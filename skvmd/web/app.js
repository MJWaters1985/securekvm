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
  if (s.authenticated) return startViewer();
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
  if (r.ok) return startViewer();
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

// ---- settings ----

function serversToText(list) {
  return (list || []).map((s) => s.host + (s.nts ? ' nts' : '')).join('\n');
}

function textToServers(text) {
  return text.split('\n').map((l) => l.trim()).filter((l) => l && !l.startsWith('#')).map((l) => {
    const f = l.split(/\s+/);
    return { host: f[0], nts: f.slice(1).includes('nts') };
  });
}

async function openSettings() {
  show('settings');
  const r = await api('/api/settings');
  if (r.status === 401) { stopViewer(); return show('login'); }
  const s = await r.json();
  $('ntp-defaults').textContent = s.ntp.defaults.map((d) => d.host).join(', ');
  $('ntp-servers').value = s.ntp.custom ? serversToText(s.ntp.servers) : '';
  $('ntp-msg').textContent = s.ntp.custom ? 'Using custom servers.' : 'Using the defaults.';
  $('totp-status').textContent = s.totp
    ? 'On: logins need the password and an authenticator code. Turn off over SSH with: skvmd totp disable'
    : 'Off. To require an authenticator code, connect over SSH and run: skvmd totp enable';
  await loadAudit();
}

async function loadAudit() {
  const r = await api('/api/audit');
  if (!r.ok) return;
  const rows = await r.json();
  const body = $('audit').tBodies[0];
  body.replaceChildren(...rows.map((e) => {
    const tr = document.createElement('tr');
    const when = e.uptime
      ? `before time sync (${Math.round(e.uptime)} s after boot)`
      : e.time.replace('T', ' ').replace(/\..*$|Z$/, '');
    for (const v of [when, e.event, e.addr || '', e.detail || '']) {
      const td = document.createElement('td');
      td.textContent = v; // never innerHTML: entries can contain client-supplied text
      tr.append(td);
    }
    return tr;
  }));
}

async function saveNTP(servers) {
  $('ntp-msg').textContent = 'Saving…';
  const r = await api('/api/settings/ntp', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ servers }),
  });
  const body = await r.json().catch(() => ({}));
  if (!r.ok) { $('ntp-msg').textContent = 'Not saved: ' + (body.error || r.status); return; }
  await openSettings();
  $('ntp-msg').textContent = servers.length ? 'Saved; time sync restarted with your servers.' : 'Back to the defaults.';
}

$('settings-btn').addEventListener('click', openSettings);
$('settings-close').addEventListener('click', () => show('viewer'));
$('ntp-form').addEventListener('submit', (e) => { e.preventDefault(); saveNTP(textToServers($('ntp-servers').value)); });
$('ntp-reset').addEventListener('click', () => saveNTP([]));

init().catch((e) => setStatus('error: ' + e));
