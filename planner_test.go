package main

import (
	"net/http"
	"net/http/httptest"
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
	tr, ok := planTransition(a, b, nil, 0, nil)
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
	if tr, _ = planTransition(a, b, nil, 0, &want); tr.Plan != want || !tr.Edited {
		t.Errorf("edit ignored: %+v", tr.Plan)
	}
	bad := Plan{Style: styleBlend, Bars: 16, AOut: 9999}
	if tr, _ = planTransition(a, b, nil, 0, &bad); tr.Edited {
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
