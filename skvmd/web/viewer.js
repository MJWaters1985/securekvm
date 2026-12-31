'use strict';
// Viewer settings and tools: the owner's key combinations, the keyboard
// layout, the video quality, which computers are kept awake or use the
// relative mouse, and the addresses for Wake-on-LAN are saved on the device
// (GET/POST /api/viewer), and so are the computers' names
// (POST /api/settings/computers); scrolling, the pointer, touch and the live
// figures are saved in this browser. Also full screen and
// screenshots. Uses $, api, input, pc and renderStatus from app.js, call from
// settings.js, TouchControl from touch.js. Names are inserted with
// textContent, never as HTML.

let viewerCfg = null; // the last GET /api/viewer
let figures = ''; // shown in the status line (app.js)

async function loadViewer() {
  const r = await api('/api/viewer');
  if (!r.ok) return;
  viewerCfg = await r.json();
  renderViewer();
}

// Whether the KVM has a switch: from the settings (settings.js) or from the
// status of the picture (switch.js), whichever came first.
const manyComputers = () => !!(current?.names?.length || lastSwitch?.present);

// "NAS", or "computer 2" for a port without a name; computerTitle is for the
// start of a sentence and for labels.
function portName(port) { return computerNames[port - 1] || (manyComputers() ? `computer ${port}` : 'the computer'); }
function computerTitle(port) { return computerNames[port - 1] || (manyComputers() ? `Computer ${port}` : 'The computer'); }

async function saveViewer(change, msgEl, done) {
  const data = await call('/api/viewer', change, msgEl);
  if (!data) return false;
  viewerCfg.settings = data.settings;
  renderViewer();
  said(msgEl, done);
  return true;
}

function renderViewer() {
  const s = viewerCfg.settings;
  window.renderShortcuts?.(s.shortcuts); // keys.js
  window.renderLayouts?.(viewerCfg.layouts, s.layout); // paste.js
  window.renderKeyboard?.(viewerCfg.layouts, s.layout); // osk.js

  fillChoices($('viewer-quality'), viewerCfg.qualities, (q) => `${q.name} (${q.mbps} Mbit/s)`, s.quality);
  fillChoices($('viewer-layout'), viewerCfg.layouts, (l) => l.name, s.layout);
  renderNames();
  applyMouse();
  renderSaving();

  const body = $('shortcut-table').tBodies[0];
  body.replaceChildren(...s.shortcuts.map((k, i) => {
    const tr = document.createElement('tr');
    for (const text of [k.name, k.keys.map(keyLabel).join('+')]) {
      const td = document.createElement('td');
      td.textContent = text;
      tr.append(td);
    }
    const td = document.createElement('td');
    td.className = 'actions';
    const del = document.createElement('button');
    del.type = 'button';
    del.className = 'secondary';
    del.textContent = 'Remove';
    del.setAttribute('aria-label', `Remove ${k.name}`);
    del.addEventListener('click', () => saveViewer(
      { shortcuts: viewerCfg.settings.shortcuts.filter((_, j) => j !== i) }, $('shortcut-msg'), 'Removed.'));
    td.append(del);
    tr.append(td);
    return tr;
  }));
  $('shortcut-table').hidden = !s.shortcuts.length;
  $('shortcut-add').disabled = s.shortcuts.length >= viewerCfg.max_shortcuts;
}

// The parts that show the computers' names (also from switch.js).
function renderNames() {
  if (!$('port-names-form').contains(document.activeElement)) {
    for (const n of [1, 2, 3, 4]) $(`port-name-${n}`).value = computerNames[n - 1] || '';
  }
  for (const e of document.querySelectorAll('.many-computers')) e.hidden = !manyComputers();
  if (!viewerCfg) return;
  perComputer('keep-awake', 'keep_awake', 'Saved.');
  perComputer('relative-mouse', 'relative_mouse', 'Saved. The keyboard and mouse reconnect if this added or removed the second mouse.');
  portBoxes('local-rest', local.rest);
  renderWake();
}

// A box for each computer, ticked as in the list. A KVM without a switch uses
// only the first entry, and its box says what it does.
function portBoxes(id, list) {
  const many = manyComputers();
  const boxes = (many ? list : list.slice(0, 1)).map((on, i) => {
    const c = document.createElement('input');
    c.type = 'checkbox';
    c.id = `${id}-${i + 1}`;
    c.dataset.port = i + 1;
    c.checked = on;
    return c;
  });
  $(id).replaceChildren(...boxes.map((c, i) => {
    const l = document.createElement('label');
    l.className = 'check';
    l.append(c, ` ${many ? computerTitle(i + 1) : $(id).dataset.one}`);
    return l;
  }));
  return boxes;
}

// The same for the list called key in the settings of the KVM.
function perComputer(id, key, done) {
  portBoxes(id, viewerCfg.settings[key]).forEach((c, i) => c.addEventListener('change', async () => {
    const list = viewerCfg.settings[key].map((v, j) => (j === i ? c.checked : v));
    if (!await saveViewer({ [key]: list }, $(`${id}-msg`), done)) c.checked = !c.checked;
  }));
}

// The kind of mouse of the computer that is selected (also from switch.js).
function applyMouse() {
  input.setRelative(!!viewerCfg?.settings.relative_mouse[selectedPort() - 1]);
}
// ---- Wake-on-LAN ----

for (let i = 1; i <= 4; i++) {
  const l = document.createElement('label');
  l.htmlFor = `wake-mac-${i}`;
  const c = document.createElement('input');
  Object.assign(c, { id: l.htmlFor, maxLength: 24, autocomplete: 'off', spellcheck: false, placeholder: '02:00:5e:10:20:30' });
  $('wake-macs').append(l, c);
}

function renderWake() {
  const s = viewerCfg.settings;
  const many = manyComputers();
  s.wake_macs.forEach((m, i) => {
    const mac = $(`wake-mac-${i + 1}`);
    const label = $('wake-macs').querySelector(`label[for="${mac.id}"]`);
    mac.value = m;
    label.textContent = many ? computerTitle(i + 1) : 'MAC address';
    mac.hidden = label.hidden = !many && i > 0;
  });
  showWake();
}

const selectedPort = () => (lastSwitch?.present ? lastSwitch.port : 1);

// The button is there only while a computer with an address is selected
// (also from switch.js).
function showWake() {
  const on = !$('viewer').hidden && viewerCfg?.settings.wake_macs[selectedPort() - 1];
  $('wake-btn').hidden = !on;
  if (!$('wake-btn').disabled) setLabel($('wake-btn'), `Wake ${portName(selectedPort())}`);
  const cover = $('no-picture-wake');
  cover.hidden = !on || !lastVideo.startsWith('no signal') || !!lost;
  if (!cover.disabled) setLabel(cover, `Wake ${portName(selectedPort())}`);
}

$('wake-form').addEventListener('submit', (e) => {
  e.preventDefault();
  saveViewer({ wake_macs: [1, 2, 3, 4].map((n) => $(`wake-mac-${n}`).value) }, $('wake-msg'), 'Saved.');
});

// The second button is on the cover that says there is no picture.
for (const id of ['wake-btn', 'no-picture-wake']) {
  $(id).addEventListener('click', async () => {
    const b = $(id);
    const name = portName(selectedPort());
    b.disabled = true;
    const r = await api('/api/wake', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ port: selectedPort() }),
    }).catch(() => null);
    notify(r?.ok ? `Wake signal sent to ${name}.` : `The wake signal for ${name} couldn't be sent.`);
    setTimeout(() => { b.disabled = false; showWake(); }, 3000);
  });
}

// The computer in the browser's tab, and beside the picture while a keyboard
// hides the page's buttons.
function showTitle() {
  const name = pc && lastSwitch?.present ? portName(lastSwitch.port) : '';
  document.title = name ? `${name} · SecureKVM` : 'SecureKVM';
  if ($('kb-name').textContent !== name) $('kb-name').textContent = name;
  setLabel($('settings-close'), name ? `Back to ${name}` : 'Back to the picture');
}

input.onLockError = () => notify("The browser didn't give the mouse to this page. Wait a second, then click the picture again.");

function fillChoices(sel, list, label, value) {
  sel.replaceChildren(...list.map((c) => {
    const o = document.createElement('option');
    o.value = c.id;
    o.textContent = label(c);
    return o;
  }));
  sel.value = value;
}

// ---- keys for the owner's combinations ----

const MOD_KEYS = [['Ctrl', 0xe0], ['Shift', 0xe1], ['Alt', 0xe2], ['Windows', 0xe3]];
const PLAIN_KEYS = (() => {
  const out = [];
  for (let i = 0; i < 26; i++) out.push([String.fromCharCode(65 + i), 0x04 + i]);
  for (let i = 1; i <= 10; i++) out.push([String(i % 10), 0x1d + i]);
  for (let i = 1; i <= 12; i++) out.push([`F${i}`, 0x39 + i]);
  return out.concat([
    ['Enter', 0x28], ['Esc', 0x29], ['Backspace', 0x2a], ['Tab', 0x2b], ['Space', 0x2c],
    ['Insert', 0x49], ['Delete', 0x4c], ['Home', 0x4a], ['End', 0x4d], ['Page Up', 0x4b], ['Page Down', 0x4e],
    ['Left', 0x50], ['Right', 0x4f], ['Up', 0x52], ['Down', 0x51],
    ['Print Screen', 0x46], ['Scroll Lock', 0x47], ['Pause', 0x48], ['Num Lock', 0x53], ['Caps Lock', 0x39], ['Menu', 0x65],
  ]);
})();

function keyLabel(usage) {
  const k = MOD_KEYS.concat(PLAIN_KEYS).find(([, u]) => u === usage);
  return k ? k[0] : `key ${usage}`;
}

for (const [name, usage] of MOD_KEYS) {
  const l = document.createElement('label');
  l.className = 'check';
  const c = document.createElement('input');
  c.type = 'checkbox';
  c.value = usage;
  l.append(c, ' ' + name);
  $('shortcut-mods').append(l);
}
for (const [name, usage] of [['(no other key)', ''], ...PLAIN_KEYS]) {
  const o = document.createElement('option');
  o.value = usage;
  o.textContent = name;
  $('shortcut-key').append(o);
}

$('shortcut-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const boxes = [...$('shortcut-mods').querySelectorAll('input')];
  const keys = boxes.filter((c) => c.checked).map((c) => Number(c.value));
  if ($('shortcut-key').value) keys.push(Number($('shortcut-key').value));
  if (!keys.length) { $('shortcut-msg').textContent = 'Choose at least one key.'; return; }
  const shortcuts = viewerCfg.settings.shortcuts.concat({ name: $('shortcut-name').value, keys });
  if (!await saveViewer({ shortcuts }, $('shortcut-msg'), 'Added. It is at the top of the Keys menu.')) return;
  $('shortcut-form').reset();
});

$('viewer-quality').addEventListener('change', async (e) => {
  if (!await saveViewer({ quality: e.target.value }, $('viewer-quality-msg'), 'Saved. The picture restarts.')) {
    e.target.value = viewerCfg.settings.quality;
  }
});

// ---- saving data ----

// The lowest quality, one button away: for a phone network or slow Wi-Fi. The
// KVM has one video encoder, so it is the same for everyone who is watching,
// and it stays until someone turns it off.
const LOW = 'low';
const BEFORE_KEY = 'skvm-quality-before'; // what to go back to, in this browser
const savingData = () => viewerCfg?.settings.quality === LOW;

function renderSaving() {
  $('data-btn').setAttribute('aria-checked', String(savingData()));
  $('data-chip').hidden = !savingData();
  if (savingData()) $('slow').hidden = true;
}

async function saveData(on) {
  $('slow').hidden = true;
  if (!viewerCfg || on === savingData()) return;
  let quality = LOW;
  if (on) {
    try { localStorage.setItem(BEFORE_KEY, viewerCfg.settings.quality); } catch { /* back to High then */ }
  } else {
    let before = null;
    try { before = localStorage.getItem(BEFORE_KEY); } catch { /* storage is off */ }
    quality = viewerCfg.qualities.some((q) => q.id === before && before !== LOW) ? before : 'high';
  }
  const msg = document.createElement('span');
  const ok = await saveViewer({ quality }, msg, '').catch(() => { msg.textContent = "the KVM didn't answer"; });
  if (!ok) notify(`The quality wasn't changed: ${msg.textContent}.`);
  else if (on) notify('Saving data. The picture is less sharp for everyone who is watching.');
  else notify(`The quality is ${viewerCfg.qualities.find((q) => q.id === quality).name} again.`);
}

$('data-btn').addEventListener('click', () => saveData(!savingData()));
$('data-chip').addEventListener('click', () => { saveData(false); input.focus(); });
$('slow-on').addEventListener('click', () => { saveData(true); input.focus(); });
$('slow-no').addEventListener('click', () => { $('slow').hidden = true; input.focus(); });

// Offers it, once, when data gets lost or the picture stops for some seconds.
// These are the browser's own figures: the KVM does nothing for them.
const SLOW_MS = 1800, SLOW_TIMES = 3, SLOW_LOST = 0.05;
let slowPrev = null, slowRun = 0, slowAsked = false;

function watchSlow(conn, video) {
  const now = { conn, time: video.timestamp, lost: video.packetsLost, got: video.packetsReceived,
    frames: video.framesDecoded, stops: video.freezeCount || 0 };
  const usable = lastVideo.startsWith('streaming') && $('no-picture').hidden && !switching && !document.hidden;
  if (!usable || slowPrev?.conn !== conn) { slowPrev = usable ? now : null; slowRun = 0; return; }
  if (now.time - slowPrev.time < SLOW_MS) return;
  const lost = now.lost - slowPrev.lost, all = lost + now.got - slowPrev.got;
  const bad = (all >= 20 && lost / all > SLOW_LOST) || now.stops > slowPrev.stops || now.frames === slowPrev.frames;
  slowPrev = now;
  slowRun = bad ? slowRun + 1 : 0;
  if (slowRun < SLOW_TIMES) return;
  slowAsked = true;
  $('slow').hidden = false;
}

$('viewer-layout').addEventListener('change', async (e) => {
  if (!await saveViewer({ layout: e.target.value }, $('viewer-layout-msg'), 'Saved.')) {
    e.target.value = viewerCfg.settings.layout;
  }
});

$('port-names-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const names = [1, 2, 3, 4].map((n) => $(`port-name-${n}`).value);
  const res = await call('/api/settings/computers', { names }, $('port-names-msg'));
  if (!res) return;
  document.activeElement?.blur(); // so the form shows what was saved
  setComputerNames(res.names);
  renderNames();
  said($('port-names-msg'), 'Saved.');
});

// ---- settings of this browser ----

const LOCAL_KEY = 'skvm-viewer';
const local = { reverse: false, speed: 1, pointer: false, figures: false, touchpad: false, rest: [true, true, true, true], theme: '' };
const touch = new TouchControl($('screen'), input, $('touch-mark'), $('zoom-reset'));
try {
  const saved = JSON.parse(localStorage.getItem(LOCAL_KEY)) || {};
  for (const k of ['reverse', 'pointer', 'figures', 'touchpad']) local[k] = saved[k] === true;
  local.rest = local.rest.map((_, i) => saved.rest?.[i] !== false);
  if (saved.theme === 'light' || saved.theme === 'dark') local.theme = saved.theme;
  if (Number.isInteger(saved.speed) && saved.speed >= 1 && saved.speed <= 5) local.speed = saved.speed;
} catch { /* storage is off or damaged: the defaults */ }

function applyLocal() {
  input.setOptions(local);
  touch.touchpad = local.touchpad;
  setTheme(local.theme);
  $('local-theme').value = local.theme;
  $('local-touchpad').checked = local.touchpad;
  $('local-reverse').checked = local.reverse;
  $('local-speed').value = local.speed;
  $('local-speed-out').textContent = local.speed === 1 ? 'normal' : `${local.speed} times`;
  $('local-pointer').checked = local.pointer;
  $('local-figures').checked = local.figures;
  if (!local.figures) figures = '';
}

for (const [id, read] of [
  ['local-theme', (el) => { local.theme = el.value; }],
  ['local-reverse', (el) => { local.reverse = el.checked; }],
  ['local-speed', (el) => { local.speed = Number(el.value); }],
  ['local-touchpad', (el) => { local.touchpad = el.checked; }],
  ['local-pointer', (el) => { local.pointer = el.checked; }],
  ['local-rest', (el) => { local.rest[el.dataset.port - 1] = el.checked; }],
  ['local-figures', (el) => { local.figures = el.checked; }],
]) {
  $(id).addEventListener('input', (e) => {
    read(e.target);
    applyLocal();
    try { localStorage.setItem(LOCAL_KEY, JSON.stringify(local)); } catch { /* kept until the page closes */ }
  });
}
applyLocal();

// ---- live figures ----

let lastStats = null; // { conn, time, bytes, lost, received }

// Called with every status poll (app.js). The browser's own figures: the
// device does nothing for them.
async function updateFigures() {
  const conn = pc;
  if (!local.figures) { figures = ''; lastStats = null; }
  const mayAsk = !slowAsked && viewerCfg && !savingData();
  if (!conn || (!local.figures && !mayAsk)) return;
  let video = null, pair = null;
  for (const s of (await conn.getStats()).values()) {
    if (s.type === 'inbound-rtp' && s.kind === 'video') video = s;
    if (s.type === 'candidate-pair' && s.state === 'succeeded' && (s.nominated || !pair)) pair = s;
  }
  if (!video || pc !== conn) return;
  if (mayAsk) watchSlow(conn, video);
  if (!local.figures) return;
  const now = { conn, time: video.timestamp, bytes: video.bytesReceived, lost: video.packetsLost, received: video.packetsReceived };
  const prev = lastStats;
  lastStats = now;
  if (!prev || prev.conn !== conn || now.time <= prev.time) return;
  const mbit = ((now.bytes - prev.bytes) * 8) / ((now.time - prev.time) * 1000);
  const lost = Math.max(0, now.lost - prev.lost);
  const all = lost + Math.max(0, now.received - prev.received);
  const parts = [`${mbit.toFixed(1)} Mbit/s`, `${Math.round(video.framesPerSecond || 0)} frames/s`,
    `${all ? ((100 * lost) / all).toFixed(1) : '0.0'}% lost`];
  if (pair?.currentRoundTripTime !== undefined) parts.push(`${Math.round(pair.currentRoundTripTime * 1000)} ms`);
  figures = parts.join(', ');
  renderStatus();
}

// ---- full screen ----

// iPhones can't put a page in full screen: there the picture fills the page.
const isFull = () => !!document.fullscreenElement || document.body.classList.contains('fill');

function leaveFull() {
  if (document.fullscreenElement) document.exitFullscreen();
  else if (isFull()) { document.body.classList.remove('fill'); fullChanged(); }
}

$('full-btn').addEventListener('click', async () => {
  if (!document.fullscreenEnabled) {
    document.body.classList.add('fill');
    fullChanged();
    input.focus();
    return;
  }
  try {
    // keyboardLock: Firefox then gives the page Esc and keys such as Ctrl+W.
    await $('viewer').requestFullscreen({ navigationUI: 'hide', keyboardLock: 'browser' });
  } catch (e) {
    notify(`Full screen is not available: ${e.message}`);
    return;
  }
  input.focus();
  // Chrome and Edge: Esc, Alt+Tab and the Windows key go to the page too.
  // Holding Esc leaves full screen.
  try { await navigator.keyboard?.lock?.(); } catch { /* the browser keeps those keys */ }
});
// The bar with Keys and Exit: shown for a moment, then when the pointer
// rests at the top edge. It is hidden otherwise, as it covers the picture. By
// touch, a small tab stays there to open it.
const EDGE_PX = 3, EDGE_MS = 300, BAR_MS = 3000;
let barTimer = 0;
let edgeTimer = 0;
// (After a tap, a button counts as hovered until the next one.)
const canHover = matchMedia('(hover: hover)');
const barInUse = () => (canHover.matches && $('full-bar').matches(':hover')) || $('keys-menu').matches(':popover-open');
function showBar() {
  $('full-bar').hidden = false;
  $('full-tab').hidden = true;
  clearTimeout(barTimer);
  barTimer = setTimeout(hideBar, BAR_MS);
}
function hideBar() {
  clearTimeout(barTimer);
  if (isFull() && barInUse()) { barTimer = setTimeout(hideBar, 500); return; }
  $('full-bar').hidden = true;
  $('full-tab').hidden = !isFull() || !touchScreen.matches;
}
$('full-tab').addEventListener('click', showBar);
$('viewer').addEventListener('pointermove', (e) => {
  const atEdge = isFull() && e.pointerType !== 'touch' && e.clientY <= EDGE_PX && !e.buttons;
  if (!atEdge) { clearTimeout(edgeTimer); edgeTimer = 0; return; }
  if (!edgeTimer) edgeTimer = setTimeout(showBar, EDGE_MS);
});
$('viewer').addEventListener('pointerleave', () => { clearTimeout(edgeTimer); edgeTimer = 0; });
$('full-exit').addEventListener('click', leaveFull);

function fullChanged() {
  if (isFull()) { showBar(); return; }
  closeMenu($('keys-menu'));
  hideBar();
  navigator.keyboard?.unlock?.();
  input.releaseAll(); // the keys that left full screen
}
document.addEventListener('fullscreenchange', fullChanged);

// ---- no picture ----

// Without a signal the KVM sends no video, and the browser keeps showing the
// last picture, which can be another computer's. A cover hides it until the
// browser has drawn a new one.
let freshPicture = false, watchingPicture = false, pictureReceived = 0;

function coverPicture(on, text = '', sub = '') {
  for (const [id, t] of [['no-picture-text', text], ['no-picture-sub', sub]]) {
    if ($(id).textContent !== t) $(id).textContent = t; // read aloud once
  }
  $('no-picture').hidden = !on;
}

const canWatchPicture = () => !!$('screen').requestVideoFrameCallback;

function watchPicture() {
  if (watchingPicture || !canWatchPicture()) return;
  watchingPicture = true;
  $('screen').requestVideoFrameCallback((now, frame) => {
    watchingPicture = false;
    freshPicture = true;
    pictureReceived = frame.receiveTime || 0; // not in every browser
    if (!$('no-picture').hidden && pc) pollStatus().catch(() => {}); // don't wait for the next one
  });
}

function whyNoPicture(video) {
  if (video.startsWith('video error')) return ['No picture', video];
  if (video !== 'no signal') return ['Waiting for the picture…', ''];
  if (!lastSwitch?.present) return ['No picture', 'The computer may be off, asleep or not connected.'];
  const p = lastSwitch.ports.find((x) => x.port === lastSwitch.port);
  const name = `No picture from ${portName(lastSwitch.port)}`;
  if (!p?.hdmi && !p?.usb) return [name, 'Nothing is connected, or the computer is off.'];
  if (!p.hdmi) return [name, 'USB is connected, but no video. Check the HDMI cable.'];
  return [name, 'The computer may be off or asleep. A key press or a click can wake it.'];
}

// There is no connection, or not yet: the last picture is not live.
function pictureLost(text, sub) {
  freshPicture = false;
  coverPicture(true, text, sub);
  watchPicture();
}

// Called by pollStatus (app.js) with the video status.
function pictureProgress(video) {
  const v = String(video);
  if (lost) return; // the cover says so
  if (v.startsWith('streaming')) {
    if (freshPicture || !canWatchPicture()) coverPicture(false);
    return;
  }
  freshPicture = false;
  coverPicture(true, ...whyNoPicture(v));
  watchPicture();
}

// ---- screenshot ----

function fileStamp(d) {
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}`;
}

$('shot-btn').addEventListener('click', () => {
  const v = $('screen');
  if (!v.videoWidth || v.readyState < 2 || switching || !$('no-picture').hidden) { notify('There is no picture to save.'); return; }
  const c = document.createElement('canvas');
  c.width = v.videoWidth;
  c.height = v.videoHeight;
  c.getContext('2d').drawImage(v, 0, 0);
  const port = lastSwitch?.present ? portName(lastSwitch.port).replace(/[^\p{L}\p{N}_-]+/gu, '-') + '-' : '';
  c.toBlob((blob) => {
    if (!blob) { notify("The picture couldn't be saved."); return; }
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = `kvm-${port}${fileStamp(new Date())}.png`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 60000);
  }, 'image/png');
});
