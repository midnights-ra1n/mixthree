package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/oto/v3"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// App is what the interface can call.
type App struct {
	ctx    context.Context
	engine *Engine
	lib    *Library
	player *oto.Player

	mu       sync.Mutex
	set      []string
	items    []SetItem
	edits    map[string]Plan
	checks   map[string]Check
	settings Settings
	planned  int // library version the set was planned with
	notice   string
	plans    int
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	if err := a.open(); err != nil {
		runtime.MessageDialog(ctx, runtime.MessageDialogOptions{Type: runtime.ErrorDialog, Title: "Mixthree ne peut pas démarrer", Message: err.Error()})
		os.Exit(1) // without touching a library we could not read
	}
	a.lib.add(os.Args[1:]) // Mixthree folder... imports from a terminal
	runtime.OnFileDrop(ctx, func(_, _ int, paths []string) { a.importPaths(paths) })
	var old []string
	for _, t := range a.lib.all() {
		if t.Version != analysisVersion {
			old = append(old, t.Path)
		}
	}
	a.lib.add(old)
	go a.feedDecks()
	go a.listenAhead()
	go a.autosave()
}

func (a *App) open() error {
	conf, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(conf, "Mixthree")
	if d := os.Getenv("MIXTHREE_HOME"); d != "" {
		dir = d
	}
	lib, st, err := openLibrary(dir)
	if err != nil {
		return err
	}
	a.lib, a.set, a.edits, a.settings = lib, st.Set, st.Edits, st.Settings
	a.checks = map[string]Check{}
	if a.edits == nil {
		a.edits = map[string]Plan{}
	}
	if a.settings.Decks != 2 {
		a.settings.Decks = 4
	}
	a.mu.Lock()
	a.replan()
	a.mu.Unlock()
	out, ready, err := oto.NewContext(&oto.NewContextOptions{SampleRate: sampleRate, ChannelCount: 2, Format: oto.FormatFloat32LE, BufferSize: 40 * time.Millisecond})
	if err != nil {
		return fmt.Errorf("sortie audio indisponible : %w", err)
	}
	<-ready
	a.player = out.NewPlayer(a.engine)
	a.player.SetBufferSize(4 * hop * 8)
	a.player.Play()
	return nil
}

func (a *App) shutdown(context.Context) {
	if a.player != nil {
		a.player.Pause()
	}
	a.save()
}

func (a *App) save() {
	a.mu.Lock()
	st := savedState{Set: slices.Clone(a.set), Edits: map[string]Plan{}, Settings: a.settings}
	for k, v := range a.edits {
		st.Edits[k] = v
	}
	a.mu.Unlock()
	if err := a.lib.save(st); err != nil {
		a.tell("Enregistrement impossible : " + err.Error())
	}
}

func (a *App) tell(msg string) {
	a.mu.Lock()
	a.notice = msg
	a.mu.Unlock()
}

func (a *App) autosave() {
	for range time.Tick(5 * time.Second) {
		a.lib.mu.Lock()
		dirty := a.lib.dirty
		a.lib.dirty = false
		a.lib.mu.Unlock()
		if dirty {
			a.save()
		}
	}
}

func (a *App) touch() {
	a.lib.mu.Lock()
	a.lib.dirty = true
	a.lib.mu.Unlock()
}

// feedDecks loads what the running set needs, ahead of time.
func (a *App) feedDecks() {
	for range time.Tick(150 * time.Millisecond) {
		wants := a.engine.wants()
		if len(wants) == 0 {
			continue
		}
		w := wants[0]
		pcm, err := decode(w.Track.Path)
		if err != nil {
			a.tell(w.Track.Title + " a été retiré du set : " + err.Error())
			a.mu.Lock()
			a.set = slices.DeleteFunc(a.set, func(id string) bool { return id == w.Track.ID })
			a.replan()
			a.mu.Unlock()
			a.touch()
			a.engine.skip(w.Track.ID)
			continue
		}
		a.engine.mu.Lock()
		if d := a.engine.decks[w.Deck]; a.engine.auto && !d.playing {
			d.load(w.Track, pcm)
		}
		a.engine.mu.Unlock()
	}
}

// listenAhead checks the coming transitions of a running set on their real sound, nearest first,
// and replans when one needs correcting.
func (a *App) listenAhead() {
	var lastID string // consecutive transitions share a track
	var lastPCM []int16
	load := func(t *Track) []int16 {
		if t.ID != lastID {
			pcm, err := decode(t.Path)
			if err != nil {
				return nil // the deck loader reports unreadable files
			}
			lastID, lastPCM = t.ID, pcm
		}
		return lastPCM
	}
	for range time.Tick(300 * time.Millisecond) {
		from, to, tr := a.unchecked()
		if tr == nil {
			lastID, lastPCM = "", nil
			continue
		}
		var c Check
		pa := load(from)
		if pb := load(to); pa != nil && pb != nil {
			plain := *tr
			plain.BStart -= plain.Nudge
			c = checkOverlap(from, to, pa, pb, &plain)
		}
		a.mu.Lock()
		a.checks[checkKey(from, to, tr.Plan)] = c
		a.replan()
		a.mu.Unlock()
	}
}

func (a *App) unchecked() (from, to *Track, tr *Transition) {
	current := a.playingID()
	if current == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.IndexFunc(a.items, func(it SetItem) bool { return it.ID == current })
	for k := i; i >= 0 && k+1 < min(len(a.items), i+20); k++ {
		if n := a.items[k].Next; n != nil && !n.Checked {
			return a.items[k].Track, a.items[k+1].Track, n
		}
	}
	return
}

// replan recomputes every transition; the caller holds a.mu.
func (a *App) replan() {
	a.lib.mu.Lock()
	a.planned = a.lib.version
	var tracks []*Track
	for _, id := range a.set {
		if t := a.lib.tracks[id]; t != nil {
			tracks = append(tracks, t)
		}
	}
	a.lib.mu.Unlock()
	a.plans++
	a.items = planSet(tracks, a.edits, a.settings.Decks == 4, a.checks)
	a.engine.replan(slices.Clone(a.items))
}

// serve gives the interface waveforms and covers.
func (a *App) serve(w http.ResponseWriter, r *http.Request) {
	kind, id, _ := strings.Cut(strings.Trim(r.URL.Path, "/"), "/")
	t := a.lib.get(id)
	if t == nil {
		http.NotFound(w, r)
		return
	}
	switch kind {
	case "wave":
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, a.lib.wave(id))
	case "cover":
		if m := tags(t.Path); m != nil && m.Picture() != nil {
			w.Header().Set("Cache-Control", "max-age=86400")
			w.Header().Set("Content-Type", m.Picture().MIMEType)
			w.Write(m.Picture().Data)
			return
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}

// ---- library

func (a *App) Tracks() []Track {
	all := a.lib.all()
	out := make([]Track, len(all))
	for i, t := range all {
		out[i] = *t
		out[i].Bars, out[i].Lyrics = nil, nil
	}
	return out
}

func (a *App) Track(id string) (*Track, error) {
	if t := a.lib.get(id); t != nil {
		return t, nil
	}
	return nil, errors.New("morceau introuvable")
}

func (a *App) ImportFolder() error {
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "Choisir un dossier de musique"})
	if err != nil || dir == "" {
		return err
	}
	a.importPaths([]string{dir})
	return nil
}

func (a *App) ImportFiles() error {
	var patterns []string
	for ext := range audioExts {
		patterns = append(patterns, "*"+ext)
	}
	files, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   "Choisir des morceaux",
		Filters: []runtime.FileFilter{{DisplayName: "Fichiers audio", Pattern: strings.Join(patterns, ";")}},
	})
	if err != nil || len(files) == 0 {
		return err
	}
	a.importPaths(files)
	return nil
}

func (a *App) importPaths(paths []string) {
	if n := a.lib.add(paths); n == 0 {
		a.tell("Rien à ajouter : ces morceaux sont déjà là, ou leur format n'est pas pris en charge")
	} else if n == 1 {
		a.tell("1 morceau ajouté, analyse en cours")
	} else {
		a.tell(fmt.Sprintf("%d morceaux ajoutés, analyse en cours", n))
	}
}

// Remove forgets tracks; the audio files are left alone.
func (a *App) Remove(ids []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lib.mu.Lock()
	for _, id := range ids {
		delete(a.lib.tracks, id)
		os.Remove(a.lib.wave(id))
	}
	a.lib.version++
	a.lib.dirty = true
	a.lib.mu.Unlock()
	a.set = slices.DeleteFunc(a.set, func(id string) bool { return slices.Contains(ids, id) })
	a.replan()
}

func (a *App) Reveal(id string) error {
	t, err := a.Track(id)
	if err != nil {
		return err
	}
	return exec.Command("open", "-R", t.Path).Run()
}

// SetBPM redoes the beat grid around a tempo given by the user.
func (a *App) SetBPM(id string, bpm float64) error {
	t, err := a.Track(id)
	if err != nil {
		return err
	}
	if !(bpm >= 40 && bpm <= 240) {
		return errors.New("le tempo doit être compris entre 40 et 240 BPM")
	}
	n, err := a.lib.scan(t.Path, t, bpm)
	if err != nil {
		return err
	}
	a.update(n)
	return nil
}

// ShiftGrid moves the beat grid by seconds; ShiftBeat by whole beats when bars are counted wrong.
func (a *App) ShiftGrid(id string, sec float64) error {
	t, err := a.Track(id)
	if err != nil {
		return err
	}
	if math.IsNaN(sec) || math.IsInf(sec, 0) {
		return errors.New("décalage invalide")
	}
	n := *t
	n.Fixed = true
	n.Offset = math.Mod(t.Offset+sec, t.barDur())
	if n.Offset < 0 {
		n.Offset += t.barDur()
	}
	if last := n.Offset + float64(len(n.Bars))*n.barDur(); last > n.Duration && len(n.Bars) > 0 {
		n.Bars = n.Bars[:len(n.Bars)-1]
	}
	a.update(&n)
	return nil
}

func (a *App) ShiftBeat(id string, beats int) error {
	t, err := a.Track(id)
	if err != nil {
		return err
	}
	return a.ShiftGrid(id, float64(beats)*60/t.BPM)
}

// SetDownbeat puts the first beat of a bar where the deck is now.
func (a *App) SetDownbeat(i int) error {
	var id string
	var sec float64
	if err := a.deck(i, func(d *Deck) {
		if d.track != nil {
			id, sec = d.track.ID, d.pos/sampleRate-d.track.Offset
		}
	}); err != nil {
		return err
	}
	if id == "" {
		return errors.New("aucun titre sur ce deck")
	}
	return a.ShiftGrid(id, sec)
}

func (a *App) update(t *Track) {
	a.lib.mu.Lock()
	a.lib.put(t)
	a.lib.mu.Unlock()
	a.engine.mu.Lock()
	for _, d := range a.engine.decks {
		if d.track != nil && d.track.ID == t.ID {
			d.track = t
		}
	}
	a.engine.mu.Unlock()
	a.mu.Lock()
	a.replan()
	a.mu.Unlock()
}

// ---- set

func (a *App) Set() []SetItem {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lib.mu.Lock()
	stale := a.lib.version != a.planned
	a.lib.mu.Unlock()
	if stale {
		a.replan()
	}
	return a.items
}

// BuildSet orders tracks by tempo, key and energy. first, when given, opens the set.
func (a *App) BuildSet(ids []string, first string) error {
	if id := a.playingID(); id != "" {
		first = id // the track on air stays on air
	}
	var tracks []*Track
	if t := a.lib.get(first); t != nil {
		tracks = append(tracks, t)
	}
	for _, id := range ids {
		if t := a.lib.get(id); t != nil && id != first {
			tracks = append(tracks, t)
		}
	}
	if len(tracks) < 2 {
		return errors.New("il faut au moins deux morceaux pour faire un set")
	}
	var order []string
	for _, t := range orderTracks(tracks, first != "") {
		order = append(order, t.ID)
	}
	a.Arrange(order)
	return nil
}

func (a *App) playingID() string {
	e := a.engine
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.auto {
		return ""
	}
	return e.items[e.cur].ID
}

// Arrange stores an order chosen by hand.
func (a *App) Arrange(ids []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.set = ids
	a.replan()
	a.touch()
}

func (a *App) EditTransition(from, to string, p Plan) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := from + ">" + to
	old, had := a.edits[key]
	a.edits[key] = p
	a.replan()
	for _, it := range a.items {
		if it.ID == from && it.Next != nil && it.Next.To == to && !it.Next.Edited {
			delete(a.edits, key)
			if had {
				a.edits[key] = old
			}
			a.replan()
			return errors.New("ce réglage sort du morceau ou ne convient pas aux tempos")
		}
	}
	a.touch()
	return nil
}

func (a *App) ResetTransition(from, to string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.edits, from+">"+to)
	a.replan()
	a.touch()
}

func (a *App) StartSet(index int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if index < 0 || index >= len(a.items) {
		return errors.New("le set est vide")
	}
	a.engine.start(slices.Clone(a.items), index, a.settings.Decks)
	return nil
}

// Preview plays only what surrounds each transition, from the given track on.
func (a *App) Preview(index int) error {
	if err := a.StartSet(index); err != nil {
		return err
	}
	a.engine.mu.Lock()
	a.engine.preview = true
	a.engine.mu.Unlock()
	return nil
}

func (a *App) StopSet() {
	a.engine.mu.Lock()
	defer a.engine.mu.Unlock()
	a.engine.stop()
	for _, d := range a.engine.decks {
		d.playing, d.looping = false, false
	}
}

func (a *App) MixNow() { a.engine.mixNow() }

func (a *App) SetSettings(s Settings) {
	if s.Decks != 2 {
		s.Decks = 4
	}
	if s.Theme != "light" && s.Theme != "dark" {
		s.Theme = ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.settings = s
	a.lib.mu.Lock()
	a.lib.online = s.OnlineLyrics
	a.lib.mu.Unlock()
	a.replan()
	a.touch()
}

// ---- decks

func (a *App) deck(i int, fn func(*Deck)) error {
	if i < 0 || i > 3 {
		return errors.New("deck inconnu")
	}
	a.engine.mu.Lock()
	defer a.engine.mu.Unlock()
	fn(a.engine.decks[i])
	return nil
}

func (a *App) LoadDeck(i int, id string) error {
	t, err := a.Track(id)
	if err != nil {
		return err
	}
	busy := func() bool { return a.engine.auto && i < a.engine.n }
	a.engine.mu.Lock()
	b := busy()
	a.engine.mu.Unlock()
	if b {
		return errors.New("ce deck est tenu par le set : arrête le set pour le reprendre")
	}
	pcm, err := decode(t.Path)
	if err != nil {
		return err
	}
	return a.deck(i, func(d *Deck) {
		if !busy() {
			d.load(t, pcm)
		}
	})
}

// TogglePlay pauses everything when the deck belongs to the running set.
func (a *App) TogglePlay(i int) error {
	return a.deck(i, func(d *Deck) {
		if e := a.engine; e.auto && i < e.n {
			e.paused = !e.paused
			return
		}
		a.engine.paused = false
		if d.track != nil {
			if d.pos >= float64(d.frames()) {
				d.seek(d.track.Offset)
			}
			d.playing = !d.playing
		}
	})
}

func (a *App) Pause() {
	a.engine.mu.Lock()
	a.engine.paused = !a.engine.paused
	a.engine.mu.Unlock()
}

func (a *App) Seek(i int, sec float64) error {
	return a.deck(i, func(d *Deck) {
		if d.track != nil && !(a.engine.tr != nil && i < a.engine.n) { // a jump would break the overlap
			d.seek(sec)
		}
	})
}

// Loop toggles a loop of that many beats, starting on the beat being played.
func (a *App) Loop(i int, beats float64) error {
	return a.deck(i, func(d *Deck) {
		if d.track == nil || beats <= 0 || a.engine.tr != nil && i < a.engine.n {
			return
		}
		beat := 60 / d.track.BPM
		if d.looping && math.Abs(d.loopLen/sampleRate-beats*beat) < 0.001 {
			d.looping = false
			return
		}
		n := math.Floor((d.pos/sampleRate - d.track.Offset) / beat)
		d.loop(d.track.Offset+n*beat, beats*beat, -1)
	})
}

func (a *App) Knob(i int, name string, v float64) error {
	if math.IsNaN(v) {
		return errors.New("valeur invalide")
	}
	return a.deck(i, func(d *Deck) {
		switch name {
		case "vol":
			d.vol = clamp01(v)
		case "low":
			d.low = clamp01(v)
		case "mid":
			d.mid = clamp01(v)
		case "high":
			d.high = clamp01(v)
		case "filter":
			d.filter = math.Max(-1, math.Min(1, v))
		case "echo":
			d.fx.echo = clamp01(v)
		case "reverb":
			d.fx.reverb = clamp01(v)
		case "flanger":
			d.fx.flanger = clamp01(v)
		case "phaser":
			d.fx.phaser = clamp01(v)
		case "rate":
			if !(a.engine.auto && i < a.engine.n) {
				d.rate = math.Max(0.84, math.Min(1.16, v))
			}
		}
	})
}

func (a *App) Volume(v float64) {
	a.engine.mu.Lock()
	a.engine.volume = clamp01(v)
	a.engine.mu.Unlock()
}

// Sync matches a deck's tempo and beat to the loudest other deck.
func (a *App) Sync(i int) error {
	var fail error
	err := a.deck(i, func(d *Deck) {
		var ref *Deck
		for j, o := range a.engine.decks {
			if j != i && o.playing && (ref == nil || o.gain > ref.gain) {
				ref = o
			}
		}
		if d.track == nil || ref == nil {
			fail = errors.New("aucun autre deck ne joue")
			return
		}
		if a.engine.auto && i < a.engine.n {
			fail = errors.New("le set cale déjà ce deck")
			return
		}
		rate, mult := tempoMatch(ref.track, d.track)
		if rate *= ref.rate; math.Abs(rate-1) > 0.16 {
			fail = errors.New("tempos trop éloignés pour être calés")
			return
		}
		d.rate = rate
		beats := func(x *Deck, m float64) float64 { return (x.pos/sampleRate - x.track.Offset) * x.track.BPM * m / 60 }
		off := math.Remainder(beats(ref, 1)-beats(d, mult), 1)
		d.seek(d.pos/sampleRate + off*60/(d.track.BPM*mult))
	})
	return errors.Join(err, fail)
}

type DeckState struct {
	ID       string  `json:"id"`
	Pos      float64 `json:"pos"`
	Rate     float64 `json:"rate"`
	Playing  bool    `json:"playing"`
	Looping  bool    `json:"looping"`
	LoopIn   float64 `json:"loopIn"`
	LoopLen  float64 `json:"loopLen"`
	LoopLeft int     `json:"loopLeft"`
	Level    float64 `json:"level"`
	Vol      float64 `json:"vol"`
	Low      float64 `json:"low"`
	Mid      float64 `json:"mid"`
	High     float64 `json:"high"`
	Filter   float64 `json:"filter"`
	Echo     float64 `json:"echo"`
	Reverb   float64 `json:"reverb"`
	Flanger  float64 `json:"flanger"`
	Phaser   float64 `json:"phaser"`
	AutoVol  float64 `json:"autoVol"`
	AutoLow  float64 `json:"autoLow"`
}

type State struct {
	Decks    []DeckState `json:"decks"`
	Volume   float64     `json:"volume"`
	Auto     bool        `json:"auto"`
	Paused   bool        `json:"paused"`
	Preview  bool        `json:"preview"`
	Planned  int         `json:"planned"` // changes when transitions were recomputed
	Current  string      `json:"current"`
	CurDeck  int         `json:"curDeck"`
	NextDeck int         `json:"nextDeck"`
	Next     *Transition `json:"next"`   // the one coming or running
	Mixing   float64     `json:"mixing"` // 0..1 during a transition, else -1
	Version  int         `json:"version"`
	Progress Progress    `json:"progress"`
	Settings Settings    `json:"settings"`
	Notice   string      `json:"notice"`
}

func (a *App) State() State {
	s := State{Mixing: -1, NextDeck: -1}
	e := a.engine
	e.mu.Lock()
	for _, d := range e.decks {
		ds := DeckState{Pos: d.pos / sampleRate, Rate: d.rate, Playing: d.playing && !e.paused, Looping: d.looping,
			LoopIn: d.loopIn / sampleRate, LoopLen: d.loopLen / sampleRate, LoopLeft: d.loopLeft, Level: math.Min(1, d.peak),
			Vol: d.vol, Low: d.low, Mid: d.mid, High: d.high, Filter: d.filter, Echo: d.fx.echo, Reverb: d.fx.reverb, Flanger: d.fx.flanger, Phaser: d.fx.phaser, AutoVol: d.autoVol, AutoLow: d.autoLow}
		if d.track != nil {
			ds.ID = d.track.ID
		}
		s.Decks = append(s.Decks, ds)
	}
	s.Volume, s.Auto, s.Paused, s.Preview = e.volume, e.auto, e.paused, e.preview
	if e.auto {
		s.Current, s.CurDeck, s.Next = e.items[e.cur].ID, e.curDeck, e.items[e.cur].Next
		if e.cur+1 < len(e.items) {
			s.NextDeck = e.deckFor(1)
		}
		if e.tr != nil {
			s.Next, s.Mixing = e.tr, e.elapsed/e.length
		}
	}
	e.mu.Unlock()
	a.lib.mu.Lock()
	s.Version, s.Progress = a.lib.version, a.lib.progress
	s.Progress.Failed = slices.Clone(s.Progress.Failed)
	a.lib.mu.Unlock()
	a.mu.Lock()
	s.Settings, s.Notice, s.Planned = a.settings, a.notice, a.plans
	a.notice = ""
	a.mu.Unlock()
	return s
}
