package audio

import (
	"encoding/binary"
	"math"
)

// A pcmFormat is a device's sample format: container bits a sample takes,
// valid bits of them (the most significant), floats or integers, and
// channels a frame.
type pcmFormat struct {
	bits, valid int
	float       bool
	channels    int
}

// frameBytes returns the bytes of a frame.
func (f pcmFormat) frameBytes() int { return f.bits / 8 * f.channels }

// encode writes the stereo frames of src into dst in the format, the
// channels after the first two silent. A sample the integer format holds
// exactly, as one decoded from a file of as many bits or fewer at volume 1,
// is written as it is; another is dithered (TPDF, of a step's size) where
// the format has 24 valid bits or fewer, so that what it loses is noise
// rather than distortion. noise is the dither's state.
func (f pcmFormat) encode(dst []byte, src []float32, noise *uint32) {
	step := f.bits / 8
	scale := math.Ldexp(1, f.valid-1) // a full-scale sample, in steps
	lo, hi := -scale, scale-1
	shift := uint(f.bits - f.valid)
	o := 0
	for i := 0; i+1 < len(src); i += 2 {
		for c := range f.channels {
			var s float32
			if c < 2 {
				s = src[i+c]
			}
			if f.float {
				binary.LittleEndian.PutUint32(dst[o:], math.Float32bits(s))
				o += 4
				continue
			}
			q := float64(s) * scale
			if q != math.Trunc(q) && f.valid <= 24 {
				q += tpdf(noise)
			}
			q = min(max(math.Round(q), lo), hi)
			v := uint32(int32(q)) << shift
			switch step {
			case 2:
				binary.LittleEndian.PutUint16(dst[o:], uint16(v))
			case 3:
				dst[o], dst[o+1], dst[o+2] = byte(v), byte(v>>8), byte(v>>16)
			default:
				binary.LittleEndian.PutUint32(dst[o:], v)
			}
			o += step
		}
	}
}

// tpdf returns triangular noise of a step's size either way: the sum of
// two uniform in [-0.5, 0.5), from xorshift32.
func tpdf(state *uint32) float64 {
	next := func() float64 {
		x := *state
		if x == 0 {
			x = 0x9e3779b9
		}
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		*state = x
		return float64(x)/(1<<32) - 0.5
	}
	return next() + next()
}

// candidateRates returns the rates to try for rate, best first: it, its
// multiples and halves, as one family resampled by a whole ratio, and then
// what the system mixes at and the common rates.
func candidateRates(rate, mix int) []int {
	var rates []int
	add := func(r int) {
		if r >= 8000 && r <= 768000 {
			for _, x := range rates {
				if x == r {
					return
				}
			}
			rates = append(rates, r)
		}
	}
	add(rate)
	add(rate * 2)
	add(rate * 4)
	if rate/2 >= 44100 {
		add(rate / 2)
	}
	add(mix)
	add(48000)
	add(44100)
	add(96000)
	return rates
}

// candidateFormats returns the sample formats to try, best first: 32-bit
// integers, which USB DACs take most, then 24 bits in 32, packed 24,
// floats and 16 bits.
func candidateFormats(ch int) []pcmFormat {
	return []pcmFormat{
		{bits: 32, valid: 32, channels: ch},
		{bits: 32, valid: 24, channels: ch},
		{bits: 24, valid: 24, channels: ch},
		{bits: 32, valid: 32, float: true, channels: ch},
		{bits: 16, valid: 16, channels: ch},
	}
}
