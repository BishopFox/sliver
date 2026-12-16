package hostmetrics

import (
	"cmp"
	"slices"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/protobuf/proto"
)

// Cursor tracks only versions, never samples. Slow watches skip intermediate
// revisions without queuing updates or blocking a publisher.
type Cursor map[string]version
type version struct {
	revision, inventory uint64
	state               clientpb.HostMetricsState
}

type snapshot struct {
	node    *clientpb.HostMetricsSnapshot
	history *History
}

// Read returns a full snapshot for a nil cursor and changes since the
// previous call otherwise. The first snapshot may include history.
func (r *Registry) Read(q *clientpb.HostMetricsQuery, previous Cursor) (*clientpb.HostMetricsUpdate, Cursor) {
	r.mu.Lock()
	now := r.now()
	r.expire(now)
	next := make(Cursor)
	var selected []snapshot
	for _, s := range r.sources {
		if len(q.GetKinds()) != 0 && !slices.Contains(q.Kinds, s.Kind) {
			continue
		}
		if len(q.GetSourceIDs()) != 0 && !slices.Contains(q.SourceIDs, s.id) {
			continue
		}
		v := version{s.revision, s.inventory, s.state(now)}
		next[s.id] = v
		if old, ok := previous[s.id]; !ok || v != old {
			selected = append(selected, s.snapshot(q, v.state, !ok || v.inventory != old.inventory, previous == nil))
		}
	}
	r.mu.Unlock()

	update := &clientpb.HostMetricsUpdate{ServerTimeUnixMs: now.UnixMilli()}
	for _, view := range selected {
		node := view.node
		if !q.GetIncludeGPU() {
			omitGPUs(node)
		}
		if view.history != nil {
			node.History = view.history.Buckets(now, q.GetIncludeGPU())
		}
		update.Sources = append(update.Sources, node)
	}
	for id := range previous {
		if _, ok := next[id]; !ok {
			update.RemovedSourceIDs = append(update.RemovedSourceIDs, id)
		}
	}
	slices.Sort(update.RemovedSourceIDs)
	slices.SortFunc(update.Sources, func(a, b *clientpb.HostMetricsSnapshot) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.SourceID, b.SourceID))
	})
	return update, next
}

func (s *series) snapshot(q *clientpb.HostMetricsQuery, state clientpb.HostMetricsState, inventory, initial bool) snapshot {
	node := &clientpb.HostMetricsSnapshot{
		SourceID: s.id, Kind: s.Kind, Name: s.Name, GOOS: s.GOOS, GOARCH: s.GOARCH,
		HostUUID: s.HostUUID, State: state,
	}
	if inventory {
		node.Hardware = s.hardware
	}
	if !s.last.IsZero() && state != clientpb.HostMetricsState_PENDING && state != clientpb.HostMetricsState_UNSUPPORTED {
		node.Current = s.current
		node.ObservedAtUnixMs = s.last.UnixMilli()
	}
	view := snapshot{node: node}
	if initial && q.GetIncludeHistory() {
		// Shallow copy of the ring under the registry lock. Values are
		// immutable, so the expensive aggregation happens after unlock.
		h := s.history
		view.history = &h
	}
	return view
}

func omitGPUs(node *clientpb.HostMetricsSnapshot) {
	if h := node.Hardware; len(h.GetGPUs()) > 0 {
		node.Hardware = &clientpb.HostHardware{LogicalCPUs: h.LogicalCPUs, MemoryTotalBytes: h.MemoryTotalBytes}
	}
	if len(node.Current.GetGPUs()) > 0 {
		node.Current = proto.CloneOf(node.Current)
		node.Current.GPUs = nil
	}
}
