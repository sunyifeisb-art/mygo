//go:build windows && (amd64 || arm64)

package mygo

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/internal/platform"
	"github.com/egoist/mygo/internal/surface"
	win "github.com/egoist/mygo/internal/windows"
)

var automationRoles = []string{
	"group", "text", "button", "link", "checkbox", "radio", "switch", "slider", "progress",
	"text_field", "image", "list", "scroll", "dialog", "popup", "tooltip", "popup_button",
	"tab_list", "tab", "splitter", "status", "table", "row", "cell", "column_header", "tree",
	"tree_item", "list_item", "menu_button", "toolbar", "radio_group", "toggle_button",
	"combo_box", "disclosure", "meter", "stepper", "color_well", "alert_dialog", "menu",
	"menu_bar", "menu_item", "menu_checkbox", "menu_radio", "heading",
}

var automationActions = []struct {
	name string
	flag platform.AccessActions
	kind platform.AccessActionKind
}{
	{"activate", platform.ActionPress, platform.AccessPress},
	{"focus", platform.ActionFocus, platform.AccessFocus},
	{"increment", platform.ActionIncrement, platform.AccessIncrement},
	{"decrement", platform.ActionDecrement, platform.AccessDecrement},
	{"set_value", platform.ActionSetValue, platform.AccessSetValue},
	{"scroll_into_view", platform.ActionScrollIntoView, platform.AccessScrollIntoView},
	{"expand", platform.ActionExpand, platform.AccessExpand},
	{"collapse", platform.ActionExpand, platform.AccessCollapse},
}

// automationFrameGap is how long input waits between batches: two frames
// at 60 Hz, so at least one frame is drawn between them.
const automationFrameGap = 40 * time.Millisecond

// automationFingerEvent marks, in a batch, a finger on the touchscreen
// rather than an event for the content: Button is its phase (0 down, 1
// moving, 2 lifted) and ID its time in milliseconds from the first. It
// goes through the window's surface as a touchscreen's WM_POINTER
// messages do (win.AutomationFinger), and never to the content as it is.
const automationFingerEvent platform.SurfaceEventKind = 250

// Automate sends input through the same content handler as native input,
// or reads the window's controls (see AutomationInput). Coordinate units
// are DIPs relative to the window's content.
//
// Pointer presses, moves and releases go in batches a few frames apart, as
// a hand's do: content that reacts to a press held over a frame, such as a
// slider that seeks once let go, sees each of them. Call it off the main
// thread, which draws those frames meanwhile.
//
// A window hidden or minimized takes input too: it keeps its size while
// minimized, and a frame is drawn after each batch, as none would come
// from the display.
func (w *Window) Automate(in AutomationInput) (result AutomationResult, err error) {
	var batches [][]platform.SurfaceEvent
	var conn *surface.Conn
	err = errDestroyed
	onMain(func() {
		conn = w.conn
		result, batches, err = w.automate(in)
	})
	if err != nil {
		return
	}
	start := uint32(time.Now().UnixMilli())
	// finger gives the surface a finger's message, or, where the gesture
	// leaves the finger, the content the mouse Windows makes of it.
	finger := func(e platform.SurfaceEvent) {
		if win.AutomationFinger(w.NativeHandle(), e.Button, e.X, e.Y, start+uint32(e.ID)) {
			return
		}
		at := platform.SurfaceEvent{Kind: platform.PointerMove, X: e.X, Y: e.Y}
		switch e.Button {
		case 0:
			conn.Event(at)
			at.Kind, at.Clicks = platform.PointerDown, 1
		case 2:
			at.Kind, at.Clicks = platform.PointerUp, 1
		}
		conn.Event(at)
	}
	for i, batch := range batches {
		if i > 0 {
			time.Sleep(automationFrameGap)
		}
		gone := false
		onMain(func() {
			if w.conn != conn || conn == nil {
				gone = true
				return
			}
			for _, event := range batch {
				if w.conn != conn {
					break
				}
				if event.Kind == automationFingerEvent {
					finger(event)
					continue
				}
				conn.Event(event)
			}
			w.contentChanged()
			if result.Background {
				w.automationFrame()
			}
		})
		if gone {
			break
		}
	}
	return
}

// AutomationCapture returns the window's content as PNG, as CapturePage
// does, drawing a frame first when the window is out of sight.
func (w *Window) AutomationCapture() ([]byte, error) {
	onMain(func() {
		if w.conn != nil && w.native != nil && w.automationBackground() {
			w.automationFrame()
		}
	})
	return w.CapturePage()
}

// AutomationSize returns the size of the window's content in DIPs.
func (w *Window) AutomationSize() (width, height int) {
	onMain(func() {
		if w.conn != nil {
			x, y, _ := w.conn.Surface.Size()
			width, height = int(math.Ceil(x)), int(math.Ceil(y))
		}
	})
	return
}

// automationBackground reports whether the window is out of sight, and
// keeps it its size while minimized from then on. It runs on the main
// thread.
func (w *Window) automationBackground() bool {
	win.KeepSizeWhenMinimized(w.NativeHandle())
	return w.IsMinimized() || !w.IsVisible()
}

// automationFrame draws a frame now, as the display would ask for one of a
// window in sight. It runs on the main thread.
func (w *Window) automationFrame() {
	if w.conn != nil && w.conn.Event != nil {
		w.conn.Event(platform.SurfaceEvent{Kind: platform.SurfaceFrame})
	}
}

func (w *Window) automate(in AutomationInput) (AutomationResult, [][]platform.SurfaceEvent, error) {
	if w.native == nil || w.conn == nil || w.conn.Event == nil {
		return AutomationResult{}, nil, errors.New("window has no attached MyGo content")
	}
	background := w.automationBackground()
	if background {
		// What the window shows now, laid out at its own size.
		w.automationFrame()
	}
	width, height := w.AutomationSize()
	result := AutomationResult{Title: w.Title(), Width: width, Height: height, Background: background}
	if in.Action == "inspect" {
		nodes, focus := win.AutomationTree(w.NativeHandle())
		if background {
			// Assistive technology may have turned on just now: its tree
			// comes with the next frame.
			w.automationFrame()
			nodes, focus = win.AutomationTree(w.NativeHandle())
		}
		result.Nodes = make([]AutomationNode, 0, len(nodes))
		if focus != 0 {
			result.Focus = strconv.FormatUint(focus, 10)
		}
		for _, n := range nodes {
			result.Nodes = append(result.Nodes, describeAutomationNode(n))
		}
		return result, nil, nil
	}
	var node *platform.AccessNode
	if in.Element != "" {
		id, err := strconv.ParseUint(in.Element, 10, 64)
		if err != nil || id == 0 {
			return result, nil, errors.New("element must be an ID returned by inspect")
		}
		nodes, _ := win.AutomationTree(w.NativeHandle())
		for i := range nodes {
			if nodes[i].ID == id {
				node = &nodes[i]
				break
			}
		}
		if node == nil || node.States&platform.AccessDisabled != 0 {
			return result, nil, errors.New("element is missing or disabled; inspect the current window")
		}
	}
	var batches [][]platform.SurfaceEvent
	var events []platform.SurfaceEvent
	// flush ends a batch: what follows comes a frame or more later.
	flush := func() {
		if len(events) > 0 {
			batches = append(batches, events)
			events = nil
		}
	}
	point := in.Point
	if node != nil {
		if point != nil {
			return result, nil, errors.New("specify either element or point")
		}
		b := node.Bounds
		point = &AutomationPoint{X: b.X + b.W/2, Y: b.Y + b.H/2}
	}
	valid := func(p *AutomationPoint) bool {
		return p != nil && p.X >= 0 && p.Y >= 0 && p.X < float64(width) && p.Y < float64(height)
	}
	pointer := func(kind platform.SurfaceEventKind, p *AutomationPoint, button, clicks int) {
		events = append(events, platform.SurfaceEvent{Kind: kind, X: p.X, Y: p.Y, Button: button, Clicks: clicks})
	}
	finger := func(phase int, p *AutomationPoint, ms uint64) {
		events = append(events, platform.SurfaceEvent{Kind: automationFingerEvent, X: p.X, Y: p.Y, Button: phase, ID: ms})
	}
	switch in.Action {
	case "click", "double_click", "right_click", "move", "scroll":
		if !valid(point) || node != nil && node.States&platform.AccessOffscreen != 0 {
			return result, nil, errors.New("point is outside the window or the element is offscreen")
		}
		pointer(platform.PointerMove, point, 0, 0)
		switch in.Action {
		case "move":
		case "scroll":
			if !finiteWithin(in.DX, 2400) || !finiteWithin(in.DY, 2400) || in.DX == 0 && in.DY == 0 {
				return result, nil, errors.New("use a nonzero dx or dy within 2400 DIPs")
			}
			events = append(events, platform.SurfaceEvent{Kind: platform.PointerScroll, X: point.X, Y: point.Y, DX: in.DX, DY: in.DY})
		default:
			button, count := 0, 1
			if in.Action == "right_click" {
				button = 1
			}
			if in.Action == "double_click" {
				count = 2
			}
			flush()
			for i := range count {
				pointer(platform.PointerDown, point, button, i+1)
				flush()
				pointer(platform.PointerUp, point, button, i+1)
				if i+1 < count {
					flush()
				}
			}
		}
	case "drag":
		if len(in.Path) < 2 || len(in.Path) > 64 {
			return result, nil, errors.New("drag requires 2 to 64 content points")
		}
		for i := range in.Path {
			if !valid(&in.Path[i]) {
				return result, nil, errors.New("drag path leaves the content window")
			}
		}
		pointer(platform.PointerMove, &in.Path[0], 0, 0)
		flush()
		pointer(platform.PointerDown, &in.Path[0], 0, 1)
		for i := 1; i < len(in.Path); i++ {
			flush()
			pointer(platform.PointerMove, &in.Path[i], 0, 0)
		}
		flush()
		pointer(platform.PointerUp, &in.Path[len(in.Path)-1], 0, 1)
	case "tap", "long_press":
		// A finger on a touchscreen: a tap clicks, one held right-clicks.
		if !valid(point) || node != nil && node.States&platform.AccessOffscreen != 0 {
			return result, nil, errors.New("point is outside the window or the element is offscreen")
		}
		hold := uint64(60)
		if in.Action == "long_press" {
			hold = 700
		}
		finger(0, point, 0)
		flush()
		finger(2, point, hold)
	case "swipe":
		// A finger dragged across a touchscreen, which scrolls what is
		// under it, or drags a slider or a title bar as the mouse does.
		if len(in.Path) < 2 || len(in.Path) > 64 {
			return result, nil, errors.New("swipe requires 2 to 64 content points")
		}
		for i := range in.Path {
			if !valid(&in.Path[i]) {
				return result, nil, errors.New("swipe path leaves the content window")
			}
		}
		finger(0, &in.Path[0], 0)
		for i := 1; i < len(in.Path); i++ {
			flush()
			finger(1, &in.Path[i], uint64(16*i))
		}
		flush()
		finger(2, &in.Path[len(in.Path)-1], uint64(16*len(in.Path)))
	case "key":
		key, mods, err := automationKey(in.Key, in.Mods)
		if err != nil {
			return result, nil, err
		}
		events = append(events, platform.SurfaceEvent{Kind: platform.KeyPressed, Key: key, PhysicalKey: key, Mods: mods},
			platform.SurfaceEvent{Kind: platform.KeyReleased, Key: key, PhysicalKey: key, Mods: mods},
			platform.SurfaceEvent{Kind: platform.ModifiersChanged})
	case "type":
		if in.Text == "" || utf8.RuneCountInString(in.Text) > 4096 {
			return result, nil, errors.New("type requires 1 to 4096 characters")
		}
		events = append(events, platform.SurfaceEvent{Kind: platform.TextInput, Text: in.Text})
	default:
		for _, action := range automationActions {
			if action.name == in.Action && node != nil && node.Actions&action.flag != 0 {
				events = append(events, platform.SurfaceEvent{Kind: platform.AccessAction, ID: node.ID, Action: action.kind, Text: in.Text})
				break
			}
		}
		if len(events) == 0 {
			return result, nil, errors.New("unknown action or action unavailable for this element")
		}
	}
	flush()
	for i := len(batches) - 1; i >= 0 && result.Pointer == nil; i-- {
		for j := len(batches[i]) - 1; j >= 0 && result.Pointer == nil; j-- {
			switch e := batches[i][j]; e.Kind {
			case platform.PointerMove, platform.PointerDown, platform.PointerUp, platform.PointerScroll, automationFingerEvent:
				result.Pointer = &AutomationPoint{X: e.X, Y: e.Y}
			}
		}
	}
	return result, batches, nil
}

func describeAutomationNode(n platform.AccessNode) AutomationNode {
	value := n.Value
	if n.States&platform.AccessPassword != 0 {
		value = ""
	}
	role := "unknown"
	if int(n.Role) < len(automationRoles) {
		role = automationRoles[n.Role]
	}
	b := n.Bounds
	out := AutomationNode{
		ID: strconv.FormatUint(n.ID, 10), Parent: n.Parent, Role: role, Label: n.Label,
		Value: value, Description: n.Description, Bounds: [4]float64{b.X, b.Y, b.W, b.H},
		Disabled: n.States&platform.AccessDisabled != 0, Offscreen: n.States&platform.AccessOffscreen != 0,
		Selected: n.States&platform.AccessSelected != 0, Checked: n.States&platform.AccessChecked != 0,
	}
	for _, a := range automationActions {
		if n.Actions&a.flag != 0 {
			out.Actions = append(out.Actions, a.name)
		}
	}
	return out
}

func finiteWithin(v, limit float64) bool { return !math.IsNaN(v) && math.Abs(v) <= limit }

func automationKey(name string, modifiers []string) (platform.Key, platform.Modifiers, error) {
	names := map[string]platform.Key{
		"enter": platform.KeyEnter, "escape": platform.KeyEscape, "tab": platform.KeyTab, "space": platform.KeySpace,
		"backspace": platform.KeyBackspace, "delete": platform.KeyDelete, "insert": platform.KeyInsert,
		"home": platform.KeyHome, "end": platform.KeyEnd, "pageup": platform.KeyPageUp, "pagedown": platform.KeyPageDown,
		"left": platform.KeyLeft, "right": platform.KeyRight, "up": platform.KeyUp, "down": platform.KeyDown,
		"context_menu": platform.KeyContextMenu,
	}
	name = strings.ToLower(name)
	key := names[name]
	switch {
	case len(name) == 1:
		key = platform.KeyForRune(rune(name[0]))
	case strings.HasPrefix(name, "f"):
		if n, err := strconv.Atoi(name[1:]); err == nil && n >= 1 && n <= 12 {
			key = platform.KeyF1 + platform.Key(n-1)
		}
	}
	if key == platform.KeyUnknown {
		return key, 0, fmt.Errorf("unsupported key %q", name)
	}
	var mods platform.Modifiers
	for _, mod := range modifiers {
		switch strings.ToLower(mod) {
		case "ctrl":
			mods |= platform.ModCtrl
		case "shift":
			mods |= platform.ModShift
		case "alt":
			mods |= platform.ModAlt
		case "super":
			mods |= platform.ModSuper
		default:
			return key, 0, fmt.Errorf("unsupported modifier %q", mod)
		}
	}
	return key, mods, nil
}
