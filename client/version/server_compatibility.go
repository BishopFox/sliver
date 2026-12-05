// Package version provides version and compatibility checks for Sliver clients.
package version

import (
	"context"
	"fmt"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
)

// CheckServerCompatibility returns an advisory for an operator or builder connection.
func CheckServerCompatibility(ctx context.Context, rpc rpcpb.SliverRPCClient) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	server, err := rpc.GetVersion(ctx, &commonpb.Empty{})
	if err != nil {
		return ServerCompatibilityWarning(nil)
	}
	return ServerCompatibilityWarning(server)
}

// ServerCompatibilityWarning checks the version triple reported by GetVersion.
func ServerCompatibilityWarning(server *clientpb.Version) string {
	if server == nil || server.Major < 0 || server.Minor < 0 || server.Patch < 0 ||
		(server.Major == 0 && server.Minor == 0 && server.Patch == 0) {
		return "Could not determine the server version. This release expects v1.8.0 or newer."
	}
	if server.Major < 1 || (server.Major == 1 && server.Minor < 8) {
		return fmt.Sprintf("Server reports v%d.%d.%d. This release expects v1.8.0 or newer.", server.Major, server.Minor, server.Patch)
	}
	return ""
}
