// Package hostmetrics collects read-only infrastructure health measurements.
package hostmetrics

import (
	"context"
	"crypto/rand"
	"runtime"
	"sync"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Protocol headers and the sampling cadence shared by servers and reporters.
const (
	// CapabilityHeader advertises v1 on registration. The server returns
	// a separate, ephemeral registration ID for the reporting stream.
	CapabilityHeader   = "sliver-host-metrics"
	RegistrationHeader = "sliver-host-metrics-registration"
	Interval           = time.Second
	staleAfter         = 5 * Interval
	maxSources         = 1024
)

// Source comes from a successful registration, never from a report.
type Source struct {
	Kind                                clientpb.HostMetricsKind
	Owner, Name, HostUUID, GOOS, GOARCH string
}

type sourceKey struct {
	kind      clientpb.HostMetricsKind
	owner, id string
}

func (s Source) key() sourceKey {
	id := s.Name
	if s.Kind == clientpb.HostMetricsKind_CRACKSTATION {
		id = s.HostUUID
	}
	return sourceKey{s.Kind, s.Owner, id}
}

type series struct {
	Source
	id                  string
	active              *Registration
	last                time.Time
	hardware            *clientpb.HostHardware
	current             *clientpb.HostMetricsValues
	history             History
	revision, inventory uint64
}

// Registry is shared by all listeners in a server process. Stored protobufs
// are immutable. Readers can serialize a snapshot without holding the lock.
type Registry struct {
	mu            sync.Mutex
	sources       map[sourceKey]*series
	registrations map[string]*Registration
	now           func() time.Time
}

// NewRegistry creates an empty store with a server-controlled clock.
func NewRegistry() *Registry {
	return &Registry{
		sources:       make(map[sourceKey]*series),
		registrations: make(map[string]*Registration),
		now:           time.Now,
	}
}

// Run samples the local machine and expires remote data even without readers.
func (r *Registry) Run(ctx context.Context) {
	local := r.Register(Source{Kind: clientpb.HostMetricsKind_SERVER, Name: "server",
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}, true)
	if local == nil {
		return
	}
	defer local.Close()
	sampler := NewSampler()
	tick := time.NewTicker(Interval)
	defer tick.Stop()
	for {
		sample := sampler.Sample()
		r.mu.Lock()
		now := r.now()
		local.record(now, sample)
		r.expire(now)
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Registration lasts exactly as long as the associated registration RPC.
// ID is private to that connection and never exposed in operator snapshots.
type Registration struct {
	ID                                  string
	registry                            *Registry
	source                              *series
	done                                chan struct{}
	reporting, received, needsInventory bool
}

// Register opens a source or reattaches its recent history. A disabled or
// full registry returns nil so a monitoring failure cannot prevent startup.
func (r *Registry) Register(source Source, supported bool) *Registration {
	if r == nil || len(source.Name) > 256 || len(source.Owner) > 256 || len(source.HostUUID) > 128 ||
		len(source.GOOS) > 32 || len(source.GOARCH) > 32 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := source.key()
	s := r.sources[key]
	if s == nil {
		if len(r.sources) >= maxSources {
			return nil // Monitoring capacity must never block registration.
		}
		s = &series{id: rand.Text()}
		r.sources[key] = s
	} else if s.active != nil {
		return nil
	}
	reg := &Registration{registry: r, source: s, done: make(chan struct{})}
	if supported {
		reg.ID = rand.Text()
		if source.Kind != clientpb.HostMetricsKind_SERVER {
			r.registrations[reg.ID] = reg
		}
	}
	s.Source, s.active = source, reg
	s.revision++
	return reg
}

// Close detaches the current writer and retains recent samples until expiry.
func (reg *Registration) Close() {
	if reg == nil {
		return
	}
	r := reg.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	s := reg.source
	if s.active != reg {
		return
	}
	delete(r.registrations, reg.ID)
	close(reg.done)
	s.active = nil
	s.revision++
	if s.current == nil {
		delete(r.sources, s.key())
	}
}

// BeginReport allows one authenticated writer per live registration.
func (r *Registry) BeginReport(ctx context.Context, id, peer string) (*Registration, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg := r.registrations[id]
	if reg == nil || peer != reg.source.Owner || !CanReport(ctx, peer, reg.source.Kind) {
		return nil, status.Error(codes.PermissionDenied, "invalid host metrics registration")
	}
	if reg.reporting {
		return nil, status.Error(codes.AlreadyExists, "host metrics stream already active")
	}
	reg.reporting = true
	reg.needsInventory = true
	return reg, nil
}

// Done closes when the owning registration ends.
func (reg *Registration) Done() <-chan struct{} { return reg.done }

// EndReport releases the writer slot after a reporting stream terminates.
func (reg *Registration) EndReport() {
	reg.registry.mu.Lock()
	defer reg.registry.mu.Unlock()
	reg.reporting = false
}

// Report takes ownership of the decoded reading. A stream which outlives
// its registration cannot write into a later connection's history.
func (reg *Registration) Report(reading *clientpb.HostMetricsReading) error {
	r := reg.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	s := reg.source
	if s.active != reg || !reg.reporting {
		return status.Error(codes.FailedPrecondition, "host metrics registration closed")
	}
	now := r.now()
	if reg.received && now.Sub(s.last) < Interval/4 {
		return status.Error(codes.ResourceExhausted, "host metrics reports too frequent")
	}
	if reg.needsInventory && reading.GetHardware() == nil {
		return status.Error(codes.InvalidArgument, "initial hardware inventory required")
	}
	if err := validateReading(reading, s.hardware, s.Kind); err != nil {
		return err
	}
	reg.record(now, reading)
	return nil
}

func (reg *Registration) record(now time.Time, reading *clientpb.HostMetricsReading) {
	s := reg.source
	reg.received = true
	reg.needsInventory = false
	s.revision++
	if reading.Hardware != nil && !proto.Equal(reading.Hardware, s.hardware) {
		s.hardware = reading.Hardware
		s.inventory = s.revision
	}
	s.last, s.current = now, reading.Values
	s.history.Add(now, reading.Values)
}

func (r *Registry) expire(now time.Time) {
	for key, s := range r.sources {
		s.history.Expire(now)
		if s.current == nil || now.Unix()-s.last.Unix() < historySeconds {
			continue
		}
		if s.active == nil {
			delete(r.sources, key)
			continue
		}
		s.current = nil
		s.last = time.Time{}
		s.revision++
	}
}

func (s *series) state(now time.Time) clientpb.HostMetricsState {
	switch {
	case s.active == nil:
		return clientpb.HostMetricsState_OFFLINE
	case s.active.ID == "":
		return clientpb.HostMetricsState_UNSUPPORTED
	case !s.active.received:
		return clientpb.HostMetricsState_PENDING
	case s.current == nil || now.Sub(s.last) >= staleAfter:
		return clientpb.HostMetricsState_STALE
	default:
		return clientpb.HostMetricsState_LIVE
	}
}
