//go:build server && go_sqlite && sliver_e2e

package c2_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	implantCrypto "github.com/bishopfox/sliver/implant/sliver/source/cryptography"
	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
	implantHandlers "github.com/bishopfox/sliver/implant/sliver/source/handlers"
	"github.com/bishopfox/sliver/implant/sliver/source/transports/dnsclient"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"github.com/bishopfox/sliver/server/assets"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/configs"
	"github.com/bishopfox/sliver/server/core"
	serverCrypto "github.com/bishopfox/sliver/server/cryptography"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"github.com/bishopfox/sliver/server/generate"
	"github.com/bishopfox/sliver/server/transport"
	"google.golang.org/protobuf/proto"
	uuid "uuid"
)

const dnsE2EEchoMsgType = uint32(0x7fffffff)

func TestDNS_EndToEndPingRPC(t *testing.T) {
	for _, noTXT := range []bool{false, true} {
		t.Run(fmt.Sprintf("AAAA=%t", noTXT), func(t *testing.T) {
			testDNSEndToEndPingRPC(t, noTXT)
		})
	}
}

func TestDNS_AV1GarbledImplantPingRPC(t *testing.T) {
	t.Cleanup(func() {
		for _, session := range core.Sessions.All() {
			core.Sessions.Remove(session.ID)
		}
	})
	certs.SetupCAs()
	assets.Setup(false, false)
	grpcServer, grpcListener, err := transport.LocalListener()
	if err != nil {
		t.Fatalf("start local grpc listener: %v", err)
	}
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = grpcListener.Close()
	})
	rpcConn, err := dialBufConn(context.Background(), grpcListener)
	if err != nil {
		t.Fatalf("dial grpc/bufconn: %v", err)
	}
	t.Cleanup(func() { _ = rpcConn.Close() })
	rpcClient := rpcpb.NewSliverRPCClient(rpcConn)
	dnsParent := "av1.example.com."
	dnsPort := freeUDPPort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dnsListener, err := rpcClient.StartDNSListener(ctx, &clientpb.DNSListenerReq{
		Domains: []string{dnsParent}, Canaries: false, Host: "127.0.0.1", Port: dnsPort,
	})
	if err != nil {
		t.Fatalf("StartDNSListener: %v", err)
	}
	t.Cleanup(func() {
		if job := core.Jobs.Get(int(dnsListener.JobID)); job != nil {
			job.JobCtrl <- true
		}
		_ = db.DeleteListener(dnsListener.JobID)
	})
	config := &clientpb.ImplantConfig{
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Format: clientpb.OutputFormat_EXECUTABLE,
		IncludeDNS: true, ObfuscateSymbols: true, NetGoEnabled: true,
		ReconnectInterval: int64(time.Second), MaxConnectionErrors: 20,
		C2: []*clientpb.ImplantC2{{URL: fmt.Sprintf("dns://%s?resolvers=127.0.0.1:%d&timeout=250ms&retry-wait=50ms&retry-count=10&max-errors=10&workers-per-resolver=1", dnsParent, dnsPort)}},
	}
	build, err := generate.GenerateConfig("av1-dns-garbled", config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveImplantBuild(build); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Session().Where("name = ?", build.Name).Delete(&models.ImplantBuild{}).Error })
	adapter := generate.SliverCoreAdapter{}
	output, err := adapter.Compile(ctx, build.Name, build, config, configs.GenerateDefaultHTTPC2Config().ImplantConfig)
	if err != nil {
		t.Fatalf("compile garbled DNS implant: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(filepath.Dir(output))) })
	var logs bytes.Buffer
	implant := exec.Command(output)
	implant.Stdout = &logs
	implant.Stderr = &logs
	if err := implant.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if implant.Process != nil {
			_ = implant.Process.Kill()
		}
		_ = implant.Wait()
		if logs.Len() > 0 {
			t.Logf("garbled DNS implant logs:\n%s", logs.Bytes())
		}
	})
	sessionID := waitForSessionID(t, 30*time.Second)
	const nonce = int32(0x61d15)
	pingResp, err := rpcClient.Ping(ctx, &sliverpb.Ping{
		Nonce: nonce, Request: &commonpb.Request{SessionID: sessionID, Timeout: int64(10 * time.Second)},
	})
	if err != nil {
		t.Fatalf("Ping garbled DNS implant: %v", err)
	}
	if pingResp.Nonce != nonce {
		t.Fatalf("ping nonce mismatch: %d != %d", pingResp.Nonce, nonce)
	}
}

func testDNSEndToEndPingRPC(t *testing.T, noTXT bool) {
	t.Helper()
	// NOTE: If you run this test in a restricted environment where writes to
	// `~/.sliver` are blocked, set `SLIVER_ROOT_DIR` to a writable temp dir.

	t.Cleanup(func() {
		for _, session := range core.Sessions.All() {
			core.Sessions.Remove(session.ID)
		}
	})

	setupDNSKeyExImplantBuild(t)

	grpcServer, grpcListener, err := transport.LocalListener()
	if err != nil {
		t.Fatalf("start local grpc listener: %v", err)
	}
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = grpcListener.Close()
	})

	rpcConn, err := dialBufConn(context.Background(), grpcListener)
	if err != nil {
		t.Fatalf("dial grpc/bufconn: %v", err)
	}
	t.Cleanup(func() { _ = rpcConn.Close() })
	rpcClient := rpcpb.NewSliverRPCClient(rpcConn)

	dnsParent := "e2e.example.com."
	dnsPort := freeUDPPort(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dnsListener, err := rpcClient.StartDNSListener(ctx, &clientpb.DNSListenerReq{
		Domains:  []string{dnsParent},
		Canaries: false,
		Host:     "127.0.0.1",
		Port:     dnsPort,
	})
	if err != nil {
		t.Fatalf("StartDNSListener: %v", err)
	}
	t.Cleanup(func() {
		if job := core.Jobs.Get(int(dnsListener.JobID)); job != nil {
			job.JobCtrl <- true
		}
		_ = db.DeleteListener(dnsListener.JobID)
	})

	// Give the UDP listener a moment to bind before the implant starts sending queries.
	time.Sleep(50 * time.Millisecond)

	stopImplant := startTestDNSImplant(t, dnsParent, dnsPort, noTXT)
	t.Cleanup(stopImplant)

	sessionID := waitForSessionID(t, 10*time.Second)

	pingReq := &sliverpb.Ping{
		Nonce: 31337,
		Request: &commonpb.Request{
			SessionID: sessionID,
			Timeout:   int64(5 * time.Second),
		},
	}
	pingResp, err := rpcClient.Ping(ctx, pingReq)
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if pingResp.Nonce != pingReq.Nonce {
		t.Fatalf("ping nonce mismatch: %d != %d", pingResp.Nonce, pingReq.Nonce)
	}

	// Extra validation: send a larger request/response directly via the session to
	// force message fragmentation and reassembly over the DNS C2 transport.
	session := core.Sessions.Get(sessionID)
	if session == nil {
		t.Fatalf("session not found: %s", sessionID)
	}
	large := make([]byte, 8192)
	if _, err := rand.Read(large); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	resp, err := session.Request(dnsE2EEchoMsgType, 20*time.Second, large)
	if err != nil {
		t.Fatalf("session.Request(echo): %v", err)
	}
	if !bytesEqual(resp, large) {
		t.Fatalf("echo response mismatch: %d != %d bytes", len(resp), len(large))
	}
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func freeUDPPort(t *testing.T) uint32 {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer conn.Close()
	_, portStr, err := net.SplitHostPort(conn.LocalAddr().String())
	if err != nil {
		t.Fatalf("split udp addr: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse udp port: %v", err)
	}
	if port <= 0 || 65535 < port {
		t.Fatalf("unexpected udp port: %d", port)
	}
	return uint32(port)
}

func setupDNSKeyExImplantBuild(t *testing.T) {
	t.Helper()

	certs.SetupCAs()
	serverHybridKeyPair := serverCrypto.HybridServerKeyPair()
	peerHybridKeyPair, err := serverCrypto.RandomHybridKeyPair()
	if err != nil {
		t.Fatalf("random hybrid key pair: %v", err)
	}
	authSecret := make([]byte, 32)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatalf("random authentication secret: %v", err)
	}
	signingSeed := make([]byte, 32)
	if _, err := rand.Read(signingSeed); err != nil {
		t.Fatalf("random envelope signing seed: %v", err)
	}
	authSecretString := base64.RawStdEncoding.EncodeToString(authSecret)
	signingSeedString := base64.RawStdEncoding.EncodeToString(signingSeed)
	pqSeedBytes := make([]byte, signatures.SeedSize)
	if _, err := rand.Read(pqSeedBytes); err != nil {
		t.Fatal(err)
	}
	signer, err := signatures.NewPrivateKey(signingSeed, pqSeedBytes)
	if err != nil {
		t.Fatal(err)
	}
	pqSeed := base64.RawStdEncoding.EncodeToString(pqSeedBytes)
	signingPublic := base64.RawStdEncoding.EncodeToString(signer.PublicKey().Bytes())
	signingKeyID := signer.PublicKey().ID()
	signingID := hex.EncodeToString(signingKeyID[:])
	serverPublic, err := serverCrypto.EnvelopeServerPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	implantCrypto.SetEnvelopeSecrets(signingSeedString, pqSeed, serverPublic)
	peerSignature, err := serverCrypto.EnvelopeServerSignPeerKey([]byte(peerHybridKeyPair.Public))
	if err != nil {
		t.Fatal(err)
	}
	implantCrypto.SetSecrets(
		peerHybridKeyPair.Public,
		peerHybridKeyPair.Private,
		peerSignature,
		serverHybridKeyPair.Public,
		authSecretString,
		signingSeedString,
		"",
	)

	digest := sha256.Sum256([]byte(peerHybridKeyPair.Public))
	publicKeyDigest := hex.EncodeToString(digest[:])
	implantBuild := &models.ImplantBuild{
		Name:                  "test-" + publicKeyDigest,
		PeerPublicKey:         peerHybridKeyPair.Public,
		PeerPublicKeyDigest:   publicKeyDigest,
		PeerPrivateKey:        peerHybridKeyPair.Private,
		HybridServerPublicKey: serverHybridKeyPair.Public,
		KeyExchangeAuthSecret: authSecretString,
		EnvelopeSigningSeed:   signingSeedString,
		EnvelopePQSigningSeed: pqSeed, EnvelopeSigningPublicKey: signingPublic,
		EnvelopeSigningKeyID: signingID, EnvelopeServerPublicKey: serverPublic,
		EnvelopeSignatureSuite: signatures.SuiteEd25519MLDSA65,
	}

	if err := db.Session().Create(implantBuild).Error; err != nil {
		t.Fatalf("create implant build: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Session().Delete(implantBuild).Error
	})
}

func startTestDNSImplant(t *testing.T, dnsParent string, dnsPort uint32, noTXT bool) func() {
	t.Helper()

	opts := &dnsclient.DNSOptions{
		QueryTimeout:       250 * time.Millisecond,
		RetryWait:          50 * time.Millisecond,
		RetryCount:         10,
		MaxErrors:          10,
		WorkersPerResolver: 1,
		NoTXT:              noTXT,
		ForceResolvers:     fmt.Sprintf("127.0.0.1:%d", dnsPort),
	}

	// Starting the UDP listener is asynchronous relative to the gRPC call that
	// created it. Retry session init for a short time to avoid flakes.
	var (
		client *dnsclient.SliverDNSClient
		err    error
	)
	deadline := time.Now().Add(5 * time.Second)
	for {
		client, err = dnsclient.DNSStartSession(dnsParent, opts)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("DNSStartSession: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	register := &sliverpb.Register{
		Name:              "e2e-dns",
		Hostname:          "localhost",
		Uuid:              uuid.NewV4().String(),
		Username:          "unit-test",
		Os:                runtime.GOOS,
		Arch:              runtime.GOARCH,
		Pid:               int32(os.Getpid()),
		Filename:          "sliver-e2e",
		ActiveC2:          "dns://e2e",
		Version:           "e2e",
		ReconnectInterval: 0,
		ProxyURL:          "",
		Locale:            "en_US",
	}
	regData, err := proto.Marshal(register)
	if err != nil {
		t.Fatalf("marshal register: %v", err)
	}
	if err := client.WriteEnvelope(&sliverpb.Envelope{Type: sliverpb.MsgRegister, Data: regData}); err != nil {
		t.Fatalf("send register: %v", err)
	}

	handlers := implantHandlers.GetSystemHandlers()
	abort := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-abort:
				return
			default:
			}

			envelope, err := client.ReadEnvelope()
			switch err {
			case nil:
				if envelope == nil {
					time.Sleep(25 * time.Millisecond)
					continue
				}
			case dnsclient.ErrTimeout:
				continue
			case dnsclient.ErrClosed:
				return
			default:
				// Treat transient resolver errors as retryable in this test loop.
				continue
			}

			if envelope.ID == 0 {
				continue
			}
			if envelope.Type == dnsE2EEchoMsgType {
				_ = client.WriteEnvelope(&sliverpb.Envelope{ID: envelope.ID, Data: envelope.Data})
				continue
			}

			handler, ok := handlers[envelope.Type]
			if !ok {
				_ = client.WriteEnvelope(&sliverpb.Envelope{ID: envelope.ID, UnknownMessageType: true})
				continue
			}

			handler(envelope.Data, func(data []byte, err error) {
				_ = err
				_ = client.WriteEnvelope(&sliverpb.Envelope{ID: envelope.ID, Data: data})
			})
		}
	}()

	return func() {
		close(abort)
		_ = client.CloseSession()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
}
