package hostmetrics

import (
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	memoryStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	pdh          = windows.NewLazySystemDLL("pdh.dll")
	openQuery    = pdh.NewProc("PdhOpenQueryW")
	closeQuery   = pdh.NewProc("PdhCloseQuery")
	addCounter   = pdh.NewProc("PdhAddEnglishCounterW")
	collectData  = pdh.NewProc("PdhCollectQueryData")
	readCounter  = pdh.NewProc("PdhGetRawCounterValue")
)

func readHostCounters() hostCounters {
	var host hostCounters
	host.logicalCPUs = windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS)
	host.cpu = windowsCPU(host.logicalCPUs)
	// MEMORYSTATUSEX, including the five unused page-file and virtual fields.
	var mem struct {
		size, load       uint32
		total, available uint64
		_                [5]uint64
	}
	mem.size = uint32(unsafe.Sizeof(mem))
	if ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&mem))); ok != 0 {
		host.totalRAM, host.availableRAM = mem.total, &mem.available
	}
	host.disks = windowsDisks()
	host.interfaces = windowsNetwork()
	return host
}

func windowsCPU(count uint32) *cpuTicks {
	// SYSTEM_PROCESSOR_PERFORMANCE_INFORMATION covers all processors,
	// including hosts with multiple processor groups. Kernel includes idle.
	type processor struct {
		idle, kernel, user uint64
		_                  [3]uint64
	}
	if count == 0 {
		return nil
	}
	rows := make([]processor, count)
	size := uint32(unsafe.Sizeof(rows[0])) * count
	var n uint32
	if err := windows.NtQuerySystemInformation(windows.SystemProcessorPerformanceInformation,
		unsafe.Pointer(&rows[0]), size, &n); err != nil || n != size {
		return nil
	}
	var ticks cpuTicks
	for _, row := range rows {
		if row.kernel < row.idle {
			return nil
		}
		ticks.busy += row.kernel - row.idle + row.user
		ticks.idle += row.idle
	}
	return &ticks
}

func windowsDisks() map[string]diskCounters {
	// Ask Performance Data Helper for cumulative, untranslated physical disk
	// totals. Use the OS's aggregate instead of counting drive letters or
	// partitions. Disabled disk counters stay disabled.
	if openQuery.Find() != nil || closeQuery.Find() != nil || addCounter.Find() != nil ||
		collectData.Find() != nil || readCounter.Find() != nil {
		return nil
	}
	var query uintptr
	if status, _, _ := openQuery.Call(0, 0, uintptr(unsafe.Pointer(&query))); status != 0 {
		return nil
	}
	defer func() { _, _, _ = closeQuery.Call(query) }()
	names := [...]string{"Disk Read Bytes/sec", "Disk Write Bytes/sec", "Disk Reads/sec", "Disk Writes/sec"}
	var handles [len(names)]uintptr
	for i, name := range names {
		path, _ := windows.UTF16PtrFromString("\\PhysicalDisk(_Total)\\" + name)
		status, _, _ := addCounter.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&handles[i])))
		if status != 0 {
			return nil
		}
	}
	if status, _, _ := collectData.Call(query); status != 0 {
		return nil
	}
	var counters diskCounters
	for i, handle := range handles {
		// PDH_RAW_COUNTER. FirstValue contains the cumulative numerator
		// for each of these rate counters. Accept VALID_DATA and NEW_DATA.
		var raw struct {
			status        uint32
			time          windows.Filetime
			_             uint32
			first, second int64
			count         uint32
			_             uint32
		}
		status, _, _ := readCounter.Call(handle, 0, uintptr(unsafe.Pointer(&raw)))
		if status != 0 || raw.status > 1 || raw.first < 0 {
			return nil
		}
		counters[i] = uint64(raw.first)
	}
	return map[string]diskCounters{"_Total": counters}
}

func windowsNetwork() map[string]networkCounters {
	var table *windows.MibIfTable2
	if windows.GetIfTable2Ex(windows.MibIfTableNormal, &table) != nil || table == nil {
		return nil
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	var set networkSet
	rows := unsafe.Slice(&table.Table[0], table.NumEntries)
	for i := range rows {
		row := &rows[i]
		const hardwareInterface, filterInterface = 1, 2 // MIB_IF_ROW2
		if row.Type != windows.IF_TYPE_SOFTWARE_LOOPBACK && row.OperStatus == windows.IfOperStatusUp &&
			row.InterfaceAndOperStatusFlags&filterInterface == 0 {
			physical := row.InterfaceAndOperStatusFlags&hardwareInterface != 0
			set.add(strconv.FormatUint(row.InterfaceLuid, 10), physical, networkCounters{
				row.InOctets, row.OutOctets,
				row.InUcastPkts + row.InNUcastPkts, row.OutUcastPkts + row.OutNUcastPkts,
				row.InErrors, row.OutErrors, row.InDiscards, row.OutDiscards,
			})
		}
	}
	return set.counters
}
