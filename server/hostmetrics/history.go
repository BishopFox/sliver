package hostmetrics

import (
	"maps"
	"slices"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
)

const historySeconds = 15 * 60

// History retains one immutable sample per UTC second for one source. Its zero
// value is ready for use. The owner synchronizes reads with Add and Expire.
type History struct {
	slots        [historySeconds]*clientpb.HostMetricsValues
	latestSecond int64
	initialized  bool
}

func historyIndex(second int64) int64 {
	i := second % historySeconds
	if i < 0 {
		i += historySeconds
	}
	return i
}

// Add records a sample at its server receipt time. The last sample received in
// a second replaces the previous one. Callers must not mutate values afterward.
func (h *History) Add(at time.Time, values *clientpb.HostMetricsValues) {
	h.Expire(at)
	second := at.Unix()
	if values != nil && second > h.latestSecond-historySeconds {
		h.slots[historyIndex(second)] = values
	}
}

// Expire releases old samples even when a source has stopped reporting.
func (h *History) Expire(now time.Time) {
	second := now.Unix()
	if h.initialized {
		if second <= h.latestSecond {
			return
		}
		if second-h.latestSecond >= historySeconds {
			clear(h.slots[:])
		} else {
			// Each newly opened slot may still hold the previous lap's sample.
			for s := h.latestSecond + 1; s <= second; s++ {
				h.slots[historyIndex(s)] = nil
			}
		}
	}
	h.latestSecond = second
	h.initialized = true
}

// Buckets returns the last 15 minutes, oldest first, including empty intervals
// and the current partial second. Reading never advances or changes the ring.
func (h *History) Buckets(now time.Time, includeGPU bool) []*clientpb.HostMetricsBucket {
	start := now.Unix() - historySeconds + 1
	buckets := make([]*clientpb.HostMetricsBucket, 0, 138)
	for _, tier := range [...]struct{ span, width int64 }{
		{5 * 60, 30}, // 15–10 minutes ago
		{5 * 60, 15}, // 10–5 minutes ago
		{4 * 60, 5},  // 5–1 minutes ago
		{60, 1},      // most recent minute
	} {
		for range tier.span / tier.width {
			buckets = append(buckets, h.bucket(start, tier.width, includeGPU))
			start += tier.width
		}
	}
	return buckets
}

func (h *History) bucket(start, width int64, includeGPU bool) *clientpb.HostMetricsBucket {
	b := &clientpb.HostMetricsBucket{StartUnixMs: start * 1000, DurationSeconds: uint32(width)}
	var host [hostMetricCount]metricStats
	devices := make(map[string]*[gpuMetricCount]metricStats)
	for second := start; second < start+width; second++ {
		if second <= h.latestSecond-historySeconds || second > h.latestSecond {
			continue
		}
		values := h.slots[historyIndex(second)]
		if values == nil {
			continue
		}
		b.SampleCount++
		for i, field := range hostMetricFields(values) {
			host[i].add(*field)
		}
		if !includeGPU {
			continue
		}
		addDeviceSamples(devices, values.GPUs)
	}
	if b.SampleCount == 0 {
		return b
	}

	b.Average, b.Peak = &clientpb.HostMetricsValues{}, &clientpb.HostMetricsValues{}
	avg, peak := hostMetricFields(b.Average), hostMetricFields(b.Peak)
	for i := range host {
		*avg[i], *peak[i] = host[i].result()
	}
	for _, id := range slices.Sorted(maps.Keys(devices)) {
		a, p := &clientpb.GPUMetricsValues{ID: id}, &clientpb.GPUMetricsValues{ID: id}
		avg, peak := gpuMetricFields(a), gpuMetricFields(p)
		stats := devices[id]
		for i := range stats {
			*avg[i], *peak[i] = stats[i].result()
		}
		b.Average.GPUs = append(b.Average.GPUs, a)
		b.Peak.GPUs = append(b.Peak.GPUs, p)
	}
	return b
}

func addDeviceSamples(devices map[string]*[gpuMetricCount]metricStats, gpus []*clientpb.GPUMetricsValues) {
	for _, gpu := range gpus {
		if gpu == nil || gpu.ID == "" {
			continue
		}
		stats := devices[gpu.ID]
		if stats == nil {
			stats = new([gpuMetricCount]metricStats)
			devices[gpu.ID] = stats
		}
		for i, field := range gpuMetricFields(gpu) {
			stats[i].add(*field)
		}
	}
}

// Each optional gauge has its own denominator. A missing reading must neither
// dilute an average nor turn a missing or negative peak into a measured zero.
type metricStats struct {
	count      int
	mean, peak float64
}

func (s *metricStats) add(v *float64) {
	if v == nil {
		return
	}
	if s.count == 0 || *v > s.peak {
		s.peak = *v
	}
	s.count++
	s.mean += (*v - s.mean) / float64(s.count)
}

func (s *metricStats) result() (*float64, *float64) {
	if s.count == 0 {
		return nil, nil
	}
	return &s.mean, &s.peak
}

// Use the same field order to read and write optional protobuf scalars. Taking
// the address of each pointer preserves field presence without reflection.
const (
	hostMetricCount = 14
	gpuMetricCount  = 7
)

func hostMetricFields(v *clientpb.HostMetricsValues) [hostMetricCount]**float64 {
	return [hostMetricCount]**float64{
		&v.CPUPercent, &v.MemoryUsedBytes,
		&v.DiskReadBytesPerSec, &v.DiskWriteBytesPerSec,
		&v.DiskReadOpsPerSec, &v.DiskWriteOpsPerSec,
		&v.RxBytesPerSec, &v.TxBytesPerSec,
		&v.RxPacketsPerSec, &v.TxPacketsPerSec,
		&v.RxErrorsPerSec, &v.TxErrorsPerSec,
		&v.RxDropsPerSec, &v.TxDropsPerSec,
	}
}

func gpuMetricFields(v *clientpb.GPUMetricsValues) [gpuMetricCount]**float64 {
	return [gpuMetricCount]**float64{
		&v.UtilizationPercent, &v.MemoryUsedBytes, &v.TemperatureCelsius,
		&v.PowerWatts, &v.FanPercent, &v.CoreMHz, &v.MemoryMHz,
	}
}
