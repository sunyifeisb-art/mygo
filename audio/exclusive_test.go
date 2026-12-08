package audio

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

// withRate mixes at rate for the test.
func withRate(t *testing.T, rate int) {
	t.Helper()
	mu.Lock()
	setRateLocked(rate)
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		setRateLocked(sampleRate)
		mu.Unlock()
	})
}

// A sample decoded from 16 bits reaches a device of 16, 24 or 32 bits as
// it was, shifted up, with no dither: what plays exclusively at volume 1
// is the file's.
func TestEncodeKeepsWholeSamples(t *testing.T) {
	values := []int32{-32768, -12345, -1, 0, 1, 255, 12345, 32767}
	src := make([]float32, 0, 2*len(values))
	for _, v := range values {
		s := float32(v) / 32768
		src = append(src, s, s)
	}
	for _, f := range []pcmFormat{
		{bits: 16, valid: 16, channels: 2},
		{bits: 24, valid: 24, channels: 2},
		{bits: 32, valid: 24, channels: 2},
		{bits: 32, valid: 32, channels: 2},
	} {
		dst := make([]byte, len(values)*f.frameBytes())
		var noise uint32
		f.encode(dst, src, &noise)
		for i, v := range values {
			for c := range 2 {
				o := (i*2 + c) * f.bits / 8
				var got int32
				switch f.bits {
				case 16:
					got = int32(int16(binary.LittleEndian.Uint16(dst[o:])))
				case 24:
					got = int32(uint32(dst[o])<<8|uint32(dst[o+1])<<16|uint32(dst[o+2])<<24) >> 8
				default:
					got = int32(binary.LittleEndian.Uint32(dst[o:])) >> (32 - f.valid)
				}
				if want := v << (f.valid - 16); got != want {
					t.Errorf("%+v: sample %d = %d, want %d", f, v, got, want)
				}
			}
		}
		if noise != 0 {
			t.Errorf("%+v: dithered whole samples", f)
		}
	}
}

// A sample between two steps is dithered: on average where it is, never
// more than a step off.
func TestEncodeDithersBetweenSteps(t *testing.T) {
	f := pcmFormat{bits: 16, valid: 16, channels: 2}
	const n = 20000
	src := make([]float32, 2*n)
	for i := range src {
		src[i] = 0.3 / 32768
	}
	dst := make([]byte, n*f.frameBytes())
	var noise uint32
	f.encode(dst, src, &noise)
	sum := 0
	for i := range 2 * n {
		v := int16(binary.LittleEndian.Uint16(dst[2*i:]))
		if v < -1 || v > 1 {
			t.Fatalf("sample %d = %d", i, v)
		}
		sum += int(v)
	}
	if mean := float64(sum) / (2 * n); math.Abs(mean-0.3) > 0.05 {
		t.Errorf("mean %v, want 0.3", mean)
	}
}

func TestEncodeClipsAndSilencesOtherChannels(t *testing.T) {
	f := pcmFormat{bits: 16, valid: 16, channels: 4}
	dst := make([]byte, 2*f.frameBytes())
	for i := range dst {
		dst[i] = 0xff
	}
	var noise uint32
	f.encode(dst, []float32{1.5, -1, 1, -2}, &noise)
	want := []int16{32767, -32768, 0, 0, 32767, -32768, 0, 0}
	for i, w := range want {
		if got := int16(binary.LittleEndian.Uint16(dst[2*i:])); got != w {
			t.Errorf("sample %d = %d, want %d", i, got, w)
		}
	}

	fl := pcmFormat{bits: 32, valid: 32, float: true, channels: 2}
	dst = make([]byte, fl.frameBytes())
	fl.encode(dst, []float32{0.123, -0.5}, &noise)
	if l, r := math.Float32frombits(binary.LittleEndian.Uint32(dst)), math.Float32frombits(binary.LittleEndian.Uint32(dst[4:])); l != 0.123 || r != -0.5 {
		t.Errorf("floats = %v, %v", l, r)
	}
}

// A player at the output's rate, at volume 1 and speed 1, is mixed sample
// for sample, whatever the rate: exclusive mode at a track's rate hands
// the device the track.
func TestMixerPlaysItsRateAsDecoded(t *testing.T) {
	for _, rate := range []int{44100, 96000, 192000} {
		setup(t)
		withRate(t, rate)
		samples := make([]float32, 2*3000)
		for i := range samples {
			samples[i] = float32(int16(i*7919%65536-32768)) / 32768
		}
		NewSound(rate, 2, samples).Play()
		out := render(3000)
		for i := range samples {
			if out[i] != samples[i] {
				t.Fatalf("%d Hz: sample %d = %v, want %v", rate, i, out[i], samples[i])
			}
		}
	}
}

// At another rate, players are resampled to the output's, and their
// position keeps time with what is mixed.
func TestMixerResamplesToItsRate(t *testing.T) {
	setup(t)
	withRate(t, 96000)
	p := NewSound(48000, 1, ramp(48000)).Play()
	render(9600) // 100 ms at 96 kHz
	if got, want := p.Position(), 100*time.Millisecond; got < want-time.Millisecond || got > want+time.Millisecond {
		t.Errorf("position = %v, want %v", got, want)
	}
	mu.Lock()
	r, d := rampFrames, declickFrames
	mu.Unlock()
	if r != 480 || d != 288 {
		t.Errorf("ramp %d, declick %d frames at 96 kHz, want 480 and 288", r, d)
	}
}

func TestCandidateRates(t *testing.T) {
	got := candidateRates(44100, 48000)
	want := []int{44100, 88200, 176400, 48000, 96000}
	if len(got) != len(want) {
		t.Fatalf("rates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rates = %v, want %v", got, want)
		}
	}
}

// Asking for a rate while shared, or the rate the output has, opens
// nothing again.
func TestSetRateReopensOnlyExclusive(t *testing.T) {
	moved.Store(false)
	setOpenFormat(Format{Rate: 48000, Exclusive: false}, true)
	SetRate(96000)
	if moved.Load() {
		t.Error("shared output asked to reopen")
	}
	setOpenFormat(Format{Rate: 96000, Exclusive: true}, true)
	SetRate(96000)
	SetRate(0)
	if !moved.Load() {
		t.Error("exclusive output at 96 kHz not reopened for 48")
	}
	moved.Store(false)
	setOpenFormat(Format{Rate: 48000, Exclusive: true}, true)
	SetRate(48000)
	if moved.Load() {
		t.Error("reopened although the rate asked for is the same")
	}
	setOpenFormat(Format{}, false)
	SetRate(0)
	moved.Store(false)
}

// Asked to yield, an output that has the device to itself gives it back
// once what it held is heard, not idleClose later; shared, or not asked,
// it keeps it idleClose as ever. Playing again takes the ask back.
func TestYield(t *testing.T) {
	held := 40 * time.Millisecond
	for _, c := range []struct {
		name             string
		idle             time.Duration
		exclusive, yield bool
		want             bool
	}{
		{"exclusive, yielding, still heard", held, true, true, false},
		{"exclusive, yielding, heard", held + yieldMargin, true, true, true},
		{"exclusive, not asked", time.Second, true, false, false},
		{"shared, yielding", time.Second, false, true, false},
		{"shared, idle long", idleClose, false, false, true},
	} {
		if got := idleDone(c.idle, c.exclusive, c.yield, held); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}

	setup(t)
	p := NewSound(sampleRate, 1, ramp(100)).NewPlayer()
	Yield()
	if !yielding() {
		t.Fatal("Yield did not ask")
	}
	p.Play()
	if yielding() {
		t.Error("playing again kept the ask")
	}
}
