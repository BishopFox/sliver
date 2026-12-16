package hostmetrics

import (
	"math"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const maxGPUs = 16

// Validate before retaining anything from a remote peer. Inventory and
// readings must describe the same set of physical device IDs. Missing
// gauges and missing devices are allowed.
func validateReading(reading *clientpb.HostMetricsReading, hardware *clientpb.HostHardware, kind clientpb.HostMetricsKind) error {
	if reading.GetValues() == nil || proto.Size(reading) > 16<<10 {
		return status.Error(codes.InvalidArgument, "missing or oversized host reading")
	}
	if reading.Hardware != nil {
		hardware = reading.Hardware
	}
	if hardware == nil {
		return status.Error(codes.InvalidArgument, "initial hardware inventory required")
	}
	v := reading.Values
	if kind != clientpb.HostMetricsKind_CRACKSTATION && (len(hardware.GPUs) != 0 || len(v.GPUs) != 0) {
		return status.Error(codes.InvalidArgument, "unexpected GPU metrics")
	}
	v.ProtoReflect().SetUnknown(nil)
	for _, f := range hostMetricFields(v) {
		if *f != nil && !validNumber(**f) {
			return status.Error(codes.InvalidArgument, "invalid host measurement")
		}
	}
	if v.GetCPUPercent() > 100 || (hardware.MemoryTotalBytes != 0 && v.GetMemoryUsedBytes() > float64(hardware.MemoryTotalBytes)) {
		return status.Error(codes.InvalidArgument, "host utilization outside range")
	}
	return validateGPUs(hardware.GPUs, v.GPUs)
}

func validNumber(v float64) bool {
	return v >= 0 && v <= math.MaxUint64
}

func validateGPUs(inventory []*clientpb.GPUHardware, values []*clientpb.GPUMetricsValues) error {
	if len(inventory) > maxGPUs || len(values) > len(inventory) {
		return status.Error(codes.InvalidArgument, "invalid GPU count")
	}
	devices := make(map[string]*clientpb.GPUHardware, len(inventory))
	for _, device := range inventory {
		id := device.GetID()
		if id == "" || len(id) > 128 || devices[id] != nil || len(device.Name) > 256 || len(device.Vendor) > 128 ||
			!validNumber(device.GetPowerLimitWatts()) {
			return status.Error(codes.InvalidArgument, "invalid GPU inventory")
		}
		devices[id] = device
	}
	for _, v := range values {
		device := devices[v.GetID()]
		if device == nil || !validGPU(v, device.GetMemoryTotalBytes()) {
			return status.Error(codes.InvalidArgument, "invalid or duplicate GPU reading")
		}
		v.ProtoReflect().SetUnknown(nil)
		delete(devices, v.ID)
	}
	return nil
}

func validGPU(v *clientpb.GPUMetricsValues, total uint64) bool {
	if v.GetUtilizationPercent() > 100 || v.GetFanPercent() > 100 || (total != 0 && v.GetMemoryUsedBytes() > float64(total)) {
		return false
	}
	for _, f := range gpuMetricFields(v) {
		if *f == nil {
			continue
		}
		if f == &v.TemperatureCelsius {
			if !(**f >= -273.15 && **f <= 1000) {
				return false
			}
		} else if !validNumber(**f) {
			return false
		}
	}
	return true
}
