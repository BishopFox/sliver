package hostmetrics

import (
	"runtime"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
)

// Sampler measures the whole host visible to the OS. Each local reporting
// loop owns a sampler and calls Sample sequentially, including after idle periods.
type Sampler struct {
	previous hostCounters
	at       time.Time
}

// NewSampler creates a sampler without a previous counter baseline.
func NewSampler() *Sampler { return &Sampler{} }

type cpuTicks struct {
	busy, idle uint64
}

// Keep device IDs and cumulative counters local. A single aggregate counter
// could jump whenever an interface or a disk is added, removed or reset.
type hostCounters struct {
	logicalCPUs  uint32
	totalRAM     uint64
	availableRAM *uint64
	cpu          *cpuTicks
	disks        map[string]diskCounters
	interfaces   map[string]networkCounters
}

// Read/write bytes, then read/write operations.
type diskCounters [4]uint64

// Rx/Tx pairs for bytes, packets, errors and drops, in that order.
type networkCounters [8]uint64

// Prefer hardware interfaces so tunnel or bridge traffic is not counted
// again on its way to the wire. Containers may expose only virtual links.
type networkSet struct {
	physical bool
	counters map[string]networkCounters
}

func (set *networkSet) add(id string, physical bool, values networkCounters) {
	if set.physical && !physical {
		return
	}
	if set.counters == nil || physical != set.physical {
		set.counters = make(map[string]networkCounters)
		set.physical = physical
	}
	set.counters[id] = values
}

// Sample never sleeps to establish a baseline. The first reading includes
// inventory and available gauges. Rates appear after two successful readings.
func (s *Sampler) Sample() *clientpb.HostMetricsReading {
	current := readHostCounters()
	return s.reading(current, time.Now())
}

func (s *Sampler) reading(current hostCounters, now time.Time) *clientpb.HostMetricsReading {
	prev := s.previous
	values := &clientpb.HostMetricsValues{}
	if current.logicalCPUs == 0 {
		current.logicalCPUs = uint32(runtime.NumCPU())
	}
	if current.totalRAM == 0 {
		current.totalRAM = prev.totalRAM
	} else if current.availableRAM != nil && *current.availableRAM <= current.totalRAM {
		values.MemoryUsedBytes = new(float64(current.totalRAM - *current.availableRAM))
	}
	if elapsed := now.Sub(s.at).Seconds(); elapsed > 0 && !s.at.IsZero() {
		if prev.cpu != nil && current.cpu != nil && prev.logicalCPUs == current.logicalCPUs &&
			current.cpu.busy >= prev.cpu.busy && current.cpu.idle >= prev.cpu.idle {
			busy := float64(current.cpu.busy - prev.cpu.busy)
			idle := float64(current.cpu.idle - prev.cpu.idle)
			if busy+idle > 0 {
				values.CPUPercent = new(100 * busy / (busy + idle))
			}
		}
		writeRates(prev.disks, current.disks, elapsed,
			&values.DiskReadBytesPerSec, &values.DiskWriteBytesPerSec,
			&values.DiskReadOpsPerSec, &values.DiskWriteOpsPerSec)
		writeRates(prev.interfaces, current.interfaces, elapsed,
			&values.RxBytesPerSec, &values.TxBytesPerSec,
			&values.RxPacketsPerSec, &values.TxPacketsPerSec,
			&values.RxErrorsPerSec, &values.TxErrorsPerSec,
			&values.RxDropsPerSec, &values.TxDropsPerSec)
	}
	s.previous, s.at = current, now
	return &clientpb.HostMetricsReading{
		Hardware: &clientpb.HostHardware{
			LogicalCPUs:      current.logicalCPUs,
			MemoryTotalBytes: current.totalRAM,
		},
		Values: values,
	}
}

// Start a new baseline on a device change. A counter reset invalidates just
// that field for this interval. A measured zero remains present in protobuf.
func writeRates[C diskCounters | networkCounters](prev, current map[string]C, elapsed float64, fields ...**float64) {
	if len(prev) == 0 || len(prev) != len(current) {
		return
	}
fields:
	for i, dst := range fields {
		var total float64
		for id, counters := range current {
			before, ok := prev[id]
			if !ok || counters[i] < before[i] {
				continue fields
			}
			total += float64(counters[i] - before[i])
		}
		*dst = new(total / elapsed)
	}
}
