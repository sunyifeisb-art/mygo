//go:build windows && (amd64 || arm64)

package audio

import (
	"sync"
	"time"
	"unsafe"
)

// Exclusive mode (SetExclusive): the device to the output alone, in a
// format it takes as it is, at the rate asked for where it takes it. It
// runs in push mode, the output polling how much the device holds, rather
// than in event mode, which holds only a device period, a few milliseconds:
// pushing, it holds as far ahead as shared, and plays on through a busy
// moment as shared does.

const (
	audclntShareModeExclusive = 1

	audclntEUnsupportedFormat    = 0x88890008
	audclntEDeviceInUse          = 0x8889000a
	audclntEExclusiveNotAllowed  = 0x8889000e
	audclntEBufferSizeError      = 0x88890016
	audclntEBufferSizeNotAligned = 0x88890019
	audclntEInvalidDevicePeriod  = 0x88890020

	waveFormatIEEEFloat = 3
)

var ksDataFormatSubtypePCM = guid{0x00000001, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}

// mixInfo is what the system's mixer plays a device at, from its mix
// format.
type mixInfo struct {
	rate, channels, valid int
	float                 bool
	mask                  uint32
}

// mixFormat returns the client's mix format, or zero.
func mixFormat(client uintptr) mixInfo {
	var p unsafe.Pointer
	if hr := comCall(client, 8, uintptr(unsafe.Pointer(&p))); failed(hr) || p == nil {
		return mixInfo{}
	}
	defer procCoTaskMemFree.Call(uintptr(p))
	w := (*waveFormatExtensible)(p)
	m := mixInfo{rate: int(w.samplesPerSec), channels: int(w.channels), valid: int(w.bitsPerSample)}
	m.float = w.formatTag == waveFormatIEEEFloat
	if w.formatTag == waveFormatExtensibleTag && w.size >= 22 {
		m.valid = int(w.validBits)
		m.mask = w.channelMask
		m.float = w.subFormat == ksDataFormatSubtypeFloat
	}
	return m
}

var (
	refusedMu sync.Mutex
	openID    string                      // the device open now
	refused   = map[string]map[int]bool{} // rates each device took no format at
)

func init() {
	rateRefused = func(rate int) bool {
		refusedMu.Lock()
		defer refusedMu.Unlock()
		return refused[openID][rate]
	}
}

func setOpenDevice(id string) {
	refusedMu.Lock()
	defer refusedMu.Unlock()
	openID = id
}

func refuse(id string, rate int) {
	refusedMu.Lock()
	defer refusedMu.Unlock()
	if refused[id] == nil {
		refused[id] = map[int]bool{}
	}
	refused[id][rate] = true
}

func waveFormat(f pcmFormat, rate int, mask uint32) waveFormatExtensible {
	sub := ksDataFormatSubtypePCM
	if f.float {
		sub = ksDataFormatSubtypeFloat
	}
	return waveFormatExtensible{
		formatTag:      waveFormatExtensibleTag,
		channels:       uint16(f.channels),
		samplesPerSec:  uint32(rate),
		avgBytesPerSec: uint32(rate * f.frameBytes()),
		blockAlign:     uint16(f.frameBytes()),
		bitsPerSample:  uint16(f.bits),
		size:           22,
		validBits:      uint16(f.valid),
		channelMask:    mask,
		subFormat:      sub,
	}
}

// exclusiveErr returns the error of HRESULT hr from exclusive mode: one of
// the reasons Format.Shared names where it is one.
func exclusiveErr(what string, hr uintptr) error {
	switch uint32(hr) {
	case audclntEDeviceInUse:
		return ErrDeviceInUse
	case audclntEExclusiveNotAllowed:
		return ErrExclusiveNotAllowed
	case audclntEUnsupportedFormat:
		return ErrNoExclusiveFormat
	}
	return hresult(what, hr)
}

// pickFormat finds a format the client takes exclusively, at rate or the
// nearest it takes, in stereo or else in the device's channels.
func (d *wasapiDevice) pickFormat(rate int, mix mixInfo) (pcmFormat, int, uint32, error) {
	layouts := []struct {
		ch   int
		mask uint32
	}{{channels, speakerFrontLeft | speakerFrontRight}}
	if mix.channels > channels {
		layouts = append(layouts, struct {
			ch   int
			mask uint32
		}{mix.channels, mix.mask})
	}
	for _, r := range candidateRates(rate, mix.rate) {
		for _, l := range layouts {
			for _, f := range candidateFormats(l.ch) {
				w := waveFormat(f, r, l.mask)
				hr := comCall(d.client, 7, audclntShareModeExclusive, uintptr(unsafe.Pointer(&w)), 0)
				switch {
				case hr == 0:
					return f, r, l.mask, nil
				case uint32(hr) == audclntEDeviceInUse || uint32(hr) == audclntEExclusiveNotAllowed:
					return pcmFormat{}, 0, 0, exclusiveErr("IAudioClient.IsFormatSupported", hr)
				}
			}
		}
		refuse(d.id, r)
	}
	return pcmFormat{}, 0, 0, ErrNoExclusiveFormat
}

// initExclusive initializes a client of dev for the device alone, at rate
// or the nearest it takes, holding about ahead.
func (d *wasapiDevice) initExclusive(dev uintptr, ahead time.Duration, rate int) error {
	if err := d.activate(dev); err != nil {
		return err
	}
	mix := mixFormat(d.client)
	d.mix = mix
	f, r, mask, err := d.pickFormat(rate, mix)
	if err != nil {
		return err
	}
	var period, minPeriod int64 // in 100 ns
	comCall(d.client, 9, uintptr(unsafe.Pointer(&period)), uintptr(unsafe.Pointer(&minPeriod)))
	duration := max(int64(ahead/100), 4*period)
	w := waveFormat(f, r, mask)
	for try := 0; ; try++ {
		hr := comCall(d.client, 3, audclntShareModeExclusive, 0, uintptr(duration), 0, uintptr(unsafe.Pointer(&w)), 0)
		if !failed(hr) {
			break
		}
		if try >= 3 {
			return exclusiveErr("IAudioClient.Initialize", hr)
		}
		switch uint32(hr) {
		case audclntEBufferSizeNotAligned:
			// The device's buffer is of whole periods: as much as it
			// rounded to, in a client of its own.
			var frames uint32
			comCall(d.client, 4, uintptr(unsafe.Pointer(&frames)))
			duration = int64(1e7*float64(frames)/float64(r) + 0.5)
		case audclntEBufferSizeError, audclntEInvalidDevicePeriod:
			// Too long for it: two periods, the least that plays on.
			duration = max(2*period, 2*minPeriod, 100000)
		default:
			return exclusiveErr("IAudioClient.Initialize", hr)
		}
		release(d.client)
		d.client = 0
		if err := d.activate(dev); err != nil {
			return err
		}
	}
	d.exclusive, d.pcm, d.rate = true, f, r
	d.writeFrames = max(r/100, 1)
	return nil
}
