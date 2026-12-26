package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestCamelot(t *testing.T) {
	for key, want := range map[int]string{0: "8B", 7: "9B", 21: "8A", 14: "7A", 16: "9A"} {
		n, minor := camelot(key)
		got := string(rune('0'+n)) + map[bool]string{true: "A", false: "B"}[minor]
		if got != want {
			t.Errorf("key %d = %s, want %s", key, got, want)
		}
	}
	if d := keyDistance(0, 21); d != 1 {
		t.Errorf("C major to A minor = %d", d)
	}
}

func TestOrderGroupsCompatibleTracks(t *testing.T) {
	mk := func(id string, bpm float64, key int) *Track {
		return &Track{ID: id, Analysis: Analysis{BPM: bpm, Key: key, Energy: 0.5}}
	}
	in := []*Track{mk("a", 120, 0), mk("x", 150, 6), mk("b", 121, 7), mk("y", 151, 6), mk("c", 122, 7)}
	got := ""
	for _, tr := range orderTracks(in, true) {
		got += tr.ID
	}
	if got != "abcxy" && got != "abcyx" {
		t.Errorf("order %s", got)
	}
}

func TestPlanAvoidsVoicesAndHonoursEdits(t *testing.T) {
	a, _ := testTrack("a", 124, 0, 0, 72)
	b, _ := testTrack("b", 124, 0, 0, 72)
	tr, ok := planTransition(a, b, nil, 0, nil, nil)
	if !ok {
		t.Fatal("no plan")
	}
	ga, gb := newGrid(a, 1), newGrid(b, 1)
	for j := 0; j < tr.Bars; j++ {
		if ga.bars[tr.aBar(j)].Vocal*gb.bars[tr.bBar(j)].Vocal > 0.2 {
			t.Errorf("voices clash at bar %d of %+v", j, tr.Plan)
		}
	}
	want := Plan{Style: styleFilter, Bars: 4, AOut: 40, BIn: 8, ALoop: 2}
	if tr, _ = planTransition(a, b, nil, 0, &want, nil); tr.Plan != want || !tr.Edited {
		t.Errorf("edit ignored: %+v", tr.Plan)
	}
	bad := Plan{Style: styleBlend, Bars: 16, AOut: 9999}
	if tr, _ = planTransition(a, b, nil, 0, &bad, nil); tr.Edited {
		t.Error("out-of-range edit accepted")
	}
}

func TestLyricsRaiseVocalLevel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("track_name") != "T & T" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		w.Write([]byte(`{"syncedLyrics":"[00:04.00] salut\n[00:06.00]\n[00:08.50][00:12.00] refrain"}`))
	}))
	defer srv.Close()
	lyricsURL = srv.URL
	tr := &Track{Title: "T & T", Artist: "A", Analysis: Analysis{BPM: 120, Bars: make([]Bar, 10)}}
	tr.Lyrics = fetchLyrics(tr)
	tr.applyLyrics()
	if len(tr.Lyrics) != 4 || tr.Bars[1].Vocal != 0 || tr.Bars[2].Vocal != 0.9 || tr.Bars[3].Vocal != 0 {
		t.Errorf("%+v %+v", tr.Lyrics, tr.Bars)
	}
}

func TestLeavesFromChorusToChorusWhenTracksFit(t *testing.T) {
	song := func(id string, key int) *Track {
		tr, _ := testTrack(id, 124, 0, key, 128)
		for i := range tr.Bars {
			tr.Bars[i] = Bar{Energy: 0.7, Low: 0.7, Vocal: 0.3}
			if i%32 >= 24 { // choruses at 24, 56, 88 and 120
				tr.Bars[i] = Bar{Energy: 0.95, Low: 0.95, Vocal: 0.4, Chorus: 1}
			}
		}
		return tr
	}
	tr, ok := planTransition(song("a", 0), song("b", 0), nil, 0, nil, nil)
	if !ok || !tr.Chorus || tr.AOut > 100 || tr.AOut < minPlay {
		t.Errorf("fitting tracks: %+v chorus %v", tr.Plan, tr.Chorus)
	}
	if tr, _ = planTransition(song("a", 0), song("b", 6), nil, 0, nil, nil); tr.Chorus {
		t.Error("clashing keys must not mix chorus on chorus")
	}
}

func TestDoesNotCutTheSinger(t *testing.T) {
	a, _ := testTrack("a", 124, 0, 0, 72)
	b, _ := testTrack("b", 124, 0, 0, 72)
	for i := range a.Bars { // sung throughout, apart from the last four bars
		a.Bars[i].Vocal = 0.9
		if i >= 68 {
			a.Bars[i].Vocal = 0
		}
	}
	tr, ok := planTransition(a, b, nil, 0, nil, nil)
	if !ok {
		t.Fatal("no plan")
	}
	for j := tr.Bars * 3 / 4; j < tr.Bars; j++ {
		if a.Bars[tr.aBar(j)].Vocal > 0 {
			t.Errorf("fades out over the voice at bar %d of %+v", j, tr.Plan)
		}
	}
}

// MIXTHREE_LIB=/path/library.json go test -run RealLibrary -v
func TestRealLibrary(t *testing.T) {
	b, err := os.ReadFile(os.Getenv("MIXTHREE_LIB"))
	if err != nil {
		t.Skip("MIXTHREE_LIB not set")
	}
	var st savedState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	for _, it := range planSet(orderTracks(st.Tracks, false), nil, true, nil) {
		if n := it.Next; n != nil {
			t.Logf("%-32.32s %5.1f %s out %4.0f/%4.0f in %3.0f %+v layer %v chorus %v duck %v", it.Track.Title, it.Track.BPM, map[bool]string{true: "min", false: "maj"}[it.Track.Key >= 12], n.AStart, it.Track.Duration, n.BStart, n.Plan, n.Layer != nil, n.Chorus, n.Duck)
		}
	}
}
