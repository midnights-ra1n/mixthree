package main

import (
	"fmt"
	"math"
)

const audible = 0.008 // seconds; smaller gaps are within what the time-stretch itself moves

// Check is what listening to an overlap, without playing it, says about it.
type Check struct {
	Late  float64 // seconds the incoming beats land after the outgoing ones
	Heard bool    // both tracks had clear enough beats to tell
	Loose bool    // the beats slide apart: these two must not overlap
}

// checkKey changes whenever anything the measurement depends on does.
func checkKey(a, b *Track, p Plan) string {
	return fmt.Sprintf("%s %s %v %.6f %.6f %.6f %.6f", a.ID, b.ID, p, a.BPM, a.Offset, b.BPM, b.Offset)
}

// checkOverlap renders both sides of a transition with the real decks and compares their beats.
func checkOverlap(a, b *Track, pcmA, pcmB []int16, tr *Transition) Check {
	da, db := newDeck(), newDeck()
	da.load(a, pcmA)
	db.load(b, pcmB)
	da.seek(tr.AStart)
	db.seek(tr.BStart)
	db.rate = tr.Rate
	if tr.ALoopLen > 0 {
		da.loop(tr.ALoopStart, tr.ALoopLen, -1)
	}
	if tr.BLoopTimes > 1 {
		db.loop(tr.BStart, tr.BLoopLen, tr.BLoopTimes-1)
	}
	ea, eb := attacks(da, tr.Seconds), attacks(db, tr.Seconds)
	period := 60 / a.BPM * onsetFPS
	la, lb := beatLags(ea, period), beatLags(eb, period)
	var late []float64
	for i := range min(len(la), len(lb)) {
		if !math.IsNaN(la[i]) && !math.IsNaN(lb[i]) {
			late = append(late, lb[i]-la[i])
		}
	}
	var c Check
	if len(late) >= 2 && len(late)*3 >= min(len(la), len(lb)) {
		if len(late) >= 4 {
			h := len(late) / 2
			c.Loose = math.Abs(quantile(late[h:], 0.5)-quantile(late[:h], 0.5)) > 0.03
		}
		c.Late, c.Heard = steady(late)
		c.Heard = c.Heard || c.Loose
		return c
	}
	// Intros and outros often have no drums: judge each track where it does, right before and after.
	lagA, okA := ownLag(a, pcmA, tr.AStart-16*a.barDur())
	lagB, okB := ownLag(b, pcmB, tr.BStart+tr.Seconds*tr.Rate)
	if okA && okB {
		c.Late, c.Heard = lagB/tr.Rate-lagA, true
	}
	return c
}

// steady gives the middle of the measures if they agree with each other.
func steady(x []float64) (float64, bool) {
	return quantile(x, 0.5), len(x) >= 2 && quantile(x, 0.75)-quantile(x, 0.25) < 0.015
}

// ownLag tells how far a track's beats fall from its own grid over 16 bars.
func ownLag(t *Track, pcm []int16, from float64) (float64, bool) {
	from = t.Offset + math.Max(0, math.Round((from-t.Offset)/t.barDur()))*t.barDur()
	d := newDeck()
	d.load(t, pcm)
	d.seek(from)
	var x []float64
	for _, v := range beatLags(attacks(d, 16*t.barDur()), 60/t.BPM*onsetFPS) {
		if !math.IsNaN(v) {
			x = append(x, v)
		}
	}
	return steady(x)
}

// beatLags measures, every 8 beats, how late the attacks are in seconds; NaN where beats are unclear.
// A longer view would blur beats that slide.
func beatLags(env []float64, period float64) []float64 {
	var out []float64
	for from := 0.0; int(from+8*period) <= len(env); from += 8 * period {
		i := int(from)
		pos, strength := beatAt(env[i:int(from+8*period)], period, float64(i))
		if strength < 2.5 {
			pos = math.NaN()
		}
		out = append(out, pos/onsetFPS)
	}
	return out
}

func attacks(d *Deck, sec float64) []float64 {
	d.playing = true
	var mono []float64
	for i := 0; i < int(sec*sampleRate)/hop; i++ {
		var out [hop][2]float64
		d.render(&out)
		for _, f := range out {
			mono = append(mono, (f[0]+f[1])/2)
		}
	}
	o := detectOnsets(halve(mono))
	for i := range o.flux {
		o.flux[i] = (o.flux[i] + o.low[i]) / 2
	}
	return o.flux
}

// beatAt finds where attacks gather around the beat, up to an eighth of a beat away, and how clearly:
// further off, it is a riff playing sixteenths and not a beat out of place.
// env starts `skip` frames after a beat.
func beatAt(env []float64, period, skip float64) (pos, strength float64) {
	for p := -period / 8; p <= period/8; p += 0.25 {
		s, n := 0.0, 0.0
		for q := math.Ceil((skip+period/4)/period)*period - skip + p; q < float64(len(env)); q += period {
			s += at(env, q)
			n++
		}
		if n > 0 && s/n > strength {
			pos, strength = p, s/n
		}
	}
	return
}
