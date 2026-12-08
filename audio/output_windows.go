//go:build windows && (amd64 || arm64)

package audio

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

// Windows plays through WASAPI in shared mode on the default output,
// opened again when the default changes or the device goes. Every call
// runs on the output's thread, locked, in COM's multithreaded apartment.

type guid struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

var (
	clsidMMDeviceEnumerator   = guid{0xbcde0395, 0xe52f, 0x467c, [8]byte{0x8e, 0x3d, 0xc4, 0x57, 0x92, 0x91, 0x69, 0x2e}}
	iidIMMDeviceEnumerator    = guid{0xa95664d2, 0x9614, 0x4f35, [8]byte{0xa7, 0x46, 0xde, 0x8d, 0xb6, 0x36, 0x17, 0xe6}}
	iidIAudioClient           = guid{0x1cb9ad4c, 0xdbfa, 0x4c32, [8]byte{0xb1, 0x78, 0xc2, 0xf5, 0x68, 0xa7, 0x03, 0xb2}}
	iidIAudioRenderClient     = guid{0xf294acfc, 0x3146, 0x4483, [8]byte{0xa7, 0xbf, 0xad, 0xdc, 0xa7, 0xc2, 0x60, 0xe2}}
	iidIAudioClock            = guid{0xcd63314f, 0x3fba, 0x4a1b, [8]byte{0x81, 0x2c, 0xef, 0x96, 0x35, 0x87, 0x28, 0xe7}}
	ksDataFormatSubtypeFloat  = guid{0x00000003, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	ole32                     = syscall.NewLazyDLL("ole32.dll")
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procCoInitializeEx        = ole32.NewProc("CoInitializeEx")
	procCoCreateInstance      = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree         = ole32.NewProc("CoTaskMemFree")
	procCreateEventW          = kernel32.NewProc("CreateEventW")
	procWaitForSingleObject   = kernel32.NewProc("WaitForSingleObject")
	procCloseHandle           = kernel32.NewProc("CloseHandle")
	procQueryPerfCounter      = kernel32.NewProc("QueryPerformanceCounter")
	procQueryPerfFrequency    = kernel32.NewProc("QueryPerformanceFrequency")
	comInitialized            bool
	errDefaultDeviceChanged   = errors.New("audio: the default output changed")
	errAudioClientUnresponded = errors.New("audio: the audio client stopped asking for frames")
)

type waveFormatExtensible struct {
	formatTag      uint16
	channels       uint16
	samplesPerSec  uint32
	avgBytesPerSec uint32
	blockAlign     uint16
	bitsPerSample  uint16
	size           uint16
	validBits      uint16
	channelMask    uint32
	subFormat      guid
}

const (
	clsctxAll                     = 0x17
	coinitMultithreaded           = 0
	eRender                       = 0
	eConsole                      = 0
	waveFormatExtensibleTag       = 0xfffe
	speakerFrontLeft              = 0x1
	speakerFrontRight             = 0x2
	audclntShareModeShared        = 0
	audclntStreamFlagsEventCB     = 0x00040000
	audclntStreamFlagsAutoConvert = 0x80000000
	audclntStreamFlagsSRCQuality  = 0x08000000
	waitObject0                   = 0
	windowsFrames                 = sampleRate / 100 // per write: 10 ms
)

// comCall calls method i of the COM interface obj. Pointers converted to
// uintptr in the call stay valid until it returns (go:uintptrescapes).
//
//go:uintptrescapes
func comCall(obj uintptr, i int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(native(obj))
	fn := *(*uintptr)(unsafe.Add(native(vtbl), i*int(unsafe.Sizeof(uintptr(0)))))
	var a [16]uintptr
	a[0] = obj
	n := copy(a[1:], args)
	r, _, _ := syscall.SyscallN(fn, a[:n+1]...)
	return r
}

// native converts a native address to a pointer.
func native(addr uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&addr)) }

func failed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

func hresult(what string, hr uintptr) error {
	return fmt.Errorf("audio: %s failed (HRESULT %#08x)", what, uint32(hr))
}

func release(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

type wasapiDevice struct {
	enumerator, client, render uintptr
	event                      uintptr
	frames                     uint32 // the client's buffer
	id                         string // the device's endpoint ID
	checked                    time.Time
	want                       string // the output asked for, "" for the default
	fellBack                   bool   // the default, while the one asked for is gone

	// clock is the client's IAudioClock, where it has one, which counts
	// clockFreq a second.
	clock     uintptr
	clockFreq uint64

	rate        int // frames a second the mixer mixes at for the device
	writeFrames int // frames a write takes: 10 ms

	// The device to itself (SetExclusive): in its format, pcm, into which
	// writes encode, with noise the dither's state. Shared, shared is why
	// although exclusive was asked for, and mix what the system mixes at.
	exclusive bool
	pcm       pcmFormat
	noise     uint32
	shared    error
	mix       mixInfo
}

// defaultID returns the endpoint ID of the default output.
func defaultID(enumerator uintptr) (string, error) {
	var dev uintptr
	if hr := comCall(enumerator, 4, eRender, eConsole, uintptr(unsafe.Pointer(&dev))); failed(hr) {
		if uint32(hr) == 0x80070490 { // E_NOTFOUND
			return "", errors.New("audio: no audio output")
		}
		return "", hresult("GetDefaultAudioEndpoint", hr)
	}
	defer release(dev)
	var p *uint16
	if hr := comCall(dev, 5, uintptr(unsafe.Pointer(&p))); failed(hr) {
		return "", hresult("IMMDevice.GetId", hr)
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), n*2)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n)), nil
}

func openDevice(ahead time.Duration) (device, int, error) {
	if !comInitialized {
		// S_FALSE, already initialized, succeeds as well.
		if hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded); failed(hr) {
			return nil, 0, hresult("CoInitializeEx", hr)
		}
		comInitialized = true
	}
	// The output asked for, or the default, which it falls back to while
	// the one asked for is gone.
	moved.Store(false)
	want := chosenOutput()
	d := &wasapiDevice{want: want}
	err := d.open(ahead, want)
	if err != nil && want != "" {
		d.close()
		d = &wasapiDevice{want: want, fellBack: true}
		err = d.open(ahead, "")
	}
	if err != nil {
		d.close()
		return nil, 0, err
	}
	return d, d.writeFrames, nil
}

// open opens the output of the endpoint ID want, or the default for "".
func (d *wasapiDevice) open(ahead time.Duration, want string) error {
	if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&d.enumerator))); failed(hr) {
		return hresult("CoCreateInstance(MMDeviceEnumerator)", hr)
	}
	var dev uintptr
	if want != "" {
		id, _ := syscall.UTF16PtrFromString(want)
		if hr := comCall(d.enumerator, 5, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&dev))); failed(hr) {
			return hresult("GetDevice", hr)
		}
		defer release(dev)
		var state uint32
		if hr := comCall(dev, 6, uintptr(unsafe.Pointer(&state))); failed(hr) || state != deviceStateActive {
			return errors.New("audio: the output is not there")
		}
		d.id = want
	} else {
		if hr := comCall(d.enumerator, 4, eRender, eConsole, uintptr(unsafe.Pointer(&dev))); failed(hr) {
			if uint32(hr) == 0x80070490 { // E_NOTFOUND
				return errors.New("audio: no audio output")
			}
			return hresult("GetDefaultAudioEndpoint", hr)
		}
		defer release(dev)
		id, err := defaultID(d.enumerator)
		if err != nil {
			return err
		}
		d.id = id
	}
	setOpenDevice(d.id)
	if ex, rate := wanted(); ex {
		err := d.initExclusive(dev, ahead, rate)
		if err == nil {
			err = d.start()
			// A write fits the device twice over, however little it holds.
			d.writeFrames = max(min(d.writeFrames, int(d.frames)/2), 1)
			return err
		}
		// Shared, as without, saying why.
		d.shared = err
		release(d.client)
		d.client = 0
	}
	if err := d.activate(dev); err != nil {
		return err
	}
	d.mix = mixFormat(d.client)
	f := waveFormatExtensible{
		formatTag:      waveFormatExtensibleTag,
		channels:       channels,
		samplesPerSec:  sampleRate,
		avgBytesPerSec: sampleRate * channels * 4,
		blockAlign:     channels * 4,
		bitsPerSample:  32,
		size:           22,
		validBits:      32,
		channelMask:    speakerFrontLeft | speakerFrontRight,
		subFormat:      ksDataFormatSubtypeFloat,
	}
	// ahead, converted to the device's format by WASAPI's resampler.
	duration := uintptr(ahead / 100) // in 100 ns
	// Without AUDCLNT_STREAMFLAGS_NOPERSIST: the volume the listener sets for
	// the app in Windows' volume mixer is kept for its next start, as for
	// any app; with it, the app came back at full volume each time.
	flags := uintptr(audclntStreamFlagsEventCB | audclntStreamFlagsAutoConvert | audclntStreamFlagsSRCQuality)
	if hr := comCall(d.client, 3, audclntShareModeShared, flags, duration, 0, uintptr(unsafe.Pointer(&f)), 0); failed(hr) {
		return hresult("IAudioClient.Initialize", hr)
	}
	ev, _, err := procCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return fmt.Errorf("audio: CreateEvent failed: %v", err)
	}
	d.event = ev
	if hr := comCall(d.client, 13, d.event); failed(hr) {
		return hresult("IAudioClient.SetEventHandle", hr)
	}
	d.rate, d.writeFrames = sampleRate, windowsFrames
	return d.start()
}

// activate activates an audio client of dev.
func (d *wasapiDevice) activate(dev uintptr) error {
	if hr := comCall(dev, 3, uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&d.client))); failed(hr) {
		return hresult("IMMDevice.Activate", hr)
	}
	return nil
}

// start starts the client initialized.
func (d *wasapiDevice) start() error {
	if hr := comCall(d.client, 4, uintptr(unsafe.Pointer(&d.frames))); failed(hr) {
		return hresult("IAudioClient.GetBufferSize", hr)
	}
	if hr := comCall(d.client, 14, uintptr(unsafe.Pointer(&iidIAudioRenderClient)), uintptr(unsafe.Pointer(&d.render))); failed(hr) {
		return hresult("IAudioClient.GetService", hr)
	}
	// Where what is written is heard, to the frame (played); without it,
	// it is taken to be after all the client holds.
	if hr := comCall(d.client, 14, uintptr(unsafe.Pointer(&iidIAudioClock)), uintptr(unsafe.Pointer(&d.clock))); failed(hr) {
		d.clock = 0
	} else if hr := comCall(d.clock, 3, uintptr(unsafe.Pointer(&d.clockFreq))); failed(hr) || d.clockFreq == 0 {
		release(d.clock)
		d.clock = 0
	}
	if hr := comCall(d.client, 10); failed(hr) {
		return hresult("IAudioClient.Start", hr)
	}
	d.checked = time.Now()
	return nil
}

// played returns how many of the frames written the device has played,
// as its IAudioClock says, and when: at the time the system's
// performance counter gives for it.
func (d *wasapiDevice) played() deviceClock {
	if d.clock == 0 {
		return deviceClock{}
	}
	var pos, qpc uint64
	if hr := comCall(d.clock, 4, uintptr(unsafe.Pointer(&pos)), uintptr(unsafe.Pointer(&qpc))); failed(hr) {
		return deviceClock{}
	}
	now := time.Now()
	var count, freq int64
	procQueryPerfCounter.Call(uintptr(unsafe.Pointer(&count)))
	procQueryPerfFrequency.Call(uintptr(unsafe.Pointer(&freq)))
	ago := time.Duration(0)
	if freq > 0 && qpc > 0 {
		// The counter now in 100 ns, as qpc is, without overflowing.
		hns := count/freq*1e7 + count%freq*1e7/freq
		ago = time.Duration(hns-int64(qpc)) * 100
		if ago < 0 || ago > time.Second {
			ago = 0
		}
	}
	return deviceClock{played: playedFrames(pos, d.clockFreq, d.rate), at: now.Add(-ago), ok: true}
}

// playedFrames returns position pos of a clock counting freq a second as
// frames at rate.
func playedFrames(pos, freq uint64, rate int) int64 {
	return int64(pos/freq)*int64(rate) + int64(pos%freq)*int64(rate)/int64(freq)
}

func (d *wasapiDevice) outputFormat() (Format, int, int64) {
	if d.exclusive {
		f := d.pcm
		return Format{Rate: d.rate, Bits: f.valid, Float: f.float, Channels: f.channels, Exclusive: true}, d.rate, int64(d.frames)
	}
	f := Format{Rate: sampleRate, Bits: 32, Float: true, Channels: channels, Shared: d.shared}
	if d.mix.rate > 0 {
		// What the system's mixer plays at: what the device is heard at.
		f.Rate, f.Bits, f.Float, f.Channels = d.mix.rate, d.mix.valid, d.mix.float, d.mix.channels
	}
	return f, sampleRate, int64(d.frames)
}

func (d *wasapiDevice) write(samples []float32) error {
	n := uint32(len(samples) / channels)
	deadline := time.Now().Add(time.Second)
	for {
		var padding uint32
		if hr := comCall(d.client, 6, uintptr(unsafe.Pointer(&padding))); failed(hr) {
			return hresult("IAudioClient.GetCurrentPadding", hr)
		}
		if padding <= d.frames && d.frames-padding >= n {
			break
		}
		if time.Now().After(deadline) {
			return errAudioClientUnresponded
		}
		if d.exclusive {
			// No event in exclusive push mode: wait for what is missing to
			// play out, as the device plays it.
			missing := int64(n) - int64(d.frames-min(padding, d.frames))
			time.Sleep(max(frames(missing, d.rate), time.Millisecond))
		} else {
			procWaitForSingleObject.Call(d.event, 100)
		}
	}
	var p unsafe.Pointer
	if hr := comCall(d.render, 3, uintptr(n), uintptr(unsafe.Pointer(&p))); failed(hr) {
		return hresult("IAudioRenderClient.GetBuffer", hr)
	}
	if d.exclusive {
		d.pcm.encode(unsafe.Slice((*byte)(p), int(n)*d.pcm.frameBytes()), samples, &d.noise)
	} else {
		copy(unsafe.Slice((*float32)(p), len(samples)), samples)
	}
	if hr := comCall(d.render, 4, uintptr(n), 0); failed(hr) {
		return hresult("IAudioRenderClient.ReleaseBuffer", hr)
	}
	// Another output asked for (SetOutput) opens at once.
	if moved.Load() {
		return errDefaultDeviceChanged
	}
	// The default output changing (headphones plugged in, a choice in
	// Settings) moves a shared stream nowhere: open the new one. An output
	// asked for stays, and one that was gone opens again once it is back.
	if time.Since(d.checked) > 500*time.Millisecond {
		d.checked = time.Now()
		switch {
		case d.want == "":
			if id, err := defaultID(d.enumerator); err != nil || id != d.id {
				return errDefaultDeviceChanged
			}
		case d.fellBack:
			if outputActive(d.enumerator, d.want) {
				return errDefaultDeviceChanged
			}
		}
	}
	return nil
}

func (d *wasapiDevice) close() {
	if d.client != 0 {
		comCall(d.client, 11)
	}
	release(d.clock)
	release(d.render)
	release(d.client)
	release(d.enumerator)
	d.clock, d.render, d.client, d.enumerator = 0, 0, 0, 0
	if d.event != 0 {
		procCloseHandle.Call(d.event)
		d.event = 0
	}
}
