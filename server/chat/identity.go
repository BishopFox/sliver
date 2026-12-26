package chat

import (
	"context"

	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

type operatorKey struct{}

// LocalServerName is reserved for the trusted, in-process server console.
const LocalServerName = "server"

type operatorIdentity struct {
	id    models.UUID
	name  string
	all   bool
	local bool
}

// WithOperator binds the authenticated token account to a chat request. It copies
// only identity and permission fields so later mutation cannot change the caller.
// This must only be called by the server's authentication middleware.
func WithOperator(ctx context.Context, operator *models.Operator) context.Context {
	identity := operatorIdentity{}
	if operator != nil {
		identity = operatorIdentity{id: operator.ID, name: operator.Name, all: operator.PermissionAll}
	}
	return context.WithValue(ctx, operatorKey{}, identity)
}

// WithLocalServer identifies the in-process server console. Only the local
// bufconn authentication middleware may install this identity; network peers,
// request metadata, and operator names cannot establish local trust.
func WithLocalServer(ctx context.Context) context.Context {
	return context.WithValue(ctx, operatorKey{}, operatorIdentity{name: LocalServerName, all: true, local: true})
}

// IsLocalServer reports whether the local authentication middleware installed
// the server identity. WithOperator replaces it when authenticating a token.
func IsLocalServer(ctx context.Context) bool {
	identity, ok := ctx.Value(operatorKey{}).(operatorIdentity)
	return ok && identity.local && identity.name == LocalServerName && identity.all
}

// OperatorName returns the existing operator name after binding its authenticated
// token account to the verified mTLS certificate, or the trusted local server
// identity. Callers must separately check remote account liveness.
func OperatorName(ctx context.Context) (string, error) {
	identity, err := authenticatedOperator(ctx)
	return identity.name, err
}

// OperatorID returns the authenticated token row ID for an account-liveness check.
// The chat identity itself remains the operator name, including across rotations.
// The trusted local server has no token row and returns the nil UUID.
func OperatorID(ctx context.Context) (models.UUID, error) {
	identity, err := authenticatedOperator(ctx)
	return identity.id, err
}

func authenticatedOperator(ctx context.Context) (operatorIdentity, error) {
	identity, ok := ctx.Value(operatorKey{}).(operatorIdentity)
	if IsLocalServer(ctx) {
		return identity, nil
	}
	if !ok || identity.id == models.NilUUID() || identity.name == "" {
		return operatorIdentity{}, status.Error(codes.Unauthenticated, "chat requires an authenticated operator")
	}
	client, ok := peer.FromContext(ctx)
	if !ok || client == nil {
		return operatorIdentity{}, status.Error(codes.Unauthenticated, "chat requires a verified operator certificate")
	}
	tlsInfo, ok := client.AuthInfo.(credentials.TLSInfo)
	if !ok || len(tlsInfo.State.VerifiedChains) == 0 || len(tlsInfo.State.VerifiedChains[0]) == 0 || tlsInfo.State.VerifiedChains[0][0] == nil {
		return operatorIdentity{}, status.Error(codes.Unauthenticated, "chat requires a verified operator certificate")
	}
	if tlsInfo.State.VerifiedChains[0][0].Subject.CommonName != identity.name {
		return operatorIdentity{}, status.Error(codes.Unauthenticated, "chat operator token and certificate identities differ")
	}
	if !identity.all {
		return operatorIdentity{}, status.Error(codes.PermissionDenied, "chat requires operator permissions")
	}
	if identity.name == LocalServerName {
		return operatorIdentity{}, status.Error(codes.PermissionDenied, "chat name server is reserved for the local server console")
	}
	return identity, nil
}
