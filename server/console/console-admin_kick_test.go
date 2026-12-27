package console

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	clientassets "github.com/bishopfox/sliver/client/assets"
	clienttransport "github.com/bishopfox/sliver/client/transport"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	servertransport "github.com/bishopfox/sliver/server/transport"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"gorm.io/gorm"
)

func TestKickOperatorClosesActiveEventStreams(t *testing.T) {
	certs.SetupCAs()

	listener := bufconn.Listen(2 * 1024 * 1024)
	grpcServer, err := servertransport.StartMtlsClientServer(listener)
	if err != nil {
		t.Fatalf("start mTLS client server: %v", err)
	}
	defer grpcServer.Stop()
	defer closeKickTestResource(t, listener, "mTLS listener")

	operatorName := uniqueKickOperatorName(t)
	t.Cleanup(func() {
		_ = removeOperator(operatorName)
		_ = certs.OperatorClientRemoveCertificate(operatorName)
		servertransport.CloseOperatorStreams(operatorName)
	})

	config := mustNewOperatorAssetsConfig(t, operatorName)
	rpcClient, conn, err := mustMTLSBufconnClient(t, listener, config)
	if err != nil {
		t.Fatalf("connect operator client: %v", err)
	}
	defer closeKickTestResource(t, conn, "operator client")

	stream, err := rpcClient.Events(context.Background(), &commonpb.Empty{})
	if err != nil {
		t.Fatalf("start events stream: %v", err)
	}

	waitForCondition(t, 3*time.Second, func() bool {
		return operatorActive(operatorName)
	}, "operator to appear in the active client registry")

	recvErr := make(chan error, 1)
	go func() {
		_, err := stream.Recv()
		recvErr <- err
	}()

	if err := kickOperator(operatorName); err != nil {
		t.Fatalf("kick operator: %v", err)
	}

	assertKickedOperatorStreamClosed(t, recvErr)

	waitForCondition(t, 3*time.Second, func() bool {
		return !operatorActive(operatorName)
	}, "operator to leave the active client registry")

	_, err = rpcClient.GetVersion(context.Background(), &commonpb.Empty{})
	if err == nil {
		t.Fatal("expected kicked operator to be denied on subsequent RPCs")
	}
	code := status.Code(err)
	if code != codes.Unauthenticated && code != codes.Unavailable {
		t.Fatalf("expected unauthenticated or unavailable after kick, got %v", err)
	}

	exists, err := operatorExists(operatorName)
	if err != nil {
		t.Fatalf("lookup operator after kick: %v", err)
	}
	if exists {
		t.Fatal("expected operator record to be removed after kick")
	}

	_, _, err = certs.OperatorClientGetCertificate(operatorName)
	if !errors.Is(err, certs.ErrCertDoesNotExist) {
		t.Fatalf("expected operator certificate to be removed after kick, got %v", err)
	}
}

func TestKickOperatorRevokesAccessWhenWireGuardIPReleaseFails(t *testing.T) {
	certs.SetupCAs()
	certs.SetupMultiplayerWGKeys()

	listener := bufconn.Listen(2 * 1024 * 1024)
	grpcServer, err := servertransport.StartMtlsClientServer(listener)
	if err != nil {
		t.Fatalf("start mTLS client server: %v", err)
	}
	defer grpcServer.Stop()
	defer closeKickTestResource(t, listener, "mTLS listener")

	operatorName := uniqueKickOperatorName(t)
	t.Cleanup(func() {
		_ = removeOperator(operatorName)
		_ = certs.OperatorClientRemoveCertificate(operatorName)
		servertransport.CloseOperatorStreams(operatorName)
	})

	config := mustNewWireGuardKickOperatorConfig(t, operatorName)

	rpcClient, conn, err := mustMTLSBufconnClient(t, listener, config)
	if err != nil {
		t.Fatalf("connect operator client: %v", err)
	}
	defer closeKickTestResource(t, conn, "operator client")

	// A successful RPC puts the operator in the authentication cache. Revocation
	// must invalidate that entry even when reservation cleanup fails.
	if _, err := rpcClient.GetVersion(context.Background(), &commonpb.Empty{}); err != nil {
		t.Fatalf("warm operator authentication cache: %v", err)
	}
	stream, err := rpcClient.Events(context.Background(), &commonpb.Empty{})
	if err != nil {
		t.Fatalf("start events stream: %v", err)
	}
	waitForCondition(t, 3*time.Second, func() bool {
		return operatorActive(operatorName)
	}, "operator to appear in the active client registry")

	recvErr := make(chan error, 1)
	go func() {
		for {
			if _, err := stream.Recv(); err != nil {
				recvErr <- err
				return
			}
		}
	}()

	rejectRelease, injectedErr := rejectKickTestWireGuardIPRelease(t, operatorName)

	if err := kickOperator(operatorName); !errors.Is(err, injectedErr) {
		t.Fatalf("kick operator error = %v, want injected WireGuard IP release failure", err)
	}

	assertOperatorPendingWireGuardCleanup(t, operatorName)
	assertKickedOperatorAccessDenied(t, rpcClient, operatorName)
	assertKickedOperatorStreamClosed(t, recvErr)

	waitForCondition(t, 3*time.Second, func() bool {
		return !operatorActive(operatorName)
	}, "operator to leave the active client registry")

	reservation := &models.WGIPReservation{}
	if err := db.Session().Where(&models.WGIPReservation{TunIP: config.WG.ClientIP}).First(reservation).Error; err != nil {
		t.Fatalf("expected failed release to leave WireGuard IP reservation: %v", err)
	}
	if reservation.OwnerType != models.WGIPOwnerTypeOperator || reservation.OwnerID != operatorName {
		t.Fatalf("unexpected WireGuard IP reservation owner: %s/%s", reservation.OwnerType, reservation.OwnerID)
	}

	rejectRelease.Store(false)
	if err := kickOperator(operatorName); err != nil {
		t.Fatalf("retry kick operator after WireGuard IP release recovers: %v", err)
	}
	err = db.Session().Where(&models.WGIPReservation{TunIP: config.WG.ClientIP}).First(&models.WGIPReservation{}).Error
	if !errors.Is(err, db.ErrRecordNotFound) {
		t.Fatalf("expected retry to release WireGuard IP reservation, got %v", err)
	}
}

func closeKickTestResource(t *testing.T, resource io.Closer, description string) {
	t.Helper()
	if err := resource.Close(); err != nil {
		t.Errorf("close %s: %v", description, err)
	}
}

func mustNewWireGuardKickOperatorConfig(t *testing.T, operatorName string) *clientassets.ClientConfig {
	t.Helper()
	configJSON, err := NewOperatorConfig(operatorName, "bufnet", 31337, []string{"all"}, true)
	if err != nil {
		t.Fatalf("generate WireGuard operator config: %v", err)
	}
	config := &clientassets.ClientConfig{}
	if err := json.Unmarshal(configJSON, config); err != nil {
		t.Fatalf("parse WireGuard operator config: %v", err)
	}
	if config.WG == nil || config.WG.ClientIP == "" {
		t.Fatal("expected WireGuard operator to have a reserved tunnel IP")
	}
	t.Cleanup(func() { _ = db.ReleaseWGIP(config.WG.ClientIP) })

	return config
}

func rejectKickTestWireGuardIPRelease(t *testing.T, operatorName string) (*atomic.Bool, error) {
	t.Helper()
	injectedErr := errors.New("injected WireGuard IP release failure")
	callbackName := "test:reject-wg-ip-release-" + operatorName
	var rejectRelease atomic.Bool
	rejectRelease.Store(true)
	if err := db.Client.Callback().Delete().Before("gorm:delete").Register(callbackName, func(tx *gorm.DB) {
		if !rejectRelease.Load() {
			return
		}
		if _, ok := tx.Statement.Dest.(*models.WGIPReservation); ok {
			_ = tx.AddError(injectedErr)
		}
	}); err != nil {
		t.Fatalf("register WireGuard IP deletion failure: %v", err)
	}
	t.Cleanup(func() {
		rejectRelease.Store(false)
		_ = db.Client.Callback().Delete().Remove(callbackName)
	})

	return &rejectRelease, injectedErr
}

func assertOperatorPendingWireGuardCleanup(t *testing.T, operatorName string) {
	t.Helper()
	exists, err := operatorExists(operatorName)
	if err != nil {
		t.Fatalf("lookup operator after failed cleanup: %v", err)
	}
	if exists {
		t.Fatal("expected operator record to be removed despite WireGuard IP release failure")
	}
	names, err := operatorNames()
	if err != nil {
		t.Fatalf("list operators after partial cleanup: %v", err)
	}
	listed := false
	for _, name := range names {
		listed = listed || name == operatorName
	}
	if !listed {
		t.Fatal("expected pending WireGuard cleanup to remain selectable for retry")
	}
}

func assertKickedOperatorAccessDenied(t *testing.T, rpcClient rpcpb.SliverRPCClient, operatorName string) {
	t.Helper()
	callCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := rpcClient.GetVersion(callCtx, &commonpb.Empty{})
	code := status.Code(err)
	if code != codes.Unauthenticated && code != codes.Unavailable {
		t.Fatalf("expected cached operator token to be rejected, got %v", err)
	}
	newStream, err := rpcClient.Events(callCtx, &commonpb.Empty{})
	if err == nil {
		_, err = newStream.Recv()
	}
	code = status.Code(err)
	if code != codes.Unauthenticated && code != codes.Unavailable {
		t.Fatalf("expected a new event stream to be rejected after kick, got %v", err)
	}

	_, _, err = certs.OperatorClientGetCertificate(operatorName)
	if !errors.Is(err, certs.ErrCertDoesNotExist) {
		t.Fatalf("expected operator certificate to be removed despite cleanup failure, got %v", err)
	}
}

func assertKickedOperatorStreamClosed(t *testing.T, recvErr <-chan error) {
	t.Helper()
	select {
	case err := <-recvErr:
		if err == nil {
			t.Fatal("expected kicked operator event stream to close")
		}
		if !errors.Is(err, io.EOF) {
			code := status.Code(err)
			if code != codes.Canceled && code != codes.Unavailable && code != codes.Unknown {
				t.Fatalf("expected stream cancellation after kick, got %v", err)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for kicked operator event stream to close")
	}
}

func mustNewOperatorAssetsConfig(t *testing.T, operatorName string) *clientassets.ClientConfig {
	t.Helper()

	configJSON, err := NewOperatorConfig(operatorName, "bufnet", 31337, []string{"all"}, false)
	if err != nil {
		t.Fatalf("generate operator config: %v", err)
	}

	config := &clientassets.ClientConfig{}
	if err := json.Unmarshal(configJSON, config); err != nil {
		t.Fatalf("parse operator config: %v", err)
	}
	return config
}

func mustMTLSBufconnClient(t *testing.T, listener *bufconn.Listener, config *clientassets.ClientConfig) (rpcpb.SliverRPCClient, *grpc.ClientConn, error) {
	t.Helper()

	dialCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := grpc.DialContext(dialCtx, "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(credentials.NewTLS(mustClientTLSConfig(t, config))),
		grpc.WithPerRPCCredentials(staticTokenAuth(config.Token)),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(clienttransport.ClientMaxReceiveMessageSize)),
		grpc.WithBlock(),
	)
	if err != nil {
		return nil, nil, err
	}
	return rpcpb.NewSliverRPCClient(conn), conn, nil
}

func mustClientTLSConfig(t *testing.T, config *clientassets.ClientConfig) *tls.Config {
	t.Helper()

	clientCert, err := tls.X509KeyPair([]byte(config.Certificate), []byte(config.PrivateKey))
	if err != nil {
		t.Fatalf("parse client certificate: %v", err)
	}

	caCertPool := x509.NewCertPool()
	caCertPool.AppendCertsFromPEM([]byte(config.CACertificate))

	return &tls.Config{
		Certificates:       []tls.Certificate{clientCert},
		RootCAs:            caCertPool,
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS13,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return clienttransport.RootOnlyVerifyCertificate(config.CACertificate, rawCerts)
		},
	}
}

func operatorActive(name string) bool {
	for _, active := range core.Clients.ActiveOperators() {
		if active == name {
			return true
		}
	}
	return false
}

func waitForCondition(t *testing.T, timeout time.Duration, predicate func() bool, description string) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func uniqueKickOperatorName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("kick-operator-%d", time.Now().UnixNano())
}

type staticTokenAuth string

func (t staticTokenAuth) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{
		"Authorization": "Bearer " + string(t),
	}, nil
}

func (staticTokenAuth) RequireTransportSecurity() bool {
	return true
}
