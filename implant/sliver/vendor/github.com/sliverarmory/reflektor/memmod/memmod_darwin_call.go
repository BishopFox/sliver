//go:build darwin && !ios && (amd64 || arm64) && !cgo

package memmod

import (
	"errors"

	"github.com/ebitengine/purego"
)

func call0(fn uintptr) uintptr {
	return call10(fn, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
}

func callVoid0(fn uintptr) {
	_ = call0(fn)
}

func callVoid0OnThread(fn uintptr) error {
	_ = fn
	return errors.New("calling a Go c-shared export requires cgo")
}

func callExport(fn uintptr, args ...uintptr) uintptr {
	result, _, _ := purego.SyscallN(fn, args...)
	return result
}

func callDlopen(fn, name uintptr, flags int) uintptr {
	return call2(fn, name, uintptr(flags))
}

func callDlerror(fn uintptr) uintptr {
	return call0(fn)
}

func call1(fn, a0 uintptr) uintptr {
	return call10(fn, a0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
}

func callBool1(fn, a0 uintptr) bool {
	// C++ bool defines only the low byte of the integer return register.
	// In particular, dyld's x86_64 Diagnostics::hasError only writes AL.
	return uint8(call1(fn, a0)) != 0
}

func call2(fn, a0, a1 uintptr) uintptr {
	return call10(fn, a0, a1, 0, 0, 0, 0, 0, 0, 0, 0)
}

func call4(fn, a0, a1, a2, a3 uintptr) uintptr {
	return call10(fn, a0, a1, a2, a3, 0, 0, 0, 0, 0, 0)
}

func call6(fn, a0, a1, a2, a3, a4, a5 uintptr) uintptr {
	return call10(fn, a0, a1, a2, a3, a4, a5, 0, 0, 0, 0)
}

func call9(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8 uintptr) uintptr {
	result, _, _ := purego.SyscallN(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8)
	return result
}

func call10(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8, a9 uintptr) uintptr {
	// SyscallN uses runtime.cgocall, which aligns the stack for the C ABI.
	result, _, _ := purego.SyscallN(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8, a9)
	return result
}
