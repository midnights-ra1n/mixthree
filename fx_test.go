package main

import (
	"math"
	"math/rand"
	"testing"
)

func loudest(b *[hop][2]float64) float64 {
	m := 0.0
	for _, f := range b {
		m = math.Max(m, math.Max(math.Abs(f[0]), math.Abs(f[1])))
	}
	return m
}

func TestEchoRepeatsOnTheBeatThenDies(t *testing.T) {
	f := &effects{echo: 1}
	f.now[0] = 1
	const beat = 0.5
	first, last := 0.0, 0.0
	for k := 0; k < 30*sampleRate/hop; k++ {
		var b [hop][2]float64
		if k == 0 {
			for i := 0; i < 40; i++ {
				b[i] = [2]float64{0.8, 0.8}
			}
		} else {
			f.echo = 0
		}
		f.process(&b, beat, 0)
		for i := range b {
			if n := k*hop + i; n > 2000 && math.Abs(b[i][0]) > 0.02 {
				if first == 0 {
					first = float64(n) / sampleRate
				}
				last = float64(n) / sampleRate
			}
		}
	}
	if math.Abs(first-0.375) > 0.002 {
		t.Errorf("first repeat after %.3f s, want 0.375", first)
	}
	if last < 0.7 || last > 8 || f.ringing {
		t.Errorf("last repeat at %.1f s, still ringing %v", last, f.ringing)
	}
}

func TestEffectsStayBounded(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for name, f := range map[string]*effects{"echo": {echo: 1}, "reverb": {reverb: 1}, "flanger": {flanger: 1}, "phaser": {phaser: 1}, "all": {echo: 1, reverb: 1, flanger: 1, phaser: 1}} {
		top, changed := 0.0, false
		for k := 0; k < 15*sampleRate/hop; k++ {
			var b, dry [hop][2]float64
			for i := range b {
				v := 0.5 * (r.Float64()*2 - 1)
				b[i] = [2]float64{v, v}
			}
			dry = b
			f.process(&b, 0.5, 0)
			changed = changed || b != dry
			top = math.Max(top, loudest(&b))
		}
		if !changed || top > 4 || math.IsNaN(top) {
			t.Errorf("%s: changed %v, peak %.1f", name, changed, top)
		}
	}
}

func TestEchoTailOutlivesTheDeck(t *testing.T) {
	d := newDeck()
	tr, pcm := testTrack("a", 120, 0.2, 0, 16)
	d.load(tr, pcm)
	d.playing, d.fx.echo = true, 0.8
	for k := 0; k < 100; k++ {
		d.render(new([hop][2]float64))
	}
	d.playing, d.fx.echo = false, 0
	var b [hop][2]float64
	top := 0.0
	for k := 0; k < 20; k++ {
		b = [hop][2]float64{}
		d.render(&b)
		top = math.Max(top, loudest(&b))
	}
	if top < 0.01 {
		t.Error("the echo stopped with the deck")
	}
}
