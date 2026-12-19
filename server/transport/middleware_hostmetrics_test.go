package transport

import (
	"context"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/db/models"
	"github.com/bishopfox/sliver/server/hostmetrics"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestHostMetricsPermissions(t *testing.T) {
	for _, tc := range []struct {
		operator models.Operator
		read     bool
		builder  bool
		station  bool
	}{
		{operator: models.Operator{Name: "none"}},
		{operator: models.Operator{Name: "builder", PermissionBuilder: true}, builder: true},
		{operator: models.Operator{Name: "station", PermissionCrackstation: true}, station: true},
		{operator: models.Operator{Name: "both", PermissionBuilder: true, PermissionCrackstation: true}, builder: true, station: true},
		{operator: models.Operator{Name: "full", PermissionAll: true}, read: true, builder: true, station: true},
	} {
		t.Run(tc.operator.Name, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), Operator, &tc.operator)
			check := func(method string, err error, called, allowed bool) {
				t.Helper()
				want := codes.PermissionDenied
				if allowed {
					want = codes.OK
				}
				if status.Code(err) != want || called != allowed {
					t.Errorf("%s returned %v, called=%t, want %v, called=%t", method, err, called, want, allowed)
				}
			}

			get := &grpc.UnaryServerInfo{FullMethod: rpcpb.SliverRPC_GetHostMetrics_FullMethodName}
			called := false
			_, err := permissionsUnaryServerInterceptor()(ctx, nil, get, func(context.Context, any) (any, error) {
				called = true
				return nil, nil
			})
			check(get.FullMethod, err, called, tc.read)

			stream := &trackedServerStream{ctx: ctx}
			watch := &grpc.StreamServerInfo{FullMethod: rpcpb.SliverRPC_WatchHostMetrics_FullMethodName, IsServerStream: true}
			called = false
			err = permissionsStreamServerInterceptor()(nil, stream, watch, func(_ any, ss grpc.ServerStream) error {
				called = true
				if hostmetrics.CanReport(ss.Context(), tc.operator.Name, clientpb.HostMetricsKind_BUILDER) {
					t.Error("watch stream received reporting permissions")
				}
				return nil
			})
			check(watch.FullMethod, err, called, tc.read)

			report := &grpc.StreamServerInfo{FullMethod: rpcpb.SliverRPC_ReportHostMetrics_FullMethodName, IsClientStream: true}
			called = false
			err = permissionsStreamServerInterceptor()(nil, stream, report, func(_ any, ss grpc.ServerStream) error {
				called = true
				for kind, want := range map[clientpb.HostMetricsKind]bool{
					clientpb.HostMetricsKind_BUILDER:      tc.builder,
					clientpb.HostMetricsKind_CRACKSTATION: tc.station,
					clientpb.HostMetricsKind_SERVER:       false,
					clientpb.HostMetricsKind(-1):          false,
				} {
					if got := hostmetrics.CanReport(ss.Context(), tc.operator.Name, kind); got != want {
						t.Errorf("CanReport(%v) = %t, want %t", kind, got, want)
					}
					if hostmetrics.CanReport(ss.Context(), "another-operator", kind) {
						t.Errorf("accepted mismatched peer for %v", kind)
					}
				}
				return nil
			})
			check(report.FullMethod, err, called, tc.builder || tc.station)
		})
	}
}

func TestHostMetricsMissingReporterIdentity(t *testing.T) {
	ctx := hostmetrics.WithReporter(context.Background(), "", true, true)
	if hostmetrics.CanReport(ctx, "", clientpb.HostMetricsKind_BUILDER) {
		t.Fatal("accepted an empty operator and peer name")
	}
}

func TestHostMetricsPayloadLoggingDisabled(t *testing.T) {
	unary, stream := serverConfig.Logs.GRPCUnaryPayloads, serverConfig.Logs.GRPCStreamPayloads
	serverConfig.Logs.GRPCUnaryPayloads, serverConfig.Logs.GRPCStreamPayloads = true, true
	t.Cleanup(func() {
		serverConfig.Logs.GRPCUnaryPayloads, serverConfig.Logs.GRPCStreamPayloads = unary, stream
	})
	ctx := context.Background()
	if deciderUnary(ctx, rpcpb.SliverRPC_GetHostMetrics_FullMethodName, nil) {
		t.Error("payload logging enabled for GetHostMetrics")
	}
	for _, method := range []string{rpcpb.SliverRPC_ReportHostMetrics_FullMethodName, rpcpb.SliverRPC_WatchHostMetrics_FullMethodName} {
		if deciderStream(ctx, method, nil) {
			t.Errorf("payload logging enabled for %s", method)
		}
	}
}
