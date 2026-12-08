package ui

import (
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

// DragRegionAt tells a backend whether a finger landing would move the
// window, which Windows then leaves to the system's mouse (#1712): on a
// DragWindow handle, not on a button inside it, the content below, or a
// handle that scrolls, which the finger scrolls instead.
func TestDragRegionAt(t *testing.T) {
	closes := 0
	volume := 0.5
	tt := NewTester(func(c *Context) {
		Column(c).Children(func() {
			Row(c).Size(400, 40).DragWindow().Children(func() {
				Box(c).Size(300, 40)
				if Button(c, "Close").Clicked() {
					closes++
				}
			})
			Row(c).Children(func() {
				Scroll(c.Key("sidebar")).Size(100, 260).DragWindow().Children(func() {
					Box(c).Size(100, 1000)
				})
				Scroll(c.Key("short")).Size(100, 260).DragWindow().Children(func() {
					Box(c).Size(100, 100)
				})
				Scroll(c.Key("page")).Size(200, 260).Children(func() {
					SliderBase(c, &volume, 0, 1).Size(200, 30)
					Box(c).Size(200, 1000)
				})
			})
		})
	}, 400, 300)
	tt.Frame()
	for _, c := range []struct {
		name string
		x, y float64
		want bool
	}{
		{"the title bar", 100, 20, true},
		{"its button", 340, 20, false},
		{"a sidebar that scrolls", 50, 150, false},
		{"one with nothing to scroll", 150, 150, true},
		{"the content, which scrolls", 300, 150, false},
		// Cloudy: the slider takes the held press, to drag it.
		{"a slider in it", 300, 55, true},
	} {
		if got := tt.rt.event(platform.SurfaceEvent{Kind: platform.DragRegionAt, X: c.x, Y: c.y}); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if tt.rt.pressed != nil {
		t.Error("asking pressed an element")
	}
	// The button is where the test asks.
	tt.ClickAt(340, 20)
	tt.Frame()
	if closes != 1 {
		t.Errorf("the button was clicked %d times, want 1", closes)
	}
	tt.rt.close()
}

// Cloudy: in a list that scrolls, a slider takes a finger's held press,
// to drag it, but a row that is a drag source (a song to reorder or drag
// away) leaves the finger to the gesture, which scrolls the list and
// opens the row's menu on press and hold.
func TestDragRegionAtDragSource(t *testing.T) {
	value := 0.5
	song := &struct{ Name string }{"song"}
	tt := coreNewTester(func(c *context) {
		coreScroll(c).Size(200, 200).Children(func() {
			coreColumn(c).Children(func() {
				sliderBase(c, &value, 0, 1, 0).Size(200, 30)
				coreBox(c).Size(200, 40).Drag(song)
				coreBox(c).Size(200, 1000)
			})
		})
	}, 200, 200)
	tt.Frame()
	if !tt.rt.event(platform.SurfaceEvent{Kind: platform.DragRegionAt, X: 100, Y: 15}) {
		t.Error("the slider left the finger to the gesture")
	}
	if tt.rt.event(platform.SurfaceEvent{Kind: platform.DragRegionAt, X: 100, Y: 50}) {
		t.Error("the song row took the finger from the gesture")
	}
	tt.rt.close()
}

// A press on a handle begins moving the window; on a button in it, or on
// a handle that also takes clicks, it does not.
func TestWindowDrags(t *testing.T) {
	tt := NewTester(func(c *Context) {
		Column(c).Children(func() {
			Row(c).Size(400, 40).DragWindow().Children(func() {
				Box(c).Size(300, 40)
				Button(c, "Close")
			})
			h := Row(c.Key("clicks")).Size(400, 40).DragWindow()
			h.RightClicked()
		})
	}, 400, 300)
	tt.Frame()
	tt.Press(100, 20)
	tt.Release(100, 20)
	if got := tt.WindowDrags(); got != 1 {
		t.Fatalf("a press on the handle began %d drags, want 1", got)
	}
	tt.Press(340, 20)
	tt.Release(340, 20)
	tt.Press(100, 60)
	tt.Release(100, 60)
	if got := tt.WindowDrags(); got != 1 {
		t.Errorf("presses on a button and on a handle that clicks began %d drags in all, want 1", got)
	}
	tt.rt.close()
}
