package hostmetrics

import (
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/protobuf/proto"
)

// Exercise the native bindings on each CI host. Sandboxed runners can deny
// individual metrics, so validate present values without assuming permissions.
func TestSamplerNativeReadings(t *testing.T) {
	s := NewSampler()
	for range 2 {
		got := s.Sample()
		if got.GetHardware().GetLogicalCPUs() == 0 {
			t.Fatal("missing logical CPU count")
		}
		if err := validateReading(got, nil, clientpb.HostMetricsKind_SERVER); err != nil {
			t.Fatalf("invalid native reading %v: %v", got, err)
		}
	}
}

func TestSamplerWholeHostRates(t *testing.T) {
	s := NewSampler()
	now := time.Unix(100, 0)
	// Simulate a byte counter beyond float64 integer precision. Subtract the
	// original integers first or the small changes below will be lost.
	const large = 1 << 60
	first := s.reading(hostCounters{
		logicalCPUs: 8, totalRAM: 1024, availableRAM: new(uint64(768)),
		cpu:        &cpuTicks{busy: 90, idle: 10},
		disks:      map[string]diskCounters{"a": {large, 20, 1, 0}, "b": {}},
		interfaces: map[string]networkCounters{"c": {}, "d": {}},
	}, now)
	if first.Hardware.GetLogicalCPUs() != 8 || first.Hardware.GetMemoryTotalBytes() != 1024 ||
		!proto.Equal(first.Values, &clientpb.HostMetricsValues{MemoryUsedBytes: new(256.0)}) {
		t.Fatalf("unexpected initial reading %v", first)
	}
	second := s.reading(hostCounters{
		logicalCPUs: 8, totalRAM: 1024, availableRAM: new(uint64(512)),
		cpu:        &cpuTicks{busy: 100, idle: 40},
		disks:      map[string]diskCounters{"a": {large + 4, 25, 2, 0}, "b": {1, 5, 2, 0}},
		interfaces: map[string]networkCounters{"c": {1, 2, 3, 4}, "d": {4, 8, 12, 16, 5, 10, 15, 20}},
	}, now.Add(2500*time.Millisecond))
	want := &clientpb.HostMetricsValues{
		CPUPercent: new(25.0), MemoryUsedBytes: new(512.0),
		DiskReadBytesPerSec: new(2.0), DiskWriteBytesPerSec: new(4.0),
		DiskReadOpsPerSec: new(1.2), DiskWriteOpsPerSec: new(0.0),
		RxBytesPerSec: new(2.0), TxBytesPerSec: new(4.0),
		RxPacketsPerSec: new(6.0), TxPacketsPerSec: new(8.0),
		RxErrorsPerSec: new(2.0), TxErrorsPerSec: new(4.0),
		RxDropsPerSec: new(6.0), TxDropsPerSec: new(8.0),
	}
	if !proto.Equal(first.Hardware, second.Hardware) || !proto.Equal(second.Values, want) {
		t.Fatalf("unexpected second reading %v", second)
	}
}

func TestSamplerRebaseline(t *testing.T) {
	now := time.Unix(100, 0)
	s := NewSampler()
	s.reading(hostCounters{
		cpu:        &cpuTicks{busy: 100, idle: 100},
		disks:      map[string]diskCounters{"a": {10, 20}, "b": {}},
		interfaces: map[string]networkCounters{"if1": {}},
	}, now)
	current := hostCounters{
		totalRAM: 100, availableRAM: new(uint64(101)),
		cpu:        &cpuTicks{busy: 1, idle: 200},
		disks:      map[string]diskCounters{"a": {1, 25}, "b": {100, 0}},
		interfaces: map[string]networkCounters{"if2": {1000, 20}},
	}
	v := s.reading(current, now.Add(time.Second)).Values
	if v.CPUPercent != nil || v.MemoryUsedBytes != nil || v.DiskReadBytesPerSec != nil ||
		v.GetDiskWriteBytesPerSec() != 5 || v.RxBytesPerSec != nil {
		t.Fatalf("reset or replacement produced an invalid rate %v", v)
	}
	v = s.reading(current, now.Add(2*time.Second)).Values
	if v.CPUPercent != nil || v.DiskReadBytesPerSec == nil || v.RxBytesPerSec == nil || v.GetRxBytesPerSec() != 0 {
		t.Fatalf("expected measured zeros after a fresh baseline %v", v)
	}
	if v = s.reading(current, now.Add(2*time.Second)).Values; !proto.Equal(v, &clientpb.HostMetricsValues{}) {
		t.Fatalf("zero elapsed time yielded rates %v", v)
	}
	s.reading(hostCounters{}, now.Add(3*time.Second))
	if v = s.reading(current, now.Add(4*time.Second)).Values; !proto.Equal(v, &clientpb.HostMetricsValues{}) {
		t.Fatalf("unexpected rates after missing data %v", v)
	}
}

func TestSamplerNetworkPreference(t *testing.T) {
	var set networkSet
	set.add("veth", false, networkCounters{100})
	if set.counters["veth"][0] != 100 {
		t.Fatal("virtual-only host missing network counters")
	}
	set.add("a", true, networkCounters{30})
	set.add("b", true, networkCounters{20})
	set.add("bridge", false, networkCounters{50})
	if len(set.counters) != 2 || set.counters["a"][0] != 30 || set.counters["b"][0] != 20 {
		t.Fatalf("mixed hardware and virtual counters %v", set.counters)
	}
}
