package main

import (
	"math"
	"math/rand"
	"os"
	"testing"
)

// synth builds a four-on-the-floor track: kicks on beats, hats off-beat, a chord per bar, sections every 8 bars.
func synth(bpm, offset float64, bars int, chord []float64) []int16 {
	beat := 60 / bpm
	n := int((offset + float64(bars)*4*beat + 0.5) * sampleRate)
	x := make([]float64, n)
	r := rand.New(rand.NewSource(1))
	add := func(t, dur, amp float64, f func(t float64) float64) {
		for i, s := 0, int(math.Round(t*sampleRate)); i < int(dur*sampleRate) && s+i < n; i++ {
			x[s+i] += amp * f(float64(i)/sampleRate)
		}
	}
	for b := 0; b < bars*4; b++ {
		t, full := offset+float64(b)*beat, b/32%2 == 1
		add(t, 0.15, 0.5, func(t float64) float64 { return math.Sin(2*math.Pi*55*t) * math.Exp(-t*25) })
		add(t+beat/2, 0.04, 0.1, func(t float64) float64 { return (r.Float64()*2 - 1) * math.Exp(-t*90) })
		if b%4 == 0 {
			amp := 0.05
			if full {
				amp = 0.1
			}
			for _, f := range chord {
				add(t, beat*3.8, amp, func(t float64) float64 { return math.Sin(2 * math.Pi * f * t) })
			}
		}
	}
	pcm := make([]int16, 2*n)
	for i, v := range x {
		s := int16(32000 * math.Max(-1, math.Min(1, v)))
		pcm[2*i], pcm[2*i+1] = s, s
	}
	return pcm
}

func TestAnalyzeFindsTempoGridAndKey(t *testing.T) {
	for _, c := range []struct {
		bpm, off float64
		chord    []float64
		key      int
	}{
		{124, 0.31, []float64{110, 220, 261.63, 329.63}, 12 + 9},      // A minor
		{97.4, 1.2, []float64{130.81, 261.63, 329.63, 392.0}, 0},      // C major
		{140, 0.05, []float64{87.31, 174.61, 207.65, 261.63}, 12 + 5}, // F minor
	} {
		a, wave := analyze(synth(c.bpm, c.off, 64, c.chord), nil, 0)
		if math.Abs(a.BPM-c.bpm) > 0.02 {
			t.Errorf("bpm %v, want %v", a.BPM, c.bpm)
		}
		if a.Key != c.key {
			t.Errorf("key %d, want %d", a.Key, c.key)
		}
		d := math.Remainder(a.Offset-c.off, a.barDur())
		if math.Abs(d) > 0.012 {
			t.Errorf("%v bpm: downbeat off by %.1f ms", c.bpm, d*1000)
		}
		t.Logf("bpm %.3f offset err %.1fms phrase %d conf %.2f energy %.2f", a.BPM, d*1000, a.Phrase, a.Confidence, a.Energy)
		if len(wave) == 0 {
			t.Error("no waveform")
		}
	}
}

// Loud hi-hats and a bass line between the beats must not pull the grid half a beat away.
func TestGridIgnoresOffbeatHats(t *testing.T) {
	const bpm, off = 141.0, 0.4
	pcm, beat, r := synth(bpm, off, 64, []float64{110}), 60/bpm, rand.New(rand.NewSource(2))
	var n1, n2 float64
	for b := 0; b < 64*4; b++ {
		for i, s := 0, int((off+(float64(b)+0.5)*beat)*sampleRate); i < 4000 && 2*(s+i)+1 < len(pcm); i++ {
			n := r.Float64()*2 - 1
			v := int16(9000 * (n - 2*n1 + n2) / 2 * math.Exp(-float64(i)/900)) // no low end, like real hats
			n1, n2 = n, n1
			pcm[2*(s+i)] = max(-30000, min(30000, pcm[2*(s+i)]/2+v)) // hats are often off-centre
			pcm[2*(s+i)+1] = pcm[2*(s+i)]
		}
	}
	a, _ := analyze(pcm, nil, 0)
	if d := math.Remainder(a.Offset-off, beat); math.Abs(d) > 0.015 || math.Abs(a.BPM-bpm) > 0.02 {
		t.Errorf("bpm %.3f, beat off by %.0f ms", a.BPM, d*1000)
	}
}

// MIXTHREE_FILE=/path/song.m4a go test -run RealFile -v
func TestRealFile(t *testing.T) {
	p := os.Getenv("MIXTHREE_FILE")
	if p == "" {
		t.Skip("MIXTHREE_FILE not set")
	}
	pcm, err := decode(p)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := analyze(pcm, detectVocals(p), 0)
	for i, b := range a.Bars {
		if i%8 != 0 && os.Getenv("MIXTHREE_BARS") == "" {
			continue
		}
		t.Logf("bar %3d %6.1fs e=%.2f l=%.2f v=%.2f", i, a.Offset+float64(i)*a.barDur(), b.Energy, b.Low, b.Vocal)
	}
	a.Bars = nil
	t.Logf("%+v", a)
}
