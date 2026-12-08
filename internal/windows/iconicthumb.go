//go:build windows && (amd64 || arm64)

package windows

import (
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"unsafe"

	xdraw "golang.org/x/image/draw"
)

// A window's taskbar thumbnail as an image of the app's (SetThumbnail), as
// media players show the cover of what plays. DWM asks for it with
// WM_DWMSENDICONICTHUMBNAIL, giving the largest size it takes, and the
// window answers with a bitmap that fits.
//
// The window gives DWM each new image as it comes rather than waiting to be
// asked (nya-owo/cloudy#89, #223). The taskbar lays its thumbnail out with
// the bitmap DWM holds as the pointer comes over the button. Without one, it
// asks the window and waits only for an answer given at once: answered even
// 30 ms later, it lays the thumbnail out at the window's wide proportions
// and stretches the square cover into them, until the next time the pointer
// comes, when DWM holds the bitmap. An app's window, busy with frames on
// the thread the request comes to, answers later than that.

const (
	wmDwmSendIconicThumbnail         = 0x0323
	wmDwmSendIconicLivePreviewBitmap = 0x0326

	dwmwaForceIconicRepresentation = 7
	dwmwaHasIconicBitmap           = 10
)

// iconicImage is the type of window.thumbnail.
type iconicImage = image.Image

var (
	procDwmSetIconicThumbnail      = dwmapi.NewProc("DwmSetIconicThumbnail")
	procDwmInvalidateIconicBitmaps = dwmapi.NewProc("DwmInvalidateIconicBitmaps")
	procDwmSetIconicLivePreview    = dwmapi.NewProc("DwmSetIconicLivePreviewBitmap")
)

// dwmSetIconicThumbnail and dwmInvalidateIconicBitmaps call DWM; tests
// put their own in to see what the window gives it.
var (
	dwmSetIconicThumbnail = func(hwnd, bmp uintptr) uintptr {
		hr, _, _ := procDwmSetIconicThumbnail.Call(hwnd, bmp, 0)
		return hr
	}
	dwmInvalidateIconicBitmaps = func(hwnd uintptr) {
		procDwmInvalidateIconicBitmaps.Call(hwnd)
	}
)

// thumbnailFirstRoom is the room a thumbnail is made for before DWM has
// asked for one: the smallest it has been seen to ask for (200×102 at 175%
// on Windows 11 24H2, nya-owo/cloudy#52), which it takes everywhere. A
// larger room makes no larger cover, held to thumbnailMaxArea.
var thumbnailFirstRoom = [2]int{200, 102}

func (w *window) SetThumbnail(data []byte) {
	var img image.Image
	if len(data) > 0 {
		if m, _, err := image.Decode(bytes.NewReader(data)); err == nil && !m.Bounds().Empty() {
			img = m
		}
	}
	had := w.thumbnail != nil
	w.thumbnail, w.thumbReady = img, nil
	if !has(procDwmSetIconicThumbnail) {
		return
	}
	if (img != nil) != had {
		on := uint32(0)
		if img != nil {
			on = 1
		}
		procDwmSetWindowAttribute.Call(w.hwnd, dwmwaForceIconicRepresentation, uintptr(unsafe.Pointer(&on)), 4)
		procDwmSetWindowAttribute.Call(w.hwnd, dwmwaHasIconicBitmap, uintptr(unsafe.Pointer(&on)), 4)
	}
	if img == nil {
		return
	}
	// DWM has the new image before the pointer next comes, made for the
	// room it last asked for, else the first room. Only when it takes none
	// is it left to ask.
	room := w.thumbRoom
	if room == ([2]int{}) {
		room = thumbnailFirstRoom
	}
	if !w.giveThumbnail(room) {
		dwmInvalidateIconicBitmaps(w.hwnd)
	}
}

// sendIconicThumbnail answers WM_DWMSENDICONICTHUMBNAIL: lp holds the
// largest width in its high word and height in its low one.
func (w *window) sendIconicThumbnail(lp uintptr) {
	if w.thumbnail == nil {
		return
	}
	w.thumbRoom = [2]int{int(hiword(lp)), int(loword(lp))}
	w.giveThumbnail(w.thumbRoom)
}

// giveThumbnail gives DWM the thumbnail made for the room it asks for,
// room, reporting whether it took one: the one made for it already if
// there is, as DWM waits for no slower answer.
func (w *window) giveThumbnail(room [2]int) bool {
	if r := w.thumbReady; r != nil && r.room == room && r.give(w.hwnd) {
		return true
	}
	w.thumbReady = nil
	maxW, maxH := thumbnailRoom(room[0], room[1])
	// Windows 11 24H2 refuses some sizes within the room it asks for with
	// E_INVALIDARG, and shows the app's icon instead (nya-owo/cloudy#52):
	// smaller again until it takes one.
	for _, k := range []float64{1, 0.7, 0.5} {
		p := scaleThumbnail(w.thumbnail, int(float64(maxW)*k), int(float64(maxH)*k))
		if p == nil {
			return false
		}
		if p.give(w.hwnd) {
			p.room, w.thumbReady = room, p
			return true
		}
	}
	return false
}

// thumbnailMaxArea is the most pixels a thumbnail bitmap has: Windows 11
// 24H2's DWM refuses larger ones at some display scales (175%: 200×200
// fails, 142×142 and 200×101 go), within the room it asks for.
const thumbnailMaxArea = 200 * 101

// thumbnailRoom is the room a thumbnail of the room DWM asks for, maxW×maxH,
// is made to fit in: one pixel less high, as 24H2 takes the height it asks
// for as a bound not reached (200×102 asked, 200×102 refused, 200×101
// taken), and no more than thumbnailMaxArea, the proportions kept.
func thumbnailRoom(maxW, maxH int) (int, int) {
	maxH--
	if maxW <= 0 || maxH <= 0 {
		return 0, 0
	}
	if area := maxW * maxH; area > thumbnailMaxArea {
		k := math.Sqrt(float64(thumbnailMaxArea) / float64(area))
		maxW, maxH = int(float64(maxW)*k), int(float64(maxH)*k)
	}
	return maxW, maxH
}

// sendLivePreview answers WM_DWMSENDICONICLIVEPREVIEWBITMAP. An iconic
// window owes DWM the bitmap Aero Peek shows as the pointer rests on the
// thumbnail too, else peek shows a blank screen and a spinner: the window
// as it is, which PrintWindow draws with what DirectComposition shows.
// A minimized window has nothing to show, and gives an empty bitmap.
func (w *window) sendLivePreview() {
	var r rect
	procGetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	width, height := r.Right-r.Left, r.Bottom-r.Top
	iconic, _, _ := procIsIconic.Call(w.hwnd)
	if iconic != 0 || width <= 0 || height <= 0 {
		width, height = 1, 1
	}
	hdr := bitmapInfoHeader{Width: width, Height: -height, Planes: 1, BitCount: 32}
	hdr.Size = uint32(unsafe.Sizeof(hdr))
	var bits uintptr
	bmp, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&hdr)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == 0 {
		return
	}
	defer procDeleteObject.Call(bmp)
	if width > 1 {
		dc, _, _ := procCreateCompatibleDC.Call(0)
		old, _, _ := procSelectObject.Call(dc, bmp)
		const pwRenderFullContent = 2
		procPrintWindow.Call(w.hwnd, dc, pwRenderFullContent)
		procSelectObject.Call(dc, old)
		procDeleteDC.Call(dc)
		// GDI leaves alpha 0, which DWM would show as nothing: the visible
		// frame is opaque, the invisible resize border around it clear.
		var f rect
		if failed(dwmGetFrameBounds(w.hwnd, &f)) {
			f = r
		}
		px := unsafe.Slice((*byte)(native(bits)), int(width)*int(height)*4)
		for y := int32(0); y < height; y++ {
			for x := int32(0); x < width; x++ {
				i := (int(y)*int(width) + int(x)) * 4
				if sx, sy := r.Left+x, r.Top+y; sx >= f.Left && sx < f.Right && sy >= f.Top && sy < f.Bottom {
					px[i+3] = 255
				} else {
					px[i], px[i+1], px[i+2], px[i+3] = 0, 0, 0, 0
				}
			}
		}
	}
	procDwmSetIconicLivePreview.Call(w.hwnd, bmp, 0, 0)
}

// dwmGetFrameBounds is the window's visible frame on the screen, without
// the invisible resize border.
func dwmGetFrameBounds(hwnd uintptr, r *rect) uintptr {
	hr, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(r)), unsafe.Sizeof(*r))
	return hr
}

// thumbPixels is a thumbnail scaled for the room DWM asked for, room: w×h
// pixels of premultiplied BGRA, top down, as DWM takes them.
type thumbPixels struct {
	room [2]int
	w, h int
	pix  []byte
}

// scaleThumbnail scales img to fit maxW×maxH, keeping its proportions; nil
// when nothing fits.
func scaleThumbnail(img image.Image, maxW, maxH int) *thumbPixels {
	w, h := fitIn(img.Bounds().Dx(), img.Bounds().Dy(), maxW, maxH)
	if w <= 0 || h <= 0 {
		return nil
	}
	rgba := image.NewRGBA(image.Rect(0, 0, w, h)) // premultiplied
	xdraw.CatmullRom.Scale(rgba, rgba.Bounds(), img, img.Bounds(), xdraw.Src, nil)
	pix := rgba.Pix
	for i := 0; i < len(pix); i += 4 {
		pix[i], pix[i+2] = pix[i+2], pix[i]
	}
	return &thumbPixels{w: w, h: h, pix: pix}
}

// bitmap is p in a 32-bit top-down DIB section, 0 when none is made.
func (p *thumbPixels) bitmap() uintptr {
	hdr := bitmapInfoHeader{Width: int32(p.w), Height: -int32(p.h), Planes: 1, BitCount: 32}
	hdr.Size = uint32(unsafe.Sizeof(hdr))
	var bits uintptr
	bmp, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&hdr)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == 0 {
		return 0
	}
	copy(unsafe.Slice((*byte)(native(bits)), len(p.pix)), p.pix)
	return bmp
}

// give gives DWM p as hwnd's thumbnail, reporting whether it took it.
func (p *thumbPixels) give(hwnd uintptr) bool {
	bmp := p.bitmap()
	if bmp == 0 {
		return false
	}
	defer procDeleteObject.Call(bmp)
	return !failed(dwmSetIconicThumbnail(hwnd, bmp))
}

// thumbnailBitmap scales img to fit maxW×maxH, keeping its proportions,
// into a 32-bit top-down DIB section of premultiplied BGRA, as DWM takes.
func thumbnailBitmap(img image.Image, maxW, maxH int) uintptr {
	p := scaleThumbnail(img, maxW, maxH)
	if p == nil {
		return 0
	}
	return p.bitmap()
}

// fitIn is the largest size of w×h's proportions within maxW×maxH.
func fitIn(w, h, maxW, maxH int) (int, int) {
	if w <= 0 || h <= 0 || maxW <= 0 || maxH <= 0 {
		return 0, 0
	}
	if w*maxH > h*maxW { // wider than the space: as wide as it
		return maxW, max(h*maxW/w, 1)
	}
	return max(w*maxH/h, 1), maxH
}
