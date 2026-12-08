package audio

import (
	"errors"
	"runtime"
	"sync"
	"time"
)

// A device is the system's audio output, opened by openDevice to hold
// about ahead of what is heard.
type device interface {
	// write plays interleaved stereo frames after those written before,
	// waiting while the device holds enough already. An error closes the
	// device, and the output opens it again.
	write(samples []float32) error
	close()
}

// A clocked device says how far it has played: how many of the frames
// written to it, and when, read after each write. ok is false where it
// cannot say.
type clocked interface {
	played() deviceClock
}

// idleClose is how long the output stays open with nothing playing.
const idleClose = 5 * time.Second

// yieldMargin is how long after the frames written are heard that an
// output asked to (Yield) closes.
const yieldMargin = 30 * time.Millisecond

// yieldAsked is whether Yield asked the output to close as soon as nothing
// plays, until something plays again. mu guards it.
var yieldAsked bool

// Yield gives the device back as soon as nothing plays, once the frames it
// holds are heard, where the output has it to itself (exclusive mode):
// other apps can play through it then, as they cannot while it holds it,
// as after a pause. Something playing again opens it again. Shared, the
// output stays open idleClose as ever, for opening it again takes a
// moment, as between two songs.
func Yield() {
	mu.Lock()
	defer mu.Unlock()
	yieldAsked = true
}

func yielding() bool {
	mu.Lock()
	defer mu.Unlock()
	return yieldAsked
}

// idleDone reports whether an output that has had nothing to play for idle
// closes: after idleClose, or, having the device to itself and asked to
// yield it, once held, what it held when the sound stopped, is heard.
func idleDone(idle time.Duration, exclusive, yield bool, held time.Duration) bool {
	return idle >= idleClose || exclusive && yield && idle >= held+yieldMargin
}

var (
	openOutput = openDevice // tests replace it

	wake     = make(chan struct{}, 1)
	runOnce  sync.Once
	testMode bool // tests mix by hand
)

// wakeOutput starts the output, or tells it a voice started. The caller
// holds mu.
func wakeOutput() {
	if testMode {
		return
	}
	runOnce.Do(func() { go run() })
	select {
	case wake <- struct{}{}:
	default:
	}
}

func active() bool {
	mu.Lock()
	defer mu.Unlock()
	return len(voices) > 0 && !testMode
}

// mixFor mixes into buf for an output open at latency lat, and reports
// whether anything plays; ok is false, and it mixes nothing, once tests
// mix by hand or the latency changed.
func mixFor(buf []float32, lat Latency) (busy, ok bool) {
	mu.Lock()
	defer mu.Unlock()
	if testMode || latency != lat {
		return false, false
	}
	return mixLocked(buf), true
}

// run opens the device while anything plays, and mixes into it.
func run() {
	// Devices that need it, as COM's, stay on one thread: one the system
	// schedules as audio, where it can.
	runtime.LockOSThread()
	audioThread()
	for {
		for !active() {
			<-wake
		}
		lat := outputLatency()
		dev, n, err := openOutput(lat.ahead())
		rate := sampleRate
		var hold int64
		if err != nil {
			setErr(err)
			dev, n = newNullDevice(err != errUnsupported), nullFrames
			// It holds nothing: what it takes is heard as it takes it.
			setOutput(rate, 0)
			setOpenFormat(Format{}, false)
		} else {
			setErr(nil)
			f := Format{Rate: sampleRate, Bits: 32, Float: true, Channels: channels}
			hold = int64(lat.ahead() * sampleRate / time.Second)
			if fd, ok := dev.(formatted); ok {
				f, rate, hold = fd.outputFormat()
			} else if ex, _ := wanted(); ex {
				f.Shared = errNoExclusive
			}
			setOutput(rate, hold)
			setOpenFormat(f, true)
		}
		buf := make([]float32, n*channels)
		idle := time.Duration(0)
		per := frames(int64(n), rate)
		open, _ := OutputFormat()
		tail := frames(hold, rate)
		for {
			busy, ok := mixFor(buf, lat)
			if !ok {
				break
			}
			if err := dev.write(buf); err != nil {
				// Lost, or a null device trying the real one again.
				break
			}
			if cd, ok := dev.(clocked); ok {
				setClock(cd.played())
			}
			if busy {
				idle = 0
			} else if idle += per; idleDone(idle, open.Exclusive, yielding(), tail) {
				break
			}
		}
		dev.close()
		setClock(deviceClock{})
		setOpenFormat(Format{}, false)
	}
}

var errUnsupported = errors.New("audio: no audio output on this platform")

// nullFrames is how many frames a null device takes at a time: 10 ms.
const nullFrames = sampleRate / 100

// A nullDevice plays nothing, on time: players still end when they would
// have. One standing in for a device that failed to open fails after a
// while, so that the output tries the device again.
type nullDevice struct {
	next  time.Time
	retry time.Time
	// now and sleep are its clock, which tests replace.
	now   func() time.Time
	sleep func(time.Duration)
}

func newNullDevice(retry bool) *nullDevice {
	d := &nullDevice{next: time.Now(), now: time.Now, sleep: time.Sleep}
	if retry {
		d.retry = d.next.Add(2 * time.Second)
	}
	return d
}

var errRetry = errors.New("audio: try the device again")

func (d *nullDevice) write(samples []float32) error {
	now := d.now()
	if !d.retry.IsZero() && now.After(d.retry) {
		return errRetry
	}
	if now.Sub(d.next) > 100*time.Millisecond {
		// Behind, as after a sleep: don't hurry to catch up.
		d.next = now
	}
	d.next = d.next.Add(frames(int64(len(samples)/channels), sampleRate))
	d.sleep(d.next.Sub(d.now()))
	return nil
}

func (d *nullDevice) close() {}
