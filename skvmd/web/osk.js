'use strict';
// Typing without a keyboard. On phones and tablets the Keyboard button opens
// the device's own keyboard, with a bar above it for the keys that one lacks.
// Elsewhere, or if chosen, the page draws a keyboard: a compact one in three
// pages on upright phones, a full one on wider screens. Both send key
// positions like a real keyboard, on the same channel (input.js), using the
// saved layout from the device. Ctrl, Shift, Alt, AltGr and Windows: a tap holds the key for the
// next key or click, two quick taps lock it, and a tap lets it go.
(() => {
  const SHIFT = 0xe1, ALTGR = 0xe6;
  const MODS = { 0xe0: 'Ctrl', 0xe1: 'Shift', 0xe2: 'Alt', 0xe3: 'Win', 0xe4: 'Ctrl', 0xe6: 'AltGr' };
  const NAMES = {
    0x28: 'Enter', 0x29: 'Esc', 0x2a: '⌫', 0x2b: 'Tab', 0x2c: 'Space', 0x39: 'Caps',
    0x46: 'PrtSc', 0x47: 'ScrLk', 0x48: 'Pause', 0x49: 'Ins', 0x4a: 'Home', 0x4b: 'PgUp', 0x4c: 'Del', 0x4d: 'End', 0x4e: 'PgDn',
    0x4f: '→', 0x50: '←', 0x51: '↓', 0x52: '↑', 0x65: 'Menu',
  };
  const SPOKEN = { 0x2a: 'Backspace', 0x4f: 'Right', 0x50: 'Left', 0x51: 'Down', 0x52: 'Up', 0xe3: 'Windows' };
  for (let i = 1; i <= 12; i++) NAMES[0x39 + i] = `F${i}`;
  const WIDE_PX = 700, LOW_WIDE_PX = 560; // from here the full keyboard fits
  const lowWindow = matchMedia('(max-height: 500px)'); // a phone held sideways
  // The device is held sideways. The window alone doesn't tell: in some
  // browsers the device's keyboard makes it lower than wide.
  const sideways = () => window.innerWidth > window.innerHeight
    && !window.screen.orientation?.type.startsWith('portrait');
  const LOCK_MS = 400;

  // Rows: a number is a key (its HID usage), 'x' text is a character of the
  // layout, [key, width] a wider key, '@' starts a command.
  const letters = (s) => [...s].map((c) => 0x04 + c.charCodeAt(0) - 97);
  const range = (a, n) => Array.from({ length: n }, (_, i) => a + i);
  const DIGITS = range(0x1e, 10);
  const TOOLS = [0x29, 0x2b, 0xe0, 0xe2, 0xe3, 0x50, 0x52, 0x51, 0x4f, '@hide'];
  const SYMBOLS = '!"£$%^&*()-_=+[]{}#~@\'/?\\|<>:;`¬€';

  function compactRows(page) {
    if (page === 'symbols') {
      const all = [...SYMBOLS].filter((c) => strokeFor(c));
      const n = Math.ceil(all.length / 3);
      return [TOOLS, DIGITS, all.slice(0, n), all.slice(n, 2 * n), all.slice(2 * n),
        [['@letters', 1.5], ['@functions', 1.2], ',', [0x2c, 3], '.', [0x2a, 1.5], [0x28, 1.8]]];
    }
    if (page === 'functions') {
      return [TOOLS, range(0x3a, 6), range(0x40, 6), [0x49, 0x4a, 0x4b, 0x46, 0x47, 0x48], [0x4c, 0x4d, 0x4e, 0x65, 0x39, ALTGR],
        [['@letters', 1.5], ['@symbols', 1.5], [0x2c, 3], [0x2a, 1.5], [0x28, 1.8]]];
    }
    return [TOOLS, DIGITS, letters('qwertyuiop'), ['', ...letters('asdfghjkl'), ''],
      [[SHIFT, 1.5], ...letters('zxcvbnm'), [0x2a, 1.5]],
      [['@symbols', 1.5], ['@functions', 1.2], ',', [0x2c, 4], '.', [0x28, 1.8]]];
  }

  // Above the phone's own keyboard.
  function barRows() {
    if (sideways()) { // one row: every other one costs a lot of the picture
      return moreKeys
        ? [range(0x3a, 12), [0x49, 0x4a, 0x4d, 0x4b, 0x4e, 0x46, 0x65, '@page', '@more', '@hide']]
        : [[0x29, 0x2b, 0xe0, SHIFT, 0xe2, 0xe3, 0x50, 0x52, 0x51, 0x4f, 0x4c, '@more', '@hide']];
    }
    return [[0x29, 0x2b, 0xe0, 0xe2, 0xe3, 0x50, 0x52, 0x51, 0x4f],
      ...(moreKeys ? [range(0x3a, 12)] : []),
      [SHIFT, 0x4c, 0x49, 0x4a, 0x4d, 0x4b, 0x4e, '@more', '@page', '@hide']];
  }

  function fullRows() {
    const uk = !!keys[0x64]; // a key next to the left Shift, and one next to Enter
    const low = lowWindow.matches; // five rows: the top two share a place
    const top = !low ? [
      [0x29, ...range(0x3a, 12), 0x46, 0x49, 0x4c],
      [0x35, ...DIGITS, 0x2d, 0x2e, [0x2a, 2], 0x4a],
    ] : moreKeys ? [[0x29, ...range(0x3a, 12), 0x46, 0x49, 0x4a, 0x65, 0xe4]]
      : [[0x29, 0x35, ...DIGITS, 0x2d, 0x2e, [0x2a, 1.5], 0x4c]];
    return [
      ...top,
      [[0x2b, 1.5], ...letters('qwertyuiop'), 0x2f, 0x30, uk ? ['', 1.5] : [0x31, 1.5], 0x4b],
      [[0x39, 1.75], ...letters('asdfghjkl'), 0x33, 0x34, ...(uk ? [0x32, [0x28, 1.25]] : [[0x28, 2.25]]), 0x4e],
      [[SHIFT, uk ? 1.25 : 2.25], ...(uk ? [0x64] : []), ...letters('zxcvbnm'), 0x36, 0x37, 0x38, [SHIFT, 1.75], 0x52, 0x4d],
      [[0xe0, 1.25], [0xe3, 1.25], [0xe2, 1.25], [0x2c, 5], [ALTGR, 1.25],
        ...(low ? [['@more', 1.25]] : [[0x65, 1.25], [0xe4, 1.25]]), '@hide', 0x50, 0x51, 0x4f],
    ];
  }

  const COMMANDS = {
    more: ['Fn', 'Function keys'], page: ['⌨', "Use the page's keyboard"], native: ['⌨', "Use this device's keyboard"],
    letters: ['abc', 'Letters'], symbols: ['#+=', 'Symbols'], functions: ['Fn', 'Function keys'], hide: ['▾', 'Hide the keyboard'],
  };

  const box = $('osk');
  let keys = {}; // usage -> what it types: [plain, Shift, AltGr]
  let page = 'letters';
  let shape = ''; // what is drawn
  let mode = ''; // '' closed, 'page' or 'native'
  let moreKeys = false; // F1 to F12, and others that have no place of their own
  const mods = new Map(); // held modifier -> { locked, time }
  const held = new Map(); // pointer -> { btn, usage, extra } of a key held down

  // The key and modifier for a character, or null if the layout has none.
  function strokeFor(c) {
    for (const [usage, chars] of Object.entries(keys)) {
      const i = chars.indexOf(c);
      if (i >= 0) return { usage: Number(usage), extra: [0, SHIFT, ALTGR][i] };
    }
    return null;
  }

  // ---- drawing ----

  function draw() {
    if (box.hidden) return;
    const wide = mode === 'page' && box.clientWidth >= (lowWindow.matches ? LOW_WIDE_PX : WIDE_PX);
    const next = mode === 'native' ? `bar ${moreKeys} ${sideways()}` : wide ? `full ${lowWindow.matches} ${moreKeys}` : page;
    if (next === shape) return;
    shape = next;
    box.classList.toggle('full', wide);
    box.classList.toggle('compact', mode === 'page' && !wide);
    const rows = mode === 'native' ? barRows() : wide ? fullRows() : compactRows(page);
    // Back to the device's own keyboard.
    if (mode === 'page' && touchScreen.matches) rows.at(-1).splice(wide ? -4 : 2, 0, '@native');
    box.replaceChildren(...rows.map((row) => {
      const div = document.createElement('div');
      div.className = 'osk-row';
      div.append(...row.map(keyButton));
      return div;
    }));
    paint();
  }

  function keyButton(k) {
    let [what, width] = Array.isArray(k) ? k : [k, 1];
    if (what === '') {
      const gap = document.createElement('span');
      gap.style.flexGrow = width === 1 ? 0.5 : width;
      return gap;
    }
    const b = document.createElement('button');
    b.type = 'button';
    b.tabIndex = -1;
    b.style.flexGrow = width;
    if (typeof what === 'string' && what[0] === '@' && what.length > 1) {
      const [text, spoken] = COMMANDS[what.slice(1)];
      b.dataset.cmd = what.slice(1);
      b.className = 'osk-side';
      b.textContent = text;
      b.setAttribute('aria-label', spoken);
      return b;
    }
    if (typeof what === 'string') {
      const s = strokeFor(what);
      b.dataset.usage = s?.usage ?? '';
      b.dataset.extra = s?.extra || '';
      b.dataset.char = what;
      b.textContent = what;
      return b;
    }
    b.dataset.usage = what;
    const name = MODS[what] || NAMES[what];
    if (name) {
      b.textContent = name;
      b.className = what === 0x2c ? '' : 'osk-side';
      if (SPOKEN[what]) b.setAttribute('aria-label', SPOKEN[what]);
      if (MODS[what]) b.dataset.mod = what;
    }
    return b;
  }

  // Labels follow Shift and AltGr; held modifiers are marked.
  function paint() {
    const level = mods.has(ALTGR) ? 2 : mods.has(SHIFT) ? 1 : 0;
    for (const b of box.querySelectorAll('button')) {
      const usage = Number(b.dataset.usage);
      if (b.dataset.mod) {
        const m = mods.get(usage);
        b.setAttribute('aria-pressed', String(!!m));
        b.classList.toggle('locked', !!m?.locked);
      } else if (b.dataset.cmd === 'more') {
        b.setAttribute('aria-pressed', String(moreKeys));
      } else if (keys[usage] && !b.dataset.char) {
        b.textContent = keys[usage][level] || keys[usage][0];
        const other = keys[usage][1];
        // Both characters of a key that isn't a letter, as on a real one.
        if (!level && other && other.toLowerCase() !== keys[usage][0]) b.dataset.shifted = other;
        else delete b.dataset.shifted;
      }
    }
  }

  // ---- keys ----

  function toggleMod(usage) {
    const m = mods.get(usage);
    if (!m) {
      mods.set(usage, { locked: false, time: Date.now() });
      input.sendKey(usage, true);
    } else if (!m.locked && Date.now() - m.time < LOCK_MS) {
      m.locked = true;
    } else {
      mods.delete(usage);
      input.sendKey(usage, false);
    }
    paint();
  }

  // After a key or a click: let go of the modifiers that aren't locked.
  function endOnce() {
    for (const [usage, m] of [...mods]) {
      if (m.locked) continue;
      mods.delete(usage);
      input.sendKey(usage, false);
    }
    paint();
  }

  function press(id, b) {
    if (b.dataset.cmd) {
      const cmd = b.dataset.cmd;
      if (cmd === 'hide') open('');
      else if (cmd === 'more') { moreKeys = !moreKeys; draw(); }
      else if (cmd === 'page') choose('page');
      else if (cmd !== 'native') { page = cmd; draw(); } // native: on click, below
      return;
    }
    if (!b.dataset.usage) return;
    const usage = Number(b.dataset.usage);
    flushText();
    if (b.dataset.mod) { toggleMod(usage); return; }
    clearEntry(); // the cursor may move: corrections of earlier text no longer fit
    if ([...held.values()].some((h) => h.usage === usage)) return;
    const need = Number(b.dataset.extra);
    const extra = need && !mods.has(need) ? need : 0;
    if (extra) input.sendKey(extra, true);
    input.sendKey(usage, true);
    b.classList.add('down');
    held.set(id, { b, usage, extra });
  }

  function release(id) {
    const h = held.get(id);
    if (!h) return;
    held.delete(id);
    h.b.classList.remove('down');
    input.sendKey(h.usage, false);
    if (h.extra) input.sendKey(h.extra, false);
    if (!held.size) endOnce();
  }

  box.addEventListener('pointerdown', (e) => {
    e.preventDefault(); // the remote screen keeps the focus
    const b = e.target.closest('button');
    if (!b || e.button) return;
    if (e.pointerType === 'mouse') b.setPointerCapture(e.pointerId);
    press(e.pointerId, b);
  });
  for (const t of ['pointerup', 'pointercancel']) window.addEventListener(t, (e) => release(e.pointerId));
  // Browsers open the device's keyboard only on a real click, so that key keeps it.
  const isNative = (e) => e.target.closest('button')?.dataset.cmd === 'native';
  box.addEventListener('touchstart', (e) => { if (!isNative(e)) e.preventDefault(); }, { passive: false });
  box.addEventListener('mousedown', (e) => e.preventDefault());
  box.addEventListener('contextmenu', (e) => e.preventDefault());
  // A screen reader clicks without a pointer.
  box.addEventListener('click', (e) => {
    const b = e.target.closest('button');
    if (isNative(e)) { choose('native'); return; }
    if (b && e.detail === 0) { press('click', b); release('click'); }
  });

  // Everything was released (focus lost, page hidden, viewer closed).
  input.onRelease = () => {
    for (const h of held.values()) h.b.classList.remove('down');
    held.clear();
    mods.clear();
    textQueue.length = 0;
    clearEntry();
    paint();
  };
  input.onClick = () => { clearEntry(); endOnce(); };

  // ---- the device's own keyboard ----

  // It types into a hidden field. Phones don't report keys but changes of the
  // text, also of words already typed (suggestions, dictation), so what
  // changed is sent: Backspaces, then the new characters. The padding gives
  // Backspace something to delete.
  const entry = $('entry');
  const PAD = [...'\u200b'.repeat(8)];
  const FIXED = { '\n': 0x28, '\t': 0x2b, ' ': 0x2c };
  const TEXT_MS = 10; // between characters: some computers miss faster ones
  let sent = PAD; // the field's characters that were dealt with
  const textQueue = [];
  let textTimer = 0;
  let noteTimer = 0;

  // The key strokes for a character; none if the layout doesn't have it.
  function strokes(c) {
    return [...(SMART[c] || c)].map((x) => (FIXED[x] ? { usage: FIXED[x], extra: 0 } : strokeFor(x))).filter(Boolean);
  }

  function clearEntry() {
    if (sent === PAD && entry.value === PAD.join('')) return;
    sent = PAD;
    entry.value = PAD.join('');
    entry.setSelectionRange(entry.value.length, entry.value.length);
  }

  function readEntry() {
    const now = [...entry.value];
    let same = 0;
    while (same < now.length && same < sent.length && now[same] === sent[same]) same++;
    let del = sent.slice(Math.max(same, PAD.length)).reduce((n, c) => n + strokes(c).length, 0);
    const intoPad = same < PAD.length;
    if (intoPad && !del) del = 1; // before the text typed here
    const added = now.slice(same).filter((c) => c !== PAD[0]);
    sent = now;
    for (let i = 0; i < del; i++) textQueue.push({ usage: 0x2a, extra: 0 });
    const missing = [];
    for (const c of added) {
      const s = strokes(c);
      if (!s.length) missing.push(c);
      textQueue.push(...s);
    }
    if (missing.length) note(`The keyboard layout can't type ${missing.join(' ')}`);
    const chord = [0xe0, 0xe2, 0xe3].some((m) => mods.has(m));
    sendText();
    if (intoPad || chord || added.includes('\n') || now.length > 300) clearEntry();
  }

  function sendText() {
    if (textTimer || !textQueue.length) return;
    sendStroke(textQueue.shift());
    textTimer = setTimeout(() => { textTimer = 0; sendText(); }, TEXT_MS);
  }

  // Before another key: what was typed goes first.
  function flushText() {
    clearTimeout(textTimer);
    textTimer = 0;
    while (textQueue.length) sendStroke(textQueue.shift());
  }

  function sendStroke({ usage, extra }) {
    // Ctrl and a capital C from the phone still means Ctrl+C.
    const chord = usage <= 0x1d && [0xe0, 0xe2, 0xe3].some((m) => mods.has(m));
    const add = extra && !chord && !mods.has(extra) ? extra : 0;
    if (add) input.sendKey(add, true);
    input.sendKey(usage, true);
    input.sendKey(usage, false);
    if (add) input.sendKey(add, false);
    if (mods.size) endOnce();
  }

  function note(text) {
    $('entry-note').textContent = text;
    $('entry-note').hidden = false;
    clearTimeout(noteTimer);
    noteTimer = setTimeout(() => { $('entry-note').hidden = true; }, 3000);
  }

  entry.addEventListener('input', readEntry);
  // Keys that change no text, from a keyboard attached to the tablet.
  entry.addEventListener('keydown', (e) => {
    const usage = HID_USAGE[e.code];
    if (!usage || MODS[usage] || e.isComposing || e.key.length === 1 || ['Enter', 'Backspace', 'CapsLock'].includes(e.key)) return;
    e.preventDefault();
    flushText();
    clearEntry();
    sendStroke({ usage, extra: 0 });
  });
  // Safari's Done, or another part of the page was tapped.
  entry.addEventListener('blur', () => { if (mode === 'native') open('', false); });

  // The keyboard covers the page: the bar and the picture stay above it. When
  // it was there and is gone (Android's back key), the bar goes too.
  let seen = false;
  function fit() {
    const v = window.visualViewport;
    const covered = mode === 'native' ? Math.max(0, Math.round(window.innerHeight - v.height - v.offsetTop)) : 0;
    document.documentElement.style.setProperty('--covered', `${covered}px`);
    if (mode !== 'native' || v.scale > 1.01) return;
    if (covered > 120) seen = true;
    else if (seen && v.offsetTop < 1) open('');
  }
  for (const t of ['resize', 'scroll']) window.visualViewport?.addEventListener(t, fit);

  // Held sideways there is no room for the page's buttons as well: they make
  // way, and the computer's name stays (style.css).
  function makeRoom() {
    document.body.classList.toggle('kb-wide', (mode === 'native' && sideways()) || (mode === 'page' && lowWindow.matches));
  }

  // ---- open and close ----

  // focus: false if the user has moved on to another part of the page.
  function open(next, focus = true) {
    if (next === mode) return;
    flushText();
    for (const id of [...held.keys()]) release(id);
    for (const usage of [...mods.keys()]) { mods.delete(usage); input.sendKey(usage, false); }
    mode = next;
    seen = false;
    input.typing = mode === 'native';
    box.hidden = !mode;
    shape = '';
    moreKeys = false;
    makeRoom();
    draw();
    if (window.visualViewport) fit();
    clearEntry();
    for (const id of ['osk-btn', 'full-osk']) $(id).setAttribute('aria-pressed', String(!!mode));
    if (focus) input.focus();
  }

  // The kind of keyboard last chosen in this browser.
  const KIND_KEY = 'skvm-keyboard';
  function choose(kind) {
    try { localStorage.setItem(KIND_KEY, kind); } catch { /* until the page closes */ }
    open(kind);
  }
  function kind() {
    if (!touchScreen.matches) return 'page'; // app.js
    try { return localStorage.getItem(KIND_KEY) === 'page' ? 'page' : 'native'; } catch { return 'native'; }
  }

  for (const id of ['osk-btn', 'full-osk']) {
    $(id).addEventListener('click', () => open(mode ? '' : kind()));
    // Keeps the focus where it is: losing it would close the keyboard first.
    $(id).addEventListener('mousedown', (e) => e.preventDefault());
  }
  new ResizeObserver(() => { makeRoom(); draw(); }).observe($('viewer'));

  // The layouts of the device and the one saved (viewer.js).
  window.renderKeyboard = (layouts, saved) => {
    keys = layouts.find((l) => l.id === saved)?.keys || {};
    shape = '';
    draw();
  };
})();
