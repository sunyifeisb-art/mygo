package audio

import (
	"os"
	"testing"
	"time"
)

// Where the device says how far it has played, what is heard is where it
// says, on since then: to the frame between writes, with what it holds past
// its buffer counted, but never past what is mixed nor taking a stall for
// a latency.
func TestHeardFollowsTheDeviceClock(t *testing.T) {
	mu.Lock()
	defer mu.Unlock()
	saved := struct {
		mixed, unheard, held, opened, clockHeard int64
		clock                                    deviceClock
		rate                                     int
	}{mixed, unheard, held, opened, clockHeard, clock, outRate}
	defer func() {
		mixed, unheard, held, opened, clockHeard, clock, outRate = saved.mixed, saved.unheard, saved.held, saved.opened, saved.clockHeard, saved.clock, saved.rate
		clockNow = time.Now
	}()
	t0 := time.Unix(1000, 0)
	now := t0
	clockNow = func() time.Time { return now }
	outRate = 48000
	opened, mixed, held, unheard = 1000, 1000+48000, 4800, 4800
	clockHeard = 0

	// No clock: all the device holds is taken to be ahead.
	clock = deviceClock{}
	if got := heard(); got != mixed-held {
		t.Errorf("without a clock: %d, want %d", got, mixed-held)
	}
	// The device played 43000 frames 5 ms ago: 240 frames on since.
	clock = deviceClock{played: 43000, at: t0.Add(-5 * time.Millisecond), ok: true}
	if got, want := heard(), opened+43000+240; got != want {
		t.Errorf("with a clock: %d, want %d", got, want)
	}
	// 1 ms later, 48 frames on: smooth between writes.
	now = t0.Add(time.Millisecond)
	if got, want := heard(), opened+43000+240+48; got != want {
		t.Errorf("a millisecond on: %d, want %d", got, want)
	}
	// Long after, with nothing more written: no further than what is mixed.
	now = t0.Add(time.Second)
	if got := heard(); got != mixed {
		t.Errorf("past what is mixed: %d, want %d", got, mixed)
	}
	// A device saying it is far behind, as when it stalls: no further back
	// than a fifth of a second past what it holds.
	now = t0
	clockHeard = 0 // as a device opened anew
	clock = deviceClock{played: 0, at: t0, ok: true}
	if got, want := heard(), mixed-held-48000/clockSlack; got != want {
		t.Errorf("a stall: %d, want %d", got, want)
	}
}

// On a real device, playing silence, the position moves on smoothly, a
// millisecond at a time rather than a write's 10 ms, never back, and keeps
// to the wall clock: run with MYGO_AUDIO_LIVE set on a machine with sound.
func TestPositionLive(t *testing.T) {
	if os.Getenv("MYGO_AUDIO_LIVE") == "" {
		t.Skip("MYGO_AUDIO_LIVE unset")
	}
	mu.Lock()
	testMode = false
	mu.Unlock()
	quiet := NewSound(sampleRate, 2, make([]float32, 2*sampleRate*4)).NewPlayer()
	defer quiet.Close()
	quiet.Play()
	// Until the device opens and says where it is, as it does from its
	// first write on.
	clocked := false
	for range 200 {
		mu.Lock()
		clocked = clock.ok
		mu.Unlock()
		if clocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	t.Logf("the device has a clock: %v", clocked)
	start, t0 := quiet.Position(), time.Now()
	last, steps, big := start, 0, time.Duration(0)
	for time.Since(t0) < time.Second {
		time.Sleep(time.Millisecond)
		p := quiet.Position()
		if p < last {
			t.Fatalf("went back from %v to %v", last, p)
		}
		if p > last {
			steps++
			big = max(big, p-last)
		}
		last = p
	}
	moved, wall := last-start, time.Since(t0)
	t.Logf("%d steps, the largest %v; moved %v in %v", steps, big, moved, wall)
	if d := moved - wall; d > 30*time.Millisecond || d < -30*time.Millisecond {
		t.Errorf("moved %v in %v", moved, wall)
	}
	if clocked && big > 6*time.Millisecond {
		t.Errorf("steps of up to %v with the device's clock", big)
	}
}

// Read again after a write, a device's clock saying a frame less than it
// was followed on to does not move what is heard back.
func TestHeardNeverBack(t *testing.T) {
	mu.Lock()
	defer mu.Unlock()
	sm, su, sh, so, sc, sk, sr := mixed, unheard, held, opened, clockHeard, clock, outRate
	defer func() {
		mixed, unheard, held, opened, clockHeard, clock, outRate = sm, su, sh, so, sc, sk, sr
		clockNow = time.Now
	}()
	t0 := time.Unix(1000, 0)
	clockNow = func() time.Time { return t0 }
	outRate, opened, mixed, held, clockHeard = 48000, 0, 48000, 4800, 0
	clock = deviceClock{played: 40000, at: t0, ok: true}
	first := heard()
	clock = deviceClock{played: 39999, at: t0, ok: true}
	if got := heard(); got != first {
		t.Errorf("went back from %d to %d", first, got)
	}
}
