//go:build !windows

package app

import (
	"runtime"
	"runtime/debug"
)

// TrimMemory releases unused Go heap pages back to the OS.
func TrimMemory() {
	runtime.GC()
	debug.FreeOSMemory()
}
