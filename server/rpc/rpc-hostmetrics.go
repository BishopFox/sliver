package rpc

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/configs"
	"github.com/bishopfox/sliver/server/hostmetrics"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// Multiple transports instantiate their own Server. There must be one
// local sampler and a single view of remote hosts for the whole process.
var sharedHostMetrics = sync.OnceValue(func() *hostmetrics.Registry {
	if configs.GetServerConfig().DisableHostMetrics {
		return nil
	}
	r := hostmetrics.NewRegistry()
	go r.Run(context.Background())
	return r
})

var errMetricsDisabled = status.Error(codes.Unimplemented, "host monitoring disabled")

func (rpc *Server) registerMetrics(ctx context.Context, source hostmetrics.Source) (*hostmetrics.Registration, metadata.MD) {
	capability := metadata.ValueFromIncomingContext(ctx, hostmetrics.CapabilityHeader)
	reg := rpc.metrics.Register(source, len(capability) == 1 && capability[0] == "v1")
	if reg == nil || reg.ID == "" {
		return reg, nil
	}
	return reg, metadata.Pairs(hostmetrics.RegistrationHeader, reg.ID)
}

// ReportHostMetrics accepts only reports for the same authenticated, live
// registration that negotiated this stream. No client-supplied source IDs.
func (rpc *Server) ReportHostMetrics(stream rpcpb.SliverRPC_ReportHostMetricsServer) error {
	if rpc.metrics == nil {
		return errMetricsDisabled
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	ids := metadata.ValueFromIncomingContext(ctx, hostmetrics.RegistrationHeader)
	if len(ids) != 1 {
		return status.Error(codes.PermissionDenied, "missing metrics registration")
	}
	reg, err := rpc.metrics.BeginReport(ctx, ids[0], rpc.getClientCommonName(ctx))
	if err != nil {
		return err
	}
	defer reg.EndReport()

	frames := receiveStreamFrames(ctx, stream)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-reg.Done():
			return status.Error(codes.FailedPrecondition, "registration closed")
		case frame, ok := <-frames:
			if !ok {
				return ctx.Err()
			}
			if errors.Is(frame.err, io.EOF) {
				return stream.SendAndClose(&commonpb.Empty{})
			}
			if frame.err != nil {
				return frame.err
			}
			if err := reg.Report(frame.data); err != nil {
				return err
			}
		}
	}
}

// GetHostMetrics returns a point-in-time snapshot, optionally with recent history.
func (rpc *Server) GetHostMetrics(_ context.Context, q *clientpb.HostMetricsQuery) (*clientpb.HostMetricsUpdate, error) {
	if rpc.metrics == nil {
		return nil, errMetricsDisabled
	}
	update, _ := rpc.metrics.Read(q, nil)
	return update, nil
}

// WatchHostMetrics sends an initial snapshot followed by changed sources.
func (rpc *Server) WatchHostMetrics(q *clientpb.HostMetricsQuery, stream rpcpb.SliverRPC_WatchHostMetricsServer) error {
	if rpc.metrics == nil {
		return errMetricsDisabled
	}
	ticker := time.NewTicker(hostmetrics.Interval)
	defer ticker.Stop()
	var cursor hostmetrics.Cursor
	for {
		update, next := rpc.metrics.Read(q, cursor)
		if cursor == nil || len(update.Sources) > 0 || len(update.RemovedSourceIDs) > 0 {
			if err := stream.Send(update); err != nil {
				return err
			}
		}
		cursor = next
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-ticker.C:
		}
	}
}
