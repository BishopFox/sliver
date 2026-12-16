package hostmetrics

import (
	"encoding/binary"
	"strconv"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func readHostCounters() hostCounters {
	var host hostCounters
	host.logicalCPUs, _ = unix.SysctlUint32("hw.logicalcpu")
	host.totalRAM, _ = unix.SysctlUint64("hw.memsize")
	if mach := machHost(); mach != nil {
		// <mach/host_info.h> HOST_CPU_LOAD_INFO reports user, system,
		// idle and nice. HOST_VM_INFO begins with page counts.
		var ticks [4]uint32
		count := uint32(len(ticks))
		if mach.statistics(mach.port, 3, &ticks[0], &count) == 0 && count == 4 {
			host.cpu = &cpuTicks{
				busy: uint64(ticks[0]) + uint64(ticks[1]) + uint64(ticks[3]),
				idle: uint64(ticks[2]),
			}
		}
		var pages [15]uint32
		count = uint32(len(pages))
		if mach.pageSize != 0 && mach.statistics(mach.port, 2, &pages[0], &count) == 0 && count >= 3 {
			// Available memory approximates free plus inactive pages.
			host.availableRAM = new((uint64(pages[0]) + uint64(pages[2])) * mach.pageSize)
		}
	}
	if kit := diskKit(); kit != nil {
		host.disks = kit.disks()
	}
	host.interfaces = darwinNetwork()
	return host
}

// Resolve native functions lazily and only once. Missing libraries or symbols
// leave that group of counters unavailable.
func bindSymbol[F any](library uintptr, name string, fn *F) bool {
	sym, err := purego.Dlsym(library, name)
	if err != nil {
		return false
	}
	purego.RegisterFunc(fn, sym)
	return true
}

type machAPI struct {
	port       uint32
	pageSize   uint64
	statistics func(uint32, int32, *uint32, *uint32) int32
}

var machHost = sync.OnceValue(func() *machAPI {
	var mach machAPI
	var hostSelf func() uint32
	if !bindSymbol(purego.RTLD_DEFAULT, "mach_host_self", &hostSelf) ||
		!bindSymbol(purego.RTLD_DEFAULT, "host_statistics", &mach.statistics) {
		return nil
	}
	mach.port = hostSelf()
	// The kernel and process page sizes can differ under Rosetta.
	var hostPageSize func(uint32, *uint64) int32 // host_t, vm_size_t *
	var pageSize uint64
	if bindSymbol(purego.RTLD_DEFAULT, "host_page_size", &hostPageSize) && hostPageSize(mach.port, &pageSize) == 0 {
		mach.pageSize = pageSize
	}
	return &mach
})

// Query each IOBlockStorageDriver once, independently of its partitions
// and mounted APFS volumes. Keep IOKit and CoreFoundation open for the life
// of the process. All per-sample IOKit and CF objects are released below.
type diskAPI struct {
	matching  func(string) uintptr
	services  func(uint32, uintptr, *uint32) int32
	next      func(uint32) uint32
	id        func(uint32, *uint64) int32
	property  func(uint32, uintptr, uintptr, uint32) uintptr
	release   func(uint32) int32
	cfString  func(uintptr, string, uint32) uintptr
	cfValue   func(uintptr, uintptr) uintptr
	cfNumber  func(uintptr, int, *int64) bool
	cfRelease func(uintptr)
}

var diskKit = sync.OnceValue(func() *diskAPI {
	const frameworks = "/System/Library/Frameworks/"
	io, err := purego.Dlopen(frameworks+"IOKit.framework/IOKit", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil
	}
	cf, err := purego.Dlopen(frameworks+"CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil
	}
	var d diskAPI
	if !bindSymbol(io, "IOServiceMatching", &d.matching) ||
		!bindSymbol(io, "IOServiceGetMatchingServices", &d.services) ||
		!bindSymbol(io, "IOIteratorNext", &d.next) ||
		!bindSymbol(io, "IORegistryEntryGetRegistryEntryID", &d.id) ||
		!bindSymbol(io, "IORegistryEntryCreateCFProperty", &d.property) ||
		!bindSymbol(io, "IOObjectRelease", &d.release) ||
		!bindSymbol(cf, "CFStringCreateWithCString", &d.cfString) ||
		!bindSymbol(cf, "CFDictionaryGetValue", &d.cfValue) ||
		!bindSymbol(cf, "CFNumberGetValue", &d.cfNumber) ||
		!bindSymbol(cf, "CFRelease", &d.cfRelease) {
		return nil
	}
	return &d
})

func (d *diskAPI) disks() map[string]diskCounters {
	var iterator uint32
	match := d.matching("IOBlockStorageDriver")
	if match == 0 || d.services(0, match, &iterator) != 0 {
		return nil
	}
	defer d.release(iterator)

	// <IOKit/storage/IOBlockStorageDriver.h> statistics keys.
	keys := [...]string{"Bytes (Read)", "Bytes (Write)", "Operations (Read)", "Operations (Write)", "Statistics"}
	var names [len(keys)]uintptr
	for i, key := range keys {
		names[i] = d.cfString(0, key, 0x08000100) // kCFStringEncodingUTF8
		if names[i] == 0 {
			return nil
		}
		defer d.cfRelease(names[i])
	}
	disks := make(map[string]diskCounters)
	for drive := d.next(iterator); drive != 0; drive = d.next(iterator) {
		var id uint64
		status := d.id(drive, &id)
		stats := d.property(drive, names[4], 0, 0)
		d.release(drive)
		if stats == 0 {
			continue
		}
		var counters diskCounters
		valid := status == 0
		for i := range counters {
			number := d.cfValue(stats, names[i])
			var value int64
			if number == 0 || !d.cfNumber(number, 4, &value) || value < 0 { // kCFNumberSInt64Type
				valid = false
				break
			}
			counters[i] = uint64(value)
		}
		d.cfRelease(stats)
		if valid {
			disks[strconv.FormatUint(id, 10)] = counters
		}
	}
	return disks
}

func darwinNetwork() map[string]networkCounters {
	// NET_RT_IFLIST2 supplies 64-bit byte counters and both drop directions.
	rib, err := route.FetchRIB(unix.AF_UNSPEC, unix.NET_RT_IFLIST2, 0)
	if err != nil {
		return nil
	}
	var set networkSet
	for len(rib) >= 4 {
		size := int(binary.NativeEndian.Uint16(rib))
		if size < 4 || size > len(rib) {
			return nil
		}
		if rib[3] == unix.RTM_IFINFO2 && size >= unix.SizeofIfMsghdr2 {
			msg := (*unix.IfMsghdr2)(unsafe.Pointer(&rib[0]))
			if msg.Flags&unix.IFF_LOOPBACK == 0 && msg.Flags&unix.IFF_UP != 0 && msg.Snd_drops >= 0 {
				v := &msg.Data
				physical := v.Type == unix.IFT_ETHER || v.Type == unix.IFT_IEEE1394 || v.Type == unix.IFT_CELLULAR
				set.add(strconv.Itoa(int(msg.Index)), physical, networkCounters{
					v.Ibytes, v.Obytes, v.Ipackets, v.Opackets,
					v.Ierrors, v.Oerrors, v.Iqdrops, uint64(msg.Snd_drops),
				})
			}
		}
		rib = rib[size:]
	}
	return set.counters
}
