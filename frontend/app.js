const $ = id => document.getElementById(id);
const api = window.go.main.App;
const LETTERS = 'ABCD', WAVE_RATE = 150, HEAD = 0.34, VIEW = 26; // seconds shown in a lane
const STYLES = { blend: 'Fondu', filter: 'Filtré', cut: 'Enchaîné' };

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
// Draws a track so that second `from` sits at x0; level in the key colour, highs in white.
function drawWave(g, t, x0, x1, y, h, from, secPerPx, alpha = 1) {
  const data = wave(t.id);
  if (!data) return;
  const mid = y + h / 2, scale = h / 2 / 255 * Math.min(1.5, 1.2 * Math.sqrt(t.gain / 0.6)), n = data.length / 3;
  const colors = [keyColor(t.key), 'rgb(0 0 0 / 0.35)', '#fff'], paths = [new Path2D(), new Path2D(), new Path2D()];
  for (let x = Math.floor(x0); x < x1; x++) {
    const a = Math.floor((from + (x - x0) * secPerPx) * WAVE_RATE);
    const b = Math.max(a + 1, Math.floor((from + (x + 1 - x0) * secPerPx) * WAVE_RATE));
    if (b <= 0 || a >= n) continue;
    const m = [0, 0, 0];
    for (let i = Math.max(0, a); i < Math.min(n, b); i++) for (let k = 0; k < 3; k++) m[k] = Math.max(m[k], data[i * 3 + k]);
    const v = [Math.max(m[0], m[1]), Math.min(m[1], m[0]) * 0.5, m[2] * 0.4];
    for (let k = 0; k < 3; k++) { const s = Math.min(h / 2, v[k] * scale); paths[k].rect(x, mid - s, 1, s * 2); }
  }
  g.globalAlpha = alpha;
  paths.forEach((p, k) => { g.fillStyle = colors[k]; g.fill(p); });
  g.globalAlpha = 1;
}
function drawBars(g, t, x0, x1, y, h, from, secPerPx) {
  const bar = 240 / t.bpm;
  for (let i = Math.max(0, Math.ceil((from - t.offset) / bar)); ; i++) {
    const s = t.offset + i * bar, x = x0 + (s - from) / secPerPx;
    if (x > x1 || s > t.duration) break;
    const phrase = (i - t.phrase + 800) % 8 === 0;
    g.fillStyle = phrase ? '#fff' : '#889192';
    g.fillRect(x, y, 1, phrase ? 11 : 5);
  }
}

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
  d.knobs = [['vol', 'Volume', 0], ['high', 'Aigus', 0], ['mid', 'Médiums', 0], ['low', 'Basses', 0]].map(([k, label]) => {
    const input = el('input', { type: 'range', min: 0, max: 1, step: 0.01, oninput: () => go('Knob', i, k, +input.value), ondblclick: () => { input.value = k === 'vol' ? 1 : 0.5; input.oninput(); } });
    input.setAttribute('aria-label', `${label}, deck ${letter}`);
    return { k, label, input };
  });
  d.root = el('article', { className: 'deck' },
    el('div', { className: 'who' }, el('div', { className: 'letter', textContent: letter }), d.cover, el('div', {}, d.name, d.artist, d.nums)),
    el('div', { className: 'screen' }, d.canvas, d.lyric),
    el('div', { className: 'ctl' }, el('div', { className: 'btns' }, d.play, d.sync, ...d.loops),
      el('div', { className: 'knobs' }, ...d.knobs.flatMap(k => [el('span', { textContent: k.label }), k.input]))));
  d.root.setAttribute('aria-label', 'Deck ' + letter);
  d.canvas.onclick = e => {
    const s = state?.decks[i];
    if (!s?.id) return;
    const t = byId.get(s.id), box = d.canvas.getBoundingClientRect(), y = e.clientY - box.top, x = (e.clientX - box.left) / box.width;
    go('Seek', i, y > box.height - 14 ? x * t.duration : Math.max(0, s.pos + (x - HEAD) * VIEW * s.rate));
  };
  $('decks').append(d.root);
  return d;
});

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
  d.play.textContent = s.playing ? 'Pause' : 'Lire';
  d.play.setAttribute('aria-pressed', s.playing);
  d.loops.forEach((b, k) => b.setAttribute('aria-pressed', !!t && s.looping && Math.abs(s.loopLen - [1, 4, 8, 16][k] * 60 / t.bpm) < 0.001));
  for (const k of d.knobs) if (document.activeElement !== k.input || !k.input.matches(':active')) k.input.value = s[k.k];

  const [g, w, h] = fit(d.canvas), wh = h - 14, sec = VIEW / w, x0 = w * HEAD;
  d.lyric.textContent = '';
  if (!t) return;
  let pos = s.pos;
  if (s.playing) {
    pos += (now - stateAt) / 1000 * s.rate;
    if (s.looping && pos > s.loopIn + s.loopLen) pos -= s.loopLen;
  }
  const next = state.next, rate = s.playing ? s.rate : (i === state.nextDeck && next ? next.rate : 1);
  let head = pos, start = 0;
  const upcoming = i === state.nextDeck && next && state.mixing < 0;
  if (upcoming) { // place the next track where it will come in
    const c = state.decks[state.curDeck];
    const cp = c.pos + (c.playing ? (now - stateAt) / 1000 * c.rate : 0);
    const wait = (next.aStart - cp) / c.rate + (next.style === 'cut' ? next.seconds : 0);
    head = next.bStart - wait * rate;
    start = Math.max(0, x0 + wait / sec);
  }
  const px = sec * rate, from = head - x0 * px, begin = Math.max(start, 0);
  if (s.looping || upcoming && next.bLoopTimes > 1) {
    const li = s.looping ? s.loopIn : next.bStart, ll = s.looping ? s.loopLen : next.bLoopLen;
    g.fillStyle = '#3a4546';
    g.fillRect(x0 + (li - head) / px, 0, ll / px, wh);
  }
  if (i === state.curDeck && state.auto && next) { // where this deck leaves
    const a = x0 + (next.aStart - head) / px, len = next.seconds / sec;
    if (state.mixing < 0) {
      g.fillStyle = '#263031';
      g.fillRect(a, 0, len, wh);
      if (next.aLoopLen) { g.fillStyle = '#3a4546'; g.fillRect(x0 + (next.aLoopStart - head) / px, 0, next.aLoopLen / px, wh); }
      g.fillStyle = '#fff';
      g.fillRect(a, 0, 2, wh);
    }
  }
  drawWave(g, t, begin, w, 8, wh - 10, from + begin * px, px, s.playing || !state.auto ? 1 : 0.6);
  drawBars(g, t, begin, w, 0, wh, from + begin * px, px);
  g.fillStyle = '#fff';
  g.fillRect(x0 - 1, 0, 2, wh);
  // whole track, for finding one's way and jumping
  g.fillStyle = '#4a5556';
  g.fillRect(0, h - 9, w, 5);
  g.fillStyle = keyColor(t.key);
  g.fillRect(0, h - 9, w * Math.min(1, pos / t.duration), 5);
  if (s.playing) {
    const lines = detail(t.id)?.lyrics, line = lines?.findLast(l => l.t <= pos);
    if (line && pos - line.t < 8) d.lyric.textContent = line.text;
  }
}

function frame(now) {
  if (state) {
    for (let i = 0; i < 4; i++) paintDeck(i, now);
    paintStatus(now);
  }
  requestAnimationFrame(frame);
}

function paintStatus(now) {
  const n = state.next;
  let msg = '';
  if (state.auto) {
    const c = state.decks[state.curDeck];
    if (state.mixing >= 0) msg = `Transition vers ${byId.get(n.to)?.title ?? ''}, encore ${clock((1 - state.mixing) * n.seconds)}`;
    else if (n) msg = `Prochaine transition dans ${clock((n.aStart - c.pos - (c.playing ? (now - stateAt) / 1000 : 0)) / c.rate)} : ${byId.get(n.to)?.title ?? ''} sur le deck ${LETTERS[state.nextDeck]}`;
    else msg = 'Dernier titre du set';
  }
  if ($('status').textContent !== msg) $('status').textContent = msg;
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
function renderTable() {
  shown = filtered();
  for (const th of $('heads').children) sort.col === th.dataset.col ? th.setAttribute('aria-sort', sort.dir > 0 ? 'ascending' : 'descending') : th.removeAttribute('aria-sort');
  renderRows();
  renderEmpty();
  renderSelection();
}
// Only the visible rows exist, so a library of thousands scrolls freely.
function renderRows() {
  const box = $('tableBox'), a = Math.max(0, Math.floor(box.scrollTop / ROW) - 10), b = Math.min(shown.length, a + Math.ceil(box.clientHeight / ROW) + 20);
  const gap = n => { const r = el('tr'); r.style.height = n * ROW + 'px'; r.setAttribute('aria-hidden', true); return r; };
  const rows = shown.slice(a, b).map(t => {
    const meter = el('span', { className: 'meter', title: Math.round(t.energy * 100) + ' %' });
    meter.style.setProperty('--e', t.energy * 100 + '%');
    const cell = (text, className = '') => el('td', { textContent: text, title: text, className });
    const tr = el('tr', { onclick: e => pick(t.id, e), ondblclick: () => loadFree(t.id) },
      cell(t.title), cell(t.artist), cell(t.genre), cell(num(t.bpm), 'n'), el('td', {}, keyChip(t.key)), el('td', {}, meter), cell(clock(t.duration), 'n'));
    if (t.confidence < 0.3) tr.children[3].append(el('span', { textContent: ' ?', title: 'Tempo incertain : vérifie-le' }));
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
    el('button', { className: 'main', textContent: 'Importer un dossier', onclick: () => go('ImportFolder') }));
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
    total += (n ? n.aStart : t.duration) - since;
    since = n ? n.bStart : 0;
    if (!n) return;
    const key = n.from + '>' + n.to, loops = [n.aLoop, n.bLoopTimes > 1].filter(Boolean).length;
    const join = el('button', { className: 'join', onclick: () => { openJoin = openJoin === key ? null : key; renderSet(); $('items').querySelector('[aria-expanded=true]')?.scrollIntoView({ block: 'center' }); } },
      `${STYLES[n.style]}, ${num(n.seconds)} s`, el('span', { textContent: [loops ? plural(loops, 'boucle') : '', n.layer ? '3 decks' : '', n.edited ? 'modifié' : ''].filter(Boolean).join(', ') }), el('i', { textContent: 'à ' + clock(n.aStart) }));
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
  $('setInfo').textContent = set.length ? `${plural(set.length, 'titre')}, ${total >= 3600 ? Math.floor(total / 3600) + ' h ' + String(Math.floor(total % 3600 / 60)).padStart(2, '0') : Math.round(total / 60) + ' min'}` : '';
  $('run').disabled = !set.length && !state?.auto;
  renderEditor();
}

function renderEditor() {
  const n = set.find(s => s.next && s.next.from + '>' + s.next.to === openJoin)?.next, box = $('editor');
  box.hidden = !n;
  if (!n) return;
  const a = byId.get(n.from), b = byId.get(n.to);
  const plan = { style: n.style, bars: n.bars, aOut: n.aOut, bIn: n.bIn, aLoop: n.aLoop, aPlay: n.aPlay, bLoop: n.bLoop };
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
  if ((!wave(a.id) || !wave(b.id)) && tries < 40) setTimeout(() => drawJoin(canvas, n, a, b, tries + 1), 100);
  const [g, w, h] = fit(canvas), before = n.seconds * 0.35 + 4, sec = (n.seconds + 2 * before) / w, half = h / 2;
  const x0 = before / sec, x1 = x0 + n.seconds / sec;
  g.fillStyle = '#263031';
  g.fillRect(x0, 0, x1 - x0, h);
  const play = (t, y, from, x, to, rate) => { drawWave(g, t, x, to, y + 4, half - 8, from, sec * rate); };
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
$('run').onclick = () => state.auto ? go('StopSet') : go('StartSet', 0);
$('pause').onclick = () => go('Pause');
$('now').onclick = () => go('MixNow');
$('import').onclick = () => go('ImportFolder');
$('four').onchange = () => settings({ decks: $('four').checked ? 4 : 2 });
$('online').onchange = () => settings({ onlineLyrics: $('online').checked });
$('volume').oninput = () => go('Volume', +$('volume').value);
$('search').oninput = $('compatible').onchange = () => { $('tableBox').scrollTop = 0; renderTable(); };
$('build').onclick = async () => {
  const ids = selected.size > 1 ? shown.filter(t => selected.has(t.id)).map(t => t.id) : shown.map(t => t.id);
  $('build').disabled = true;
  await go('BuildSet', ids, selected.size === 1 ? [...selected][0] : '');
  $('build').disabled = false;
  $('items').scrollTop = 0;
  loadSet();
};

async function poll() {
  try {
    const s = await api.State(), was = state;
    state = s; stateAt = performance.now();
    if (s.version !== version) {
      version = s.version;
      tracks = await api.Tracks() ?? [];
      byId = new Map(tracks.map(t => [t.id, t]));
      details.clear();
      if (s.progress.done === s.progress.total) waves.clear();
      renderTable();
      await loadSet();
    } else if (!was || was.current !== s.current || was.auto !== s.auto) renderSet();
    if (!was || was.progress.done !== s.progress.done || was.progress.total !== s.progress.total) renderProgress(s.progress);
    if (s.notice) { toast(s.notice); loadSet(); }
    $('run').textContent = s.auto ? 'Arrêter le set' : 'Lancer le set';
    $('pause').hidden = $('now').hidden = !s.auto;
    $('pause').textContent = s.paused ? 'Reprendre' : 'Pause';
    $('now').disabled = s.mixing >= 0 || !s.next;
    $('four').checked = s.settings.decks === 4;
    $('online').checked = s.settings.onlineLyrics;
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
