package main

import "math"

const (
	hop      = 1024 // frames rendered at once, ~23 ms
	seekSpan = 441  // how far the stretcher may look for a matching waveform, 10 ms
	loopFade = 256  // crossfade hiding the loop seam
)

type biquad struct{ b0, b1, b2, a1, a2 float64 }
type memory struct{ z1, z2 float64 }

func (f *biquad) run(m *memory, x float64) float64 {
	y := f.b0*x + m.z1
	m.z1 = f.b1*x - f.a1*y + m.z2
	m.z2 = f.b2*x - f.a2*y
	return y
}

// Filters follow the RBJ audio EQ cookbook.
func shelf(freq, db float64, high bool) biquad {
	a, w := math.Pow(10, db/40), 2*math.Pi*freq/sampleRate
	cs, alpha := math.Cos(w), math.Sin(w)/math.Sqrt2
	if high {
		cs = -cs
	}
	s := 2 * math.Sqrt(a) * alpha
	a0 := (a + 1) + (a-1)*cs + s
	f := biquad{
		a * ((a + 1) - (a-1)*cs + s) / a0, 2 * a * ((a - 1) - (a+1)*cs) / a0, a * ((a + 1) - (a-1)*cs - s) / a0,
		-2 * ((a - 1) + (a+1)*cs) / a0, ((a + 1) + (a-1)*cs - s) / a0,
	}
	if high {
		f.b1, f.a1 = -f.b1, -f.a1
	}
	return f
}

func peak(freq, q, db float64) biquad {
	a, w := math.Pow(10, db/40), 2*math.Pi*freq/sampleRate
	cs, alpha := math.Cos(w), math.Sin(w)/(2*q)
	a0 := 1 + alpha/a
	return biquad{(1 + alpha*a) / a0, -2 * cs / a0, (1 - alpha*a) / a0, -2 * cs / a0, (1 - alpha/a) / a0}
}

func pass(freq float64, high bool) biquad {
	w := 2 * math.Pi * freq / sampleRate
	cs, alpha := math.Cos(w), math.Sin(w)/math.Sqrt2
	a0, k := 1+alpha, 1-cs
	if high {
		k = 1 + cs
	}
	f := biquad{k / 2 / a0, k / a0, k / 2 / a0, -2 * cs / a0, (1 - alpha) / a0}
	if high {
		f.b1 = -f.b1
	}
	return f
}

// eqDB maps a 0..1 knob (0.5 neutral) to -30..+6 dB.
func eqDB(v float64) float64 {
	if v < 0.5 {
		return (v - 0.5) * 60
	}
	return (v - 0.5) * 12
}

type Deck struct {
	track   *Track
	pcm     []int16
	pos     float64 // frames
	rate    float64
	playing bool

	looping         bool
	loopIn, loopLen float64 // frames
	loopLeft        int     // jumps left before the loop lets go, -1 for endless

	vol, low, mid, high, filter  float64 // knobs: 0..1, filter -1..1
	autoVol, autoLow, autoFilter float64 // what the automatic mix multiplies or adds
	fresh                        bool    // next block starts without continuity
	cont                         int     // frame that would follow the previous block
	gain, peak                   float64
	eq                           [4]biquad
	mem                          [4][2]memory
	eqFor                        [4]float64
	fx                           effects
	autoMid, autoEcho            float64 // mids multiplied, echo added by the automatic mix
	filtering                    bool
}

func newDeck() *Deck {
	d := &Deck{rate: 1, vol: 1, low: 0.5, mid: 0.5, high: 0.5, eqFor: [4]float64{-1, -1, -1, -9}}
	d.release()
	return d
}

// release hands the deck back to its knobs.
func (d *Deck) release() { d.autoVol, d.autoLow, d.autoMid, d.autoFilter, d.autoEcho = 1, 1, 1, 0, 0 }

func (d *Deck) frames() int { return len(d.pcm) / 2 }

func (d *Deck) load(t *Track, pcm []int16) {
	d.track, d.pcm, d.playing, d.looping, d.rate = t, pcm, false, false, 1
	d.release()
	d.seek(t.Offset)
}

func (d *Deck) seek(sec float64) {
	d.pos = math.Max(0, math.Min(float64(d.frames()), sec*sampleRate))
	d.fresh = true
}

func (d *Deck) loop(startSec, lenSec float64, jumps int) {
	d.loopIn, d.loopLen, d.loopLeft, d.looping = startSec*sampleRate, lenSec*sampleRate, jumps, true
}

func (d *Deck) raw(i int) (float64, float64) {
	if i < 0 || i >= d.frames() {
		return 0, 0
	}
	return float64(d.pcm[2*i]) / 32768, float64(d.pcm[2*i+1]) / 32768
}

// frame reads through the loop, blending the last instants into what precedes the loop start.
func (d *Deck) frame(i int) (float64, float64) {
	if !d.looping {
		return d.raw(i)
	}
	end, size := int(d.loopIn+d.loopLen), int(d.loopLen)
	if i >= end {
		return d.raw(i - size)
	}
	l, r := d.raw(i)
	if k := end - i; k < loopFade {
		m := 1 - float64(k)/loopFade
		l2, r2 := d.raw(i - size)
		l, r = l+(l2-l)*m, r+(r2-r)*m
	}
	return l, r
}

// match finds the shift around p whose waveform best continues the previous block.
func (d *Deck) match(p int) int {
	mono := func(i int) float64 { l, r := d.frame(i); return l + r }
	var ref [hop / 4]float64
	for i := range ref {
		ref[i] = mono(d.cont + i*4)
	}
	var win [hop + 2*seekSpan + 8]float64
	for i := range win {
		win[i] = mono(p - seekSpan + i)
	}
	similarity := func(shift int) float64 {
		dot, e := 0.0, 1e-9
		for i, v := range ref {
			w := win[shift+seekSpan+i*4]
			dot += v * w
			e += w * w
		}
		return dot / math.Sqrt(e)
	}
	best, top := 0, math.Inf(-1)
	for s := -seekSpan; s <= seekSpan; s += 6 {
		if v := similarity(s); v > top {
			best, top = s, v
		}
	}
	for s, c := max(-seekSpan, best-5), best; s <= min(seekSpan, c+5); s++ {
		if v := similarity(s); v > top {
			best, top = s, v
		}
	}
	return best
}

// render mixes one hop into out and advances. Speed changes keep the pitch (WSOLA).
func (d *Deck) render(out *[hop][2]float64) {
	if d.track == nil {
		return
	}
	var dry [hop][2]float64
	if d.playing {
		d.play(&dry)
	} else {
		d.gain = 0
	}
	d.fx.process(&dry, 60/(d.track.BPM*d.rate), d.autoEcho)
	d.peak = 0
	for i, f := range dry {
		out[i][0] += f[0]
		out[i][1] += f[1]
		d.peak = math.Max(d.peak, math.Max(math.Abs(f[0]), math.Abs(f[1])))
	}
}

// play reads one hop of the track through equaliser and fader, and moves on.
func (d *Deck) play(out *[hop][2]float64) {
	p := int(math.Round(d.pos))
	target := d.vol * d.vol * d.autoVol * d.track.Gain
	shift := 0
	if d.fresh {
		d.cont, d.fresh, d.gain = p, false, target
	} else if delta := d.cont - p; d.rate == 1 && delta >= -seekSpan && delta <= seekSpan {
		shift = delta // plain playback: just carry on
	} else {
		shift = d.match(p)
	}
	d.tune()
	base, step := p+shift, (target-d.gain)/hop
	for i := range out {
		l, r := d.frame(base + i)
		if base != d.cont {
			w := 0.5 - 0.5*math.Cos(math.Pi*float64(i)/hop)
			l0, r0 := d.frame(d.cont + i)
			l, r = l0+(l-l0)*w, r0+(r-r0)*w
		}
		for k := range d.eq {
			if k == 3 && !d.filtering {
				break
			}
			l, r = d.eq[k].run(&d.mem[k][0], l), d.eq[k].run(&d.mem[k][1], r)
		}
		d.gain += step
		out[i] = [2]float64{l * d.gain, r * d.gain}
	}
	d.cont = base + hop
	d.advance(hop * d.rate)
}

func (d *Deck) advance(n float64) {
	d.pos += n
	if end := d.loopIn + d.loopLen; d.looping && d.pos >= end {
		if d.loopLeft == 0 || d.pos-end > 4*hop { // finished, or the user jumped past it
			d.looping = false
		} else {
			d.pos -= d.loopLen
			d.cont -= int(d.loopLen)
			if d.loopLeft > 0 {
				d.loopLeft--
				d.looping = d.loopLeft > 0
			}
		}
	}
	if d.pos >= float64(d.frames()) {
		d.pos, d.playing = float64(d.frames()), false
	}
}

func (d *Deck) tune() {
	low := d.low * d.autoLow
	if low != d.eqFor[0] {
		d.eq[0], d.eqFor[0] = shelf(200, eqDB(low), false), low
	}
	if mid := d.mid * d.autoMid; mid != d.eqFor[1] {
		d.eq[1], d.eqFor[1] = peak(1000, 0.5, eqDB(mid)), mid
	}
	if d.high != d.eqFor[2] {
		d.eq[2], d.eqFor[2] = shelf(5000, eqDB(d.high), true), d.high
	}
	f := math.Max(-1, math.Min(1, d.filter+d.autoFilter))
	if f != d.eqFor[3] {
		d.eqFor[3] = f
		on := math.Abs(f) > 0.02
		if on && !d.filtering {
			d.mem[3] = [2]memory{}
		}
		d.filtering = on
		if f > 0 {
			d.eq[3] = pass(20*math.Pow(200, f), true) // up to 4 kHz
		} else {
			d.eq[3] = pass(18000*math.Pow(0.01, -f), false) // down to 180 Hz
		}
	}
}
