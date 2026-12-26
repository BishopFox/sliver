package c2

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	implantCrypto "github.com/bishopfox/sliver/implant/sliver/source/cryptography"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/configs"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"github.com/bishopfox/sliver/util/encoders"
)

func TestHTTPStartSessionUsesHybridKeyExchange(t *testing.T) {
	profile := configs.GenerateDefaultHTTPC2Config()
	profile.Name = "hybrid-http-test"
	if err := db.SaveHTTPC2Config(profile); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Session().Where("name = ?", profile.Name).Delete(&models.HttpC2Config{}) })
	config, err := db.SaveImplantConfig(&clientpb.ImplantConfig{HTTPC2ConfigName: profile.Name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		id, _ := models.ParseUUID(config.ID)
		db.Session().Delete(&models.ImplantConfig{ID: id})
	})

	wire, implantSessionKey, err := implantCrypto.NewKeyExchange()
	if err != nil {
		t.Fatal(err)
	}
	var digest [32]byte
	copy(digest[:], wire[:32])
	build, err := db.ImplantBuildByPublicKeyDigest(digest)
	if err != nil {
		t.Fatal(err)
	}
	previousConfigID := build.ImplantConfigID
	build.ImplantConfigID = config.ID
	if _, err := db.SaveImplantBuild(build); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		restoreImplantBuildConfig(t, build, previousConfigID)
	})

	server := &SliverHTTPC2{
		ServerConf:   &clientpb.HTTPListenerReq{},
		HTTPSessions: &HTTPSessions{active: map[string]*HTTPSession{}, mutex: &sync.RWMutex{}},
	}
	request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(wire))
	response := httptest.NewRecorder()
	server.startSessionHandler(response, request, encoders.NoEncoder{})
	if response.Code != http.StatusOK {
		t.Fatalf("HTTP hybrid bootstrap status = %d, want 200", response.Code)
	}
	plaintext, err := implantCrypto.NewCipherContext(implantSessionKey).DecryptBootstrap(response.Body.Bytes())
	if err != nil {
		t.Fatalf("implant could not decrypt HTTP bootstrap response: %v", err)
	}
	sessionID := string(plaintext)
	if sessionID == "" || server.HTTPSessions.Get(sessionID) == nil {
		t.Fatal("HTTP bootstrap did not create the returned session")
	}
	if cookies := response.Result().Cookies(); len(cookies) != 1 || cookies[0].Value != sessionID {
		t.Fatal("HTTP bootstrap cookie does not identify the created session")
	}
	t.Cleanup(func() { server.HTTPSessions.Get(sessionID).ImplantConn.Close() })

	invalidWire, _, err := implantCrypto.NewKeyExchange()
	if err != nil {
		t.Fatal(err)
	}
	invalidWire[len(invalidWire)-1] ^= 1
	invalidResponse := httptest.NewRecorder()
	server.startSessionHandler(invalidResponse, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(invalidWire)), encoders.NoEncoder{})
	if invalidResponse.Code != http.StatusNotFound || len(server.HTTPSessions.active) != 1 {
		t.Fatal("HTTP bootstrap accepted an invalid key-exchange MAC")
	}
}

func restoreImplantBuildConfig(t *testing.T, build *clientpb.ImplantBuild, configID string) {
	t.Helper()
	build.ImplantConfigID = configID
	if _, err := db.SaveImplantBuild(build); err != nil {
		t.Error(err)
	}
}
