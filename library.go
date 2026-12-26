package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dhowden/tag"
)

type Line struct {
	T    float64 `json:"t"`
	Text string  `json:"text"`
}

const analysisVersion = 2 // raise it when analyze changes: older tracks are redone at startup

// Track is never modified once stored: changes replace the pointer, so readers need no lock.
type Track struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Genre  string `json:"genre"`
	Added  int64  `json:"added"`
	Stamp  string `json:"stamp"` // size and mtime of the analysed file
	Analysis
	Lyrics  []Line `json:"lyrics,omitempty"`
	Version int    `json:"version"` // of the analysis
	Fixed   bool   `json:"fixed"`   // the user set the beat grid: never move it
}

type savedState struct {
	Tracks   []*Track        `json:"tracks"`
	Set      []string        `json:"set"`
	Edits    map[string]Plan `json:"edits"`
	Settings Settings        `json:"settings"`
}

type Settings struct {
	Decks        int    `json:"decks"`
	OnlineLyrics bool   `json:"onlineLyrics"`
	Theme        string `json:"theme"` // "light", "dark", or empty to follow macOS
}

type Progress struct {
	Total  int      `json:"total"`
	Done   int      `json:"done"`
	Failed []string `json:"failed"`
}

type Library struct {
	dir      string
	mu       sync.Mutex
	tracks   map[string]*Track
	queued   map[string]bool
	jobs     chan string
	progress Progress
	version  int
	online   bool
	dirty    bool
}

func openLibrary(dir string) (*Library, savedState, error) {
	l := &Library{dir: dir, tracks: map[string]*Track{}, queued: map[string]bool{}, jobs: make(chan string, 100000)}
	var st savedState
	if err := os.MkdirAll(filepath.Join(dir, "waves"), 0o755); err != nil {
		return nil, st, err
	}
	b, err := os.ReadFile(l.file())
	if err == nil {
		err = json.Unmarshal(b, &st)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, st, fmt.Errorf("bibliothèque illisible (%s) : %w", l.file(), err)
	}
	for _, t := range st.Tracks {
		l.tracks[t.ID] = t
	}
	l.online = st.Settings.OnlineLyrics
	for range 4 { // each decoded track takes ~100 MB while it is analysed
		go l.worker()
	}
	return l, st, nil
}

func (l *Library) file() string          { return filepath.Join(l.dir, "library.json") }
func (l *Library) wave(id string) string { return filepath.Join(l.dir, "waves", id) }
func (l *Library) get(id string) *Track  { l.mu.Lock(); defer l.mu.Unlock(); return l.tracks[id] }

func (l *Library) all() []*Track {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]*Track, 0, len(l.tracks))
	for _, t := range l.tracks {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b *Track) int { return strings.Compare(a.Path, b.Path) })
	return out
}

func (l *Library) save(st savedState) error {
	st.Tracks = l.all()
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := l.file() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, l.file())
}

// add walks files and folders and queues every audio file that is new or has changed.
func (l *Library) add(paths []string) int {
	n := 0
	for _, root := range paths {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable folder: keep going with the rest
			}
			if strings.HasPrefix(d.Name(), ".") && p != root {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !audioExts[strings.ToLower(filepath.Ext(p))] {
				return nil
			}
			l.mu.Lock()
			defer l.mu.Unlock()
			if t := l.tracks[trackID(p)]; l.queued[p] || (t != nil && t.Stamp == stamp(p) && t.Version == analysisVersion) {
				return nil
			}
			select {
			case l.jobs <- p:
				if l.progress.Done == l.progress.Total {
					l.progress = Progress{}
				}
				l.queued[p] = true
				l.progress.Total++
				n++
			default: // queue full: importing the folder again picks up the rest
			}
			return nil
		})
	}
	return n
}

func trackID(path string) string {
	h := sha1.Sum([]byte(path))
	return hex.EncodeToString(h[:8])
}

func stamp(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d-%d", st.Size(), st.ModTime().Unix())
}

func (l *Library) worker() {
	for p := range l.jobs {
		t, err := l.scan(p, l.get(trackID(p)), 0)
		l.mu.Lock()
		if err != nil {
			l.progress.Failed = append(l.progress.Failed, filepath.Base(p)+" : "+err.Error())
		} else {
			l.put(t)
		}
		delete(l.queued, p)
		l.progress.Done++
		idle := l.progress.Done == l.progress.Total
		l.mu.Unlock()
		if idle {
			debug.FreeOSMemory() // a big import leaves gigabytes behind
		}
	}
}

// put stores a track; the caller holds the lock.
func (l *Library) put(t *Track) {
	l.tracks[t.ID] = t
	l.version++
	l.dirty = true
}

// scan analyses a file, keeping what the user had set on its previous version.
func (l *Library) scan(path string, old *Track, hint float64) (t *Track, err error) {
	defer func() { // a malformed file must not take the app down
		if r := recover(); r != nil {
			err = fmt.Errorf("fichier illisible (%v)", r)
		}
	}()
	t = &Track{ID: trackID(path), Path: path, Added: time.Now().Unix(), Stamp: stamp(path), Version: analysisVersion, Fixed: hint > 0}
	keep := old != nil && old.Fixed && hint == 0
	if keep {
		hint, t.Fixed = old.BPM, true
	}
	pcm, err := decode(path)
	if err != nil {
		return nil, err
	}
	if len(pcm) < 20*2*sampleRate {
		return nil, errors.New("moins de 20 secondes")
	}
	t.readTags()
	var wave []byte
	t.Analysis, wave = analyze(pcm, detectVocals(path), hint)
	if keep {
		t.BPM = old.BPM
		t.Offset = old.Offset
	}
	if old != nil {
		t.Added = old.Added
		if len(t.Lyrics) == 0 {
			t.Lyrics = old.Lyrics
		}
	}
	if err := os.WriteFile(l.wave(t.ID), wave, 0o644); err != nil {
		return nil, err
	}
	l.mu.Lock()
	online := l.online
	l.mu.Unlock()
	if len(t.Lyrics) == 0 && online {
		t.Lyrics = fetchLyrics(t)
	}
	t.applyLyrics()
	return t, nil
}

func (t *Track) readTags() {
	name := strings.TrimSuffix(filepath.Base(t.Path), filepath.Ext(t.Path))
	if a, b, ok := strings.Cut(name, " - "); ok {
		t.Artist, t.Title = strings.TrimSpace(a), strings.TrimSpace(b)
	} else {
		t.Title = name
	}
	if b, err := os.ReadFile(strings.TrimSuffix(t.Path, filepath.Ext(t.Path)) + ".lrc"); err == nil {
		t.Lyrics = parseLRC(string(b))
	}
	m := tags(t.Path)
	if m == nil {
		return
	}
	for _, f := range []struct {
		dst *string
		v   string
	}{{&t.Title, m.Title()}, {&t.Artist, m.Artist()}, {&t.Album, m.Album()}, {&t.Genre, m.Genre()}} {
		if v := strings.TrimSpace(f.v); v != "" {
			*f.dst = v
		}
	}
	if len(t.Lyrics) == 0 {
		t.Lyrics = parseLRC(m.Lyrics())
	}
}

func tags(path string) tag.Metadata {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	m, err := tag.ReadFrom(f)
	if err != nil {
		return nil
	}
	return m
}

var lrcTime = regexp.MustCompile(`\[(\d+):(\d+(?:\.\d+)?)\]`)

// parseLRC reads time-stamped lyrics; plain text gives nothing because it cannot place the voice.
func parseLRC(s string) []Line {
	var out []Line
	for _, row := range strings.Split(s, "\n") {
		text := strings.TrimSpace(lrcTime.ReplaceAllString(row, ""))
		for _, m := range lrcTime.FindAllStringSubmatch(row, -1) {
			mn, _ := strconv.ParseFloat(m[1], 64)
			sec, _ := strconv.ParseFloat(m[2], 64)
			out = append(out, Line{mn*60 + sec, text})
		}
	}
	slices.SortStableFunc(out, func(a, b Line) int {
		if a.T < b.T {
			return -1
		} else if a.T > b.T {
			return 1
		}
		return 0
	})
	return out
}

// applyLyrics raises the vocal level of every bar covered by a lyric line.
func (t *Track) applyLyrics() {
	var spans []span
	var texts []string
	for i, line := range t.Lyrics {
		if line.Text == "" {
			continue
		}
		end := line.T + 6
		if i+1 < len(t.Lyrics) {
			end = min(end, t.Lyrics[i+1].T)
		}
		spans, texts = append(spans, span{line.T, end, 1}), append(texts, line.Text)
	}
	if len(spans) == 0 {
		return
	}
	// A line sung three times or more is the hook.
	plain := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, s)
	}
	times := map[string]int{}
	for _, line := range t.Lyrics {
		times[plain(line.Text)]++
	}
	for i := range spans {
		if times[plain(texts[i])] >= 3 {
			spans[i].Level = 2
		}
	}
	bars := slices.Clone(t.Bars)
	for i := range bars {
		from := t.Offset + float64(i)*t.barDur()
		covered, hook := 0.0, 0.0
		for _, s := range spans {
			o := max(0, min(s.End, from+t.barDur())-max(s.Start, from))
			covered += o
			if s.Level == 2 {
				hook += o
			}
		}
		bars[i].Chorus = round3(max(bars[i].Chorus, 0.9*clamp01(hook/t.barDur())))
		bars[i].Vocal = round3(max(bars[i].Vocal, 0.9*clamp01(covered/t.barDur())))
	}
	t.Bars = bars
}

var lyricsURL = "https://lrclib.net/api/get"

func fetchLyrics(t *Track) []Line {
	if t.Artist == "" || t.Title == "" {
		return nil
	}
	q := url.Values{"artist_name": {t.Artist}, "track_name": {t.Title}, "duration": {strconv.Itoa(int(t.Duration + 0.5))}}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", lyricsURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var body struct {
		Synced string `json:"syncedLyrics"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body) != nil {
		return nil
	}
	return parseLRC(body.Synced)
}
