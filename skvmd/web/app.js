'use strict';
// securekvm web client: login, then live video over WebRTC (receive only).
const $ = (id) => document.getElementById(id);
let pc = null;
let statusTimer = null;
let lastVideo = '';
const input = new RemoteInput($('screen'), renderStatus);

function show(id) {
  for (const s of ['setup', 'login', 'viewer', 'settings']) $(s).hidden = s !== id;
  const inApp = id === 'viewer' || id === 'settings';
  $('logout').hidden = !inApp;
  $('settings-btn').hidden = id !== 'viewer';
  $('media-btn').hidden = id !== 'viewer';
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
  setStatus(`video: ${lastVideo || '…'} · connection: ${conn} · ${kb}`);
  $('hint').hidden = !input.ready() || input.active;
}

async function init() {
  const s = await (await api('/api/session')).json();
  if (!s.passwordSet) return show('setup');
  if (s.authenticated) {
    // After logging in at a new address, show the pending network change.
    if (s.networkPending && !location.hash.startsWith('#settings/network')) {
      history.replaceState(null, '', '#settings/network');
    }
    if (location.hash.startsWith('#settings')) return openSettings();
    return startViewer();
  }
  $('code-row').hidden = !s.totp;
  $('code').required = !!s.totp;
  show('login');
  $('password').focus();
}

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
  input.attach(conn.createDataChannel('hid', { ordered: true }));
  conn.ontrack = (e) => { $('screen').srcObject = e.streams[0] || new MediaStream([e.track]); };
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
  renderStatus();
}

// Settings live in settings.js.
$('settings-btn').addEventListener('click', () => { location.hash = '#settings/network'; });
$('media-btn').addEventListener('click', () => { location.hash = '#settings/media'; });

init().catch((e) => setStatus('error: ' + e));
