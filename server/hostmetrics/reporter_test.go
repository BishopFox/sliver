package hostmetrics

import (
	"context"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type reportClient struct {
	rpcpb.SliverRPCClient
	open func(context.Context) (rpcpb.SliverRPC_ReportHostMetricsClient, error)
}

func (c reportClient) ReportHostMetrics(ctx context.Context, _ ...grpc.CallOption) (rpcpb.SliverRPC_ReportHostMetricsClient, error) {
	return c.open(ctx)
}

type reportStream struct {
	rpcpb.SliverRPC_ReportHostMetricsClient
	send  func(*clientpb.HostMetricsReading) error
	final error
}

func (s reportStream) Send(msg *clientpb.HostMetricsReading) error { return s.send(msg) }
func (s reportStream) CloseAndRecv() (*commonpb.Empty, error)      { return nil, s.final }

func TestReportSharesSamplesAndReplacesBacklog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer func() {
			cancel()
			synctest.Wait()
			time.Sleep(Interval) // Allow the idle sampler to exit.
		}()
		calls := 0
		enriched := 0
		feed := NewReporter(func(sample *clientpb.HostMetricsReading) {
			enriched++
			sample.Values.GPUs = []*clientpb.GPUMetricsValues{{ID: "device", UtilizationPercent: new(float64(enriched))}}
		})
		feed.sample = func() *clientpb.HostMetricsReading {
			calls++
			return &clientpb.HostMetricsReading{
				Hardware: &clientpb.HostHardware{LogicalCPUs: uint32(2 + calls/4)},
				Values:   &clientpb.HostMetricsValues{CPUPercent: new(float64(calls))},
			}
		}
		slow := make(chan *clientpb.HostMetricsReading)
		fast := make(chan *clientpb.HostMetricsReading, 5)
		client := reportClient{open: func(ctx context.Context) (rpcpb.SliverRPC_ReportHostMetricsClient, error) {
			md, _ := metadata.FromOutgoingContext(ctx)
			out := fast
			if slices.Equal(md.Get(RegistrationHeader), []string{"slow"}) {
				out = slow
			} else if !slices.Equal(md.Get(RegistrationHeader), []string{"fast"}) {
				t.Errorf("unexpected registration metadata: %v", md)
			}
			return reportStream{send: func(msg *clientpb.HostMetricsReading) error {
				select {
				case out <- msg:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}}, nil
		}}
		go feed.Report(ctx, client, "slow")
		synctest.Wait() // First Send is blocked.
		go feed.Report(ctx, client, "fast")
		synctest.Wait()
		time.Sleep(3 * Interval)
		synctest.Wait()
		if calls != 4 || enriched != 4 || len(fast) != 3 {
			t.Fatalf("got %d samples, %d enrichments, %d fast reports, want 4, 4, 3", calls, enriched, len(fast))
		}
		for i, cpus := range []uint32{2, 0, 3} {
			got := <-fast
			if got.Hardware.GetLogicalCPUs() != cpus || got.Values.GetCPUPercent() != float64(i+2) || got.Values.GPUs[0].GetUtilizationPercent() != float64(i+2) {
				t.Fatalf("fast report %d = %v", i, got)
			}
		}
		if first, newest := <-slow, <-slow; first.Values.GetCPUPercent() != 1 || newest.Values.GetCPUPercent() != 4 {
			t.Errorf("slow reports = %v then %v, want first and latest only", first, newest)
		}
		time.Sleep(Interval) // Block another Send before cancellation.
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(feed.readers) != 0 {
			t.Error("blocked sender did not unsubscribe on cancellation")
		}
	})
}

func TestReportRetryAndRemoteStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := Reporter{sample: func() *clientpb.HostMetricsReading {
			return &clientpb.HostMetricsReading{Hardware: &clientpb.HostHardware{LogicalCPUs: 1}}
		}}
		attempts := 0
		failures := []codes.Code{codes.Unavailable, codes.AlreadyExists, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Unavailable}
		client := reportClient{open: func(context.Context) (rpcpb.SliverRPC_ReportHostMetricsClient, error) {
			attempts++
			if attempts > 7 {
				t.Fatal("retried an unsupported reporting RPC")
			}
			if attempts <= len(failures) {
				return nil, status.Error(failures[attempts-1], "transient")
			}
			code := codes.Unimplemented
			if attempts == 6 {
				code = codes.Unavailable
			}
			return reportStream{send: func(msg *clientpb.HostMetricsReading) error {
				if msg.Hardware == nil {
					t.Error("first report on a new stream omitted hardware")
				}
				return io.EOF
			}, final: status.Error(code, "remote status")}, nil
		}}
		start := time.Now()
		feed.Report(t.Context(), client, "")
		if attempts != 0 {
			t.Fatal("attempted reporting without a negotiated registration")
		}
		feed.Report(t.Context(), client, "registered")
		if elapsed := time.Since(start); attempts != 7 || elapsed != (1+2+4+8+16+30)*time.Second {
			t.Errorf("got %d attempts in %v, want 7 in 61s", attempts, elapsed)
		}
		time.Sleep(Interval)
	})
}

func TestReportStopsOnAuthorizationFailure(t *testing.T) {
	for _, code := range []codes.Code{codes.PermissionDenied, codes.Unauthenticated, codes.Unimplemented} {
		calls := 0
		client := reportClient{open: func(context.Context) (rpcpb.SliverRPC_ReportHostMetricsClient, error) {
			calls++
			if calls > 1 {
				t.Fatalf("retried %v", code)
			}
			return nil, status.Error(code, "permanent")
		}}
		Report(t.Context(), client, "registered")
		if calls != 1 {
			t.Errorf("%v: got %d attempts, want 1", code, calls)
		}
	}
}
