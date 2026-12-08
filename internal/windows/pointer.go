//go:build windows && (amd64 || arm64)

package windows

import (
	"time"
	"unsafe"

	"github.com/egoist/mygo/internal/platform"
)

// Pens and fingers come as WM_POINTER messages. The surface leaves a
// pen's to DefWindowProc to make mouse messages of, as it does for windows
// that handle none. A finger's it takes (fingerMessage), so that
// DefWindowProc makes no mouse of the first finger, and gives them to a
// platform.TouchGesture: a finger dragging scrolls, two pinch, a tap
// clicks and press and hold right-clicks, as on Linux. A finger landing
// on a web view embedded in the content is left to DefWindowProc, whose
// mouse messages the web view gets (forwardMouse), as is one landing on a
// drag region of a title bar the content draws, whose press moves the
// window.
//
// This is egoist/mygo#1911 without the fingers sent on their own
// (platform.TouchDown, #1884) and the pens' pressure (#1204), which this
// fork has not taken.
var procGetPointerType = user32.NewProc("GetPointerType")

const (
	wmPointerUpdate = 0x0245
	wmPointerDown   = 0x0246
	wmPointerUp     = 0x0247
	// wmPointerCaptureChanged is WM_POINTERCAPTURECHANGED: another window
	// took the pointer, whose WM_POINTERUP comes there.
	wmPointerCaptureChanged = 0x024C

	// pointerMessageFlagPrimary and pointerMessageFlagCanceled are
	// POINTER_MESSAGE_FLAG_PRIMARY and _CANCELED, in the high word of a
	// WM_POINTER message's wParam.
	pointerMessageFlagPrimary  = 0x2000
	pointerMessageFlagCanceled = 0x8000
	// pointerMessageFlagInContact is POINTER_MESSAGE_FLAG_INCONTACT.
	pointerMessageFlagInContact = 0x0004

	ptTouch = 2
)

// pointerType is GetPointerType's answer, read on the main thread into
// this rather than into a value of each message, which would go to the
// heap.
var pointerType uint32

// isFinger reports whether WM_POINTER's pointer id is a finger on a
// touchscreen.
func isFinger(id uint32) bool {
	if !has(procGetPointerType) {
		return false
	}
	r, _, _ := procGetPointerType.Call(uintptr(id), uintptr(unsafe.Pointer(&pointerType)))
	return r != 0 && pointerType == ptTouch
}

// pointerMessage handles a WM_POINTER message, and reports whether it
// took it, of which DefWindowProc then makes no mouse: a finger's goes to
// the gesture (fingerMessage).
func (s *surface) pointerMessage(m uint32, wp, lp uintptr) bool {
	if !isFinger(uint32(loword(wp))) {
		return false
	}
	// lParam is where the finger is on the screen, in pixels.
	pt := point{int32(int16(loword(lp))), int32(int16(hiword(lp)))}
	procScreenToClient.Call(s.hwnd, uintptr(unsafe.Pointer(&pt)))
	t, _, _ := procGetMessageTime.Call()
	return s.fingerMessage(m, wp, s.toDIP(pt.X), s.toDIP(pt.Y), uint32(t))
}

// fingerMessage gives a finger's WM_POINTERDOWN, UPDATE or UP, at x, y in
// DIPs at time t, to the surface's gesture, and sends what the gesture
// makes of it. It reports whether it took the message: a finger landing
// on an embedded web view, or on a drag region of the content
// (platform.DragRegionAt), it leaves to DefWindowProc, whose mouse the web
// view gets, or which moves the window as the mouse's press does there.
func (s *surface) fingerMessage(m uint32, wp uintptr, x, y float64, t uint32) bool {
	id := uintptr(loword(wp))
	var evs []platform.SurfaceEvent
	switch {
	case m == wmPointerDown:
		if hiword(wp)&pointerMessageFlagPrimary != 0 {
			// The first finger of new touches: no other is down,
			// whatever ended unseen.
			s.touch.Reset()
		}
		if !s.touch.Holds(id) && s.leavesFinger(x, y) {
			return false
		}
		evs = s.touch.Begin(id, x, y, t)
	case !s.touch.Holds(id):
		return false
	case m == wmPointerUpdate:
		evs = s.touch.Move(id, x, y)
	default:
		evs = s.touch.End(id, x, y, t, pointerCanceled(wp))
	}
	s.sendTouch(evs, t)
	return true
}

// leavesFinger reports whether a finger landing at x, y is left to
// DefWindowProc's mouse: on an embedded web view, or on an element of a
// title bar the content draws that moves the window, whose press
// StartDrag makes the system's move, which a tap, pressing only as the
// finger lifts, could not start.
func (s *surface) leavesFinger(x, y float64) bool {
	if s.layer != nil && s.webViewAt(x, y) != nil {
		return true
	}
	return s.send(platform.SurfaceEvent{Kind: platform.DragRegionAt, X: x, Y: y})
}

// touchCaptureLost ends with no tap the finger of a
// WM_POINTERCAPTURECHANGED, whose window took it, and reports whether it
// was the gesture's.
func (s *surface) touchCaptureLost(wp uintptr) bool {
	id := uintptr(loword(wp))
	if !s.touch.Holds(id) {
		return false
	}
	s.sendTouch(s.touch.End(id, 0, 0, 0, true), 0)
	return true
}

// sendTouch sends the events of the gesture, by a finger at time t: a
// tap focuses the surface, as a click does, and counts its presses as a
// mouse's, though taps land further apart.
//
// A tap presses and releases at once, as the finger lifts: a frame is
// drawn between them, as a mouse's click has, or what the release opens
// (a context menu the press and hold right-clicks) would take that press
// for one outside it, made in the frame that builds it, and close.
func (s *surface) sendTouch(evs []platform.SurfaceEvent, t uint32) {
	for _, ev := range evs {
		ev.Mods = mods()
		if ev.Kind == platform.PointerDown {
			if !s.fingerAutomated {
				// An automated finger (AutomationFinger) leaves the
				// keyboard where it is: SetFocus would bring a window out
				// of sight to the front.
				procSetFocus.Call(s.hwnd)
			}
			// The count is in the window's pixels, as the mouse's.
			scale := float64(s.dpi()) / 96
			ms, _, _ := procGetDoubleClickTime.Call()
			w, h := systemMetric(smCxDoubleClk, s.hwnd), systemMetric(smCyDoubleClk, s.hwnd)
			dc := platform.DoubleClick{Time: time.Duration(ms) * time.Millisecond, DX: max(float64(w)/2, platform.TouchSlop*scale), DY: max(float64(h)/2, platform.TouchSlop*scale)}
			ev.Clicks = s.clicks.Press(ev.Button, ev.X*scale, ev.Y*scale, t, dc)
		}
		s.send(ev)
		if ev.Kind == platform.PointerDown {
			s.send(platform.SurfaceEvent{Kind: platform.SurfaceFrame})
		}
	}
}

// pointerCanceled reports whether a WM_POINTER message's pointer was
// canceled (IS_POINTER_CANCELED_WPARAM): the system took it, and it ends
// with no release.
func pointerCanceled(wp uintptr) bool { return hiword(wp)&pointerMessageFlagCanceled != 0 }
