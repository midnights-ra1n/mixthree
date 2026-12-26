package main

import (
	"math"
	"testing"
)

func testTrack(id string, bpm, offset float64, key, bars int) (*Track, []int16) {
	pcm := synth(bpm, offset, bars, []float64{220 * math.Pow(2, float64(key)/12)})
	t := &Track{ID: id, Title: id}
	t.Analysis = Analysis{Duration: float64(len(pcm)/2) / sampleRate, BPM: bpm, Offset: offset, Key: key, Gain: 1, Energy: 0.5}
	for i := 0; i < bars; i++ {
		b := Bar{Energy: 0.9, Low: 0.9}
		if i > 16 && i < bars-20 {
			b.Vocal = 0.8
		}
		if i < 8 {
			b.Energy = 0.5
		}
		t.Bars = append(t.Bars, b)
	}
	return t, pcm
}

func TestSetPlaysThroughInTimeOnFourDecks(t *testing.T) {
	pcm := map[string][]int16{}
	var tracks []*Track
	for _, c := range []struct {
		id  string
		bpm float64
		key int
	}{{"a", 124, 0}, {"b", 127, 0}, {"c", 126, 7}, {"d", 126, 7}, {"e", 90, 7}} {
		tr, p := testTrack(c.id, c.bpm, 0.2, c.key, 72)
		tracks, pcm[c.id] = append(tracks, tr), p
	}
	items := planSet(tracks, nil, true, nil)
	if items[0].Next.Layer == nil {
		t.Error("compatible tracks should get a third-deck layer")
	}
	if got := items[3].Next.Style; got != styleCut {
		t.Errorf("126 to 90 BPM planned as %s", got)
	}
	for _, it := range items[:4] {
		t.Logf("%s: %+v layer %v", it.ID, it.Next.Plan, it.Next.Layer != nil)
	}
	e := newEngine()
	e.start(items, 0, 4)
	seen, most, overlaps, worst := map[string]bool{}, 0, 0, 0.0
	for i := 0; i < 60*20*sampleRate/hop && e.auto; i++ {
		for _, w := range e.wants() {
			e.decks[w.Deck].load(w.Track, pcm[w.Track.ID])
		}
		e.render()
		playing := 0
		for _, d := range e.decks {
			if d.playing {
				playing++
			}
		}
		most = max(most, playing)
		if e.auto && e.started {
			seen[e.items[e.cur].ID] = true
		}
		if e.tr != nil && e.bRolled {
			a, b := e.decks[e.curDeck], e.decks[e.deckFor(1)]
			phase := func(d *Deck) float64 { return (d.pos/sampleRate - d.track.Offset) * d.track.BPM / 60 }
			ms := math.Abs(math.Remainder(phase(a)-phase(b), 1)) * 60 / a.track.BPM * 1000
			worst = math.Max(worst, ms)
			overlaps++
		}
	}
	if len(seen) != 5 || e.auto {
		t.Errorf("set did not finish: played %v", seen)
	}
	if most != 3 {
		t.Errorf("%d decks at once, want 3", most)
	}
	if overlaps == 0 || worst > 1 {
		t.Errorf("decks drift by %.2f ms", worst)
	}
	t.Logf("beat error during overlaps: %.4f ms", worst)
}

func TestStretchKeepsPitchAndTempo(t *testing.T) {
	n := 20 * sampleRate
	pcm := make([]int16, 2*n)
	for i := 0; i < n; i++ {
		v := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/sampleRate))
		pcm[2*i], pcm[2*i+1] = v, v
	}
	d := newDeck()
	d.load(&Track{Analysis: Analysis{Gain: 1, BPM: 120}}, pcm)
	d.playing, d.rate = true, 1.06
	crossings, frames, last := 0, 0, 0.0
	for k := 0; k < 400; k++ {
		var b [hop][2]float64
		d.render(&b)
		for _, f := range b {
			if last <= 0 && f[0] > 0 {
				crossings++
			}
			last = f[0]
			frames++
		}
	}
	if hz := float64(crossings) * sampleRate / float64(frames); math.Abs(hz-440) > 2 {
		t.Errorf("pitch moved to %.1f Hz", hz)
	}
	if want := float64(frames) * 1.06; math.Abs(d.pos-want) > 1 {
		t.Errorf("read %.0f frames, want %.0f", d.pos, want)
	}
}

func TestLoopRepeatsThenLetsGo(t *testing.T) {
	d := newDeck()
	d.load(&Track{Analysis: Analysis{Gain: 1, BPM: 120}}, make([]int16, 2*20*sampleRate))
	d.seek(2)
	d.playing = true
	d.loop(2, 2, 2) // three passes
	for k := 0; k < 8*sampleRate/hop; k++ {
		d.render(new([hop][2]float64))
	}
	if sec := d.pos / sampleRate; d.looping || math.Abs(sec-6) > 0.05 {
		t.Errorf("after 8 s: at %.2f s, looping %v; want 6 s, released", sec, d.looping)
	}
}
