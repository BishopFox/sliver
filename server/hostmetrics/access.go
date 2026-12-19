package hostmetrics

import (
	"context"

	"github.com/bishopfox/sliver/protobuf/clientpb"
)

type reporterKey struct{}

type reporter struct {
	name    string
	builder bool
	station bool
}

// WithReporter binds the authenticated operator and its allowed host kinds to a report stream.
func WithReporter(ctx context.Context, name string, builder, station bool) context.Context {
	return context.WithValue(ctx, reporterKey{}, reporter{name: name, builder: builder, station: station})
}

// CanReport checks the peer identity against the operator token. The caller must
// also verify that this peer owns the active registration for the host.
func CanReport(ctx context.Context, name string, kind clientpb.HostMetricsKind) bool {
	r, ok := ctx.Value(reporterKey{}).(reporter)
	if !ok || name == "" || name != r.name {
		return false
	}
	switch kind {
	case clientpb.HostMetricsKind_BUILDER:
		return r.builder
	case clientpb.HostMetricsKind_CRACKSTATION:
		return r.station
	default:
		return false
	}
}
