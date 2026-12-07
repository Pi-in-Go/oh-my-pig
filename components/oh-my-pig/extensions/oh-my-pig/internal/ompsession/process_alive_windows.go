//go:build windows

package ompsession

import (
	"errors"
	"syscall"
	"unsafe"
)

const (
	winProcessQueryLimitedInformation = 0x1000
	winStillActive                    = 259
	winErrorAccessDenied              = syscall.Errno(5)
)

var (
	modKernel32         = syscall.NewLazyDLL("kernel32.dll")
	procGetExitCodeProc = modKernel32.NewProc("GetExitCodeProcess")
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(winProcessQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		// ACCESS_DENIED means the process exists under another privilege level.
		return errors.Is(err, winErrorAccessDenied)
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	var code uint32
	r1, _, _ := procGetExitCodeProc.Call(uintptr(h), uintptr(unsafe.Pointer(&code)))
	if r1 == 0 {
		return false
	}
	return code == winStillActive
}
