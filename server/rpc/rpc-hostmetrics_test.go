package rpc

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	buildcatalog "github.com/bishopfox/sliver/server/build/catalog"
	"github.com/bishopfox/sliver/server/hostmetrics"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

type metricsTestStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s metricsTestStream) Context() context.Context { return s.ctx }

// Use the generated client and server on an in-process transport. Inject
// only the authenticated identity normally supplied by mTLS and middleware.
func metricsTestClient(t *testing.T, registry *hostmetrics.Registry) rpcpb.SliverRPCClient {
	t.Helper()
	const owner = "metrics-test"
	listener := bufconn.Listen(1 << 20)
	srv := grpc.NewServer(grpc.StreamInterceptor(func(server any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		clientPeer, _ := peer.FromContext(contextWithCommonName(owner))
		ctx := peer.NewContext(stream.Context(), clientPeer)
		ctx = hostmetrics.WithReporter(ctx, owner, true, false)
		return handler(server, metricsTestStream{stream, ctx})
	}))
	rpcpb.RegisterSliverRPCServer(srv, &Server{metrics: registry})
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///hostmetrics", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
		return listener.DialContext(ctx)
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return rpcpb.NewSliverRPCClient(conn)
}

func watchNode(t *testing.T, stream rpcpb.SliverRPC_WatchHostMetricsClient, state clientpb.HostMetricsState) *clientpb.HostMetricsSnapshot {
	t.Helper()
	update, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if len(update.Sources) != 1 || update.Sources[0].State != state {
		t.Fatalf("expected one %v node, got %v", state, update.Sources)
	}
	return update.Sources[0]
}

func TestHostMetricsOverGRPC(t *testing.T) {
	t.Setenv("SLIVER_ROOT_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	registry := hostmetrics.NewRegistry()
	client := metricsTestClient(t, registry)
	regCtx, stop := context.WithCancel(metadata.AppendToOutgoingContext(ctx, hostmetrics.CapabilityHeader, "v1"))
	defer stop()
	reg, err := client.BuilderRegister(regCtx, metricsTestBuilder(t))
	if err != nil {
		t.Fatal(err)
	}
	header, err := reg.Header()
	if err != nil {
		t.Fatal(err)
	}
	ids := header.Get(hostmetrics.RegistrationHeader)
	if len(ids) != 1 || ids[0] == "" {
		t.Fatal("missing registration ID")
	}
	ready, err := reg.Recv()
	if err != nil || ready.GetEventType() != "builder-ready" {
		t.Fatalf("assigned-step registration was not ready: %v, %v", ready, err)
	}
	q := &clientpb.HostMetricsQuery{Kinds: []clientpb.HostMetricsKind{clientpb.HostMetricsKind_BUILDER}, IncludeHistory: true}
	stream, err := client.WatchHostMetrics(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	pending := watchNode(t, stream, clientpb.HostMetricsState_PENDING)
	if len(pending.History) != 138 || pending.Name != "metrics-grpc-test" || pending.SourceID == ids[0] {
		t.Fatal("invalid initial snapshot")
	}
	values := &clientpb.HostMetricsValues{RxBytesPerSec: new(0.0), TxBytesPerSec: new(500.0), DiskWriteBytesPerSec: new(4096.0), CPUPercent: new(50.0)}
	reportCtx := metadata.AppendToOutgoingContext(ctx, hostmetrics.RegistrationHeader, ids[0])
	sendMetricsReading(reportCtx, t, client, values)
	live := watchNode(t, stream, clientpb.HostMetricsState_LIVE)
	if !proto.Equal(live.Current, values) || live.Hardware.GetLogicalCPUs() != 2 || len(live.History) != 0 {
		t.Fatal("expected a live delta")
	}
	stop()
	offline := watchNode(t, stream, clientpb.HostMetricsState_OFFLINE)
	if offline.SourceID != pending.SourceID {
		t.Fatal("new source ID on disconnect")
	}
	checkMetricsHistory(ctx, t, client, offline.SourceID, values)
	closed, err := client.ReportHostMetrics(reportCtx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := closed.CloseAndRecv(); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expired registration returned %v", err)
	}
}

func metricsTestBuilder(t *testing.T) *clientpb.Builder {
	t.Helper()
	catalog, err := (&Server{}).buildCatalog()
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := catalog.Get(buildcatalog.Reference{Name: "builtin/xor"})
	if err != nil {
		t.Fatal(err)
	}
	ref := &clientpb.BuildSpecRef{Name: snapshot.Reference.Name, Version: snapshot.Reference.Version, Digest: snapshot.Reference.Digest}
	capability := proto.Clone(buildSpecProto(snapshot).Capabilities[0]).(*clientpb.BuildSpecCapability)
	capability.Targets = []*clientpb.BuildTarget{{GOOS: "windows", GOARCH: "amd64"}}
	return &clientpb.Builder{
		Name: "metrics-grpc-test", GOOS: "linux", GOARCH: "amd64", SessionToken: make([]byte, 32),
		SpecYAML: []string{string(snapshot.RawYAML)}, SpecRefs: []*clientpb.BuildSpecRef{ref},
		Capabilities: []*clientpb.BuilderCapability{{Spec: ref, Capability: capability}},
		Status: &clientpb.BuilderStatus{
			EffectiveCPUCores: 4, AvailableMemoryBytes: 100_000_000,
			Toolchains: []*clientpb.BuilderToolchainStatus{{
				Driver: "builtin", Target: &clientpb.BuildTarget{GOOS: "windows", GOARCH: "amd64"},
				Identity: "builtin", Available: true,
			}},
		},
	}
}

func sendMetricsReading(ctx context.Context, t *testing.T, client rpcpb.SliverRPCClient, values *clientpb.HostMetricsValues) {
	t.Helper()
	stream, err := client.ReportHostMetrics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&clientpb.HostMetricsReading{Hardware: &clientpb.HostHardware{LogicalCPUs: 2}, Values: values}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.CloseAndRecv(); err != nil {
		t.Fatal(err)
	}
}

func checkMetricsHistory(ctx context.Context, t *testing.T, client rpcpb.SliverRPCClient, id string, values *clientpb.HostMetricsValues) {
	t.Helper()
	update, err := client.GetHostMetrics(ctx, &clientpb.HostMetricsQuery{SourceIDs: []string{id}, IncludeHistory: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(update.Sources) != 1 || len(update.Sources[0].History) != 138 {
		t.Fatal("missing retained history")
	}
	count := uint32(0)
	for _, b := range update.Sources[0].History {
		count += b.SampleCount
		if b.SampleCount > 0 && (!proto.Equal(b.Average, values) || !proto.Equal(b.Peak, values)) {
			t.Fatal("incorrect history aggregate")
		}
	}
	if count != 1 {
		t.Fatalf("expected one retained measurement, got %d", count)
	}
}

func TestHostMonitoringDisabled(t *testing.T) {
	client := metricsTestClient(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := client.GetHostMetrics(ctx, &clientpb.HostMetricsQuery{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("disabled query: %v", err)
	}
}

// Exercise real local and remote samplers across the wire without attaching
// a reader until collection has begun. Individual gauges can be unavailable.
func TestHostMetricsContinuousCollection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r := hostmetrics.NewRegistry()
	client := metricsTestClient(t, r)
	reg := r.Register(hostmetrics.Source{Owner: "metrics-test", Name: "remote", Kind: clientpb.HostMetricsKind_BUILDER}, true)
	defer reg.Close()
	go r.Run(ctx)
	go hostmetrics.Report(ctx, client, reg.ID)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("missing local or remote measurements")
		case <-tick.C:
			update, err := client.GetHostMetrics(ctx, &clientpb.HostMetricsQuery{IncludeHistory: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(update.Sources) == 2 && hasHostSamples(update.Sources[0], clientpb.HostMetricsKind_SERVER) &&
				hasHostSamples(update.Sources[1], clientpb.HostMetricsKind_BUILDER) {
				return
			}
		}
	}
}

func hasHostSamples(node *clientpb.HostMetricsSnapshot, kind clientpb.HostMetricsKind) bool {
	if node.Kind != kind || node.State != clientpb.HostMetricsState_LIVE || node.Hardware.GetLogicalCPUs() == 0 ||
		node.Current == nil || node.ObservedAtUnixMs == 0 {
		return false
	}
	count := uint32(0)
	for _, b := range node.History {
		count += b.SampleCount
	}
	return count >= 2
}
