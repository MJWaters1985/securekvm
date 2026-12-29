'use strict';
// SecureKVM web client: login, then live video over WebRTC (receive only).
const $ = (id) => document.getElementById(id);
let pc = null;
let statusTimer = null;
let lastVideo = '';
let lastAudio = 'unavailable';
const input = new RemoteInput($('screen'), renderStatus);

// What was typed into the page and not sent: gone after a logout.
function forgetTyped() {
  window.clearPaste?.(); // paste.js
  for (const f of document.querySelectorAll('input[type=password]:not(#password), #inst-key')) f.value = '';
}

function show(id) {
  if (id === 'login') forgetTyped();
  for (const s of ['setup', 'login', 'updating', 'viewer', 'settings']) $(s).hidden = s !== id;
  const inApp = id === 'viewer' || id === 'settings';
  $('logout').hidden = !inApp;
  $('settings-btn').hidden = id !== 'viewer';
  $('media-btn').hidden = id !== 'viewer';
  $('paste-btn').hidden = id !== 'viewer';
  $('keys-btn').hidden = id !== 'viewer';
  $('settings-close').hidden = id !== 'settings';
  if (id !== 'viewer') $('sound-btn').hidden = true;
  if (id !== 'viewer') $('port-select').hidden = true;
}

function api(path, opts = {}) {
  opts.credentials = 'same-origin';
  opts.headers = Object.assign({ 'X-Requested-With': 'skvm' }, opts.headers || {});
  return fetch(path, opts);
}

function setStatus(text) { $('status').textContent = text; }

function renderStatus() {
  const conn = pc ? pc.connectionState : 'closed';
  let kb = 'input: off';
  if (input.ready()) kb = input.active ? 'keyboard and mouse: active' : 'keyboard and mouse: click the screen';
  let snd = '';
  if (lastAudio === 'live') snd = $('screen').muted ? ' · sound: muted' : ' · sound: on';
  else if (lastAudio === 'no audio') snd = ' · sound: none from the computer';
  setStatus(`video: ${lastVideo || '…'}${snd} · connection: ${conn} · ${kb}`);
  const btn = $('sound-btn');
  btn.hidden = $('viewer').hidden || lastAudio === 'unavailable' || lastAudio === 'off';
  btn.textContent = $('screen').muted ? 'Sound off' : 'Sound on';
  btn.setAttribute('aria-pressed', String(!$('screen').muted));
  $('hint').hidden = !input.ready() || input.active;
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
    const at = e.screenX + ',' + e.screenY;
    if (at === lastPointer) return;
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
  });
  $('password').value = '';
  $('code').value = '';
  if (r.ok) return init();
  const body = await r.json().catch(() => ({}));
  $('login-error').textContent = body.error || 'Login failed';
});

$('logout').addEventListener('click', async () => {
  stopViewer();
  await api('/api/logout', { method: 'POST' });
  show('login');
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
  window.coverPicture?.(false); // switch.js
  input.releaseAll();
  if (statusTimer) { clearInterval(statusTimer); statusTimer = null; }
  if (pc) { pc.close(); pc = null; }
  $('screen').srcObject = null;
}

async function startViewer() {
  stopViewer();
  show('viewer');
  setStatus('connecting…');
  const conn = new RTCPeerConnection();
  pc = conn;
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
    if (conn.connectionState === 'failed') { setStatus('connection lost, retrying…'); setTimeout(startViewer, 2000); }
  };
  await conn.setLocalDescription(await conn.createOffer());
  await waitForIce(conn);
  const r = await api('/api/webrtc', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ type: conn.localDescription.type, sdp: conn.localDescription.sdp }),
  });
  if (r.status === 401) { stopViewer(); return show('login'); }
  if (!r.ok) {
    const body = await r.json().catch(() => ({}));
    setStatus('video unavailable: ' + (body.error || r.status));
    return;
  }
  await conn.setRemoteDescription(await r.json());
  statusTimer = setInterval(pollStatus, 2000);
  pollStatus();
}

async function pollStatus() {
  const r = await api('/api/status');
  if (r.status === 401) { stopViewer(); return show('login'); }
  if (!r.ok) return;
  const s = await r.json();
  lastVideo = s.video;
  lastAudio = s.audio || 'unavailable';
  renderStatus();
  window.renderSwitch?.(s.switch); // switch.js
  window.pictureProgress?.(s.video);
  window.switchProgress?.(s.video);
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

// After the other scripts have run: init uses functions from them.
document.addEventListener('DOMContentLoaded', () => init().catch((e) => setStatus('error: ' + e)));
