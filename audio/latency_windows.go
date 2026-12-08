//go:build windows

package audio

import (
	"syscall"
	"time"
	"unsafe"
)

// playbackAhead is LatencyPlayback's: on Windows the mixing thread is
// registered with MMCSS as an audio thread (audioThread), scheduled ahead
// of the app's others, so a tenth of a second is enough to play on through
// a busy moment, and plays, pauses, seeks and volume changes are heard
// that much sooner than at 250 ms.
const playbackAhead = 100 * time.Millisecond

var procAvSetMmThreadCharacteristicsW = syscall.NewLazyDLL("avrt.dll").NewProc("AvSetMmThreadCharacteristicsW")

// audioThread registers the thread that mixes, locked to it, with the
// Multimedia Class Scheduler as one of "Audio". Without it, or where it
// fails, the thread mixes as any other.
func audioThread() {
	if procAvSetMmThreadCharacteristicsW.Find() != nil {
		return
	}
	task, err := syscall.UTF16PtrFromString("Audio")
	if err != nil {
		return
	}
	var index uint32
	procAvSetMmThreadCharacteristicsW.Call(uintptr(unsafe.Pointer(task)), uintptr(unsafe.Pointer(&index)))
}
