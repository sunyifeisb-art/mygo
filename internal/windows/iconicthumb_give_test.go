//go:build windows && (amd64 || arm64)

package windows

import (
	"bytes"
	"image"
	"image/png"
	"testing"
	"unsafe"
)

// dwmRecord stands in for DWM: it notes the size of each bitmap given and
// each invalidation, and refuses bitmaps larger than refuseOver pixels
// across (0: none), as DWM refuses ones too large for it.
type dwmRecord struct {
	given       [][2]int
	invalidated int
	refuseOver  int
}

func (d *dwmRecord) install(t *testing.T) {
	set, inv := dwmSetIconicThumbnail, dwmInvalidateIconicBitmaps
	t.Cleanup(func() { dwmSetIconicThumbnail, dwmInvalidateIconicBitmaps = set, inv })
	dwmSetIconicThumbnail = func(hwnd, bmp uintptr) uintptr {
		var bm struct {
			typ, width, height, widthBytes int32
			planes, bitsPixel              uint16
			bits                           uintptr
		}
		gdi32.NewProc("GetObjectW").Call(bmp, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm)))
		if d.refuseOver > 0 && int(bm.width) > d.refuseOver {
			return 0x80070057 // E_INVALIDARG
		}
		d.given = append(d.given, [2]int{int(bm.width), int(bm.height)})
		return 0
	}
	dwmInvalidateIconicBitmaps = func(uintptr) { d.invalidated++ }
}

func squareCover(t *testing.T) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 600, 600))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A new cover goes to DWM as it comes, not when DWM asks: the taskbar
// stretched it to the window's wide proportions the first time the pointer
// came after a song changed (nya-owo/cloudy#89, #223).
func TestNewThumbnailGivenAtOnce(t *testing.T) {
	var d dwmRecord
	d.install(t)
	w := &window{}
	w.SetThumbnail(squareCover(t))
	if d.invalidated != 0 {
		t.Errorf("invalidated %d times, so DWM must ask again", d.invalidated)
	}
	if len(d.given) != 1 || d.given[0] != [2]int{101, 101} {
		t.Fatalf("given %v, want one 101×101 for the first room", d.given)
	}

	// DWM asks with its own room: the thumbnail is made for it, and the
	// next cover too.
	w.sendIconicThumbnail(300<<16 | 160)
	w.SetThumbnail(squareCover(t))
	if len(d.given) != 3 || d.given[1] != d.given[2] || d.given[1][0] != d.given[1][1] {
		t.Fatalf("given %v, want two of one square size for 300×160", d.given)
	}
	if d.invalidated != 0 {
		t.Errorf("invalidated %d times", d.invalidated)
	}
}

// Asked again for the room it was made for, the window gives the thumbnail
// it made, without scaling the cover anew: DWM waits for no slow answer.
func TestThumbnailAnsweredFromReady(t *testing.T) {
	var d dwmRecord
	d.install(t)
	w := &window{}
	w.SetThumbnail(squareCover(t))
	w.sendIconicThumbnail(200<<16 | 102)
	ready := w.thumbReady
	w.sendIconicThumbnail(200<<16 | 102)
	if w.thumbReady != ready || ready == nil {
		t.Error("the thumbnail was made again")
	}
	if len(d.given) != 3 {
		t.Errorf("given %v, want 3", d.given)
	}
}

// A size DWM refuses is made smaller until it takes one; when it takes
// none, it is left to ask.
func TestThumbnailRefusedSmaller(t *testing.T) {
	var d dwmRecord
	d.refuseOver = 80
	d.install(t)
	w := &window{}
	w.SetThumbnail(squareCover(t))
	if len(d.given) != 1 || d.given[0][0] > 80 || d.invalidated != 0 {
		t.Fatalf("given %v, invalidated %d", d.given, d.invalidated)
	}

	d = dwmRecord{refuseOver: 10}
	w = &window{}
	w.SetThumbnail(squareCover(t))
	if len(d.given) != 0 || d.invalidated != 1 {
		t.Fatalf("given %v, invalidated %d: want none given, invalidated once", d.given, d.invalidated)
	}
}
