package hostmetrics

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func onlyNode(t *testing.T, update *clientpb.HostMetricsUpdate, state clientpb.HostMetricsState) *clientpb.HostMetricsSnapshot {
	t.Helper()
	if len(update.Sources) != 1 || update.Sources[0].State != state {
		t.Fatalf("expected one %v node, got %v", state, update.Sources)
	}
	return update.Sources[0]
}

func TestRegistryLifecycle(t *testing.T) {
	now := time.Unix(1000, 0)
	r := NewRegistry()
	r.now = func() time.Time { return now }
	source := Source{Kind: clientpb.HostMetricsKind_BUILDER, Owner: "a", Name: "one"}
	reg := r.Register(source, true)
	legacy := r.Register(Source{Kind: clientpb.HostMetricsKind_CRACKSTATION, HostUUID: "other"}, false)
	defer legacy.Close()
	legacyOnly, _ := r.Read(&clientpb.HostMetricsQuery{Kinds: []clientpb.HostMetricsKind{clientpb.HostMetricsKind_CRACKSTATION}}, nil)
	onlyNode(t, legacyOnly, clientpb.HostMetricsState_UNSUPPORTED)
	q := &clientpb.HostMetricsQuery{Kinds: []clientpb.HostMetricsKind{source.Kind}, IncludeHistory: true}
	update, cursor := r.Read(q, nil)
	id := onlyNode(t, update, clientpb.HostMetricsState_PENDING).SourceID
	q.SourceIDs = []string{id}
	if id == reg.ID || id == "" {
		t.Fatal("public source ID must not be a registration ID")
	}
	ctx := WithReporter(t.Context(), "a", true, false)
	if _, err := r.BeginReport(ctx, reg.ID, "a"); err != nil {
		t.Fatal(err)
	}
	reading := &clientpb.HostMetricsReading{Hardware: &clientpb.HostHardware{LogicalCPUs: 4}, Values: &clientpb.HostMetricsValues{CPUPercent: new(0.0)}}
	if err := reg.Report(reading); err != nil {
		t.Fatal(err)
	}
	update, cursor = r.Read(q, cursor)
	live := onlyNode(t, update, clientpb.HostMetricsState_LIVE)
	if live.Hardware.GetLogicalCPUs() != 4 || live.Current.CPUPercent == nil || live.ObservedAtUnixMs != now.UnixMilli() || len(live.History) > 0 {
		t.Fatal("wrong initial live update")
	}
	now = now.Add(Interval)
	if err := reg.Report(&clientpb.HostMetricsReading{Values: &clientpb.HostMetricsValues{CPUPercent: new(40.0)}}); err != nil {
		t.Fatal(err)
	}
	update, cursor = r.Read(q, cursor)
	if onlyNode(t, update, clientpb.HostMetricsState_LIVE).Hardware != nil {
		t.Fatal("repeated unchanged inventory")
	}
	update, cursor = r.Read(q, cursor)
	if len(update.Sources) != 0 {
		t.Fatal("unchanged source sent again")
	}
	now = now.Add(staleAfter)
	update, cursor = r.Read(q, cursor)
	onlyNode(t, update, clientpb.HostMetricsState_STALE)
	reg.Close()
	update, cursor = r.Read(q, cursor)
	onlyNode(t, update, clientpb.HostMetricsState_OFFLINE)
	now = now.Add(historySeconds*time.Second - staleAfter)
	update, _ = r.Read(q, cursor)
	if len(update.Sources) != 0 || !slices.Equal(update.RemovedSourceIDs, []string{id}) || len(r.sources) != 1 {
		t.Fatal("failed to remove expired source")
	}
}

func TestRegistrationOwnership(t *testing.T) {
	r := NewRegistry()
	source := Source{Kind: clientpb.HostMetricsKind_BUILDER, Owner: "owner", Name: "node"}
	reg := r.Register(source, true)
	ctx := WithReporter(t.Context(), "owner", true, false)
	for _, tc := range []struct {
		ctx      context.Context
		peer, id string
	}{
		{ctx, "other", reg.ID}, {ctx, "owner", "missing"}, {t.Context(), "owner", reg.ID},
		{WithReporter(t.Context(), "owner", false, true), "owner", reg.ID},
		{WithReporter(t.Context(), "other", true, false), "other", reg.ID},
	} {
		if _, err := r.BeginReport(tc.ctx, tc.id, tc.peer); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("unauthorized stream: %v", err)
		}
	}
	if _, err := r.BeginReport(ctx, reg.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.BeginReport(ctx, reg.ID, "owner"); status.Code(err) != codes.AlreadyExists {
		t.Fatal("duplicate writer")
	}
	v := &clientpb.HostMetricsReading{Hardware: &clientpb.HostHardware{}, Values: &clientpb.HostMetricsValues{RxBytesPerSec: new(1.0)}}
	if err := reg.Report(v); err != nil {
		t.Fatal(err)
	}
	if err := reg.Report(v); status.Code(err) != codes.ResourceExhausted {
		t.Fatal("no report rate limit")
	}
	reg.Close()
	replacement := r.Register(source, true)
	defer replacement.Close()
	if _, err := r.BeginReport(ctx, reg.ID, "owner"); status.Code(err) != codes.PermissionDenied {
		t.Fatal("stale registration ID accepted")
	}
	if err := reg.Report(v); status.Code(err) != codes.FailedPrecondition {
		t.Fatal("old stream accepted")
	}
	if replacement.ID == reg.ID || replacement.source.id != reg.source.id {
		t.Fatal("incorrect series identity after reconnect")
	}
	update, _ := r.Read(&clientpb.HostMetricsQuery{IncludeHistory: true}, nil)
	node := onlyNode(t, update, clientpb.HostMetricsState_PENDING)
	if node.Current != nil || len(node.History) != 138 {
		t.Fatal("old sample presented as live or history missing")
	}
}

func TestGPUVisibilityAndValidation(t *testing.T) {
	r := NewRegistry()
	s := Source{Kind: clientpb.HostMetricsKind_CRACKSTATION, Owner: "a", HostUUID: "uuid"}
	reg := r.Register(s, true)
	defer reg.Close()
	ctx := WithReporter(t.Context(), "a", false, true)
	if _, err := r.BeginReport(ctx, reg.ID, "a"); err != nil {
		t.Fatal(err)
	}
	v := &clientpb.HostMetricsReading{
		Hardware: &clientpb.HostHardware{MemoryTotalBytes: 100, GPUs: []*clientpb.GPUHardware{{ID: "g", Name: "GPU"}}},
		Values:   &clientpb.HostMetricsValues{CPUPercent: new(0.0), GPUs: []*clientpb.GPUMetricsValues{{ID: "g", TemperatureCelsius: new(40.0)}}},
	}
	if err := validateReading(v, nil, clientpb.HostMetricsKind_BUILDER); status.Code(err) != codes.InvalidArgument {
		t.Fatal("accepted GPU metrics for builder")
	}
	for _, mutate := range []func(*clientpb.HostMetricsReading){
		func(v *clientpb.HostMetricsReading) { v.Hardware = nil },
		func(v *clientpb.HostMetricsReading) { v.Values.CPUPercent = new(math.NaN()) },
		func(v *clientpb.HostMetricsReading) { v.Values.DiskReadOpsPerSec = new(math.Inf(1)) },
		func(v *clientpb.HostMetricsReading) { v.Values.MemoryUsedBytes = new(101.0) },
		func(v *clientpb.HostMetricsReading) { v.Values.GPUs[0].ID = "missing" },
		func(v *clientpb.HostMetricsReading) { v.Values.GPUs[0].FanPercent = new(101.0) },
		func(v *clientpb.HostMetricsReading) { v.Values.GPUs = append(v.Values.GPUs, v.Values.GPUs[0]) },
	} {
		bad := proto.CloneOf(v)
		mutate(bad)
		if err := reg.Report(bad); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("accepted invalid report: %v", err)
		}
	}
	if err := reg.Report(v); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{false, true, false} {
		update, _ := r.Read(&clientpb.HostMetricsQuery{IncludeGPU: want, IncludeHistory: true}, nil)
		node := onlyNode(t, update, clientpb.HostMetricsState_LIVE)
		var samples int
		for _, b := range node.History {
			samples += len(b.Average.GetGPUs())
		}
		if (len(node.Current.GPUs) > 0) != want || (len(node.Hardware.GPUs) > 0) != want || (samples > 0) != want {
			t.Fatalf("incorrect GPU filtering: include=%v", want)
		}
	}
}
