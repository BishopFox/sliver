//go:build !linux && !darwin && !windows

package hostmetrics

// The shared sampler still reports the logical CPU count on other targets.
func readHostCounters() hostCounters { return hostCounters{} }
