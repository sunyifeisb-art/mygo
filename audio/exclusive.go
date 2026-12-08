package audio

import (
	"errors"
	"sync"
)

// Why an output plays shared although SetExclusive asked for its device
// (Format.Shared), where it is for one of these reasons.
var (
	// ErrNoExclusive: the platform has no exclusive mode.
	ErrNoExclusive = errors.New("audio: no exclusive output on this platform")
	// ErrDeviceInUse: another app has the device to itself.
	ErrDeviceInUse = errors.New("audio: another app has the output to itself")
	// ErrExclusiveNotAllowed: the device's settings do not let apps have
	// it to themselves (on Windows, its Advanced properties).
	ErrExclusiveNotAllowed = errors.New("audio: the output does not let apps have it to themselves")
	// ErrNoExclusiveFormat: the device takes no format the output plays,
	// as a Bluetooth one, which plays shared only.
	ErrNoExclusiveFormat = errors.New("audio: the output takes no format to play in exclusively")
)

var errNoExclusive = ErrNoExclusive

// rateRefused reports whether the device open now is known to take no
// format at rate, so that asking for it opens nothing again. Windows sets
// it.
var rateRefused = func(rate int) bool { return false }

// A Format is the format the output plays in: what its device takes.
type Format struct {
	// Rate is the frames a second the device plays.
	Rate int
	// Bits is the bits of each sample the device takes, as 16, 24 or 32,
	// and Float whether they are floating point.
	Bits  int
	Float bool
	// Channels is the device's channels. Sound plays in the first two,
	// left and right; the others are silent.
	Channels int
	// Exclusive reports whether the output has the device to itself
	// (SetExclusive): what it mixes reaches the device as it is, at Rate,
	// without the system's mixer and resampler between.
	Exclusive bool
	// Shared says why the output plays shared although SetExclusive asked
	// for the device to itself: another app has it, the system does not
	// let apps take it, it takes no format the output plays, or the
	// platform has no such thing. It is nil otherwise.
	Shared error
}

var (
	formatMu   sync.Mutex
	exclusive  bool   // SetExclusive's
	askedRate  int    // SetRate's, 0 for the default
	openFormat Format // the output's, while open
	isOpen     bool
)

// SetExclusive asks for the output to have its device to itself: on
// Windows, WASAPI's exclusive mode. Nothing else plays through the device
// while it does, and the system's volume for the app has no effect; the
// output plays at the rate SetRate asks for, in a format the device takes,
// with nothing between the mixer and the device: a player at that rate,
// at volume 1 and speed 1, reaches it sample for sample. Where it cannot
// have the device, or elsewhere than Windows, the output plays shared, as
// without, and OutputFormat says why. It is off by default. An output
// already open opens again, which drops what it held.
func SetExclusive(on bool) {
	formatMu.Lock()
	changed := exclusive != on
	exclusive = on
	formatMu.Unlock()
	if changed {
		outputMoved()
	}
}

// Exclusive reports whether SetExclusive asked for the device.
func Exclusive() bool {
	formatMu.Lock()
	defer formatMu.Unlock()
	return exclusive
}

// SetRate asks for the rate the output plays at while it has its device to
// itself (SetExclusive): a music player asks for the rate of the track it
// plays, so that it is heard as decoded. 0 asks for the default, 48 kHz.
// A device open exclusively at another rate opens again at this one, which
// drops what it held; where the device takes no such rate, it plays at
// the nearest it takes, and players are resampled to it. A shared output
// plays at 48 kHz whatever is asked.
func SetRate(hz int) {
	hz = max(hz, 0)
	formatMu.Lock()
	changed := askedRate != hz
	askedRate = hz
	reopen := changed && isOpen && openFormat.Exclusive && openFormat.Rate != rateFor(hz) &&
		!rateRefused(rateFor(hz))
	formatMu.Unlock()
	if reopen {
		outputMoved()
	}
}

// rateFor returns the rate asked for as hz, the default for 0.
func rateFor(hz int) int {
	if hz <= 0 {
		return sampleRate
	}
	return hz
}

// wanted returns whether the output should have its device to itself, and
// at what rate.
func wanted() (bool, int) {
	formatMu.Lock()
	defer formatMu.Unlock()
	return exclusive, rateFor(askedRate)
}

// OutputFormat returns the format the output plays in now, and false while
// it is not open: before anything plays, a few seconds after everything
// stopped, or where there is no audio output.
func OutputFormat() (Format, bool) {
	formatMu.Lock()
	defer formatMu.Unlock()
	return openFormat, isOpen
}

func setOpenFormat(f Format, open bool) {
	formatMu.Lock()
	defer formatMu.Unlock()
	openFormat, isOpen = f, open
}

// A formatted device says what it plays in: the format it reports, the
// rate the mixer mixes at for it, and how many frames it holds before they
// are heard. A device that does not plays shared at sampleRate.
type formatted interface {
	outputFormat() (f Format, mixRate int, held int64)
}
