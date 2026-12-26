package main

import (
	"fmt"
	"math"
	"slices"
	"time"
)

const (
	maxStretch = 0.08 // beyond this a tempo change is audible, so the tracks are not overlapped
	minPlay    = 24   // bars a track plays at least between two transitions
)

const (
	styleBlend  = "blend"  // long overlap, basses swapped halfway
	styleFilter = "filter" // short overlap, outgoing track high-passed away
	styleCut    = "cut"    // outgoing track loops and thins out, next one drops on the one
)

// Plan is the choice behind one transition, in bars. The user can edit it.
type Plan struct {
	Style string `json:"style"`
	Bars  int    `json:"bars"`
	AOut  int    `json:"aOut"`  // bar of the outgoing track where the transition starts
	BIn   int    `json:"bIn"`   // bar of the incoming track that is played first
	ALoop int    `json:"aLoop"` // bars looped on the outgoing track, 0 for none
	APlay int    `json:"aPlay"` // bars the outgoing track still plays before it loops
	BLoop int    `json:"bLoop"` // bars looped on the incoming track, 0 for none
}

// Layer is a drum or instrumental loop from the track after next, on a third deck.
type Layer struct {
	Track string  `json:"track"`
	Start float64 `json:"start"`
	Len   float64 `json:"len"`
	Rate  float64 `json:"rate"`
}

// Transition is a plan turned into times, in seconds of each file.
type Transition struct {
	Plan
	From       string   `json:"from"`
	To         string   `json:"to"`
	Seconds    float64  `json:"seconds"`
	AStart     float64  `json:"aStart"`
	BStart     float64  `json:"bStart"`
	Rate       float64  `json:"rate"` // speed of the incoming track during the overlap
	ALoopStart float64  `json:"aLoopStart"`
	ALoopLen   float64  `json:"aLoopLen"`
	BLoopLen   float64  `json:"bLoopLen"`
	BLoopTimes int      `json:"bLoopTimes"`
	Layer      *Layer   `json:"layer,omitempty"`
	Why        []string `json:"why"`
	Edited     bool     `json:"edited"`
	InTime     bool     `json:"inTime"`  // measured on the real sound, and corrected if needed
	Checked    bool     `json:"checked"` // nothing left to measure
	Nudge      float64  `json:"nudge"`   // seconds BStart was moved by that comparison
}

func camelot(key int) (num int, minor bool) {
	k := key
	if key >= 12 {
		k = (key - 12 + 3) % 12
	}
	return (7*k+7)%12 + 1, key >= 12
}

// keyDistance counts steps on the Camelot wheel; 0 and 1 mix cleanly.
func keyDistance(a, b int) int {
	na, ma := camelot(a)
	nb, mb := camelot(b)
	d := (na - nb + 12) % 12
	d = min(d, 12-d)
	if ma != mb {
		d++
	}
	return d
}

// tempoMatch returns the speed for b to follow a, counting b in half or double time when closer.
func tempoMatch(a, b *Track) (rate, mult float64) {
	best := math.Inf(1)
	for _, m := range []float64{1, 0.5, 2} {
		r := a.BPM / (b.BPM * m)
		if d := math.Abs(math.Log(r)); d < best-1e-9 {
			best, rate, mult = d, r, m
		}
	}
	return
}

func pairCost(a, b *Track) float64 {
	rate, _ := tempoMatch(a, b)
	gap := math.Abs(math.Log(rate)) * 100
	c := gap/2 + float64(min(keyDistance(a.Key, b.Key), 4)) + 4*math.Abs(a.Energy-b.Energy)
	if gap > maxStretch*100 {
		c += 6
	}
	return c
}

// orderTracks sorts by nearest neighbour, then untangles the path. The first track stays first
// when keepFirst is set, otherwise the calmest one opens.
func orderTracks(in []*Track, keepFirst bool) []*Track {
	p := slices.Clone(in)
	if len(p) < 3 {
		return p
	}
	if !keepFirst {
		for i := range p {
			if p[i].Energy < p[0].Energy {
				p[0], p[i] = p[i], p[0]
			}
		}
	}
	for i := 0; i+2 < len(p); i++ {
		best, cost := i+1, math.Inf(1)
		for j := i + 1; j < len(p); j++ {
			if c := pairCost(p[i], p[j]); c < cost {
				best, cost = j, c
			}
		}
		p[i+1], p[best] = p[best], p[i+1]
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	for improved := true; improved && time.Now().Before(deadline); {
		improved = false
		for i := 0; i+2 < len(p) && time.Now().Before(deadline); i++ {
			for j := i + 2; j < len(p); j++ { // 2-opt: reverse p[i+1..j]
				gain := pairCost(p[i], p[i+1]) - pairCost(p[i], p[j])
				if j+1 < len(p) {
					gain += pairCost(p[j], p[j+1]) - pairCost(p[i+1], p[j+1])
				}
				if gain > 1e-9 {
					slices.Reverse(p[i+1 : j+1])
					improved = true
				}
			}
		}
	}
	return p
}

// grid is a track counted in the outgoing track's bars.
type grid struct {
	t    *Track
	bars []Bar
	dur  float64
	step int // bars between two phrase starts
	head int // first phrase start
}

func newGrid(t *Track, mult float64) grid {
	g := grid{t, t.Bars, t.barDur(), 8, t.Phrase}
	switch mult {
	case 2:
		g.bars = nil
		for _, b := range t.Bars {
			g.bars = append(g.bars, b, b)
		}
		g.dur, g.head = g.dur/2, g.head*2
	case 0.5:
		g.bars = nil
		for i := 0; i+1 < len(t.Bars); i += 2 {
			a, b := t.Bars[i], t.Bars[i+1]
			g.bars = append(g.bars, Bar{(a.Energy + b.Energy) / 2, (a.Low + b.Low) / 2, max(a.Vocal, b.Vocal)})
		}
		g.dur, g.step, g.head = g.dur*2, 4, g.head/2
	}
	return g
}

func (g grid) time(bar int) float64 { return g.t.Offset + float64(bar)*g.dur }

func (g grid) phrases(from, to, step int) []int {
	var out []int
	for b := g.head % step; b < to; b += step {
		if b >= from {
			out = append(out, b)
		}
	}
	return out
}

func (p Plan) aBar(j int) int {
	if p.ALoop > 0 && j >= p.APlay {
		return p.AOut + p.APlay + (j-p.APlay)%p.ALoop
	}
	return p.AOut + j
}

func (p Plan) bBar(j int) int {
	if p.BLoop > 0 {
		return p.BIn + j%p.BLoop // loops until the overlap ends
	}
	return p.BIn + j
}

func mean(bars []Bar, from, to int, f func(Bar) float64) float64 {
	from, to = max(0, from), min(len(bars), to)
	if from >= to {
		return 0
	}
	s := 0.0
	for _, b := range bars[from:to] {
		s += f(b)
	}
	return s / float64(to-from)
}

func energy(b Bar) float64 { return b.Energy }
func vocal(b Bar) float64  { return b.Vocal }

// valid also guards plans typed by the user or read from disk.
func (p Plan) valid(a, b grid) bool {
	if p.Bars < 1 || p.Bars > 64 || p.AOut < 0 || p.BIn < 0 || p.ALoop < 0 || p.BLoop < 0 || p.APlay < 0 || p.APlay > p.Bars {
		return false
	}
	if p.ALoop > p.Bars || p.BLoop > 0 && p.Bars%p.BLoop != 0 {
		return false
	}
	aEnd, bEnd := p.AOut+p.Bars, p.BIn+p.Bars
	if p.ALoop > 0 {
		aEnd = p.AOut + p.APlay + p.ALoop
	}
	if p.BLoop > 0 {
		bEnd = p.BIn + p.BLoop
	}
	return aEnd <= len(a.bars) && bEnd < len(b.bars) && (p.Style == styleBlend || p.Style == styleFilter || p.Style == styleCut)
}

// tedium is the price of repeating a loop: small up to four times, then steep.
func tedium(bars, loop int) float64 {
	n := float64(bars) / float64(loop)
	return 0.02*n + 0.1*math.Max(0, n-4)
}

func (p Plan) score(a, b grid) float64 {
	n := float64(p.Bars)
	s := 1.3*math.Min(0.95, float64(p.AOut)/float64(len(a.bars))) - 1.2*float64(p.BIn)/float64(len(b.bars))
	bMean := 0.0
	for j := 0; j < p.Bars; j++ {
		ba := a.bars[p.aBar(j)]
		if j > 0 { // the outgoing track should hold steady under the new one: a loop does that best
			prev := a.bars[p.aBar(j-1)]
			s -= 0.8 * (math.Abs(ba.Energy-prev.Energy) + math.Abs(ba.Low-prev.Low)) / n
		}
		if p.Style != styleCut {
			bb := b.bars[p.bBar(j)]
			bMean += bb.Energy / n
			s -= 3 * ba.Vocal * bb.Vocal / n
			s -= 0.6 * math.Max(0, 0.45-math.Max(ba.Energy, bb.Energy)) / n
		}
		if ba.Energy < 0.15 {
			s -= 1.5 / n
		}
		if j >= p.Bars*3/4 { // do not cut someone mid-sentence
			s -= 0.8 * ba.Vocal / math.Ceil(n/4)
		}
	}
	after := p.BIn + p.Bars
	if p.BLoop > 0 {
		after = p.BIn + p.BLoop
	}
	if p.Style == styleCut {
		after = p.BIn
	}
	s += 0.9 * math.Max(0, mean(b.bars, after, after+4, energy)-bMean) // land on the drop
	s -= 0.8 * math.Max(0, 0.5-mean(b.bars, after, after+8, energy))   // no hole once the first track is gone
	if p.ALoop > 0 {
		l := p.AOut + p.APlay
		s -= 0.6*mean(a.bars, l, l+p.ALoop, vocal) + tedium(p.Bars-p.APlay, p.ALoop)
	}
	if p.BLoop > 0 {
		s -= 0.05 + 0.6*mean(b.bars, p.BIn, p.BIn+p.BLoop, vocal) + tedium(p.Bars, p.BLoop)
	}
	if p.Style == styleBlend {
		s += 0.3 * math.Log2(n/8)
	}
	return s
}

// planTransition picks where and how to go from a to b. a has been audible since second `since`.
func planTransition(a, b, next *Track, since float64, edit *Plan, checks map[string]Check) (tr Transition, ok bool) {
	rate, mult := tempoMatch(a, b)
	synced := math.Abs(rate-1) <= maxStretch
	ga, gb := newGrid(a, 1), newGrid(b, mult)
	dist := keyDistance(a.Key, b.Key)
	style, lengths := styleBlend, []int{8, 16, 32}
	cut := []int{2, 4}
	switch {
	case !synced:
		style, lengths = styleCut, cut
	case dist > 1:
		style, lengths = styleFilter, []int{4, 8}
	}
	first := int(math.Ceil((since-a.Offset)/ga.dur-0.01)) + minPlay

	var best Plan
	if edit != nil && edit.valid(ga, gb) && (synced || edit.Style == styleCut) {
		best, tr.Edited = *edit, true
	} else if best, ok = choosePlan(ga, gb, style, lengths, first); !ok {
		return tr, false
	}
	heard, checked := checks[checkKey(a, b, best)]
	if checked && heard.Loose && !tr.Edited {
		if safe, ok := choosePlan(ga, gb, styleCut, cut, first); ok {
			best = safe
		}
	}

	tr.Plan, tr.From, tr.To, tr.Rate = best, a.ID, b.ID, rate
	tr.Seconds = float64(best.Bars) * ga.dur
	tr.AStart, tr.BStart = ga.time(best.AOut), gb.time(best.BIn)
	if best.ALoop > 0 {
		tr.ALoopStart, tr.ALoopLen = ga.time(best.AOut+best.APlay), float64(best.ALoop)*ga.dur
	}
	if best.Style == styleCut {
		tr.Rate, tr.BLoop = 1, 0
	} else if best.BLoop > 0 {
		tr.BLoopLen, tr.BLoopTimes = float64(best.BLoop)*gb.dur, best.Bars/best.BLoop
	}
	tr.Checked = checked || best.Style == styleCut
	tr.InTime = checked && heard.Heard && !heard.Loose && best.Style != styleCut
	if tr.InTime && math.Abs(heard.Late) >= audible {
		tr.Nudge = heard.Late * tr.Rate
		tr.BStart += tr.Nudge
	}
	if next != nil && best.Style == styleBlend && best.Bars >= 8 {
		tr.Layer = planLayer(a, b, next)
	}
	tr.Why = explain(tr, a, b, ga, gb, dist, mult)
	if checked {
		tr.Why = append(tr.Why, verdict(heard, tr))
	}
	return tr, true
}

func verdict(c Check, tr Transition) string {
	switch {
	case c.Loose && tr.Style == styleCut:
		return "À l'écoute, les temps glissaient : les titres s'enchaînent sans se superposer"
	case c.Loose:
		return "À l'écoute, les temps glissent : raccourcis ce passage ou choisis Enchaîné"
	case !c.Heard:
		return "Percussions trop discrètes pour contrôler le calage sur le son : il suit la grille des temps"
	case math.Abs(c.Late) < audible:
		return "Calage contrôlé sur le son : les temps tombent ensemble"
	}
	return fmt.Sprintf("Calage contrôlé sur le son et corrigé de %.0f ms", math.Abs(c.Late)*1000)
}

// choosePlan tries every sensible exit, entry, length and loop, and keeps the best score.
func choosePlan(ga, gb grid, style string, lengths []int, first int) (best Plan, ok bool) {
	top := math.Inf(-1)
	for _, from := range []int{max(first, len(ga.bars)/2), first, 0} { // relax for short tracks
		for _, n := range lengths {
			aLoops := [][2]int{{0, 0}, {4, 0}, {2, 0}, {4, n / 2}}
			bIns, bLoops := gb.phrases(0, max(1, len(gb.bars)*2/5), gb.step/2), []int{0, 4}
			if style == styleCut {
				aLoops, bLoops = [][2]int{{1, 0}, {2, 0}}, []int{0}
			}
			for _, out := range ga.phrases(from, len(ga.bars), 4) {
				for _, al := range aLoops {
					for _, in := range bIns {
						for _, bl := range bLoops {
							p := Plan{style, n, out, in, al[0], al[1], bl}
							if al[0] > 0 && al[0] >= n-al[1] && style != styleCut || bl >= n { // would not repeat
								continue
							}
							if !p.valid(ga, gb) {
								continue
							}
							if s := p.score(ga, gb); s > top {
								top, best = s, p
							}
						}
					}
				}
			}
		}
		if !math.IsInf(top, -1) {
			break
		}
	}
	return best, !math.IsInf(top, -1)
}

func planLayer(a, b, c *Track) *Layer {
	rate, mult := tempoMatch(a, c)
	if math.Abs(rate-1) > maxStretch || keyDistance(a.Key, c.Key) > 1 || keyDistance(b.Key, c.Key) > 1 {
		return nil
	}
	g := newGrid(c, mult)
	top, at := 0.35, -1
	for _, i := range g.phrases(0, len(g.bars)-4, 4) {
		if mean(g.bars, i, i+4, vocal) > 0.2 {
			continue
		}
		if e := mean(g.bars, i, i+4, energy); e > top {
			top, at = e, i
		}
	}
	if at < 0 {
		return nil
	}
	return &Layer{c.ID, g.time(at), 4 * g.dur, rate}
}

func bars(n int) string {
	if n == 1 {
		return "1 mesure"
	}
	return fmt.Sprintf("%d mesures", n)
}

func explain(tr Transition, a, b *Track, ga, gb grid, dist int, mult float64) []string {
	p := tr.Plan
	var why []string
	gap := (a.BPM/(b.BPM*mult) - 1) * 100
	tempo := fmt.Sprintf("Le titre suivant est joué à %+.1f %% pour suivre le tempo", gap)
	if math.Abs(gap) < 0.05 {
		tempo = "Les tempos sont identiques"
	}
	if mult != 1 {
		tempo += ", compté en demi ou double temps"
	}
	switch {
	case p.Style == styleCut:
		why = append(why, fmt.Sprintf("Tempos trop éloignés (%.0f et %.0f BPM) : les titres s'enchaînent sans se superposer", a.BPM, b.BPM))
	case dist == 0:
		why = append(why, tempo, "Même tonalité")
	case dist == 1:
		why = append(why, tempo, "Tonalités voisines : les mélodies peuvent se superposer")
	default:
		why = append(why, tempo, "Tonalités éloignées : passage court et filtré")
	}
	if p.Style != styleCut {
		clash := 0.0
		for j := 0; j < p.Bars; j++ {
			clash = max(clash, ga.bars[p.aBar(j)].Vocal*gb.bars[p.bBar(j)].Vocal)
		}
		if clash < 0.2 {
			why = append(why, "Les voix ne se chevauchent pas")
		} else {
			why = append(why, "Les voix se croisent par moments : à vérifier à l'oreille")
		}
	}
	if p.ALoop > 0 {
		why = append(why, fmt.Sprintf("Boucle de %s (%.1f s) sur le titre sortant", bars(p.ALoop), tr.ALoopLen))
	}
	if tr.BLoopLen > 0 {
		why = append(why, fmt.Sprintf("Boucle de %s (%.1f s) sur le titre entrant, relâchée à la fin du passage", bars(p.BLoop), tr.BLoopLen/tr.Rate))
	}
	if tr.Layer != nil {
		why = append(why, "Un troisième deck ajoute une boucle instrumentale du titre d'après")
	}
	return why
}

type SetItem struct {
	Track *Track      `json:"-"`
	ID    string      `json:"id"`
	Next  *Transition `json:"next"`
}

// planSet chains the transitions: each one starts after the previous one has had time to breathe.
func planSet(tracks []*Track, edits map[string]Plan, layers bool, checks map[string]Check) []SetItem {
	items, since := make([]SetItem, len(tracks)), 0.0
	for i, t := range tracks {
		items[i] = SetItem{Track: t, ID: t.ID}
		if i+1 == len(tracks) {
			break
		}
		var edit *Plan
		if e, ok := edits[t.ID+">"+tracks[i+1].ID]; ok {
			edit = &e
		}
		var after *Track
		if layers && i+2 < len(tracks) {
			after = tracks[i+2]
		}
		tr, ok := planTransition(t, tracks[i+1], after, since, edit, checks)
		since = 0
		if ok {
			items[i].Next = &tr
			since = tr.BStart - tr.Nudge // a correction must not shift the rest of the plan
			if tr.Style != styleCut && tr.BLoopLen == 0 {
				since += tr.Seconds * tr.Rate
			}
		}
	}
	return items
}
