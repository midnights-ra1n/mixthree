package main

import "math"

// Effects of one deck. Echo and reverb are fed after the fader, so their tail rings on once the
// deck is cut; flanger and phaser act on the sound itself.
type effects struct {
	echo, reverb, flanger, phaser float64    // knobs, 0..1
	now                           [4]float64 // amounts actually applied, gliding to the knobs

	line    [][2]float64 // echo memory
	at      int
	delay   float64
	damp    [2]float64
	rumble  [2]float64
	flange  [][2]float64
	fat     int
	lfo     float64 // beats
	stages  [2][6]float64
	last    [2]float64
	room    *room
	ringing bool
}

const (
	echoLen   = 2 * sampleRate // 3/4 of a beat at 40 BPM fits
	flangeLen = 512
)

// process adds the effects to one hop. autoEcho is what the automatic mix sends to the echo.
func (f *effects) process(b *[hop][2]float64, beat, autoEcho float64) {
	want := [4]float64{math.Max(f.echo, autoEcho), f.reverb, f.flanger, f.phaser}
	idle := !f.ringing
	for i := range want {
		idle = idle && want[i] == 0 && f.now[i] < 1e-4
	}
	if idle {
		f.now = want
		return
	}
	if f.line == nil {
		f.line, f.flange, f.room = make([][2]float64, echoLen), make([][2]float64, flangeLen), newRoom()
	}
	target := math.Min(echoLen-2, 0.75*beat*sampleRate)
	if f.delay == 0 || !f.ringing {
		f.delay = target
	}
	start, tail := f.now, 0.0
	for i := range b {
		t := float64(i+1) / hop
		var amt [4]float64
		for k := range amt {
			amt[k] = start[k] + (want[k]-start[k])*t
		}
		l, r := b[i][0], b[i][1]
		f.lfo += 1 / (beat * sampleRate)
		if amt[2] > 0 {
			l, r = f.flangeAt(l, r, amt[2])
		}
		if amt[3] > 0 {
			l, r = f.phase(l, r, amt[3])
		}

		f.delay += (target - f.delay) * 0.0005
		p := float64(f.at) - f.delay
		if p < 0 {
			p += echoLen
		}
		k := int(p)
		m, k2 := p-float64(k), (k+1)%echoLen
		el := f.line[k%echoLen][0]*(1-m) + f.line[k2][0]*m
		er := f.line[k%echoLen][1]*(1-m) + f.line[k2][1]*m
		// Each repeat loses some highs and lows, and swaps sides.
		in := [2]float64{l*amt[0] + 0.55*er, r*amt[0] + 0.55*el}
		for c := range in {
			f.damp[c] += 0.45 * (in[c] - f.damp[c])
			f.rumble[c] += 0.025 * (f.damp[c] - f.rumble[c])
			f.line[f.at][c] = f.damp[c] - f.rumble[c]
		}
		f.at = (f.at + 1) % echoLen
		rl, rr := f.room.run((l + r) * amt[1])
		b[i][0], b[i][1] = l+0.7*el+rl, r+0.7*er+rr
		tail = math.Max(tail, math.Max(math.Abs(el)+math.Abs(rl), math.Abs(er)+math.Abs(rr)))
	}
	f.now = want
	// Something fed the echo within the last repeat, or can still be heard.
	f.ringing = tail > 1e-4 || want[0] > 0 || want[1] > 0 || f.ringing && f.held(target)
}

// held reports whether the echo memory still has sound on its way out.
func (f *effects) held(delay float64) bool {
	for i := 1; i < int(delay); i += 64 {
		v := f.line[(f.at-i+echoLen)%echoLen]
		if math.Abs(v[0])+math.Abs(v[1]) > 1e-4 {
			return true
		}
	}
	return false
}

// flangeAt mixes in a copy delayed by 0.7 to 6 ms, sweeping every 8 beats.
func (f *effects) flangeAt(l, r, amt float64) (float64, float64) {
	in, out := [2]float64{l, r}, [2]float64{}
	for c := range in {
		d := (0.0007 + 0.0053*(0.5-0.5*math.Cos(2*math.Pi*(f.lfo/8+float64(c)*0.1)))) * sampleRate
		p := float64(f.fat) - d + flangeLen
		k := int(p)
		m := p - float64(k)
		wet := f.flange[k%flangeLen][c]*(1-m) + f.flange[(k+1)%flangeLen][c]*m
		f.flange[f.fat][c] = in[c] + 0.6*amt*wet
		out[c] = (in[c] + amt*wet) / (1 + 0.5*amt)
	}
	f.fat = (f.fat + 1) % flangeLen
	return out[0], out[1]
}

// phase runs six all-pass stages whose notches travel from 250 Hz to 4 kHz every 4 beats.
func (f *effects) phase(l, r, amt float64) (float64, float64) {
	w := math.Pi * 250 * math.Exp2(4*(0.5-0.5*math.Cos(2*math.Pi*f.lfo/4))) / sampleRate
	a := (w - 1) / (w + 1) // tan(w) is close to w this low
	in, out := [2]float64{l, r}, [2]float64{}
	for c := range in {
		x := in[c] + 0.4*amt*f.last[c]
		for s := range f.stages[c] {
			y := a*x + f.stages[c][s]
			f.stages[c][s] = x - a*y
			x = y
		}
		f.last[c] = x
		out[c] = (in[c] + amt*x) / (1 + 0.5*amt)
	}
	return out[0], out[1]
}

// room is the classic Freeverb: eight damped combs into four all-passes per side.
type room struct {
	combs [2][8]comb1
	alls  [2][4]allpass1
}

type comb1 struct {
	buf []float64
	at  int
	low float64
}
type allpass1 struct {
	buf []float64
	at  int
}

func newRoom() *room {
	r := &room{}
	for side := range r.combs {
		for i, n := range []int{1116, 1188, 1277, 1356, 1422, 1491, 1557, 1617} {
			r.combs[side][i].buf = make([]float64, n+23*side)
		}
		for i, n := range []int{556, 441, 341, 225} {
			r.alls[side][i].buf = make([]float64, n+23*side)
		}
	}
	return r
}

func (r *room) run(in float64) (float64, float64) {
	var out [2]float64
	in *= 0.03
	for side := range out {
		x := 0.0
		for i := range r.combs[side] {
			c := &r.combs[side][i]
			y := c.buf[c.at]
			c.low = y*0.75 + c.low*0.25
			c.buf[c.at] = in + c.low*0.86
			c.at = (c.at + 1) % len(c.buf)
			x += y
		}
		for i := range r.alls[side] {
			a := &r.alls[side][i]
			y := a.buf[a.at]
			a.buf[a.at] = x + y*0.5
			a.at = (a.at + 1) % len(a.buf)
			x = y - x
		}
		out[side] = x
	}
	return out[0], out[1]
}
