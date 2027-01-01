'use strict';
// SecureKVM web client: login, then live video over WebRTC (receive only).
const $ = (id) => document.getElementById(id);
let pc = null;
let statusTimer = null;
let lastVideo = '';
let lastAudio = 'unavailable';
const input = new RemoteInput($('screen'), $('entry'), renderStatus);

// What was typed into the page and not sent: gone after a logout.
function forgetTyped() {
  window.clearPaste?.(); // paste.js
  for (const f of document.querySelectorAll('input[type=password]:not(#password), #inst-key')) f.value = '';
}

function show(id) {
  if (id === 'login') { forgetTyped(); clearInterval(restTimer); restTimer = 0; }
  if (id !== 'viewer') { leaveFull(); $('paste-dlg').close(); } // viewer.js
  for (const s of ['setup', 'login', 'updating', 'restarting', 'viewer', 'settings']) $(s).hidden = s !== id;
  const inApp = id === 'viewer' || id === 'settings';
  $('brand').hidden = inApp;
  $('tools').hidden = id !== 'viewer';
  $('settings-close').hidden = id !== 'settings';
  if (id !== 'viewer') {
    for (const b of ['wake-btn', 'sound-btn', 'ports']) $(b).hidden = true;
    closeMenu($('more-menu'));
  }
  // In Settings, Log out is on the bar: More is not there.
  if (id === 'settings') $('bar').append($('logout')); else $('status').before($('logout'));
  showBarStatus();
  // Back from Settings: don't wait for the next status.
  if (id === 'viewer' && pc) { renderStatus(); renderSwitch(lastSwitch); }
}

// The text of a button that also has an icon.
function setLabel(btn, text) { btn.querySelector('span').textContent = text; }

// ---- menus ----

function closeMenu(menu) { if (menu.matches(':popover-open')) menu.hidePopover(); }

// Opens a menu below its button, kept on the screen. width: as in style.css.
function placeMenu(menu, btn, width) {
  const r = btn.getBoundingClientRect();
  const w = Math.min(width, window.innerWidth - 16);
  menu.style.top = `${r.bottom + 4}px`;
  menu.style.left = `${Math.max(8, Math.min(r.left, window.innerWidth - w - 8))}px`;
  menu.style.maxHeight = `${window.innerHeight - r.bottom - 12}px`;
}

$('more-menu').addEventListener('beforetoggle', (e) => { if (e.newState === 'open') placeMenu($('more-menu'), $('more-btn'), 272); });
// A choice closes the menu, and typing goes on at the computer.
$('more-menu').addEventListener('click', (e) => {
  const b = e.target.closest('button');
  if (!b) return;
  closeMenu($('more-menu'));
  if (['data-btn', 'sound-btn', 'shot-btn', 'wake-btn'].includes(b.id)) input.focus();
});

function api(path, opts = {}) {
  opts.credentials = 'same-origin';
  opts.headers = Object.assign({ 'X-Requested-With': 'skvm' }, opts.headers || {});
  return fetch(path, opts);
}

// The main way to point is a finger: no click is needed first.
const touchScreen = matchMedia('(pointer: coarse)');

// Characters that phones and word processors put in, and the ones on a
// keyboard that they stand for.
const SMART = { '‘': "'", '’': "'", '′': "'", '“': '"', '”': '"', '″': '"', '–': '-', '—': '-', '‑': '-', '−': '-', '…': '...', '\u00a0': ' ', '\u202f': ' ' };

// Shows that something worked. The text goes away by itself, or when the
// form it belongs to is changed. after: what is there otherwise.
const saidTimers = new WeakMap();
function said(el, text, after = '') {
  el.textContent = text;
  el.dataset.said = text;
  el.dataset.after = after;
  clearTimeout(saidTimers.get(el));
  saidTimers.set(el, setTimeout(() => forget(el, text), Math.max(5000, 80 * text.length)));
}
function forget(el, text) {
  if (el.dataset.said === text && el.textContent === text) el.textContent = el.dataset.after;
}
document.addEventListener('input', (e) => {
  for (const el of e.target.closest('form')?.querySelectorAll('[data-said]') || []) forget(el, el.dataset.said);
});

function setStatus(text) { $('status').textContent = text; }

// Says over the picture what went wrong. The status line has no room for it:
// the next status would replace it.
let noticeTimer = 0;
function notify(text) {
  $('notice').textContent = text;
  $('notice').hidden = false;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => { $('notice').hidden = true; }, Math.max(6000, 90 * text.length));
}

function renderStatus() {
  const conn = pc ? pc.connectionState : 'closed';
  let kb = 'input: off';
  // The relative mouse needs the browser's own pointer out of the way.
  const free = input.relative && !input.locked() && !touchScreen.matches;
  if (input.ready()) {
    if (!input.active) kb = touchScreen.matches ? 'keyboard and mouse: ready' : 'keyboard and mouse: click the picture';
    else kb = free ? 'keyboard: active, mouse: click the picture' : 'keyboard and mouse: active';
    if (input.relative) kb += ' (relative mouse)';
  }
  let snd = '';
  if (lastAudio === 'live') snd = $('screen').muted ? ' · sound: muted' : ' · sound: on';
  else if (lastAudio === 'no audio') snd = ' · sound: none from the computer';
  const fig = figures ? ` · ${figures}` : ''; // viewer.js
  setStatus(`video: ${lastVideo || '…'}${fig}${snd} · connection: ${conn} · ${kb}`);
  const btn = $('sound-btn');
  btn.hidden = $('viewer').hidden || lastAudio === 'unavailable' || lastAudio === 'off';
  setLabel(btn, $('screen').muted ? 'Turn sound on' : 'Turn sound off');
  showBarStatus();
  $('hint').hidden = !input.ready() || (input.active && !free) || touchScreen.matches;
  $('hint').textContent = input.relative
    ? 'Click the picture to use keyboard and mouse. Esc gives the mouse back.' : 'Click the picture to use keyboard and mouse';
}

// The short form of the status, on the bar. The live figures, if chosen, get
// a line of their own in windows where the bar has no room (style.css).
function showBarStatus() {
  const off = $('viewer').hidden;
  const mode = lastVideo.match(/^streaming · (.+) at (.+)$/);
  $('bar-status').textContent = off ? '' : figures || (mode ? `${mode[1]}, ${mode[2]}` : '');
  $('figures-line').hidden = off || !figures;
  $('figures-line').textContent = figures;
}

// ---- idle logout ----
// The KVM ends a session after a time without activity (Settings, Security).
// What the page asks for by itself doesn't count, so it says when somebody
// uses it. Browsers also send a pointer event when only the page moved under
// a resting pointer: that is not somebody.
let lastActivity = 0;
let lastPointer = '';
let idleTimer = null;

const loggedIn = () => !$('viewer').hidden || !$('settings').hidden;

function activity(e) {
  if (!e.isTrusted || e.repeat || !loggedIn()) return;
  if (e.type === 'pointermove') {
    // The relative mouse holds the pointer in place and reports only moves.
    const held = document.pointerLockElement && (e.movementX || e.movementY);
    const at = e.screenX + ',' + e.screenY;
    if (at === lastPointer && !held) return;
    lastPointer = at;
  }
  const warned = !$('idle-note').hidden;
  if (Date.now() - lastActivity < (warned ? 1000 : 20000)) return;
  lastActivity = Date.now();
  api('/api/activity', { method: 'POST' }).then(() => { if (warned) checkIdle(); }).catch(() => {});
}
for (const t of ['pointermove', 'pointerdown', 'keydown', 'wheel']) {
  document.addEventListener(t, activity, { capture: true, passive: true });
}

// In full screen only what is inside the viewer can be seen.
function placeIdleNote() {
  const note = $('idle-note');
  const full = !$('viewer').hidden && isFull(); // viewer.js
  if (full === (note.parentElement === $('stage'))) return;
  if (full) $('stage').append(note); else document.querySelector('main').before(note);
}

async function checkIdle() {
  clearTimeout(idleTimer);
  let wait = 10000;
  if (loggedIn()) {
    try {
      const r = await api('/api/session', { cache: 'no-store' });
      const s = r.ok ? await r.json() : null;
      if (s && !s.authenticated && loggedIn()) {
        $('idle-note').hidden = true;
        stopViewer();
        await init();
        $('login-note').textContent = 'You were logged out.';
        $('login-note').hidden = $('login').hidden;
      } else if (s) {
        const left = s.idleSeconds || 0;
        placeIdleNote();
        $('idle-note').hidden = left > 60;
        $('idle-left').textContent = left;
        if (left <= 60) wait = 1000;
      }
    } catch (e) { /* not answering: the next time */ }
  } else {
    $('idle-note').hidden = true;
  }
  clearTimeout(idleTimer);
  idleTimer = setTimeout(checkIdle, wait);
}
idleTimer = setTimeout(checkIdle, 10000);

async function init() {
  const s = await (await api('/api/session')).json();
  if (!s.passwordSet) return showSetup(s.setupSeconds || 0);
  // An update in progress (firmware.js): keep showing it through the restarts.
  const upd = updateState();
  if (upd && !upd.done) return waitForUpdate(upd.version);
  if (s.authenticated) {
    if (upd) history.replaceState(null, '', '#settings/system');
    // After logging in at a new address, show the pending network change.
    if (s.networkPending && !location.hash.startsWith('#settings/network')) {
      history.replaceState(null, '', '#settings/network');
    }
    if (location.hash.startsWith('#settings')) return openSettings();
    return startViewer();
  }
  $('login-note').hidden = !upd;
  if (upd) $('login-note').textContent = `The device is back after installing ${upd.version}. Log in to see the result.`;
  $('code-row').hidden = !s.totp;
  $('code').required = !!s.totp;
  show('login');
  $('password').focus();
}

// ---- first-run setup (no password yet) ----

let setupTimer = null;

function showSetup(seconds) {
  show('setup');
  clearInterval(setupTimer);
  const end = Date.now() + seconds * 1000;
  const tick = () => {
    const left = Math.max(0, Math.round((end - Date.now()) / 1000));
    const open = left > 0;
    $('setup-form').hidden = !open;
    $('setup-closed').hidden = open;
    $('setup-left').textContent = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
    if (!open) clearInterval(setupTimer);
  };
  tick();
  if (seconds > 0) {
    setupTimer = setInterval(tick, 1000);
    $('setup-pw').focus();
  }
}

$('setup-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const err = $('setup-error');
  err.textContent = '';
  if ($('setup-pw').value !== $('setup-pw2').value) {
    err.textContent = "The two passwords don't match.";
    return;
  }
  const r = await api('/api/setup', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password: $('setup-pw').value }),
  });
  if (r.ok) {
    $('setup-pw').value = '';
    $('setup-pw2').value = '';
    clearInterval(setupTimer);
    sessionStorage.setItem('skvm-setup', 'network');
    history.replaceState(null, '', '#settings/network');
    return init();
  }
  const body = await r.json().catch(() => ({}));
  if (r.status === 409) { // closed, or someone else finished setup
    $('setup-pw').value = '';
    $('setup-pw2').value = '';
    await init();
    if (!$('login').hidden) { $('login-error').textContent = body.error || ''; return; }
  }
  err.textContent = body.error || 'Setup failed';
});

$('login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  $('login-error').textContent = '';
  const r = await api('/api/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password: $('password').value, code: $('code').value.trim() }),
  }).catch(() => null);
  if (!r) { $('login-error').textContent = "The KVM didn't answer. Check the connection and try again."; return; }
  $('password').value = '';
  $('code').value = '';
  if (r.ok) return init();
  const body = await r.json().catch(() => ({}));
  $('login-error').textContent = body.error || 'Login failed';
});

$('logout').addEventListener('click', async () => {
  stopViewer();
  const r = await api('/api/logout', { method: 'POST' }).catch(() => null);
  show('login');
  if (!r) $('login-error').textContent = "The KVM didn't answer, so you may still be logged in. Reload the page and log out again.";
});

function waitForIce(conn) {
  if (conn.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise((resolve) => {
    const t = setTimeout(resolve, 3000);
    conn.addEventListener('icegatheringstatechange', () => {
      if (conn.iceGatheringState === 'complete') { clearTimeout(t); resolve(); }
    });
  });
}

function stopViewer() {
  window.endSwitch?.();
  clearTimeout(retryTimer);
  clearTimeout(answerTimer);
  clearTimeout(dropTimer);
  retryTimer = 0;
  lost = '';
  tries = 0;
  window.coverPicture?.(false);
  dropConnection();
  window.showTitle?.();
}

function dropConnection() {
  input.releaseAll();
  if (statusTimer) { clearInterval(statusTimer); statusTimer = null; }
  if (pc) { pc.close(); pc = null; }
  $('screen').srcObject = null;
}

// ---- a lost connection ----

// The browser takes 15 seconds or more to call a connection failed, and keeps
// showing the last picture meanwhile. So the page also watches whether the
// KVM answers, says when it doesn't, and tries until it is back.
const ANSWER_MS = 5000; // no answer for this long: lost
const DROP_MS = 3000; // the video connection may recover for this long
const RETRY_MS = [500, 1000, 2000]; // between attempts, the last one from then on
let lost = ''; // what the cover says
let tries = 0;
let retryTimer = 0;
let answerTimer = 0;
let dropTimer = 0;

function answered() {
  clearTimeout(answerTimer);
  answerTimer = setTimeout(() => {
    // A slow network may hold up the answers while the picture still moves.
    const n = framesDrawn();
    answerTimer = setTimeout(() => { if (framesDrawn() > n) answered(); else sayLost('Connection lost'); }, 700);
  }, ANSWER_MS);
}

const framesDrawn = () => $('screen').getVideoPlaybackQuality?.().totalVideoFrames || 0;

function sayLost(text, sub = 'Trying again…') {
  if (!pc && !retryTimer) return; // closed meanwhile
  lost = text;
  window.endSwitch?.();
  pictureLost(text, sub); // viewer.js
}

function reconnect(text, sub) {
  clearTimeout(answerTimer);
  clearTimeout(dropTimer);
  clearTimeout(retryTimer);
  // In Settings: a new connection starts on the way back to the picture.
  if ($('viewer').hidden) { rest(); return; }
  retryTimer = setTimeout(() => ($('viewer').hidden ? rest() : startViewer()), RETRY_MS[Math.min(tries++, RETRY_MS.length - 1)]);
  sayLost(text, sub);
  dropConnection();
}

// ---- nobody looks at the page ----

// After a minute in a hidden tab the video stops, and with the last viewer
// the KVM's encoder. It starts again when the page is shown. Sound and text
// that is being typed go on. Settings can turn it off for a computer (local.rest).
const HIDDEN_MS = 60000;
let hiddenTimer = 0;
let restTimer = 0; // set while there is no video

function hidden() {
  if (!document.hidden || (!pc && !retryTimer)) return;
  if (!local.rest[selectedPort() - 1] || !$('screen').muted || window.isTyping()) { hiddenTimer = setTimeout(hidden, HIDDEN_MS); return; }
  rest();
}

// Ends the video but not the login: the status asked for every two seconds
// kept that alive, so ask for it now and then.
function rest() {
  const title = document.title;
  stopViewer();
  document.title = title;
  clearInterval(restTimer);
  restTimer = setInterval(async () => {
    const r = await api('/api/status').catch(() => null);
    if (r?.status === 401 && !($('viewer').hidden && $('settings').hidden)) show('login');
  }, HIDDEN_MS);
}

// The phone woke up, or the network is back: don't wait for the next attempt.
function wakeUp() {
  clearTimeout(hiddenTimer);
  if (document.hidden) { hiddenTimer = setTimeout(hidden, HIDDEN_MS); return; }
  if ($('viewer').hidden) return;
  if (restTimer && !pc) { startViewer(); return; }
  if (retryTimer) { clearTimeout(retryTimer); tries = 0; startViewer(); return; }
  if (!pc) return;
  if (['disconnected', 'failed'].includes(pc.connectionState)) { tries = 0; reconnect('Connection lost'); return; }
  if (statusTimer) pollStatus(); else startViewer(); // an attempt that may hang
}
document.addEventListener('visibilitychange', wakeUp);
for (const t of ['online', 'pageshow']) window.addEventListener(t, wakeUp);

async function startViewer() {
  clearInterval(restTimer);
  restTimer = 0;
  retryTimer = 0;
  window.endSwitch?.();
  dropConnection();
  show('viewer');
  const conn = new RTCPeerConnection();
  pc = conn;
  if (!lost) pictureLost('Connecting…', '');
  setStatus('connecting…');
  try {
    await openViewer(conn);
  } catch (e) {
    if (pc === conn) reconnect('Connection lost');
  }
}

// Throws if the KVM can't be reached.
async function openViewer(conn) {
  loadViewer().catch(() => {}); // viewer.js
  conn.addTransceiver('video', { direction: 'recvonly' });
  conn.addTransceiver('audio', { direction: 'recvonly' });
  input.attach(conn.createDataChannel('hid', { ordered: true }));
  // Video and audio arrive as two tracks of one stream; play both in the
  // (initially muted) video element.
  conn.ontrack = (e) => {
    const v = $('screen');
    const s = e.streams[0];
    if (s) { if (v.srcObject !== s) v.srcObject = s; return; }
    if (!v.srcObject) v.srcObject = new MediaStream();
    v.srcObject.addTrack(e.track);
  };
  conn.onconnectionstatechange = () => {
    if (pc !== conn) return;
    clearTimeout(dropTimer);
    if (conn.connectionState === 'failed') reconnect('Connection lost');
    if (conn.connectionState === 'disconnected') dropTimer = setTimeout(() => reconnect('Connection lost'), DROP_MS);
    if (conn.connectionState === 'connected') tries = 0;
  };
  await conn.setLocalDescription(await conn.createOffer());
  await waitForIce(conn);
  const r = await api('/api/webrtc', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ type: conn.localDescription.type, sdp: conn.localDescription.sdp }),
    signal: AbortSignal.timeout(6000),
  });
  if (pc !== conn) return;
  if (r.status === 401) { stopViewer(); return show('login'); }
  if (!r.ok) {
    const body = await r.json().catch(() => ({}));
    if (pc === conn) reconnect('No picture yet', `The KVM says: ${body.error || r.status}. Trying again…`);
    return;
  }
  await conn.setRemoteDescription(await r.json());
  if (pc !== conn) return;
  statusTimer = setInterval(pollStatus, 2000);
  answered();
  pollStatus();
}

async function pollStatus() {
  const conn = pc;
  let r, s;
  try {
    r = await api('/api/status', { signal: AbortSignal.timeout(ANSWER_MS) });
    if (r.status === 401) { stopViewer(); return show('login'); }
    if (!r.ok) return;
    s = await r.json();
  } catch { return; } // no answer: answerTimer says so
  if (!conn || pc !== conn) return; // about an earlier connection
  answered();
  lost = '';
  lastVideo = s.video;
  lastAudio = s.audio || 'unavailable';
  renderStatus();
  window.renderSwitch?.(s.switch); // switch.js
  window.pictureProgress?.(s.video); // viewer.js
  window.switchProgress?.(s.video);
  updateFigures().catch(() => {}); // viewer.js
}

// Settings live in settings.js.
$('settings-btn').addEventListener('click', () => { location.hash = '#settings/network'; });
// Browsers only play sound after a click, so sound starts muted.
$('sound-btn').addEventListener('click', () => {
  const v = $('screen');
  v.muted = !v.muted;
  if (!v.muted) v.play().catch(() => {});
  renderStatus();
});
$('media-btn').addEventListener('click', () => { location.hash = '#settings/media'; });

// Once every script has run: they use each other's functions.
document.addEventListener('DOMContentLoaded', () => init().catch(() => { $('start-error').hidden = false; }));
