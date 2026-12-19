package hostmetrics

import (
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/protobuf/proto"
)

func TestHistoryResolutionAndWrap(t *testing.T) {
	var h History
	now := time.Unix(500, 123456789)
	// Cross the epoch and wrap the ring. The retained values should be 1..900.
	for i := range 901 {
		h.Add(now.Add(time.Duration(i-900)*time.Second), &clientpb.HostMetricsValues{
			MemoryUsedBytes: proto.Float64(float64(i)),
		})
	}
	got := h.Buckets(now, false)
	if len(got) != 138 {
		t.Fatalf("got %d buckets, want 138", len(got))
	}
	first := 1
	for i, b := range got {
		width := 1
		switch {
		case i < 10:
			width = 30
		case i < 30:
			width = 15
		case i < 78:
			width = 5
		}
		last := first + width - 1
		start := (now.Unix() + int64(first-900)) * 1000
		if b.StartUnixMs != start || int(b.DurationSeconds) != width || int(b.SampleCount) != width {
			t.Fatalf("bucket %d should start at %d and contain %d seconds: %v", i, start, width, b)
		}
		if b.Average.GetMemoryUsedBytes() != float64(first+last)/2 || b.Peak.GetMemoryUsedBytes() != float64(last) {
			t.Fatalf("bucket %d should aggregate values %d..%d: %v", i, first, last, b)
		}
		first += width
	}
}

func TestHistoryExpirationAndGaps(t *testing.T) {
	var h History
	now := time.Unix(1000, 0)
	v := &clientpb.HostMetricsValues{CPUPercent: proto.Float64(1)}
	h.Add(now, v)
	h.Add(now.Add(900*time.Millisecond), &clientpb.HostMetricsValues{CPUPercent: proto.Float64(2)})
	h.Add(now.Add(-15*time.Minute), v) // Too late to replace the current slot.
	buckets := h.Buckets(now.Add(899*time.Second), false)
	if b := buckets[0]; b.SampleCount != 1 || b.Average.GetCPUPercent() != 2 {
		t.Fatalf("last reading in the same second should win: %v", b)
	}
	checkGaps := func(buckets []*clientpb.HostMetricsBucket) {
		t.Helper()
		for _, b := range buckets {
			if b.SampleCount != 0 || b.Average != nil || b.Peak != nil {
				t.Fatalf("expected an empty gap, got %v", b)
			}
		}
	}
	checkGaps(buckets[1:])
	checkGaps(h.Buckets(now.Add(15*time.Minute), false))
	checkGaps(h.Buckets(now.Add(-time.Second), false))

	// Expire must release references even when there are no subsequent writes.
	h.Add(now.Add(time.Second), v)
	h.Expire(now.Add(15 * time.Minute))
	if b := h.Buckets(now.Add(15*time.Minute), false)[0]; b.SampleCount != 1 || b.Average.GetCPUPercent() != 1 {
		t.Fatalf("expected just the second slot to remain: %v", b)
	}
	h.Expire(now.Add(time.Hour))
	for _, sample := range h.slots {
		if sample != nil {
			t.Fatal("idle history retained an expired sample")
		}
	}
}

func TestHistoryOptionalMetricsAndDeviceIdentity(t *testing.T) {
	var h History
	now := time.Unix(1700000000, 0)
	h.Add(now.Add(-64*time.Second), &clientpb.HostMetricsValues{
		CPUPercent: proto.Float64(0), DiskReadOpsPerSec: proto.Float64(6), RxBytesPerSec: proto.Float64(8),
		GPUs: []*clientpb.GPUMetricsValues{
			{ID: "b", FanPercent: proto.Float64(0)},
			{ID: "a", TemperatureCelsius: proto.Float64(-6), CoreMHz: proto.Float64(400)},
		},
	})
	h.Add(now.Add(-60*time.Second), &clientpb.HostMetricsValues{
		CPUPercent: proto.Float64(60), RxBytesPerSec: proto.Float64(0), TxDropsPerSec: proto.Float64(0),
		GPUs: []*clientpb.GPUMetricsValues{
			{ID: "a", TemperatureCelsius: proto.Float64(-2)},
			{ID: "b", FanPercent: proto.Float64(40)},
		},
	})
	// These samples fall at opposite ends of the final 5-second bucket.
	b := h.Buckets(now, true)[77]
	avg := &clientpb.HostMetricsValues{
		CPUPercent: proto.Float64(30), DiskReadOpsPerSec: proto.Float64(6),
		RxBytesPerSec: proto.Float64(4), TxDropsPerSec: proto.Float64(0),
		GPUs: []*clientpb.GPUMetricsValues{
			{ID: "a", TemperatureCelsius: proto.Float64(-4), CoreMHz: proto.Float64(400)},
			{ID: "b", FanPercent: proto.Float64(20)},
		},
	}
	peak := &clientpb.HostMetricsValues{
		CPUPercent: proto.Float64(60), DiskReadOpsPerSec: proto.Float64(6),
		RxBytesPerSec: proto.Float64(8), TxDropsPerSec: proto.Float64(0),
		GPUs: []*clientpb.GPUMetricsValues{
			{ID: "a", TemperatureCelsius: proto.Float64(-2), CoreMHz: proto.Float64(400)},
			{ID: "b", FanPercent: proto.Float64(40)},
		},
	}
	if b.SampleCount != 2 || !proto.Equal(b.Average, avg) || !proto.Equal(b.Peak, peak) {
		t.Fatalf("unexpected sparse aggregate: %v", b)
	}
	*b.Average.CPUPercent = 99
	*b.Peak.GPUs[0].CoreMHz = 0
	b = h.Buckets(now, true)[77]
	if !proto.Equal(b.Average, avg) || !proto.Equal(b.Peak, peak) {
		t.Fatal("mutating returned aggregates changed the stored readings")
	}
	avg.GPUs, peak.GPUs = nil, nil
	b = h.Buckets(now, false)[77]
	if !proto.Equal(b.Average, avg) || !proto.Equal(b.Peak, peak) {
		t.Fatalf("unexpected aggregate with GPU details disabled: %v", b)
	}
}
