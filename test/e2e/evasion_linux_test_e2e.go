package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
	linuxEvision "github.com/bishopfox/sliver/implant/evasion"
)

// findCleanupModule


func TestFindCleanupModuleNonexistentModule(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test only meaningful on Linux")
	}

	_, err := linuxEvision.findCleanupModule("this_module_definitely_does_not_exist_9f8e7d6c")
	if err == nil {
		t.Fatal("expected error for nonexistent module, got nil")
	}
	if !strings.Contains(err.Error(), "cleanup error") {
		t.Errorf("expected 'cleanup error' in message, got: %v", err)
	}
}

func TestFindCleanupModuleEmptyName(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test only meaningful on Linux")
	}

	_, err := linuxEvision.findCleanupModule("")
	if err == nil {
		t.Fatal("expected error for empty module name, got nil")
	}
}


func TestFindCleanupModuleKptrRestrict(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test only meaningful on Linux")
	}

	addr, err := linuxEvision.findCleanupModule("nonexistent_module_xyz_123")
	if err == nil && addr == "" {
		t.Fatal("got nil error with empty address; contract violated")
	}
	if err != nil && !strings.Contains(err.Error(), "cleanup error") &&
		!strings.Contains(err.Error(), "kptr_restrict") &&
		!os.IsPermission(err) {
		t.Logf("findCleanupModule returned unexpected error (acceptable): %v", err)
	}
}


// hasTracerPID



func TestHasTracerPIDMatchesProcStatus(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test only meaningful on Linux")
	}

	got := linuxEvision.hasTracerPID()

	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Skipf("cannot read /proc/self/status: %v", err)
	}

	expected := false
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "TracerPid:") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "TracerPid:"))
			if val != "0" && val != "" {
				expected = true
			}
			break
		}
	}

	if got != expected {
		t.Errorf("hasTracerPID() = %v, but /proc/self/status indicates %v", got, expected)
	}
}


func TestHasTracerPIDDoesNotPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("hasTracerPID panicked: %v", r)
		}
	}()
	_ = linuxEvision.hasTracerPID()
}


// cpuNumberCheck


func TestCPUCountCheckMatchesNumCPU(t *testing.T) {
	want := runtime.NumCPU() < 4
	got := linuxEvision.cpuNumberCheck()
	if got != want {
		t.Errorf("cpuNumberCheck() = %v, runtime.NumCPU()=%d, want %v",
			got, runtime.NumCPU(), want)
	}
}

// timetoguard

func TestTimeToGuardDurationAndResult(t *testing.T) {
	t.Parallel()

	start := time.Now()
	got := linuxEvision.timetoguard()
	elapsed := time.Since(start)

	if elapsed < 2700*time.Millisecond {
		t.Errorf("timetoguard returned too quickly: %v (expected ~3s)", elapsed)
	}
	if elapsed > 5*time.Second {
		t.Errorf("timetoguard took unexpectedly long: %v", elapsed)
	}

	if got {
		t.Logf("timetoguard returned true (elapsed=%v) - timing fell below 2.8s threshold", elapsed)
	}
}

// loadModule

func TestLoadModuleNonexistentFile(t *testing.T) {
	err := linuxEvision.loadModule("/nonexistent/path/to/module.ko")
	if err == nil {
		t.Fatal("expected error for nonexistent .ko file, got nil")
	}
	if !os.IsNotExist(err) {
		t.Errorf("expected 'file does not exist' error, got: %v", err)
	}
}

func TestLoadModuleInvalidFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test only meaningful on Linux")
	}

	f, err := os.CreateTemp(t.TempDir(), "notamodule-*.ko")
	if err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}
	path := f.Name()
	f.Close()

	err = linuxEvision.loadModule(path)
	if err == nil {
		t.Log("loadModule unexpectedly succeeded on empty file " +
			"(are we root with an unusual kernel?)")
	}
}

// 
// Unhook

func TestUnhookRequiresRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; skipping non-root test")
	}

	err := linuxEvision.Unhook("test_module")
	if err == nil {
		t.Fatal("expected error for non-root user, got nil")
	}
	if !strings.Contains(err.Error(), "root") {
		t.Errorf("expected 'root' in error message, got: %v", err)
	}
}


func TestUnhookRootNonexistentModule(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to reach post-root error path")
	}
	if runtime.GOOS != "linux" {
		t.Skip("test only meaningful on Linux")
	}

	err := linuxEvision.Unhook("this_module_definitely_does_not_exist_9f8e7d6c")
	if err == nil {
		t.Fatal("expected error for nonexistent module, got nil")
	}
	if !strings.Contains(err.Error(), "cleanup error") &&
		!strings.Contains(err.Error(), "kptr_restrict") {
		t.Logf("Unhook returned unexpected error (acceptable): %v", err)
	}
}

// AntiDebug

func TestAntiDebugDoesNotPanic(t *testing.T) {
	t.Parallel()

	defer func() {
		if r := recover(); r != nil {
			t.Errorf("AntiDebug panicked: %v", r)
		}
	}()
	linuxEvision.AntiDebug()
}