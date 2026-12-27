package version

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"google.golang.org/grpc"
)

type versionRPC struct {
	rpcpb.SliverRPCClient
	t     *testing.T
	reply *clientpb.Version
	err   error
}

func (rpc versionRPC) GetVersion(ctx context.Context, _ *commonpb.Empty, _ ...grpc.CallOption) (*clientpb.Version, error) {
	if _, ok := ctx.Deadline(); !ok {
		rpc.t.Fatal("version lookup must have a deadline")
	}
	return rpc.reply, rpc.err
}

func TestServerCompatibilityWarning(t *testing.T) {
	for _, test := range []struct {
		name    string
		server  *clientpb.Version
		message string
	}{
		{"missing version", nil, "Could not determine"},
		{"unversioned server", &clientpb.Version{Commit: "dev"}, "Could not determine"},
		{"invalid version", &clientpb.Version{Major: 2, Patch: -1}, "Could not determine"},
		{"older major", &clientpb.Version{Minor: 9}, "v0.9.0"},
		{"older minor", &clientpb.Version{Major: 1, Minor: 7, Patch: 99}, "v1.7.99"},
		{"minimum", &clientpb.Version{Major: 1, Minor: 8}, ""},
		{"later patch", &clientpb.Version{Major: 1, Minor: 8, Patch: 1}, ""},
		{"later minor", &clientpb.Version{Major: 1, Minor: 10}, ""},
		{"later major", &clientpb.Version{Major: 2}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := CheckServerCompatibility(t.Context(), versionRPC{t: t, reply: test.server})
			if test.message == "" {
				if got != "" {
					t.Errorf("compatible version produced a warning: %q", got)
				}
				return
			}
			if !strings.Contains(got, test.message) || !strings.Contains(got, "v1.8.0 or newer") {
				t.Errorf("warning %q omitted the version context or minimum", got)
			}
		})
	}
}

func TestServerCompatibilityWarningOnRPCFailure(t *testing.T) {
	warning := CheckServerCompatibility(t.Context(), versionRPC{t: t, err: errors.New("version unavailable")})
	if !strings.Contains(warning, "Could not determine") {
		t.Errorf("unexpected warning for unavailable server version: %q", warning)
	}
}
