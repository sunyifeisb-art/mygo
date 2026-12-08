package audio

import (
	"os"
	"testing"
	"time"
)

// The output takes the default device to itself at the rates asked for,
// or says why it plays shared, playing silence: run with MYGO_AUDIO_LIVE
// set on a machine with sound. Other apps are silent for the second or so
// it has the device.
func TestExclusiveLive(t *testing.T) {
	if os.Getenv("MYGO_AUDIO_LIVE") == "" {
		t.Skip("MYGO_AUDIO_LIVE unset")
	}
	mu.Lock()
	testMode = false
	mu.Unlock()
	defer SetExclusive(false)
	defer SetRate(0)
	SetExclusive(true)
	quiet := NewSound(sampleRate, 2, make([]float32, 2*sampleRate*3)).NewPlayer()
	defer quiet.Close()
	for _, rate := range []int{44100, 96000, 48000} {
		SetRate(rate)
		quiet.Play()
		f, ok := waitFormat(func(f Format) bool { return f.Exclusive && f.Rate == rate || f.Shared != nil })
		t.Logf("asked %d Hz: open=%v %+v", rate, ok, f)
		if !ok {
			t.Fatalf("no output open: %v", Err())
		}
		if f.Shared != nil {
			t.Logf("shared: %v", f.Shared)
			return
		}
		if f.Rate != rate {
			t.Logf("the device took %d Hz for %d", f.Rate, rate)
		}
	}
	SetExclusive(false)
	f, ok := waitFormat(func(f Format) bool { return !f.Exclusive && f.Shared == nil })
	t.Logf("shared again: open=%v %+v", ok, f)
	if !ok || f.Exclusive {
		t.Errorf("not shared again: %+v", f)
	}
}

// waitFormat waits up to two seconds for the output to open in a format
// done says it should.
func waitFormat(done func(Format) bool) (Format, bool) {
	var f Format
	var ok bool
	for range 200 {
		if f, ok = OutputFormat(); ok && done(f) {
			return f, true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return f, ok
}
