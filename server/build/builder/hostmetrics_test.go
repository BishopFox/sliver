package builder

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/hostmetrics"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type metricsClient struct {
	rpcpb.SliverRPCClient
	header     metadata.MD
	advertised bool
	reports    chan context.Context
	stop       chan struct{}
}

type registrationStream struct {
	rpcpb.SliverRPC_BuilderRegisterClient
	client *metricsClient
	ctx    context.Context
}

func (s registrationStream) Header() (metadata.MD, error) { return s.client.header, nil }

func (s registrationStream) Recv() (*clientpb.Event, error) {
	select {
	case <-s.client.stop:
	case <-s.ctx.Done():
	}
	return nil, io.EOF
}

func (c *metricsClient) BuilderRegister(ctx context.Context, _ *clientpb.Builder, _ ...grpc.CallOption) (rpcpb.SliverRPC_BuilderRegisterClient, error) {
	md, _ := metadata.FromOutgoingContext(ctx)
	c.advertised = len(md.Get(hostmetrics.CapabilityHeader)) == 1
	return registrationStream{client: c, ctx: ctx}, nil
}

func (c *metricsClient) ReportHostMetrics(ctx context.Context, _ ...grpc.CallOption) (rpcpb.SliverRPC_ReportHostMetricsClient, error) {
	c.reports <- ctx
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestBuilderMonitoringNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name             string
		disabled, legacy bool
		cancelParent     bool
	}{
		{name: "supported"}, {name: "legacy", legacy: true}, {name: "disabled", disabled: true},
		{name: "parent canceled", cancelParent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &metricsClient{reports: make(chan context.Context, 1), stop: make(chan struct{})}
			if !tc.legacy {
				client.header = metadata.Pairs(hostmetrics.RegistrationHeader, "assigned")
			}
			b := NewBuilder(&clientpb.Builder{Name: "test"}, nil, client, nil)
			b.DisableHostMetrics = tc.disabled
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			events, err := b.buildEvents(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if client.advertised == tc.disabled {
				t.Fatal("wrong monitoring capability")
			}
			timeout := time.After(5 * time.Second)
			var report context.Context
			if !tc.disabled && !tc.legacy {
				report = waitForReport(t, client.reports, timeout)
			}
			if tc.cancelParent {
				cancel()
			} else {
				close(client.stop)
			}
			select {
			case _, ok := <-events:
				if ok {
					t.Fatal("expected registration to close")
				}
			case <-timeout:
				t.Fatal("registration did not exit")
			}
			if report != nil {
				select {
				case <-report.Done():
				case <-timeout:
					t.Fatal("report outlived registration")
				}
			}
			if len(client.reports) != 0 {
				t.Fatal("unexpected reporting stream")
			}
		})
	}
}

func waitForReport(t *testing.T, reports <-chan context.Context, timeout <-chan time.Time) context.Context {
	t.Helper()
	select {
	case report := <-reports:
		md, _ := metadata.FromOutgoingContext(report)
		if ids := md.Get(hostmetrics.RegistrationHeader); len(ids) != 1 || ids[0] != "assigned" {
			t.Fatal("missing registration binding")
		}
		return report
	case <-timeout:
		t.Fatal("reporting never started")
		return nil
	}
}
