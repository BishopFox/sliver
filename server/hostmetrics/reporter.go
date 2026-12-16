package hostmetrics

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

var processReports Reporter

// Report runs in a separate goroutine for the lifetime of one registration.
// A missing registration ID means the peer did not negotiate monitoring.
func Report(ctx context.Context, client rpcpb.SliverRPCClient, registrationID string) {
	processReports.Report(ctx, client, registrationID)
}

// Reporter samples once for all its concurrent reporting streams. Its zero
// value collects the standard host counters. A reporter must not be copied.
type Reporter struct {
	enrich  func(*clientpb.HostMetricsReading)
	mu      sync.Mutex
	readers map[chan *clientpb.HostMetricsReading]struct{}
	sample  func() *clientpb.HostMetricsReading
}

// NewReporter lets a hardware provider supplement each host reading before
// publication. The callback runs once per tick, must return promptly, and may
// only mutate the reading during the call.
func NewReporter(enrich func(*clientpb.HostMetricsReading)) *Reporter {
	return &Reporter{enrich: enrich}
}

// Report forwards host readings until the registration ends.
func (f *Reporter) Report(ctx context.Context, client rpcpb.SliverRPCClient, registrationID string) {
	if registrationID == "" {
		return
	}
	ctx = metadata.AppendToOutgoingContext(ctx, RegistrationHeader, registrationID)
	const maxDelay = 30 * time.Second
	delay := Interval
	for ctx.Err() == nil {
		start := time.Now()
		switch status.Code(f.send(ctx, client)) {
		case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.AlreadyExists:
			if time.Since(start) >= maxDelay {
				delay = Interval
			}
		default:
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = min(2*delay, maxDelay)
		}
	}
}

func (f *Reporter) send(ctx context.Context, client rpcpb.SliverRPCClient) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Never let a transport retry replay older readings as fresh samples.
	stream, err := client.ReportHostMetrics(ctx, grpc.MaxRetryRPCBufferSize(0))
	if err != nil {
		return err
	}
	updates, unsubscribe := f.subscribe()
	defer unsubscribe()
	var last *clientpb.HostHardware
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case sample := <-updates:
			// Readings are immutable and shared across concurrent reporters.
			msg := &clientpb.HostMetricsReading{Values: sample.Values}
			if !proto.Equal(last, sample.Hardware) {
				msg.Hardware = sample.Hardware
				last = sample.Hardware
			}
			if err := stream.Send(msg); err != nil {
				if err == io.EOF {
					// gRPC exposes remote failures through the final response.
					_, err = stream.CloseAndRecv()
				}
				return err
			}
		}
	}
}

func (f *Reporter) subscribe() (<-chan *clientpb.HostMetricsReading, func()) {
	updates := make(chan *clientpb.HostMetricsReading, 1)
	f.mu.Lock()
	if f.readers == nil {
		f.readers = make(map[chan *clientpb.HostMetricsReading]struct{})
		go f.collect()
	}
	f.readers[updates] = struct{}{}
	f.mu.Unlock()
	return updates, func() {
		f.mu.Lock()
		delete(f.readers, updates)
		f.mu.Unlock()
	}
}

func (f *Reporter) collect() {
	// Restart cumulative counter baselines after a period with no readers.
	measure := f.sample
	if measure == nil {
		measure = NewSampler().Sample
	}
	tick := time.NewTicker(Interval)
	defer tick.Stop()
	for {
		f.mu.Lock()
		if len(f.readers) == 0 {
			f.readers = nil
			f.mu.Unlock()
			return
		}
		f.mu.Unlock()

		sample := measure()
		if f.enrich != nil {
			f.enrich(sample)
		}
		f.mu.Lock()
		for ch := range f.readers {
			// Replace any pending sample. A slow stream cannot block its peers.
			select {
			case <-ch:
			default:
			}
			ch <- sample
		}
		f.mu.Unlock()
		<-tick.C
	}
}
