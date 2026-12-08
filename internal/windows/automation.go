//go:build windows && (amd64 || arm64)

package windows

import "github.com/egoist/mygo/internal/platform"

// AutomationTree returns the controls of a window showing MyGo content, as
// assistive technology sees them, and the one with the keyboard focus. It
// runs on the main thread.
func AutomationTree(hwnd uintptr) ([]platform.AccessNode, uint64) {
	s := surfaceByHandle(hwnd)
	if s == nil {
		return nil, 0
	}
	s.accessRoot()
	nodes := make([]platform.AccessNode, 0, len(s.access.order))
	for _, e := range s.access.order {
		nodes = append(nodes, e.n)
	}
	return nodes, s.access.focus
}

// KeepSizeWhenMinimized keeps the content of a window its size while the
// window is minimized, which takes its client area away, so that
// automation lays it out and draws it out of sight. A window minimized
// already gets back the size it had. It runs on the main thread.
func KeepSizeWhenMinimized(hwnd uintptr) {
	s := surfaceByHandle(hwnd)
	if s == nil || s.keepSize {
		return
	}
	s.keepSize = true
	if s.w.IsMinimized() && s.width > 0 && s.height > 0 {
		procSetWindowPos.Call(s.hwnd, 0, 0, 0, uintptr(s.width), uintptr(s.height), swpNoZOrder|swpNoActivate)
	}
}

// AutomationFinger gives the surface of a window a finger's
// WM_POINTERDOWN (phase 0), WM_POINTERUPDATE (1) or WM_POINTERUP (2) at
// x, y in DIPs at time t, in milliseconds, as a touchscreen would, and
// reports whether the gesture took it (fingerMessage). One it leaves, as
// on a drag region or a slider, is the mouse's, which DefWindowProc would
// make of it: the caller sends that. It runs on the main thread.
func AutomationFinger(hwnd uintptr, phase int, x, y float64, t uint32) bool {
	s := surfaceByHandle(hwnd)
	if s == nil || phase < 0 || phase > 2 {
		return false
	}
	// A pointer ID of its own, which no touchscreen gives so high.
	const id = 0xFFF0
	m := [...]uint32{wmPointerDown, wmPointerUpdate, wmPointerUp}[phase]
	flags := [...]uintptr{pointerMessageFlagPrimary | pointerMessageFlagInContact, pointerMessageFlagInContact, 0}[phase]
	s.fingerAutomated = true
	defer func() { s.fingerAutomated = false }()
	return s.fingerMessage(m, flags<<16|id, x, y, t)
}
