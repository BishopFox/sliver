package chat

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"testing"

	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

func chatIdentityPeer(ctx context.Context, name string, verified bool) context.Context {
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: name}}
	state := tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}
	if verified {
		state.VerifiedChains = [][]*x509.Certificate{{leaf}}
	}
	return peer.NewContext(ctx, &peer.Peer{AuthInfo: credentials.TLSInfo{State: state}})
}

func TestOperatorIdentityRequiresMatchingAuthenticatedCertificate(t *testing.T) {
	operator := &models.Operator{ID: models.NewUUID(), Name: "Alice", PermissionAll: true}
	ctx := WithOperator(context.Background(), operator)
	for _, tc := range []struct {
		name string
		ctx  context.Context
		code codes.Code
	}{
		{"matching", chatIdentityPeer(ctx, "Alice", true), codes.OK},
		{"other certificate", chatIdentityPeer(ctx, "Bob", true), codes.Unauthenticated},
		{"case mismatch", chatIdentityPeer(ctx, "alice", true), codes.Unauthenticated},
		{"unverified certificate", chatIdentityPeer(ctx, "Alice", false), codes.Unauthenticated},
		{"no certificate", ctx, codes.Unauthenticated},
		{"no token identity", chatIdentityPeer(context.Background(), "Alice", true), codes.Unauthenticated},
		{"unmarked local context", context.Background(), codes.Unauthenticated},
		{"nil token account", chatIdentityPeer(WithOperator(context.Background(), nil), "Alice", true), codes.Unauthenticated},
		{"empty account ID", chatIdentityPeer(WithOperator(context.Background(), &models.Operator{Name: "Alice", PermissionAll: true}), "Alice", true), codes.Unauthenticated},
		{"builder", chatIdentityPeer(WithOperator(context.Background(), &models.Operator{ID: models.NewUUID(), Name: "Alice", PermissionBuilder: true}), "Alice", true), codes.PermissionDenied},
		{"crackstation", chatIdentityPeer(WithOperator(context.Background(), &models.Operator{ID: models.NewUUID(), Name: "Alice", PermissionCrackstation: true}), "Alice", true), codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, err := OperatorName(tc.ctx)
			if status.Code(err) != tc.code {
				t.Fatalf("OperatorName returned %q, %v; want %s", name, err, tc.code)
			}
			id, err := OperatorID(tc.ctx)
			if status.Code(err) != tc.code {
				t.Fatalf("OperatorID returned %s, %v; want %s", id, err, tc.code)
			}
			if tc.code == codes.OK && (name != operator.Name || id != operator.ID) {
				t.Fatalf("unexpected authenticated identity: %q, %s", name, id)
			}
			if tc.code != codes.OK && (name != "" || id != models.NilUUID()) {
				t.Fatalf("rejected identity was returned: %q, %s", name, id)
			}
		})
	}
}

func TestLocalServerIdentityRequiresTrustedContext(t *testing.T) {
	ctx := WithLocalServer(context.Background())
	name, err := OperatorName(ctx)
	if err != nil || name != LocalServerName || !IsLocalServer(ctx) {
		t.Fatalf("trusted local identity: %q, %v", name, err)
	}
	id, err := OperatorID(ctx)
	if err != nil || id != models.NilUUID() {
		t.Fatalf("local server unexpectedly requires a token row: %s, %v", id, err)
	}
	assertRemoteIdentityCannotRetainLocalPrivileges(ctx, t)
}

func assertRemoteIdentityCannotRetainLocalPrivileges(ctx context.Context, t *testing.T) {
	t.Helper()
	// A certificate common name cannot create the private local marker.
	untrusted := chatIdentityPeer(context.Background(), LocalServerName, true)
	if name, err := OperatorName(untrusted); status.Code(err) != codes.Unauthenticated || name != "" || IsLocalServer(untrusted) {
		t.Fatalf("certificate impersonated local server: %q, %v", name, err)
	}
	remote := &models.Operator{ID: models.NewUUID(), Name: LocalServerName, PermissionAll: true}
	untrusted = chatIdentityPeer(WithOperator(ctx, remote), LocalServerName, true)
	if name, err := OperatorName(untrusted); status.Code(err) != codes.PermissionDenied || name != "" || IsLocalServer(untrusted) {
		t.Fatalf("remote token impersonated reserved server identity: %q, %v", name, err)
	}
	remote.Name = "Alice"
	remoteCtx := chatIdentityPeer(WithOperator(ctx, remote), remote.Name, true)
	if name, err := OperatorName(remoteCtx); err != nil || name != remote.Name || IsLocalServer(remoteCtx) {
		t.Fatalf("token authentication retained local privileges: %q, %v", name, err)
	}
	if cleared := WithOperator(ctx, nil); IsLocalServer(cleared) {
		t.Fatal("empty token identity retained local privileges")
	}
}

func TestOperatorIdentityCopiesAuthenticationState(t *testing.T) {
	id := models.NewUUID()
	operator := &models.Operator{ID: id, Name: "Alice", PermissionAll: true}
	ctx := chatIdentityPeer(WithOperator(context.Background(), operator), "Alice", true)
	operator.ID, operator.Name, operator.PermissionAll = models.NewUUID(), "Bob", false
	name, err := OperatorName(ctx)
	if err != nil || name != "Alice" {
		t.Fatalf("mutating original account changed authenticated name: %q, %v", name, err)
	}
	gotID, err := OperatorID(ctx)
	if err != nil || gotID != id {
		t.Fatalf("mutating original account changed authenticated row: %s, %v", gotID, err)
	}
}
