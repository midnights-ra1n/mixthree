package main

import (
	"math"
	"math/cmplx"
	"slices"
)

// Bar is what the planner knows about one bar of music. All levels are 0..1 within the track.
type Bar struct {
	Energy float64 `json:"e"`
	Low    float64 `json:"l"`
	Vocal  float64 `json:"v"`
	Chorus float64 `json:"c"` // how much it belongs to the part that keeps coming back
}

type Analysis struct {
	Duration   float64 `json:"duration"`
	BPM        float64 `json:"bpm"`
	Offset     float64 `json:"offset"` // time of the first downbeat, seconds
	Phrase     int     `json:"phrase"` // index (0..7) of the first bar that opens an 8-bar phrase
	Confidence float64 `json:"confidence"`
	Key        int     `json:"key"` // 0..11 = C..B major, 12..23 = C..B minor
	Energy     float64 `json:"energy"`
	Gain       float64 `json:"gain"`
	Bars       []Bar   `json:"bars"`
}

func (a *Analysis) barDur() float64 { return 240 / a.BPM }

// fft is an in-place radix-2 transform; len(x) must be a power of two.
func fft(x []complex128, tw []complex128) {
	n := len(x)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half, step := size/2, n/size
		for s := 0; s < n; s += size {
			for k := 0; k < half; k++ {
				t := tw[k*step] * x[s+k+half]
				x[s+k+half] = x[s+k] - t
				x[s+k] += t
			}
		}
	}
}

func twiddles(n int) []complex128 {
	tw := make([]complex128, n/2)
	for i := range tw {
		tw[i] = cmplx.Rect(1, -2*math.Pi*float64(i)/float64(n))
	}
	return tw
}

// spectra calls fn with the Hann-windowed magnitude spectrum of each frame.
func spectra(x []float64, n, hop int, fn func(i int, mag []float64)) {
	tw, win := twiddles(n), make([]float64, n)
	for i := range win {
		win[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n))
	}
	buf, mag := make([]complex128, n), make([]float64, n/2)
	for i := 0; i*hop+n <= len(x); i++ {
		for k := range buf {
			buf[k] = complex(x[i*hop+k]*win[k], 0)
		}
		fft(buf, tw)
		for k := range mag {
			mag[k] = cmplx.Abs(buf[k]) / float64(n)
		}
		fn(i, mag)
	}
}

func halve(x []float64) []float64 {
	y := make([]float64, len(x)/2)
	for i := range y {
		y[i] = (x[2*i] + x[2*i+1]) / 2
	}
	return y
}

const (
	onsetN, onsetHop = 1024, 128
	onsetSR          = sampleRate / 2
	onsetFPS         = float64(onsetSR) / onsetHop
	nBands           = 24
)

type onsets struct {
	flux, low []float64         // attack strength, all bands / bass only
	punch     []float64         // attacks of kick, bass and snare, without the hi-hats
	bands     [][nBands]float64 // log energy
}

func detectOnsets(x []float64) onsets {
	var o onsets
	edges := [nBands + 1]int{}
	for i := range edges { // log-spaced from 1 to 511
		edges[i] = max(i+1, int(math.Pow(511, float64(i)/nBands)))
	}
	prev := make([]float64, onsetN/2)
	var body, snare []float64
	spectra(x, onsetN, onsetHop, func(i int, mag []float64) {
		var f, l, m, h float64
		var b [nBands]float64
		for band := 0; band < nBands; band++ {
			for k := edges[band]; k < max(edges[band+1], edges[band]+1) && k < len(mag); k++ {
				v := math.Log1p(1000 * mag[k])
				if d := v - prev[k]; d > 0 {
					f += d
					if k <= 7 {
						l += d
					}
					if k >= 6 && k < 30 { // 130-650 Hz
						m += d
					} else if k >= 30 && k < 120 { // up to 2.6 kHz
						h += d
					}
				}
				prev[k] = v
				b[band] += v
			}
		}
		o.flux, o.low, o.bands = append(o.flux, f), append(o.low, l), append(o.bands, b)
		body, snare = append(body, m), append(snare, h)
	})
	o.flux, o.low = sharpen(o.flux), sharpen(o.low)
	body, snare = sharpen(body), sharpen(snare)
	o.punch = make([]float64, len(o.low))
	for i := range o.punch {
		o.punch[i] = (o.low[i] + body[i] + snare[i]) / 3
	}
	return o
}

// sharpen removes the local average so only attacks stay, then scales to unit mean.
func sharpen(x []float64) []float64 {
	const w = 43 // a quarter of a second
	sum := make([]float64, len(x)+1)
	for i, v := range x {
		sum[i+1] = sum[i] + v
	}
	y, total := make([]float64, len(x)), 0.0
	for i, v := range x {
		a, b := max(0, i-w), min(len(x), i+w)
		y[i] = max(0, v-(sum[b]-sum[a])/float64(b-a))
		total += y[i]
	}
	if total > 0 {
		for i := range y {
			y[i] *= float64(len(y)) / total
		}
	}
	return y
}

// pulse measures how strongly env repeats at bpm, with its first harmonics.
func pulse(env []float64, bpm float64) float64 {
	s := 0.0
	for h := 1.0; h <= 4; h *= 2 {
		rot := cmplx.Rect(1, -2*math.Pi*h*bpm/60/onsetFPS)
		var acc complex128
		ph := complex(1, 0)
		for _, v := range env {
			acc += complex(v, 0) * ph
			ph *= rot
		}
		s += cmplx.Abs(acc)
	}
	return s / float64(len(env))
}

// comb averages env on a regular beat.
func comb(env []float64, phase, period float64) float64 {
	s, n := 0.0, 0.0
	for q := phase; q < float64(len(env)); q += period {
		if q >= 0 {
			s += at(env, q)
			n++
		}
	}
	return s / math.Max(1, n)
}

// bestComb finds the phase between from and to where the beat hits hardest.
func bestComb(env []float64, from, to, period float64) (phase, top float64) {
	top = -1
	for p := from; p < to; p += 0.25 {
		if s := comb(env, p, period); s > top {
			phase, top = p, s
		}
	}
	return
}

func at(x []float64, p float64) float64 {
	i := int(p)
	if i < 0 || i+1 >= len(x) {
		return 0
	}
	f := p - float64(i)
	return x[i]*(1-f) + x[i+1]*f
}

// findTempo returns the tempo, the time of one beat and a 0..1 confidence.
// shortcut: assumes a constant tempo, use a per-beat grid if live-drummed music must beatmatch.
// A positive hint (typed by the user) replaces the search.
func findTempo(o onsets, hint float64) (bpm, phase, conf float64) {
	env := o.flux
	ac := func(lag float64) float64 {
		s, n := 0.0, 0
		for i := 0; float64(i)+lag+1 < float64(len(env)); i += 2 {
			s += env[i] * at(env, float64(i)+lag)
			n++
		}
		if n == 0 {
			return 0
		}
		return s / float64(n)
	}
	base, best := ac(onsetFPS*0.137)+1e-9, -1.0
	bpm = 120
	for b := 62.0; b < 190; b *= 1.006 {
		lag := 60 * onsetFPS / b
		oct := math.Log2(b/122) / 0.75
		s := (ac(lag) + ac(2*lag) + ac(4*lag)) / 3 * math.Exp(-oct*oct/2)
		if s > best {
			best, bpm = s, b
		}
	}
	conf = math.Min(1, math.Max(0, (best/base-1)/2))
	refine := func(b float64, spans ...[2]float64) (float64, float64) {
		top := -1.0
		for _, r := range spans {
			center := b
			top = -1
			for c := center - r[0]; c <= center+r[0]; c += r[1] {
				if s := pulse(env, c); s > top {
					top, b = s, c
				}
			}
		}
		return b, top
	}
	// Autocorrelation also peaks at 2/3 or 3/4 of the real tempo: keep the ratio whose beats hit hardest.
	guess, top, ratios := bpm, -1.0, []float64{1, 1.5, 2. / 3, 4. / 3, 0.75}
	if hint > 0 {
		guess, bpm, conf, ratios = hint, hint, 1, ratios[:1]
	}
	for _, m := range ratios {
		c := guess * m
		if c < 62 || c > 190 {
			continue
		}
		oct := math.Log2(c/122) / 0.75
		b, _ := refine(c, [2]float64{1.5, 0.1}, [2]float64{0.12, 0.005})
		_, hit := bestComb(o.punch, 0, 60*onsetFPS/b, 60*onsetFPS/b)
		// Every other beat hits just as hard: the square root settles for the faster count.
		if hit *= math.Sqrt(b) * math.Exp(-oct*oct/2); hit > top {
			bpm, top = b, hit
		}
	}
	bpm, _ = refine(bpm, [2]float64{0.12, 0.005}, [2]float64{0.008, 0.0005})
	// Most music is made at a whole tempo, but a wrong one would drift: round only if the beats agree.
	if r := math.Round(bpm); math.Abs(bpm-r) < 0.03 && pulse(env, r) > 0.985*pulse(env, bpm) {
		bpm = r
	}
	period := 60 * onsetFPS / bpm
	all := make([]float64, len(env))
	for i := range all {
		all[i] = env[i] + o.low[i]
	}
	phase, _ = bestComb(all, 0, period, period)
	// Off-beat hi-hats or bass can win that vote: the beat is where kick and snare strike.
	near := period / 10
	_, on := bestComb(o.punch, phase-near, phase+near, period)
	if _, off := bestComb(o.punch, phase+period/2-near, phase+period/2+near, period); off > on {
		phase, _ = bestComb(all, phase+period/2-near, phase+period/2+near, period)
	}
	phase = math.Mod(phase+period, period)
	return bpm, phase, conf
}

// boundaries scores each unit by how much the sound differs before and after it.
func boundaries(units [][nBands]float64, w int) []float64 {
	out := make([]float64, len(units))
	for i := w; i+w <= len(units); i++ {
		for b := 0; b < nBands; b++ {
			var before, after float64
			for k := 0; k < w; k++ {
				before += units[i-1-k][b]
				after += units[i+k][b]
			}
			out[i] += math.Abs(after-before) / float64(w)
		}
	}
	return out
}

func bestPhase(score []float64, mod int) int {
	sums := make([]float64, mod)
	for i, v := range score {
		sums[i%mod] += v
	}
	return slices.Index(sums, slices.Max(sums))
}

func pool(bands [][nBands]float64, start, size float64) [][nBands]float64 {
	var out [][nBands]float64
	for p := start; p+size <= float64(len(bands)); p += size {
		var m [nBands]float64
		a, b := int(p), int(p+size)
		for i := a; i < b; i++ {
			for k := range m {
				m[k] += bands[i][k] / float64(b-a)
			}
		}
		out = append(out, m)
	}
	return out
}

var (
	majorProfile = [12]float64{6.35, 2.23, 3.48, 2.33, 4.38, 4.09, 2.52, 5.19, 2.39, 3.66, 2.29, 2.88}
	minorProfile = [12]float64{6.33, 2.68, 3.52, 5.38, 2.60, 3.53, 2.54, 4.75, 3.98, 2.69, 3.34, 3.17}
)

func findKey(x []float64, sr float64) int {
	const n = 8192
	var chroma [12]float64
	spectra(x, n, n/2, func(_ int, mag []float64) {
		var c [12]float64
		total := 0.0
		for k := int(65 * n / sr); k < int(1600*n/sr); k++ {
			if mag[k] > mag[k-1] && mag[k] >= mag[k+1] {
				midi := 69 + 12*math.Log2(float64(k)*sr/n/440)
				v := math.Sqrt(mag[k])
				c[(int(math.Round(midi))%12+12)%12] += v
				total += v
			}
		}
		if total > 1e-6 {
			for i := range c {
				chroma[i] += c[i] / total
			}
		}
	})
	best, key := math.Inf(-1), 0
	for k := 0; k < 24; k++ {
		prof := majorProfile
		if k >= 12 {
			prof = minorProfile
		}
		if r := correlate(chroma, prof, k%12); r > best {
			best, key = r, k
		}
	}
	return key
}

func correlate(c, p [12]float64, root int) float64 {
	var mc, mp float64
	for i := range c {
		mc += c[i] / 12
		mp += p[i] / 12
	}
	var num, dc, dp float64
	for i := range c {
		a, b := c[(i+root)%12]-mc, p[i]-mp
		num += a * b
		dc += a * a
		dp += b * b
	}
	return num / math.Sqrt(dc*dp+1e-12)
}

func quantile(x []float64, q float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(x))
	return s[int(q*float64(len(s)-1))]
}

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }

const waveRate = 150 // waveform columns per second, 3 bytes each: bass, mids, highs

func analyze(pcm []int16, vocals []span, hint float64) (Analysis, []byte) {
	mono := make([]float64, len(pcm)/2)
	for i := range mono {
		mono[i] = (float64(pcm[2*i]) + float64(pcm[2*i+1])) / 65536
	}
	a := Analysis{Duration: float64(len(mono)) / sampleRate}
	half := halve(mono)
	o := detectOnsets(half)
	bpm, phase, conf := findTempo(o, hint)
	a.BPM, a.Confidence = bpm, conf

	beat := 60 * onsetFPS / bpm
	beats := pool(o.bands, phase, beat)
	nov, hits := boundaries(beats, 4), make([]float64, len(beats))
	meanNov, meanHit := 1e-9, 1e-9
	for i := range nov {
		hits[i] = at(o.low, phase+float64(i)*beat)
		meanNov += nov[i] / float64(len(nov))
		meanHit += hits[i] / float64(len(nov))
	}
	for i := range nov { // squared: the few big section changes say more than many small ones
		nov[i] = nov[i]/meanNov*nov[i]/meanNov + 0.3*hits[i]/meanHit
	}
	if len(nov) > 0 {
		phase += float64(bestPhase(nov, 4)) * beat
	}
	if bars := pool(o.bands, phase, 4*beat); len(bars) > 16 {
		a.Phrase = bestPhase(boundaries(bars, 4), 8)
	}
	// An attack peaks in the flux when it reaches the steep part of the window, before its centre.
	a.Offset = math.Max(0, (phase*onsetHop+onsetN*0.78)/onsetSR)

	a.Key = findKey(halve(half), sampleRate/4)

	low, mid := split(mono)
	n := int((a.Duration - a.Offset) / a.barDur())
	var rms, bass []float64
	for i := 0; i < n; i++ {
		s := int((a.Offset + float64(i)*a.barDur()) * sampleRate)
		e := min(len(mono), s+int(a.barDur()*sampleRate))
		rms = append(rms, level(mono[s:e]))
		bass = append(bass, level(low[s:e]))
	}
	loud, topBass := quantile(rms, 0.9)+1e-9, quantile(bass, 0.9)+1e-9
	for i := range rms {
		t := a.Offset + float64(i)*a.barDur()
		a.Bars = append(a.Bars, Bar{round3(clamp01(rms[i] / loud)), round3(clamp01(bass[i] / topBass)), round3(vocalLevel(vocals, t, t+a.barDur())), 0})
	}
	markChorus(a.Bars, pool(o.bands, phase, beat))
	a.Gain = 1
	if loud > 1e-6 {
		a.Gain = math.Max(0.35, math.Min(2.5, 0.2/loud))
	}
	attacks := 0
	for i := 1; i+1 < len(o.flux); i++ {
		if o.flux[i] > 3 && o.flux[i] > o.flux[i-1] && o.flux[i] >= o.flux[i+1] {
			attacks++
		}
	}
	db := 20 * math.Log10(loud)
	a.Energy = round3(0.45*clamp01((db+22)/14) + 0.3*clamp01(float64(attacks)/a.Duration/7) + 0.25*clamp01((bpm-70)/80))
	return a, waveform(mono, low, mid)
}

// markChorus looks for the loud, sung passages that come back several times.
func markChorus(bars []Bar, beats [][nBands]float64) {
	const span = 8
	n := min(len(bars), len(beats)/4)
	if n < 4*span {
		return
	}
	feat := make([][]float64, n) // a bar is the shape of its four beats, level removed
	for i := range feat {
		for _, b := range beats[i*4 : i*4+4] {
			feat[i] = append(feat[i], b[:]...)
		}
	}
	for k := range feat[0] { // what never changes in the track says nothing
		m := 0.0
		for i := range feat {
			m += feat[i][k] / float64(n)
		}
		for i := range feat {
			feat[i][k] -= m
		}
	}
	for i := range feat {
		l := 1e-9
		for _, v := range feat[i] {
			l += v * v
		}
		for k := range feat[i] {
			feat[i][k] /= math.Sqrt(l)
		}
	}
	back := make([]float64, n-span+1) // likeness of the 8 bars starting here to their best two returns
	for i := range back {
		var best [2]float64
		for j := range back {
			if j > i-span && j < i+span {
				continue
			}
			s := 0.0
			for k := 0; k < span; k++ {
				for f, v := range feat[i+k] {
					s += v * feat[j+k][f] / span
				}
			}
			if s > best[0] {
				best[0], best[1] = s, best[0]
			} else if s > best[1] {
				best[1] = s
			}
		}
		back[i] = best[0] + best[1]
	}
	score := make([]float64, n)
	for i, b := range back {
		s := b * mean(bars, i, i+span, func(b Bar) float64 { return b.Energy * b.Energy * (0.35 + b.Vocal) })
		for k := i; k < i+span; k++ {
			score[k] = math.Max(score[k], s)
		}
	}
	lo, hi := quantile(score, 0.5), quantile(score, 0.95)
	for i, s := range score {
		bars[i].Chorus = round3(clamp01((s - lo) / (hi - lo + 1e-9)))
	}
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

func level(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v * v
	}
	return math.Sqrt(s / float64(max(1, len(x))))
}

// split isolates the bass (<~180 Hz) and everything below ~2.5 kHz with one-pole filters run twice.
func split(x []float64) (low, mid []float64) {
	low, mid = make([]float64, len(x)), make([]float64, len(x))
	kl, km := 1-math.Exp(-2*math.Pi*180/sampleRate), 1-math.Exp(-2*math.Pi*2500/sampleRate)
	var l1, l2, m1, m2 float64
	for i, v := range x {
		l1 += kl * (v - l1)
		l2 += kl * (l1 - l2)
		m1 += km * (v - m1)
		m2 += km * (m1 - m2)
		low[i], mid[i] = l2, m2
	}
	return
}

func waveform(x, low, mid []float64) []byte {
	const step = sampleRate / waveRate
	out := make([]byte, 0, len(x)/step*3)
	for i := 0; i+step <= len(x); i += step {
		var l, m, h float64
		for j := i; j < i+step; j++ {
			l = math.Max(l, math.Abs(low[j]))
			m = math.Max(m, math.Abs(mid[j]-low[j]))
			h = math.Max(h, math.Abs(x[j]-mid[j]))
		}
		for _, v := range []float64{l, m, h} {
			out = append(out, byte(255*math.Min(1, v)))
		}
	}
	return out
}

func vocalLevel(spans []span, from, to float64) float64 {
	sum, weight := 0.0, 0.0
	for _, s := range spans {
		if o := math.Min(to, s.End) - math.Max(from, s.Start); o > 0 {
			sum += s.Level * o
			weight += o
		}
	}
	if weight == 0 {
		return 0
	}
	return sum / weight
}
