package audio

import "testing"

func steady(n int, v float32) []float32 {
	s := make([]float32, n)
	for i := range s {
		s[i] = v
	}
	return s
}

// A player started with another comes in on the very frame the other
// reaches, even inside a block the output mixes at once.
func TestPlayWithLinesUp(t *testing.T) {
	setup(t)
	a := NewSound(sampleRate, 1, steady(4000, 0.25)).NewPlayer()
	b := NewSound(sampleRate, 1, steady(4000, 0.5)).NewPlayer()
	a.Play()
	render(100)
	b.PlayWith(a, 1000)
	out := render(1200)
	// a is at its frame 100 as out begins, so b comes in 900 frames on.
	for i := range 1200 {
		want := float32(0.25)
		if i >= 900 {
			want = 0.75
		}
		if !near(out[2*i], want) {
			t.Fatalf("frame %d = %v, want %v", i, out[2*i], want)
		}
	}
	if p := b.Position(); p <= 0 {
		t.Errorf("b did not move: %v", p)
	}
}

// While the other is paused, the one waiting on it waits too.
func TestPlayWithWaitsWhileOtherPaused(t *testing.T) {
	setup(t)
	a := NewSound(sampleRate, 1, steady(4000, 0.25)).NewPlayer()
	b := NewSound(sampleRate, 1, steady(4000, 0.5)).NewPlayer()
	a.Play()
	b.PlayWith(a, 500)
	render(100)
	a.Pause()
	out := render(2000)
	for i := 1000; i < 2000; i++ {
		if out[2*i] != 0 {
			t.Fatalf("frame %d = %v with both waiting", i, out[2*i])
		}
	}
	if !b.Playing() {
		t.Fatal("b gave up waiting")
	}
	a.Play()
	out = render(1000)
	if !near(out[2*999], 0.75) {
		t.Fatalf("b did not come in after a resumed: %v", out[2*999])
	}
}

// Past the frame already, or the other at its end, it starts at once.
func TestPlayWithLate(t *testing.T) {
	setup(t)
	a := NewSound(sampleRate, 1, steady(4000, 0.25)).NewPlayer()
	b := NewSound(sampleRate, 1, steady(4000, 0.5)).NewPlayer()
	a.Play()
	render(1000)
	b.PlayWith(a, 10)
	out := render(10)
	if !near(out[0], 0.75) {
		t.Fatalf("late start = %v, want both", out[0])
	}
	c := NewSound(sampleRate, 1, steady(100, 0.25)).NewPlayer()
	d := NewSound(sampleRate, 1, steady(100, 0.5)).NewPlayer()
	setup(t)
	c.Play()
	render(200)
	d.PlayWith(c, 1000)
	if out := render(10); !near(out[0], 0.5) {
		t.Fatalf("after the other ended = %v", out[0])
	}
}

// Softened, a sum over full scale bends below it; what is under the knee
// is as mixed.
func TestSoftClip(t *testing.T) {
	setup(t)
	SetSoftClip(true)
	t.Cleanup(func() { SetSoftClip(false) })
	NewSound(sampleRate, 1, steady(10, 0.9)).Play()
	NewSound(sampleRate, 1, steady(10, 0.9)).Play()
	out := render(1)
	if out[0] > 1 || out[0] <= softKnee {
		t.Fatalf("1.8 softened to %v", out[0])
	}
	if got := soften(0.5); got != 0.5 {
		t.Fatalf("0.5 softened to %v", got)
	}
	prev := float32(0)
	for x := float32(0); x < 4; x += 0.01 {
		y := soften(x)
		if y < prev || y > 1 {
			t.Fatalf("soften(%v) = %v after %v", x, y, prev)
		}
		prev = y
	}
}
