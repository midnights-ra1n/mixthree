package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"testing"
)

func TestCheckHearsMisalignedBeats(t *testing.T) {
	a, pa := testTrack("a", 124, 0.2, 0, 72)
	b, pb := testTrack("b", 127, 0.2, 0, 72)
	run := func(b Track) (Check, *Transition) {
		tr, ok := planTransition(a, &b, nil, 0, nil, nil)
		if !ok {
			t.Fatal("no plan")
		}
		return checkOverlap(a, &b, pa, pb, &tr), &tr
	}
	if c, _ := run(*b); !c.Heard || c.Loose || math.Abs(c.Late) > 0.01 {
		t.Errorf("aligned tracks: %+v", c)
	}
	off := *b
	off.Offset -= 0.025 // grid 25 ms early: its beats will be heard late
	c, tr := run(off)
	if !c.Heard || c.Loose || math.Abs(c.Late-0.025) > 0.01 {
		t.Errorf("25 ms late: %+v", c)
	}
	fixed, _ := planTransition(a, &off, nil, 0, nil, map[string]Check{checkKey(a, &off, tr.Plan): c})
	if again := checkOverlap(a, &off, pa, pb, &fixed); math.Abs(again.Late) > 0.01 {
		t.Errorf("still off after the correction: %+v", again)
	}
	bad := *b
	bad.BPM = 126.6 // wrong tempo: beats slide
	c, tr = run(bad)
	if !c.Loose {
		t.Errorf("sliding beats not noticed: %+v", c)
	}
	if safe, _ := planTransition(a, &bad, nil, 0, nil, map[string]Check{checkKey(a, &bad, tr.Plan): c}); safe.Style != styleCut {
		t.Errorf("sliding tracks still overlap: %s", safe.Style)
	}
}

// MIXTHREE_LIB=/path/library.json go test -run RealChecks -v
func TestRealChecks(t *testing.T) {
	b, err := os.ReadFile(os.Getenv("MIXTHREE_LIB"))
	if err != nil {
		t.Skip("MIXTHREE_LIB not set")
	}
	var st savedState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	tracks := orderTracks(st.Tracks, false)
	for i, it := range planSet(tracks, nil, true, nil) {
		if it.Next == nil || it.Next.Style == styleCut {
			continue
		}
		t.Run(it.Next.To, func(t *testing.T) {
			t.Parallel()
			a, b := tracks[i], tracks[i+1]
			pa, err1 := decode(a.Path)
			pb, err2 := decode(b.Path)
			if err1 != nil || err2 != nil {
				t.Fatal(err1, err2)
			}
			first := checkOverlap(a, b, pa, pb, it.Next)
			line := fmt.Sprintf("%-30.30s > %-30.30s %2d bars: %+.1f ms %+v", a.Title, b.Title, it.Next.Bars, first.Late*1000, first)
			if first.Heard && !first.Loose && math.Abs(first.Late) >= audible {
				fixed := *it.Next
				fixed.BStart += first.Late * fixed.Rate
				line += fmt.Sprintf(" then %+.1f ms", checkOverlap(a, b, pa, pb, &fixed).Late*1000)
			}
			t.Log(line)
		})
	}
}

func TestPreviewVisitsEveryTransitionQuickly(t *testing.T) {
	pcm := map[string][]int16{}
	var tracks []*Track
	for _, id := range []string{"a", "b", "c", "d"} {
		tr, p := testTrack(id, 124, 0.2, 0, 72)
		tracks, pcm[id] = append(tracks, tr), p
	}
	e := newEngine()
	e.start(planSet(tracks, nil, true, nil), 0, 4)
	e.preview = true
	seen, blocks := map[string]bool{}, 0
	for ; blocks < 600*sampleRate/hop && e.auto; blocks++ {
		for _, w := range e.wants() {
			e.decks[w.Deck].load(w.Track, pcm[w.Track.ID])
		}
		e.render()
		if e.tr != nil {
			seen[e.tr.To] = true
		}
	}
	if sec := blocks * hop / sampleRate; len(seen) != 3 || e.auto || sec > 200 {
		t.Errorf("heard %v in %d s, still running %v", seen, sec, e.auto)
	}
}
