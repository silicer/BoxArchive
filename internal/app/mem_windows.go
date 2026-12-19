//go:build windows

package app

import (
	"runtime"
	"runtime/debug"
	"syscall"
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcess    = kernel32.NewProc("GetCurrentProcess")
	procSetProcessWorkingSet = kernel32.NewProc("SetProcessWorkingSetSize")
)

// TrimMemory releases unused Go heap pages back to the OS and trims the
// Windows process working set (used after closing the window to tray).
func TrimMemory() {
	runtime.GC()
	debug.FreeOSMemory()
	h, _, _ := procGetCurrentProcess.Call()
	if h != 0 {
		all := ^uintptr(0)
		_, _, _ = procSetProcessWorkingSet.Call(h, all, all)
	}
}
