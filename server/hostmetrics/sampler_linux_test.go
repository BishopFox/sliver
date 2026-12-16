package hostmetrics

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxHostCounters(t *testing.T) {
	cpu := linuxCPU("cpu 10 20 30 40 50 60 70 80 90 100")
	if cpu == nil || cpu.busy != 270 || cpu.idle != 90 || linuxCPU("cpu 1 x 3 4") != nil {
		t.Fatalf("unexpected CPU ticks %+v", cpu)
	}
	total, available := linuxMemory("MemTotal: 1024 kB\nMemFree: 40 kB\nMemAvailable: 512 kB\n")
	if total != 1024*1024 || available == nil || *available != 512*1024 {
		t.Fatalf("unexpected memory %d, %v", total, available)
	}
	if _, available := linuxMemory("MemTotal: 1024 kB\nMemFree: 40 kB\n"); available != nil {
		t.Fatal("free memory substituted for missing available memory")
	}
}

func TestLinuxWholeDisks(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"nvme0n1", "dm-0", "loop0", "malformed"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if name == "nvme0n1" || name == "malformed" {
			if err := os.Mkdir(filepath.Join(dir, "device"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		stat := "10 0 200 0 12 0 300 0 0 0 0\n"
		if name == "malformed" {
			stat = "1 2 3\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0600); err != nil {
			t.Fatal(err)
		}
	}
	disks := linuxDisks(root)
	if len(disks) != 1 || disks["nvme0n1"] != (diskCounters{200 * 512, 300 * 512, 10, 12}) {
		t.Fatalf("unexpected disk counters %v", disks)
	}
}

func TestLinuxNetworkCounters(t *testing.T) {
	interfaces := []net.Interface{
		{Name: "lo", Index: 1, Flags: net.FlagLoopback | net.FlagUp},
		{Name: "eth0", Index: 2, Flags: net.FlagUp},
		{Name: "tun0", Index: 3, Flags: net.FlagUp},
	}
	dev := "lo: 10 2 3 4 0 0 0 0 10 2 3 4\n eth0: 1 3 5 7 0 0 0 0 2 4 6 8\ntun0: 1 3 5 7 0 0 0 0 2 4 6 8\n"
	root := t.TempDir()
	if counters := linuxNetwork(dev, interfaces, root); len(counters) != 2 {
		t.Fatalf("unexpected virtual interface counters %v", counters)
	}
	if err := os.MkdirAll(filepath.Join(root, "eth0", "device"), 0700); err != nil {
		t.Fatal(err)
	}
	counters := linuxNetwork(dev, interfaces, root)
	if len(counters) != 1 || counters["2"] != (networkCounters{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Fatalf("unexpected physical interface counters %v", counters)
	}
}
