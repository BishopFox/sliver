package hostmetrics

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func readHostCounters() hostCounters {
	var host hostCounters
	if file, err := os.Open("/proc/stat"); err == nil {
		s := bufio.NewScanner(file)
		if s.Scan() {
			host.cpu = linuxCPU(s.Text())
		}
		for s.Scan() && strings.HasPrefix(s.Text(), "cpu") {
			host.logicalCPUs++
		}
		_ = file.Close()
	}
	if mem, err := os.ReadFile("/proc/meminfo"); err == nil {
		host.totalRAM, host.availableRAM = linuxMemory(string(mem))
	}
	host.disks = linuxDisks("/sys/block")
	if dev, err := os.ReadFile("/proc/net/dev"); err == nil {
		if interfaces, err := net.Interfaces(); err == nil {
			host.interfaces = linuxNetwork(string(dev), interfaces, "/sys/class/net")
		}
	}
	return host
}

func linuxCPU(line string) *cpuTicks {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return nil
	}
	// guest and guest_nice are already included in user and nice. Treat
	// iowait as idle, just as the kernel accounts for an idle processor.
	var ticks cpuTicks
	for i, field := range fields[1:min(len(fields), 9)] {
		n, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return nil
		}
		if i == 3 || i == 4 {
			ticks.idle += n
		} else {
			ticks.busy += n
		}
	}
	return &ticks
}

func linuxMemory(info string) (total uint64, available *uint64) {
	for line := range strings.SplitSeq(info, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		n, err := strconv.ParseUint(fields[1], 10, 54)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = n * 1024
		case "MemAvailable:":
			available = new(n * 1024)
		}
		if total != 0 && available != nil {
			break
		}
	}
	return total, available
}

func linuxDisks(root string) map[string]diskCounters {
	// /sys/block contains whole disks. Requiring a backing device excludes
	// stacked dm/md and loop devices that would count physical I/O twice.
	devices, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	disks := make(map[string]diskCounters)
	for _, dev := range devices {
		dir := filepath.Join(root, dev.Name())
		if _, err := os.Stat(filepath.Join(dir, "device")); err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(dir, "stat"))
		if err != nil {
			continue
		}
		var counters diskCounters
		if parseCounters(strings.Fields(string(stat)), counters[:], 2, 6, 0, 4) {
			// Linux block statistics always use 512-byte sectors.
			counters[0] *= 512
			counters[1] *= 512
			disks[dev.Name()] = counters
		}
	}
	return disks
}

func linuxNetwork(dev string, interfaces []net.Interface, root string) map[string]networkCounters {
	ids := make(map[string]int)
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback == 0 && iface.Flags&net.FlagUp != 0 {
			ids[iface.Name] = iface.Index
		}
	}
	var set networkSet
	for line := range strings.SplitSeq(dev, "\n") {
		name, data, _ := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if id, ok := ids[name]; ok {
			var counters networkCounters
			if parseCounters(strings.Fields(data), counters[:], 0, 8, 1, 9, 2, 10, 3, 11) {
				_, err := os.Stat(filepath.Join(root, name, "device"))
				set.add(strconv.Itoa(id), err == nil, counters)
			}
		}
	}
	return set.counters
}

func parseCounters(fields []string, dst []uint64, indices ...int) bool {
	for i, index := range indices {
		if index >= len(fields) {
			return false
		}
		n, err := strconv.ParseUint(fields[index], 10, 64)
		if err != nil {
			return false
		}
		dst[i] = n
	}
	return true
}
