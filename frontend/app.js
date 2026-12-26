const $ = id => document.getElementById(id);
const api = window.go.main.App;
const LETTERS = 'ABCD', WAVE_RATE = 150, HEAD = 0.34;
const STYLES = { blend: 'Fondu', filter: 'Filtré', cut: 'Enchaîné' };

let view = Math.min(60, Math.max(4, +localStorage.view || 16)); // seconds shown in a lane
let tracks = [], byId = new Map(), set = [], state = null, stateAt = 0;
let sort = { col: 'artist', dir: 1 }, selected = new Set(), anchor = null, openJoin = null;
let version = -1, failedSeen = 0, shown = [];

// ---- helpers

function el(tag, props = {}, ...kids) {
  const n = Object.assign(document.createElement(tag), props);
  n.append(...kids.filter(k => k != null));
  return n;
}
function camelot(key) {
  const minor = key >= 12, k = minor ? (key - 9) % 12 : key;
  return { n: (7 * k + 7) % 12 + 1, minor };
}
const keyName = key => { const c = camelot(key); return c.n + (c.minor ? 'A' : 'B'); };
const NOTES = ['do', 'do♯', 'ré', 'mi♭', 'mi', 'fa', 'fa♯', 'sol', 'la♭', 'la', 'si♭', 'si'];
const keyTitle = key => NOTES[key % 12] + (key >= 12 ? ' mineur' : ' majeur');
// Neighbours on the Camelot wheel are neighbours in hue.
const keyColor = key => { const c = camelot(key); return `oklch(${c.minor ? 0.74 : 0.84} 0.15 ${c.n * 30})`; };
function keyChip(key) {
  const s = el('span', { className: 'key', textContent: keyName(key), title: keyTitle(key) });
  s.style.setProperty('--k', keyColor(key));
  return s;
}
function keyDistance(a, b) {
  const x = camelot(a), y = camelot(b), d = (x.n - y.n + 12) % 12;
  return Math.min(d, 12 - d) + (x.minor !== y.minor);
}
function fits(a, b) {
  const gap = Math.min(...[1, 0.5, 2].map(m => Math.abs(Math.log(a.bpm / (b.bpm * m)))));
  return gap <= 0.08 && keyDistance(a.key, b.key) <= 1;
}
const clock = s => { s = Math.max(0, Math.round(s)); return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0'); };
const num = (x, d = 1) => x.toLocaleString('fr-FR', { maximumFractionDigits: d });
const plural = (n, w) => `${n.toLocaleString('fr-FR')} ${w}${n > 1 ? (w.endsWith('u') ? 'x' : 's') : ''}`;

// WebKit drops a click when the text under it is replaced between press and release, so never rewrite it as is.
const setText = (node, text) => { if (node.textContent !== text) node.textContent = text; };

let toastTimer;
function toast(msg) {
  $('toast').textContent = msg;
  $('toast').hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => $('toast').hidden = true, 5000);
}
const call = (name, ...args) => api[name](...args).catch(e => { toast(String(e)); throw e; });
const go = (name, ...args) => call(name, ...args).catch(() => {});

// ---- waveforms

const waves = new Map(), details = new Map();
function wave(id) {
  if (!waves.has(id)) {
    waves.set(id, null);
    fetch('/wave/' + id).then(r => r.ok ? r.arrayBuffer() : Promise.reject()).then(b => waves.set(id, new Uint8Array(b))).catch(() => waves.delete(id));
    if (waves.size > 40) waves.delete(waves.keys().next().value);
  }
  return waves.get(id);
}
function detail(id) {
  if (!details.has(id)) {
    details.set(id, null);
    api.Track(id).then(t => details.set(id, t)).catch(() => details.delete(id));
  }
  return details.get(id);
}
function fit(canvas) {
  const w = Math.round(canvas.clientWidth * devicePixelRatio), h = Math.round(canvas.clientHeight * devicePixelRatio);
  if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; }
  const g = canvas.getContext('2d');
  g.setTransform(devicePixelRatio, 0, 0, devicePixelRatio, 0, 0);
  g.clearRect(0, 0, w, h);
  return [g, canvas.clientWidth, canvas.clientHeight];
}
// Bass, mids and highs, drawn from back to front.
const BANDS = [['#1f5bff', 1], ['#ff9f1c', 0.8], ['#fff6e0', 0.55]], VOICE = '#ff5fa8', TILE = 512;
const tiles = new Map(); // drawn once, then only moved: that is what keeps the scrolling smooth
function tile(t, density, h, n) { // density: device pixels per second of music
  const data = wave(t.id);
  if (!data) return null;
  const id = `${t.id} ${density.toFixed(3)} ${h} ${n}`;
  let c = tiles.get(id);
  if (c) { tiles.delete(id); tiles.set(id, c); return c; }
  c = el('canvas', { width: TILE + 1, height: h }); // one more column, so neighbours overlap
  const g = c.getContext('2d'), cols = data.length / 3, per = WAVE_RATE / density, scale = Math.min(1.6, 1.25 * Math.sqrt(t.gain / 0.6)) * h / 2 / 255;
  BANDS.forEach(([color, size], k) => {
    g.fillStyle = color;
    for (let x = 0; x <= TILE; x++) {
      const p = (n * TILE + x) * per;
      if (p >= cols) break;
      let v = 0;
      if (per >= 1) for (let i = Math.floor(p); i < Math.min(cols, p + per); i++) v = Math.max(v, data[i * 3 + k]);
      else { const i = Math.floor(p), f = p - i; v = data[i * 3 + k] * (1 - f) + (data[(i + 1) * 3 + k] ?? 0) * f; }
      const s = Math.min(h / 2, v * scale * size);
      if (s >= 0.5) g.fillRect(x, h / 2 - s, 1, s * 2);
    }
  });
  tiles.set(id, c);
  if (tiles.size > 220) tiles.delete(tiles.keys().next().value);
  return c;
}
// Draws a track so that second `from` sits at x0. sec is the scale at normal speed, secPerPx the real one.
function drawWave(g, t, x0, x1, y, h, from, secPerPx, sec) {
  if (x1 <= x0) return;
  const density = devicePixelRatio / sec, span = TILE / density, H = Math.round(h * devicePixelRatio);
  g.save();
  g.beginPath(); g.rect(x0, y, x1 - x0, h); g.clip();
  for (let n = Math.max(0, Math.floor(from / span)); n * span < from + (x1 - x0) * secPerPx && n * span < t.duration; n++) {
    const c = tile(t, density, H, n);
    if (c) g.drawImage(c, x0 + (n * span - from) / secPerPx, y, (span + 1 / density) / secPerPx, h);
  }
  g.restore();
}
function drawVoice(g, t, x0, x1, y, h, from, secPerPx) {
  const bars = detail(t.id)?.bars;
  if (!bars) return;
  const len = 240 / t.bpm;
  g.fillStyle = VOICE;
  for (let i = Math.max(0, Math.floor((from - t.offset) / len)); i < bars.length; i++) {
    const a = x0 + (t.offset + i * len - from) / secPerPx, b = a + len / secPerPx;
    if (a > x1) break;
    if (bars[i].v < 0.25 || b < x0) continue;
    g.globalAlpha = Math.min(1, 0.25 + bars[i].v);
    g.fillRect(Math.max(x0, a), y, Math.min(x1, b) - Math.max(x0, a), h);
  }
  g.globalAlpha = 1;
}
// Drawn over the sound, each line with a dark edge so it shows on loud passages too.
function drawGrid(g, t, x0, x1, h, from, secPerPx) {
  const beat = 60 / t.bpm, showBeats = beat / secPerPx > 7;
  for (let i = Math.max(0, Math.ceil((from - t.offset) / beat)); ; i++) {
    const s = t.offset + i * beat, x = x0 + (s - from) / secPerPx;
    if (x > x1 || s > t.duration) break;
    const bar = i % 4 === 0, phrase = bar && (i / 4 - t.phrase + 800) % 8 === 0;
    if (!bar && !showBeats) continue;
    const tick = bar ? h : 8;
    for (const y of bar ? [0] : [0, h - tick]) {
      g.fillStyle = 'rgb(0 0 0 / .55)';
      g.fillRect(x - 1, y, 3, tick);
      g.fillStyle = phrase ? '#fff' : bar ? 'rgb(255 255 255 / .75)' : 'rgb(255 255 255 / .85)';
      g.fillRect(x, y, 1, tick);
    }
    if (phrase) { g.fillStyle = '#fff'; g.beginPath(); g.moveTo(x - 5, 0); g.lineTo(x + 6, 0); g.lineTo(x + 0.5, 7); g.fill(); }
  }
}
// The part of a track that overlaps its neighbour in the set.
const JOIN = '#35e08a';
function drawJoinZone(g, x, len, h, label, full) {
  g.fillStyle = 'rgb(53 224 138 / .2)';
  g.fillRect(x, 0, Math.max(len, 2), h);
  g.fillStyle = JOIN;
  g.fillRect(x - 1, 0, full ? 3 : 2, h);
  if (!full) return;
  g.fillRect(x + len - 1, 0, 1, h);
  g.font = '600 11px "Avenir Next"';
  g.textAlign = 'left';
  g.textBaseline = 'middle';
  const w = g.measureText(label).width + 12;
  g.fillRect(x - 1, h - 17, w, 14);
  g.fillStyle = '#000';
  g.fillText(label, x + 5, h - 9.5);
}
// How a track of the set is entered and left.
function joins(id) {
  const i = set.findIndex(s => s.id === id);
  if (i < 0) return {};
  const live = state.auto && state.next && state.current;
  const out = live === id ? state.next : set[i].next, into = i > 0 ? (live === set[i - 1].id ? state.next : set[i - 1].next) : null;
  return { out, into: into?.to === id ? into : null };
}
const overlap = n => n.style === 'cut' ? 0 : n.seconds * n.rate; // on the incoming track

// ---- decks

const deckEls = [...LETTERS].map((letter, i) => {
  const d = {};
  d.name = el('strong'); d.artist = el('span'); d.nums = el('span', { className: 'nums' });
  d.cover = el('div', { className: 'cover' });
  d.canvas = el('canvas');
  d.lyric = el('div', { className: 'lyric' });
  d.play = el('button', { className: 'wide', textContent: 'Lire', onclick: () => go('TogglePlay', i) });
  d.sync = el('button', { className: 'wide', textContent: 'Caler', title: 'Caler le tempo et les temps sur le deck qui joue', onclick: () => go('Sync', i) });
  d.loops = [1, 4, 8, 16].map(b => el('button', { textContent: b, title: `Boucle de ${b} temps`, onclick: () => go('Loop', i, b) }));
  const slider = (k, label, min, rest, title = '') => {
    const input = el('input', { type: 'range', min, max: 1, step: 0.01, title, oninput: () => go('Knob', i, k, +input.value), ondblclick: () => { input.value = rest; input.oninput(); } });
    input.setAttribute('aria-label', `${label}, deck ${letter}`);
    return { k, label, input };
  };
  d.knobs = [slider('vol', 'Volume', 0, 1), slider('high', 'Aigus', 0, 0.5), slider('mid', 'Médiums', 0, 0.5), slider('low', 'Basses', 0, 0.5),
    slider('filter', 'Filtre', -1, 0, 'À gauche : coupe les aigus. À droite : coupe les basses. Double-clic : neutre.')];
  d.grid = el('button', { className: 'row', textContent: '1er temps ici', title: 'Cale la grille : la mesure commence sous le trait rouge', onclick: () => go('SetDownbeat', i) });
  d.dose = el('input', { type: 'range', min: 0.05, max: 1, step: 0.01, value: 0.5, oninput: () => { for (const f of d.fx) if (state.decks[i][f.k] > 0) go('Knob', i, f.k, +d.dose.value); } });
  d.dose.setAttribute('aria-label', `Dosage des effets, deck ${letter}`);
  d.fx = [['echo', 'Écho', 'Répète le son, calé sur les temps'], ['reverb', 'Réverb', 'Place le son dans une grande salle'], ['flanger', 'Flanger', 'Souffle tournant, sur 8 temps'], ['phaser', 'Phaser', 'Balayage doux, sur 4 temps']].map(([k, textContent, title]) => (
    { k, button: el('button', { textContent, title, onclick: () => go('Knob', i, k, state.decks[i][k] > 0 ? 0 : +d.dose.value) }) }));
  d.root = el('article', { className: 'deck' },
    el('div', { className: 'who' }, el('div', { className: 'letter', textContent: letter }), d.cover, el('div', {}, d.name, d.artist, d.nums)),
    el('div', { className: 'screen' }, d.canvas, d.lyric),
    el('div', { className: 'ctl' }, el('div', { className: 'btns' }, d.play, d.sync, ...d.loops, d.grid),
      el('div', { className: 'fx' }, ...d.fx.map(f => f.button), el('label', {}, 'Dosage', d.dose)),
      el('div', { className: 'knobs' }, ...d.knobs.flatMap(k => [el('span', { textContent: k.label }), k.input]))));
  d.root.setAttribute('aria-label', 'Deck ' + letter);
  d.canvas.title = 'Glisser pour avancer ou reculer, molette pour zoomer. Bleu : basses, ambre : médiums, blanc : aigus, rose : voix, vert : transition.';
  d.canvas.onpointerdown = e => {
    const t = byId.get(state?.decks[i].id);
    if (!t || e.button || state.mixing >= 0 && i < state.settings.decks) return; // nothing moves during an overlap
    d.canvas.setPointerCapture(e.pointerId);
    const box = d.canvas.getBoundingClientRect(), whole = e.clientY - box.top > box.height - OVERVIEW;
    const next = waiting(i) ? state.next : null; // on the deck coming next, dragging chooses where it enters
    const key = next ? 'entry' : 'scrub', start = next ? next.bStart : d.pos, speed = next ? next.rate : state.decks[i].rate;
    let moved = false;
    const place = x => { d[key] = Math.max(0, Math.min(t.duration, whole ? (x - box.left - GUTTER) / (box.width - 2 * GUTTER) * t.duration : start - (x - e.clientX) * view / box.width * speed)); };
    if (whole) { place(e.clientX); moved = true; }
    d.canvas.onpointermove = m => { if (moved || Math.abs(m.clientX - e.clientX) > 3) { moved = true; place(m.clientX); } };
    d.canvas.onpointerup = d.canvas.onpointercancel = async u => {
      d.canvas.onpointermove = d.canvas.onpointerup = d.canvas.onpointercancel = null;
      const at = d[key];
      if (moved && at != null && u.type === 'pointerup') {
        if (next) await enterAt(next, t, at);
        else { await go('Seek', i, at); d.pos = at; d.hold = performance.now() + 150; }
      }
      d[key] = null;
    };
  };
  d.canvas.addEventListener('wheel', e => {
    e.preventDefault();
    view = Math.min(60, Math.max(4, view * Math.exp(e.deltaY * 0.004)));
    localStorage.view = view;
  }, { passive: false });
  $('decks').append(d.root);
  return d;
});

const OVERVIEW = 22, GUTTER = 50; // the strip under each lane, with elapsed and remaining time at its ends
// The engine reports its position in small jumps: follow it at a steady pace, and jump only on a real one.
function follow(d, s, now) {
  const dt = Math.min(0.1, (now - (d.at ?? now)) / 1000);
  d.at = now;
  if (d.scrub != null) return d.scrub;
  if (now < d.hold) return d.pos;
  let target = s.pos + (s.playing ? (now - stateAt) / 1000 * s.rate : 0);
  if (!s.playing || d.shown !== s.id || d.pos == null) { d.shown = s.id; return d.pos = target; }
  const wrap = s.looping && s.loopLen > 0;
  if (wrap && target >= s.loopIn + s.loopLen) target -= s.loopLen;
  d.pos += dt * s.rate;
  if (wrap && d.pos >= s.loopIn + s.loopLen) d.pos -= s.loopLen;
  let gap = target - d.pos;
  if (wrap && Math.abs(gap) > s.loopLen / 2) gap -= Math.sign(gap) * s.loopLen;
  d.pos = Math.abs(gap) > 0.25 ? target : d.pos + gap * 0.04;
  return d.pos;
}

const waiting = i => state.auto && i === state.nextDeck && state.next && state.mixing < 0;
const planOf = n => ({ style: n.style, bars: n.bars, aOut: n.aOut, bIn: n.bIn, aLoop: n.aLoop, aPlay: n.aPlay, bLoop: n.bLoop });
async function enterAt(n, t, sec) {
  const bIn = Math.max(0, Math.round((sec - t.offset) / n.barB));
  if (bIn === n.bIn) return;
  try {
    await call('EditTransition', n.from, n.to, { ...planOf(n), bIn });
    state.next = { ...n, bIn, bStart: t.offset + bIn * n.barB }; // until the engine confirms
    toast(`${t.title} entrera à ${clock(t.offset + bIn * n.barB)}`);
  } catch { /* already shown */ }
}

function paintDeck(i, now) {
  const d = deckEls[i], s = state.decks[i], t = byId.get(s.id);
  if (d.id !== s.id || d.track !== t) {
    d.id = s.id; d.track = t; d.rate = null;
    d.name.textContent = t ? t.title : 'Deck libre';
    d.artist.textContent = t ? t.artist : 'Double-clic sur un titre';
    d.cover.style.backgroundImage = t ? `url("/cover/${t.id}")` : '';
  }
  if (d.rate !== s.rate) {
    d.rate = s.rate;
    d.nums.replaceChildren(...(t ? [keyChip(t.key), el('span', { textContent: num(t.bpm * s.rate) }), Math.abs(s.rate - 1) > 0.0005 ? el('span', { textContent: (s.rate > 1 ? '+' : '') + num((s.rate - 1) * 100) + ' %' }) : null].filter(Boolean) : []));
  }
  d.root.classList.toggle('on', s.playing);
  d.root.classList.toggle('free', !t);
  setText(d.play, s.playing ? 'Pause' : 'Lire');
  d.play.setAttribute('aria-pressed', s.playing);
  d.loops.forEach((b, k) => b.setAttribute('aria-pressed', !!t && s.looping && Math.abs(s.loopLen - [1, 4, 8, 16][k] * 60 / t.bpm) < 0.001));
  for (const f of d.fx) f.button.setAttribute('aria-pressed', s[f.k] > 0);
  for (const k of d.knobs) if (document.activeElement !== k.input || !k.input.matches(':active')) k.input.value = s[k.k];

  const [g, w, h] = fit(d.canvas), wh = h - OVERVIEW, sec = view / w, x0 = Math.round(w * HEAD);
  if (!t) { setText(d.lyric, ''); return; }
  const pos = follow(d, s, now), next = state.next;
  const rate = s.playing ? s.rate : (i === state.nextDeck && next ? next.rate : 1), px = sec * rate;
  const PARK = 0.22 * w; // a track whose turn is far off waits here, in sight, then slides in on the beat
  let head = pos, start = 0;
  const upcoming = waiting(i);
  if (upcoming) {
    const c = state.decks[state.curDeck];
    const wait = (next.aStart - (deckEls[state.curDeck].scrub ?? deckEls[state.curDeck].pos ?? c.pos)) / c.rate + (next.style === 'cut' ? next.seconds : 0);
    const ahead = Math.max(0, Math.min(PARK, wait / sec));
    head = (d.entry ?? next.bStart) - ahead * px;
    start = d.entry != null ? 0 : x0 + ahead;
  }
  const X = p => x0 + (p - head) / px, from = p => head + (p - x0) * px, { out, into } = joins(t.id);
  const zone = (a, len, color) => { g.fillStyle = color; g.fillRect(X(a), 0, len / px, wh); };
  if (s.looping) zone(s.loopIn, s.loopLen, '#17483a');
  else if (upcoming && next.bLoopTimes > 1) zone(next.bStart, next.bLoopLen, '#17483a');
  else if (out?.aLoopLen) zone(out.aLoopStart, out.aLoopLen, '#17483a');
  if (start < w) {
    drawWave(g, t, start, w, 5, wh - 10, from(start), px, sec);
    if (upcoming && start > 0) { // what will be skipped stays visible, faintly
      g.globalAlpha = 0.25;
      drawWave(g, t, 0, start, 5, wh - 10, from(0), px, sec);
      g.globalAlpha = 1;
    }
    drawGrid(g, t, start, w, wh, from(start), px);
    drawVoice(g, t, start, w, wh - 3, 3, from(start), px);
  }
  if (!upcoming) { g.fillStyle = 'rgb(0 0 0 / .45)'; g.fillRect(0, 0, x0, wh); } // already played
  if (into) drawJoinZone(g, X(d.entry ?? into.bStart), overlap(into) / px, wh, 'Entrée', true);
  if (out) drawJoinZone(g, X(out.aStart), out.aLoopLen ? (out.aLoopStart + out.aLoopLen - out.aStart) / px : out.seconds / px, wh, 'Sortie', true);
  g.fillStyle = '#ff2d2d';
  g.fillRect(x0 - 1, 0, 2, wh);

  // whole track, for finding one's way and jumping
  const oy = h - OVERVIEW + 3, oh = OVERVIEW - 7, r = w - GUTTER, whole = t.duration / (r - GUTTER), at = GUTTER + pos / whole;
  drawWave(g, t, GUTTER, r, oy, oh, 0, whole, whole);
  drawVoice(g, t, GUTTER, r, h - 3, 2, 0, whole);
  g.fillStyle = 'rgb(0 0 0 / .6)';
  g.fillRect(GUTTER, oy, at - GUTTER, oh);
  g.save();
  g.translate(0, oy);
  if (into) drawJoinZone(g, GUTTER + (d.entry ?? into.bStart) / whole, overlap(into) / whole, oh);
  if (out) drawJoinZone(g, GUTTER + out.aStart / whole, Math.min(out.seconds, t.duration - out.aStart) / whole, oh);
  g.restore();
  g.fillStyle = '#ff2d2d';
  g.fillRect(at - 1, oy - 1, 2, oh + 3);
  // both from the same whole second, so they always add up to the track's length
  const gone = Math.floor(pos), left = Math.max(0, Math.round(t.duration) - gone);
  g.font = '700 16px "DIN Alternate"';
  g.textBaseline = 'middle';
  g.fillStyle = '#fff';
  g.textAlign = 'left';
  g.fillText(clock(gone), 7, h - OVERVIEW / 2);
  g.fillStyle = s.playing && left <= 30 ? '#ff6b5e' : '#fff';
  g.textAlign = 'right';
  g.fillText('−' + clock(left), w - 7, h - OVERVIEW / 2);
  let words = '';
  if (s.playing) {
    const lines = detail(t.id)?.lyrics, line = lines?.findLast(l => l.t <= pos);
    if (line && pos - line.t < 8) words = line.text;
  }
  setText(d.lyric, words);
}

function frame(now) {
  if (state) {
    // the deck on air first: the next one is placed relative to it
    for (let k = 0; k < 4; k++) paintDeck((state.curDeck + k) % 4, now);
    paintStatus(now);
  }
  requestAnimationFrame(frame);
}

// Where the set stands, counting only what is heard of each track.
let slots = new Map(), setLength = 0, setSummary = '';
function paintSetTime() {
  const slot = state.auto && !state.preview && slots.get(state.current);
  if (!slot) return setText($('setInfo'), setSummary);
  let gone = slot.at + (deckEls[state.curDeck].pos ?? 0) - slot.since;
  if (state.mixing >= 0) gone = (slots.get(state.next.to)?.at ?? gone) + state.mixing * state.next.seconds;
  gone = Math.floor(Math.max(0, Math.min(setLength, gone)));
  setText($('setInfo'), `${longClock(gone)} passé, ${longClock(Math.round(setLength) - gone)} restant`);
}
const longClock = s => s < 3600 ? clock(s) : `${Math.floor(s / 3600)}:${String(Math.floor(s % 3600 / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`;

function paintStatus(now) {
  const n = state.next;
  let msg = '';
  if (state.auto) {
    const c = state.decks[state.curDeck];
    if (state.mixing >= 0) msg = `Transition vers ${byId.get(n.to)?.title ?? ''}, encore ${clock((1 - state.mixing) * n.seconds)}`;
    else if (n) msg = `Prochaine transition dans ${clock((n.aStart - c.pos - (c.playing ? (now - stateAt) / 1000 : 0)) / c.rate)} : ${byId.get(n.to)?.title ?? ''} sur le deck ${LETTERS[state.nextDeck]}`;
    else msg = 'Dernier titre du set';
    if (state.preview) msg = 'Essai : ' + msg[0].toLowerCase() + msg.slice(1);
  }
  setText($('status'), msg);
  paintSetTime();
}

// ---- library

const COLS = [
  ['title', 'Titre', '26%'], ['artist', 'Artiste', '19%'], ['genre', 'Genre', '13%'],
  ['bpm', 'BPM', '62px'], ['key', 'Clé', '58px'], ['energy', 'Énergie', '72px'], ['duration', 'Durée', '62px'],
];
for (const [col, label, width] of COLS) {
  const th = el('th', {}, el('button', { textContent: label, onclick: () => { sort = { col, dir: sort.col === col ? -sort.dir : 1 }; renderTable(); } }));
  th.style.width = width; th.dataset.col = col;
  $('heads').append(th);
}
const keyRank = k => { const c = camelot(k); return c.n * 2 + !c.minor; };

function filtered() {
  const words = $('search').value.toLowerCase().split(/\s+/).filter(Boolean);
  const ref = $('compatible').checked && selected.size ? byId.get([...selected][0]) : null;
  const out = tracks.filter(t => (!ref || t === ref || fits(ref, t)) && words.every(w => {
    const range = w.match(/^(\d{2,3})-(\d{2,3})$/);
    if (range) return t.bpm >= +range[1] && t.bpm <= +range[2];
    if (/^\d{1,2}[ab]$/.test(w)) return keyName(t.key).toLowerCase() === w;
    return `${t.title} ${t.artist} ${t.album} ${t.genre}`.toLowerCase().includes(w);
  }));
  const v = t => sort.col === 'key' ? keyRank(t.key) : t[sort.col];
  return out.sort((a, b) => sort.dir * (typeof v(a) === 'string' ? v(a).localeCompare(v(b), 'fr') : v(a) - v(b)) || a.title.localeCompare(b.title, 'fr'));
}

const ROW = 28;
let drawn = '';
function renderTable() {
  drawn = '';
  shown = filtered();
  for (const th of $('heads').children) sort.col === th.dataset.col ? th.setAttribute('aria-sort', sort.dir > 0 ? 'ascending' : 'descending') : th.removeAttribute('aria-sort');
  renderRows();
  renderEmpty();
  renderSelection();
}
// Only the visible rows exist, so a library of thousands scrolls freely.
function renderRows() {
  const box = $('tableBox'), a = Math.max(0, Math.floor(box.scrollTop / ROW) - 10), b = Math.min(shown.length, a + Math.ceil(box.clientHeight / ROW) + 20);
  const range = a + '-' + b;
  if (range === drawn) { // same rows: keep them, a click or double-click may be under way
    for (const r of $('rows').children) if (r.dataset.id) r.setAttribute('aria-selected', selected.has(r.dataset.id));
    return;
  }
  drawn = range;
  const gap = n => { const r = el('tr'); r.style.height = n * ROW + 'px'; r.setAttribute('aria-hidden', true); return r; };
  const rows = shown.slice(a, b).map(t => {
    const meter = el('span', { className: 'meter', title: Math.round(t.energy * 100) + ' %' });
    meter.style.setProperty('--e', t.energy * 100 + '%');
    const cell = (text, className = '') => el('td', { textContent: text, title: text, className });
    const tr = el('tr', { onclick: e => pick(t.id, e), ondblclick: () => loadFree(t.id) },
      cell(t.title), cell(t.artist), cell(t.genre), cell(num(t.bpm), 'n'), el('td', {}, keyChip(t.key)), el('td', {}, meter), cell(clock(t.duration), 'n'));
    if (t.confidence < 0.3) tr.children[3].append(el('span', { textContent: ' ?', title: 'Tempo incertain : vérifie-le' }));
    tr.dataset.id = t.id;
    tr.setAttribute('aria-selected', selected.has(t.id));
    return tr;
  });
  $('rows').replaceChildren(...(a ? [gap(a)] : []), ...rows, ...(b < shown.length ? [gap(shown.length - b)] : []));
}
$('tableBox').addEventListener('scroll', renderRows);
new ResizeObserver(renderRows).observe($('tableBox'));

function renderEmpty() {
  const box = $('empty');
  box.hidden = shown.length > 0;
  if (shown.length) return;
  if (tracks.length) { box.replaceChildren(el('strong', { textContent: 'Aucun titre ne correspond' }), 'Essaie un autre mot, une clé comme 8A ou une plage comme 120-128.'); return; }
  if (state?.progress.total > state?.progress.done) { box.replaceChildren(el('strong', { textContent: 'Analyse en cours' }), 'Les titres arrivent ici au fur et à mesure.'); return; }
  box.replaceChildren(el('strong', { textContent: 'Dépose ta musique ici' }),
    'Glisse des dossiers ou des fichiers dans la fenêtre. Mixthree mesure le tempo, la clé, l’énergie et repère les voix. Tes fichiers ne sont jamais modifiés.',
    el('div', {}, el('button', { className: 'main', textContent: 'Ajouter des morceaux', onclick: () => go('ImportFiles') }), ' ', el('button', { textContent: 'Ajouter un dossier', onclick: () => go('ImportFolder') })));
}

function pick(id, e) {
  if (e.shiftKey && anchor) {
    const ids = shown.map(t => t.id), [a, b] = [ids.indexOf(anchor), ids.indexOf(id)].sort((x, y) => x - y);
    if (a >= 0) selected = new Set(ids.slice(a, b + 1));
  } else if (e.metaKey) {
    selected.has(id) ? selected.delete(id) : selected.add(id);
    anchor = id;
  } else {
    selected = new Set([id]);
    anchor = id;
  }
  $('compatible').checked && !e.shiftKey && !e.metaKey ? renderTable() : (renderRows(), renderSelection());
}
document.addEventListener('keydown', e => {
  if (e.target.matches('input, button')) return;
  if (e.metaKey && e.key === 'a') { selected = new Set(shown.map(t => t.id)); renderRows(); renderSelection(); }
  else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
    const i = shown.findIndex(t => t.id === anchor), n = Math.max(0, Math.min(shown.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)));
    if (!shown[n]) return;
    pick(shown[n].id, { shiftKey: false, metaKey: false });
    const box = $('tableBox'), y = n * ROW;
    if (y < box.scrollTop) box.scrollTop = y; else if (y + ROW * 2 > box.scrollTop + box.clientHeight) box.scrollTop = y + ROW * 2 - box.clientHeight;
  } else if (e.key === 'Enter' && anchor) loadFree(anchor);
  else if (e.key === ' ' && state) state.auto ? go('Pause') : go('TogglePlay', Math.max(0, state.decks.findIndex(d => d.playing)));
  else return;
  e.preventDefault();
});

function loadFree(id) {
  const from = state.auto ? state.settings.decks : 0;
  const i = state.decks.findIndex((d, k) => k >= from && !d.id), j = i >= 0 ? i : state.decks.findIndex((d, k) => k >= from && !d.playing);
  j < 0 ? toast('Tous les decks sont pris. Arrête le set ou un deck pour charger un titre.') : go('LoadDeck', j, id);
}

function renderSelection() {
  const box = $('selection'), ids = [...selected].filter(id => byId.has(id));
  $('build').textContent = ids.length > 1 ? `Trier les ${ids.length} titres choisis` : 'Trier et créer le set';
  box.hidden = !ids.length;
  if (!ids.length) return;
  const t = byId.get(ids[0]), one = ids.length === 1;
  const remove = el('button', { textContent: 'Retirer', title: 'Retire de la bibliothèque, sans toucher aux fichiers', onclick: () => {
    if (remove.dataset.sure) { selected.clear(); go('Remove', ids); } else { remove.dataset.sure = 1; remove.textContent = one ? 'Confirmer le retrait' : `Retirer ${ids.length} titres ?`; }
  } });
  const kids = [el('span', { textContent: one ? t.title : plural(ids.length, 'titre') + ' choisis' })];
  if (one) {
    const bpm = el('input', { value: num(t.bpm, 3), title: 'Corriger le tempo', onkeydown: e => { if (e.key === 'Enter') fix(+bpm.value.replace(',', '.')); } });
    bpm.setAttribute('aria-label', 'Tempo en BPM');
    const fix = async v => { try { bpm.disabled = true; await call('SetBPM', t.id, v || 0); } catch { bpm.disabled = false; } };
    kids.push(...LETTERS.split('').map((l, i) => el('button', { textContent: l, title: 'Charger sur le deck ' + l, onclick: () => go('LoadDeck', i, t.id) })), bpm,
      el('button', { textContent: '÷2', title: 'Tempo divisé par deux', onclick: () => fix(t.bpm / 2) }), el('button', { textContent: '×2', title: 'Tempo doublé', onclick: () => fix(t.bpm * 2) }),
      el('button', { textContent: 'Décaler d’un temps', title: 'Quand le premier temps de la mesure est mal placé', onclick: () => go('ShiftBeat', t.id, 1) }),
      ...[-5, 5].map(ms => el('button', { textContent: (ms > 0 ? '+' : '−') + '5 ms', title: 'Affiner la grille : ' + (ms > 0 ? 'plus tard' : 'plus tôt'), onclick: () => go('ShiftGrid', t.id, ms / 1000) })),
      el('button', { textContent: 'Finder', title: 'Montrer dans le Finder', onclick: () => go('Reveal', t.id) }));
  }
  const add = ids.filter(id => !set.some(s => s.id === id));
  if (add.length) kids.push(el('button', { textContent: 'Ajouter au set', onclick: () => arrange([...set.map(s => s.id), ...add]) }));
  box.replaceChildren(...kids, remove);
}

// ---- set

async function arrange(ids) { await go('Arrange', ids); await loadSet(); }
async function loadSet() { set = await api.Set() ?? []; renderSet(); renderSelection(); }

function renderSet() {
  const live = state?.current, rows = [];
  let total = 0, since = 0;
  slots = new Map();
  set.forEach((s, i) => {
    const t = byId.get(s.id);
    if (!t) return;
    const move = d => { const ids = set.map(x => x.id); [ids[i], ids[i + d]] = [ids[i + d], ids[i]]; arrange(ids); };
    const act = (text, title, fn, disabled = false) => { const b = el('button', { className: 'quiet', textContent: text, title, onclick: fn, disabled }); b.setAttribute('aria-label', `${title} : ${t.title}`); return b; };
    rows.push(el('li', { className: 'item' + (s.id === live ? ' live' : ''), ondblclick: () => go('StartSet', i) },
      el('b', { textContent: i + 1 }), keyChip(t.key), el('span', { title: `${t.title}, ${t.artist}` }, t.title + ' ', el('small', { textContent: t.artist })),
      el('div', {}, el('em', { textContent: num(t.bpm) }), el('div', { className: 'acts' },
        act('Lire', 'Lancer le set ici', () => go('StartSet', i)), act('↑', 'Monter', () => move(-1), i === 0), act('↓', 'Descendre', () => move(1), i === set.length - 1),
        act('×', 'Retirer du set', () => arrange(set.map(x => x.id).filter(x => x !== s.id)))))));
    const n = s.next;
    slots.set(s.id, { at: total, since });
    total += (n ? n.aStart : t.duration) - since;
    since = n ? n.bStart : 0;
    if (!n) return;
    const key = n.from + '>' + n.to, loops = [n.aLoop, n.bLoopTimes > 1].filter(Boolean).length;
    const join = el('button', { className: 'join', onclick: () => { openJoin = openJoin === key ? null : key; renderSet(); $('items').querySelector('[aria-expanded=true]')?.scrollIntoView({ block: 'center' }); } },
      `${STYLES[n.style]}, ${num(n.seconds)} s`, el('span', { textContent: [loops ? plural(loops, 'boucle') : '', n.layer ? '3 decks' : '', n.chorus ? 'refrain' : '', n.edited ? 'modifié' : '', n.inTime ? 'calé' : ''].filter(Boolean).join(', ') }), el('i', { textContent: 'à ' + clock(n.aStart) }));
    join.style.setProperty('--ka', keyColor(t.key));
    join.style.setProperty('--kb', keyColor(byId.get(n.to)?.key ?? 0));
    join.setAttribute('aria-expanded', openJoin === key);
    rows.push(el('li', {}, join));
  });
  if (!rows.length) {
    const li = el('li', { textContent: 'Le tri enchaîne les titres par tempo, clé et énergie, puis règle chaque transition. Sans sélection, toute la bibliothèque affichée est utilisée.' });
    li.style.cssText = 'padding: 6px 12px; color: var(--soft)';
    rows.push(li);
  }
  const top = $('items').scrollTop;
  $('items').replaceChildren(...rows);
  $('items').scrollTop = top;
  setLength = total;
  setSummary = set.length ? `${plural(set.length, 'titre')}, ${total >= 3600 ? Math.floor(total / 3600) + ' h ' + String(Math.floor(total % 3600 / 60)).padStart(2, '0') : Math.round(total / 60) + ' min'}` : '';
  $('run').disabled = !state?.auto && tracks.length < 2;
  $('preview').disabled = tracks.length < 2;
  renderEditor();
}

function renderEditor() {
  const n = set.find(s => s.next && s.next.from + '>' + s.next.to === openJoin)?.next, box = $('editor');
  box.hidden = !n;
  if (!n) return;
  const a = byId.get(n.from), b = byId.get(n.to);
  const plan = planOf(n);
  const edit = async patch => { await go('EditTransition', n.from, n.to, { ...plan, ...patch }); loadSet(); };
  const step = (label, value, down, up) => el('div', { className: 'step' }, el('span', { textContent: label }),
    ...[['−', down], [null], ['+', up]].map(([sign, patch]) => {
      if (!sign) return el('output', { textContent: value });
      const x = el('button', { textContent: sign, disabled: !patch, onclick: () => edit(patch) });
      x.setAttribute('aria-label', `${label} : ${sign === '+' ? 'augmenter' : 'réduire'}`);
      return x;
    }));
  const pow = (v, min, max) => [v > min ? v / 2 : null, v < max ? v * 2 : null];
  const [shorter, longer] = pow(n.bars, n.style === 'cut' ? 1 : 2, 32);
  const length = v => v && { bars: v, aLoop: Math.min(n.aLoop, v), aPlay: 0, bLoop: Math.min(n.bLoop, v) };
  const loop = (v, name, min) => { const s = [0, 1, 2, 4, 8].filter(x => x >= min && x <= n.bars), i = s.indexOf(v); return [i > 0 ? { [name]: s[i - 1] } : null, i < s.length - 1 ? { [name]: s[i + 1] } : null]; };
  const canvas = el('canvas');
  const cut = n.style === 'cut', styles = el('div', { className: 'styles' }, ...Object.entries(STYLES).map(([k, label]) => {
    const x = el('button', { textContent: label, onclick: () => edit({ style: k, ...(k === 'cut' ? { bLoop: 0, aPlay: 0, aLoop: n.aLoop || Math.min(2, n.bars) } : {}) }) });
    x.setAttribute('aria-pressed', n.style === k);
    return x;
  }));
  box.replaceChildren(canvas,
    el('div', { className: 'legend' }, el('span', { textContent: `Sortie à ${clock(n.aStart)}` }), el('span', { textContent: `Entrée à ${clock(n.bStart)}` })),
    el('ul', {}, ...n.why.map(w => el('li', { textContent: w }))), styles,
    el('div', { className: 'steps' },
      step('Départ de la sortie', clock(n.aStart), { aOut: n.aOut - 4 }, { aOut: n.aOut + 4 }), step('Point d’entrée', clock(n.bStart), { bIn: n.bIn - 4 }, { bIn: n.bIn + 4 }),
      step('Durée en mesures', n.bars, length(shorter), length(longer)), el('span'),
      step('Boucle sortante', n.aLoop || 'non', ...loop(n.aLoop, 'aLoop', cut ? 1 : 0)), cut ? el('span') : step('Boucle entrante', n.bLoop || 'non', ...loop(n.bLoop, 'bLoop', 0))),
    el('div', { className: 'edfoot' }, n.edited ? el('button', { textContent: 'Revenir au calcul', onclick: async () => { await go('ResetTransition', n.from, n.to); loadSet(); } }) : null,
      el('button', { textContent: 'Fermer', onclick: () => { openJoin = null; renderSet(); } })));
  drawJoin(canvas, n, a, b);
}

// The overlap, unrolled as it will be heard: loops are repeated on screen too.
function drawJoin(canvas, n, a, b, tries = 0) {
  if (!canvas.isConnected) return;
  if ((!wave(a.id) || !wave(b.id) || !detail(a.id) || !detail(b.id)) && tries < 40) setTimeout(() => drawJoin(canvas, n, a, b, tries + 1), 100);
  const [g, w, h] = fit(canvas), before = n.seconds * 0.35 + 4, sec = (n.seconds + 2 * before) / w, half = h / 2;
  const x0 = before / sec, x1 = x0 + n.seconds / sec;
  g.fillStyle = '#2c2c2c';
  g.fillRect(x0, 0, x1 - x0, h);
  const play = (t, y, from, x, to, rate) => { drawWave(g, t, x, to, y + 4, half - 9, from, sec * rate, sec); drawVoice(g, t, x, to, y + half - 4, 3, from, sec * rate); };
  const edges = [];
  if (n.aLoopLen) {
    const l = x0 + (n.aLoopStart - n.aStart) / sec;
    play(a, 0, n.aStart - before, 0, l, 1);
    for (let x = l; x < x1 - 1; x += n.aLoopLen / sec) { play(a, 0, n.aLoopStart, x, Math.min(x1, x + n.aLoopLen / sec), 1); edges.push([x, 0]); }
  } else play(a, 0, n.aStart - before, 0, x1, 1);
  const enter = n.style === 'cut' ? x1 : x0;
  let x = enter;
  for (let k = 1; k < n.bLoopTimes; k++) { const len = n.bLoopLen / n.rate / sec; play(b, half, n.bStart, x, x + len, n.rate); edges.push([x, half]); x += len; }
  if (n.bLoopTimes > 1) edges.push([x, half]);
  play(b, half, n.bStart, x, w, n.rate);
  g.fillStyle = '#fff';
  for (const [x, y] of edges) g.fillRect(x, y, 1, half);
  g.fillRect(x0 - 1, 0, 2, h);
  g.fillRect(x1 - 1, 0, 2, h);
}

// ---- top bar and polling

function settings(patch) { const s = { ...state.settings, ...patch }; state.settings = s; return go('SetSettings', s).then(loadSet); }
// One click is enough: without a set, make one first.
async function launch(how) {
  try {
    if (!set.length) await build();
    await call(how, 0);
  } catch { /* already shown */ }
}
$('run').onclick = () => state.auto ? go('StopSet') : launch('StartSet');
$('preview').onclick = () => launch('Preview');
$('pause').onclick = () => go('Pause');
$('now').onclick = () => go('MixNow');
// macOS only delivers the drop (to Go, with real paths) if the page accepts the drag.
let dragTimer;
const dragging = on => { clearTimeout(dragTimer); $('drop').hidden = !on; if (on) dragTimer = setTimeout(() => dragging(false), 1500); };
for (const type of ['dragenter', 'dragover']) addEventListener(type, e => {
  if (!e.dataTransfer.types.includes('Files')) return;
  e.preventDefault();
  e.dataTransfer.dropEffect = 'copy';
  dragging(true);
});
addEventListener('dragleave', e => { if (!e.relatedTarget) dragging(false); });
addEventListener('drop', e => { e.preventDefault(); dragging(false); });

const system = matchMedia('(prefers-color-scheme: dark)');
const applyTheme = () => { document.documentElement.dataset.theme = state?.settings.theme || (system.matches ? 'dark' : 'light'); };
system.onchange = applyTheme;
applyTheme();
$('theme').onchange = () => { settings({ theme: $('theme').value }); applyTheme(); };
$('files').onclick = () => go('ImportFiles');
$('import').onclick = () => go('ImportFolder');
$('four').onchange = () => settings({ decks: $('four').checked ? 4 : 2 });
$('online').onchange = () => settings({ onlineLyrics: $('online').checked });
$('volume').oninput = () => go('Volume', +$('volume').value);
$('search').oninput = $('compatible').onchange = () => { $('tableBox').scrollTop = 0; renderTable(); };
async function build() {
  const ids = selected.size > 1 ? shown.filter(t => selected.has(t.id)).map(t => t.id) : shown.map(t => t.id);
  $('build').disabled = true;
  try { await call('BuildSet', ids, selected.size === 1 ? [...selected][0] : ''); } finally { $('build').disabled = false; }
  $('items').scrollTop = 0;
  await loadSet();
}
$('build').onclick = () => build().catch(() => {});

let pressed = false; // redrawing a list under a pressed button would lose the click
addEventListener('pointerdown', () => pressed = true, true);
for (const type of ['pointerup', 'pointercancel', 'blur']) addEventListener(type, () => setTimeout(() => pressed = false), true);

let planned = -1;
async function poll() {
  try {
    const s = await api.State(), was = state;
    state = s; stateAt = performance.now();
    if (s.version !== version && !pressed) {
      version = s.version;
      tracks = await api.Tracks() ?? [];
      byId = new Map(tracks.map(t => [t.id, t]));
      details.clear();
      if (s.progress.done === s.progress.total) { waves.clear(); tiles.clear(); }
      renderTable();
      await loadSet();
    } else if (!pressed && planned !== s.planned) { planned = s.planned; await loadSet(); }
    else if (!was || was.current !== s.current || was.auto !== s.auto) renderSet();
    if (!was || was.progress.done !== s.progress.done || was.progress.total !== s.progress.total) renderProgress(s.progress);
    if (s.notice) { toast(s.notice); loadSet(); }
    setText($('run'), s.auto ? 'Arrêter le set' : 'Lancer le set');
    $('pause').hidden = $('now').hidden = !s.auto;
    $('preview').hidden = s.auto;
    setText($('pause'), s.paused ? 'Reprendre' : 'Pause');
    $('now').disabled = s.mixing >= 0 || !s.next;
    $('four').checked = s.settings.decks === 4;
    $('online').checked = s.settings.onlineLyrics;
    if ($('theme').value !== s.settings.theme) $('theme').value = s.settings.theme;
    applyTheme();
    $('four').disabled = s.auto;
    if (!$('volume').matches(':active')) $('volume').value = s.volume;
  } catch (e) { console.error(e); }
  setTimeout(poll, version < 0 ? 300 : 60);
}
function renderProgress(p) {
  const busy = p.done < p.total, box = $('progress');
  box.hidden = !busy;
  box.firstElementChild.style.backgroundSize = 100 * p.done / Math.max(1, p.total) + '% 100%';
  box.lastElementChild.textContent = `Analyse : ${p.done} sur ${p.total}`;
  if (!busy && p.failed?.length && p.failed.length !== failedSeen) toast(p.failed.length === 1 ? p.failed[0] : `${p.failed.length} fichiers n’ont pas pu être lus, dont ${p.failed[0]}`);
  failedSeen = p.failed?.length ?? 0;
  renderEmpty();
}
poll();
requestAnimationFrame(frame);
