package main

import (
	"encoding/binary"
	"math"
	"slices"
	"sync"
)

// Engine owns four decks and, when a set runs, performs its transitions.
// Everything is timed in rendered frames, so an offline render and live playback are identical.
type Engine struct {
	mu     sync.Mutex
	decks  [4]*Deck
	volume float64
	paused bool
	out    []byte // rendered but not yet read
	block  [hop][2]float64

	auto    bool
	items   []SetItem
	cur     int
	curDeck int
	n       int // decks used by the set, 2 or 4
	started bool
	tr      *Transition // running transition
	layer   *Layer
	elapsed float64 // frames since it began
	length  float64
	bRolled bool
	pending []SetItem // set edited during a transition
	preview bool      // only play the surroundings of each transition
	heard   float64   // frames played since the last transition
}

func newEngine() *Engine {
	e := &Engine{volume: 0.9, n: 4}
	for i := range e.decks {
		e.decks[i] = newDeck()
	}
	return e
}

// Read implements io.Reader for the audio output: 32-bit float stereo.
func (e *Engine) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		if len(e.out) == 0 {
			e.render()
		}
		c := copy(p[n:], e.out)
		e.out = e.out[c:]
		n += c
	}
	return n, nil
}

func (e *Engine) render() {
	e.mu.Lock()
	e.block = [hop][2]float64{}
	if !e.paused {
		if e.auto {
			e.conduct()
		}
		for _, d := range e.decks {
			d.render(&e.block)
		}
	}
	vol := e.volume
	e.mu.Unlock()
	buf := make([]byte, hop*8)
	for i, f := range e.block {
		binary.LittleEndian.PutUint32(buf[i*8:], math.Float32bits(float32(limit(f[0]*vol))))
		binary.LittleEndian.PutUint32(buf[i*8+4:], math.Float32bits(float32(limit(f[1]*vol))))
	}
	e.out = buf
}

// limit is transparent below 0.7 and rounds peaks off smoothly up to 1.
func limit(x float64) float64 {
	if a := math.Abs(x); a > 0.7 {
		return math.Copysign(0.7+0.3*math.Tanh((a-0.7)/0.3), x)
	}
	return x
}

func smooth(x float64) float64 { x = clamp01(x); return x * x * (3 - 2*x) }

const previewTail = 8 * sampleRate // what a preview plays after a transition

func (e *Engine) deckFor(ahead int) int { return (e.curDeck + ahead) % e.n }

// ready returns the deck holding the item `ahead` places after the current one.
func (e *Engine) ready(ahead int) *Deck {
	if ahead >= e.n || e.cur+ahead >= len(e.items) {
		return nil
	}
	d := e.decks[e.deckFor(ahead)]
	if d.track == nil || d.track.ID != e.items[e.cur+ahead].ID {
		return nil
	}
	return d
}

// conduct runs once per block, before the decks render.
func (e *Engine) conduct() {
	a := e.ready(0)
	if a == nil {
		return
	}
	if !e.started {
		a.release()
		a.rate, a.playing, e.started = 1, true, true
		e.heard = previewTail // nothing to hear before the first transition
	}
	if e.tr != nil {
		e.perform(a)
		return
	}
	e.heard += hop
	if e.preview && e.heard >= previewTail {
		if e.cur+1 >= len(e.items) {
			e.stop()
			a.playing = false
			return
		}
		if tr := e.items[e.cur].Next; tr != nil && a.pos < (tr.AStart-9)*sampleRate {
			a.seek(tr.AStart - 8)
			a.rate = 1
		}
	}
	if a.rate != 1 { // drift back to the track's own tempo, over about 10 s
		if step := 0.0002; math.Abs(a.rate-1) <= step {
			a.rate = 1
		} else {
			a.rate -= math.Copysign(step, a.rate-1)
		}
	}
	if e.cur+1 >= len(e.items) {
		if !a.playing {
			e.stop()
		}
		return
	}
	b, tr := e.ready(1), e.items[e.cur].Next
	if !a.playing || tr == nil {
		if !a.playing && b != nil { // ran to the end: just start the next one
			e.handOver(b, tr)
		}
		return
	}
	start, bar := tr.AStart*sampleRate, a.track.barDur()*sampleRate
	late := a.pos - start
	if late < 0 {
		return
	}
	if late > 2*hop*a.rate || b == nil {
		// Jumped past the mark, or the next track is still loading: wait for a coming bar.
		moved := *tr
		k := math.Ceil((late+hop)/bar) * bar / sampleRate
		moved.AStart += k
		moved.ALoopStart += k
		e.items[e.cur].Next = &moved
		return
	}
	e.begin(a, b, tr, late)
}

func (e *Engine) begin(a, b *Deck, tr *Transition, late float64) {
	e.tr, e.bRolled = tr, false
	e.elapsed = late / a.rate
	e.length = tr.Seconds * sampleRate / a.rate
	if tr.ALoopLen > 0 {
		a.loop(tr.ALoopStart, tr.ALoopLen, -1)
	}
	b.playing, b.looping = false, false
	b.rate = tr.Rate * a.rate
	if tr.Style != styleCut {
		b.seek(tr.BStart)
		b.pos += late / a.rate * b.rate
		if tr.BLoopTimes > 1 {
			b.loop(tr.BStart, tr.BLoopLen, tr.BLoopTimes-1)
		}
		b.autoVol, b.autoLow, b.playing, e.bRolled = 0, 0, true, true
	}
	e.layer = nil
	if c := e.ready(2); tr.Layer != nil && c != nil && c.track.ID == tr.Layer.Track {
		e.layer = tr.Layer
		c.seek(tr.Layer.Start)
		c.rate = tr.Layer.Rate * a.rate
		c.pos += late / a.rate * c.rate
		c.loop(tr.Layer.Start, tr.Layer.Len, -1)
		c.autoVol, c.autoLow, c.autoFilter, c.playing = 0, 0, 0.45, true
	}
	e.perform(a)
}

// perform moves the faders for the block about to be rendered.
func (e *Engine) perform(a *Deck) {
	b := e.decks[e.deckFor(1)]
	x := e.elapsed / e.length
	beat := 1 / float64(4*e.tr.Bars)
	if x >= 1 {
		e.handOver(b, e.tr)
		return
	}
	swap := smooth((x-0.5)/beat + 0.5)
	switch e.tr.Style {
	case styleBlend:
		a.autoVol, a.autoLow = 1-smooth((x-0.6)/0.4), 1-swap
		b.autoVol, b.autoLow = smooth(x/0.4), swap
		a.autoEcho = 0.35 * smooth((x-0.85)/0.15)
	case styleFilter:
		a.autoVol, a.autoLow, a.autoFilter = 1-smooth((x-0.5)/0.5), 1-swap, 0.8*x
		b.autoVol, b.autoLow = smooth(x/0.5), swap
		a.autoEcho = 0.45 * smooth((x-0.7)/0.3)
	case styleCut: // its echo carries over the start of the next track
		a.autoVol, a.autoFilter = 1-0.5*x, 0.9*x
		a.autoEcho = 0.7 * smooth((x-0.4)/0.5)
	}
	if e.tr.Duck { // one voice in front at a time
		a.autoMid, b.autoMid = 1-0.45*swap, 0.55+0.45*swap
	}
	if e.layer != nil {
		c := e.decks[e.deckFor(2)]
		c.autoVol = 0.5 * math.Min(smooth(x/0.25), smooth((1-x)/0.25))
	}
	e.elapsed += hop
}

func (e *Engine) handOver(b *Deck, tr *Transition) {
	a := e.decks[e.curDeck]
	a.playing, a.looping = false, false
	a.release()
	if e.layer != nil {
		c := e.decks[e.deckFor(2)]
		c.playing, c.looping = false, false
		c.release()
	}
	b.release()
	if e.tr == nil || !e.bRolled {
		b.looping, b.rate = false, 1
		if tr != nil {
			b.seek(tr.BStart)
		}
		b.playing = true
	}
	e.tr, e.layer, e.heard = nil, nil, 0
	e.curDeck = e.deckFor(1)
	e.cur++
	e.adopt()
}

func (e *Engine) stop() {
	e.auto, e.tr, e.layer, e.started, e.pending = false, nil, nil, false, nil
	for _, d := range e.decks {
		d.release()
	}
}

type want struct {
	Deck  int
	Track *Track
}

// wants lists the tracks the set needs that are not on their deck yet, most urgent first.
func (e *Engine) wants() []want {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []want
	if !e.auto {
		return nil
	}
	for k := 0; k < e.n && e.cur+k < len(e.items); k++ {
		if d := e.deckFor(k); e.ready(k) == nil && !e.decks[d].playing {
			out = append(out, want{d, e.items[e.cur+k].Track})
		}
	}
	return out
}

func (e *Engine) start(items []SetItem, index, decks int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stop()
	for _, d := range e.decks {
		d.playing, d.looping = false, false
	}
	e.items, e.cur, e.curDeck, e.n = items, index, 0, decks
	e.auto, e.paused, e.preview = true, false, false
	if d := e.ready(0); d != nil {
		d.seek(d.track.Offset)
	}
}

// replan swaps the set while it plays, keeping the current track in place.
func (e *Engine) replan(items []SetItem) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.auto {
		return
	}
	e.pending = items
	if e.tr == nil {
		e.adopt()
	}
}

// adopt switches to the pending set; during a transition that waits until it is over.
func (e *Engine) adopt() {
	if e.pending == nil {
		return
	}
	now := e.items[e.cur]
	i := slices.IndexFunc(e.pending, func(it SetItem) bool { return it.ID == now.ID })
	if i < 0 { // taken out while on air: let it finish, then play the new set
		now.Next = nil
		e.pending, i = append([]SetItem{now}, e.pending...), 0
	}
	e.items, e.cur, e.pending = e.pending, i, nil
}

// skip drops a track that cannot be read from the running set.
func (e *Engine) skip(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.items {
		if e.items[i].ID != id {
			continue
		}
		if i > e.cur { // replan already gave the remaining tracks new transitions
			e.items = append(e.items[:i:i], e.items[i+1:]...)
		} else if e.cur+1 < len(e.items) {
			e.cur++
			e.started = false
		} else {
			e.stop()
		}
		return
	}
}

// mixNow brings the next transition forward to the coming bar.
func (e *Engine) mixNow() {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.ready(0)
	if !e.auto || e.tr != nil || d == nil || e.items[e.cur].Next == nil {
		return
	}
	moved, bar := *e.items[e.cur].Next, d.track.barDur()
	at := d.track.Offset + math.Ceil((d.pos/sampleRate-d.track.Offset)/bar+0.05)*bar
	moved.ALoopStart += at - moved.AStart
	moved.AStart = at
	e.items[e.cur].Next = &moved
}
