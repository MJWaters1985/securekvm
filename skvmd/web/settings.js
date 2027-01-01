'use strict';
// Settings page: sections selected by #settings/<name>. Uses $, api, show,
// pc, startViewer and stopViewer from app.js. All text from the device is
// inserted with textContent, never as HTML.

const SECTIONS = ['video', 'viewer', 'media', 'network', 'time', 'security', 'audit', 'system', 'about'];
let current = null; // last GET /api/settings
let netTimer = null;

const postJSON = (path, body) => api(path, {
  method: 'POST',
  headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify(body || {}),
});

async function call(path, body, msgEl) {
  if (msgEl) msgEl.textContent = 'Working…';
  const r = await postJSON(path, body);
  const data = await r.json().catch(() => ({}));
  if (r.status === 401) { stopViewer(); show('login'); throw new Error('logged out'); }
  if (!r.ok) {
    if (msgEl) {
      msgEl.textContent = data.error || ('failed (' + r.status + ')');
      msgEl.dataset.code = data.code || '';
    }
    return null;
  }
  if (msgEl) msgEl.textContent = '';
  if (r.status === 202 && data.confirm) return waitConfirm(data.confirm, msgEl);
  return data;
}

// A root-level change waits on the device for a press of its button
// (privd's confirmer). Show what it is and follow it until it is done,
// fails, expires or is cancelled. Resolves to the change's result (or {}),
// or null if it did not happen.
function waitConfirm(st, msgEl) {
  const dlg = $('confirm-dlg');
  $('confirm-dlg-summary').textContent = st.summary;
  const hold = !!current?.button?.present; // the RM4PE's front button
  const touch = !!current?.wifi?.touch; // the RMQ1's screen
  $('confirm-dlg-press').hidden = hold || touch || !!st.pin;
  $('confirm-dlg-touch').hidden = !touch || !!st.pin;
  $('confirm-dlg-hold').hidden = !hold || !!st.pin;
  $('confirm-dlg-pin').hidden = !st.pin;
  $('confirm-dlg-why').hidden = !!st.pin;
  $('confirm-dlg-locked').hidden = !current?.lock?.on;
  const left = (s) => { $('confirm-dlg-time').textContent = s.seconds > 0 ? `Waiting ${s.seconds} s…` : ''; };
  left(st);
  dlg.showModal();
  return new Promise((resolve) => {
    let timer;
    const finish = (s) => {
      clearInterval(timer);
      if (dlg.open) dlg.close();
      const why = { expired: 'Not confirmed in time; nothing was changed.',
        cancelled: 'Cancelled; nothing was changed.',
        replaced: 'Replaced by a newer change; nothing was changed.' }[s.state];
      if (s.state === 'done') { resolve(s.result ?? {}); return; }
      if (msgEl) msgEl.textContent = s.state === 'failed' ? (s.error || 'failed') : (why || 'Nothing was changed.');
      resolve(null);
    };
    $('confirm-dlg-cancel').onclick = async () => {
      await postJSON(`/api/confirm/${st.id}/cancel`, {});
      finish({ state: 'cancelled' });
    };
    dlg.oncancel = (e) => { e.preventDefault(); $('confirm-dlg-cancel').onclick(); };
    timer = setInterval(async () => {
      const r = await api(`/api/confirm/${st.id}`);
      if (r.status === 401) { clearInterval(timer); dlg.close(); stopViewer(); show('login'); resolve(null); return; }
      const s = await r.json().catch(() => null);
      if (!r.ok || !s) { finish({ state: 'replaced' }); return; }
      left(s);
      if (s.finished) finish(s);
    }, 1000);
  });
}

function kv(dl, pairs) {
  dl.replaceChildren();
  for (const [k, v] of pairs) {
    const dt = document.createElement('dt');
    dt.textContent = k;
    const dd = document.createElement('dd');
    dd.textContent = v === undefined || v === null || v === '' ? '—' : v;
    dl.append(dt, dd);
  }
}

const lines = (t) => t.split(/[\n,]/).map((l) => l.trim()).filter(Boolean);
// Times from the device are UTC; they are shown in the device's time zone.
let deviceTZ = 'UTC';
let dateFmt = null;
function fmtDate(s) {
  if (!s) return '';
  const d = new Date(s);
  if (Number.isNaN(d.getTime())) return s;
  if (!dateFmt || dateFmt.resolvedOptions().timeZone !== (deviceTZ === 'UTC' ? 'UTC' : deviceTZ)) {
    try {
      dateFmt = new Intl.DateTimeFormat('en-GB', {
        timeZone: deviceTZ, year: 'numeric', month: '2-digit', day: '2-digit',
        hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23', timeZoneName: 'short',
      });
    } catch {
      dateFmt = null;
      return s.replace('T', ' ').replace(/\..*$|Z$/, '') + ' UTC';
    }
  }
  const p = Object.fromEntries(dateFmt.formatToParts(d).map((x) => [x.type, x.value]));
  return `${p.year}-${p.month}-${p.day} ${p.hour}:${p.minute}:${p.second} ${p.timeZoneName}`;
}
function fmtDuration(sec) {
  sec = Math.floor(sec);
  const d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60);
  return (d ? d + ' d ' : '') + (d || h ? h + ' h ' : '') + m + ' min';
}

async function openSettings() {
  const sec = (location.hash.split('/')[1] || 'network');
  show('settings');
  for (const a of document.querySelectorAll('.settings-nav a')) a.classList.toggle('active', a.dataset.sec === sec);
  for (const p of document.querySelectorAll('[data-panel]')) p.hidden = p.dataset.panel !== (SECTIONS.includes(sec) ? sec : 'network');
  $('setup-banner').hidden = !(sessionStorage.getItem('skvm-setup') && sec === 'network');
  if (sec === 'media') loadMedia(); // needs nothing from the other settings
  await loadSettings();
  if (sec === 'audit') await loadAudit();
  if (sec === 'viewer') await loadViewer(); // viewer.js
  if (sec === 'about') await loadAbout();
}

async function loadSettings() {
  const r = await api('/api/settings');
  if (r.status === 401) { stopViewer(); show('login'); return; }
  if (!r.ok) return;
  current = await r.json();
  deviceTZ = current.time.timezone || 'UTC';
  setComputerNames(current.names); // switch.js
  // One section that fails must not leave the others (such as updates) empty.
  for (const render of [
    () => renderNetwork(current.network),
    () => renderWifi(current.wifi),
    () => renderTime(current.time),
    () => renderSecurity(current.security),
    () => renderIdle(),
    () => renderSystem(current.system),
    () => renderFirmware(current.system, current.firmware),
    () => renderVideo(current.video),
    () => {
      $('led-row').hidden = !current.led.present;
      $('led-enabled').checked = current.led.enabled;
    },
    () => {
      $('port-names-form').hidden = !current.names?.length; // no port switch
      renderNames(); // viewer.js
      for (const board of ['rockchip', 'rmq1']) $(`credits-${board}`).hidden = (current.system.board === 'rmq1') !== (board === 'rmq1');
      for (const e of document.querySelectorAll('.reset-hold')) e.textContent = current.button.present ? 15 : 10; // buttonwatch.go
    },
    () => {
      $('button-row').hidden = !current.button.present;
      $('button-switch').checked = current.button.switch;
    },
    renderLock,
    () => renderScreen(current.screen),
  ]) {
    try { render(); } catch (e) { console.error(e); }
  }
}

// Restart: ends every session, so wait on a view that needs none until the
// device has gone and come back.
const RESTART_LIMIT = 3 * 60 * 1000;

$('restart-btn').addEventListener('click', async () => {
  if (!window.confirm('Restart SecureKVM now? Everyone who is watching is disconnected.')) return;
  $('restart-btn').disabled = true;
  try {
    if (await call('/api/settings/restart', {}, $('restart-msg'))) waitForRestart();
  } finally {
    $('restart-btn').disabled = false;
  }
});

async function waitForRestart() {
  stopViewer();
  show('restarting');
  setStatus('');
  const start = Date.now();
  let gone = false;
  for (;;) {
    const secs = Math.round((Date.now() - start) / 1000);
    $('restart-status').textContent = Date.now() - start < RESTART_LIMIT
      ? `The login page opens when the device is back (${secs} s).`
      : 'The device is not back yet. Check its power and network cable. Its address may have changed.';
    await new Promise((r) => setTimeout(r, 1000));
    let ok = false;
    try {
      ok = (await fetch('/api/session', { cache: 'no-store', signal: AbortSignal.timeout(3000) })).ok;
    } catch { /* down, or not answering yet */ }
    if (ok && gone) break;
    if (!ok) gone = true;
  }
  location.reload(); // the page may be a different version now
}

$('reset-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (!window.confirm('Delete every setting and restart into first-run setup? This cannot be undone.')) return;
  const res = await call('/api/settings/reset',
    { webPassword: $('reset-pw').value, code: $('reset-code').value.trim() }, $('reset-msg'));
  $('reset-pw').value = '';
  $('reset-code').value = '';
  if (!res) return;
  $('reset-msg').textContent = 'Settings deleted. The device is restarting; open it again in about a minute ' +
    '(at its new address if DHCP gives it one) and set it up within 15 minutes.';
});

$('led-enabled').addEventListener('change', async (e) => {
  const on = e.target.checked;
  if (await call('/api/settings/led', { enabled: on }, $('led-msg'))) {
    said($('led-msg'), on ? 'On.' : 'Off.');
  } else {
    e.target.checked = !on;
  }
});

$('button-switch').addEventListener('change', async (e) => {
  const on = e.target.checked;
  if (await call('/api/settings/button', { switch: on }, $('button-msg'))) {
    said($('button-msg'), on ? 'On.' : 'Off.');
  } else {
    e.target.checked = !on;
  }
});

// ---- automatic logout ----

function renderIdle() {
  const { idleMinutes, idleChoices } = current.security;
  $('idle-minutes').replaceChildren(...(idleChoices || []).map((m) => {
    const o = document.createElement('option');
    o.value = m;
    o.textContent = m < 60 ? `After ${m} minutes` : m === 60 ? 'After 1 hour' : `After ${m / 60} hours`;
    return o;
  }));
  $('idle-minutes').value = idleMinutes;
}

$('idle-minutes').addEventListener('change', async (e) => {
  const minutes = Number(e.target.value);
  if (await call('/api/settings/session', { minutes }, $('idle-msg'))) {
    current.security.idleMinutes = minutes;
    said($('idle-msg'), 'Saved.');
  } else {
    e.target.value = current.security.idleMinutes;
  }
});

// ---- PIN lock (RM4PE) ----

const LOCK_MINUTES = [0, 1, 2, 5, 10, 15, 30, 60];

function renderLock() {
  const { present, on, locked, timeout } = current.lock;
  $('lock-form').hidden = !present;
  if (!present) return;
  $('lock-state').textContent = !on ? 'The lock is off.' : locked ? 'The lock is on. The KVM is locked.' : 'The lock is on. The KVM is unlocked.';
  $('lock-pin-label').textContent = `${on ? 'New PIN' : 'PIN'} (4 to 8 digits)`;
  $('lock-set').textContent = on ? 'Change PIN' : 'Turn on';
  $('lock-now').hidden = !on;
  $('lock-now').disabled = locked;
  $('lock-off').hidden = !on;
  const choices = LOCK_MINUTES.includes(timeout) ? LOCK_MINUTES : [...LOCK_MINUTES, timeout].sort((a, b) => a - b);
  $('lock-timeout').replaceChildren(...choices.map((m) => {
    const o = document.createElement('option');
    o.value = m;
    o.textContent = m === 0 ? 'Never' : m === 1 ? 'After 1 minute' : `After ${m} minutes`;
    return o;
  }));
  $('lock-timeout').value = timeout;
}

// Changes the lock with the web password; the PIN is then typed on the device.
async function changeLock(what, body, on, done) {
  const res = await call(`/api/settings/lock/${what}`,
    { ...body, webPassword: $('lock-pw').value, code: $('lock-code').value.trim() }, $('lock-msg'));
  $('lock-pw').value = '';
  $('lock-code').value = '';
  if (!res) return;
  $('lock-pin').value = '';
  current.lock = { ...current.lock, on, locked: false };
  renderLock();
  said($('lock-msg'), done);
}

$('lock-form').addEventListener('submit', (e) => {
  e.preventDefault();
  changeLock('pin', { pin: $('lock-pin').value }, true, current.lock.on ? 'PIN changed.' : 'On.');
});

$('lock-off').addEventListener('click', () => {
  if (!$('lock-pw').reportValidity() || !$('lock-code').reportValidity()) return;
  changeLock('off', {}, false, 'Off.');
});

$('lock-now').addEventListener('click', async () => {
  if (!await call('/api/settings/lock/now', {}, $('lock-msg'))) return;
  current.lock.locked = true;
  renderLock();
  said($('lock-msg'), 'Locked.');
});

$('lock-timeout').addEventListener('change', async (e) => {
  const minutes = Number(e.target.value);
  if (await call('/api/settings/lock/timeout', { minutes }, $('lock-msg'))) {
    current.lock.timeout = minutes;
    said($('lock-msg'), 'Saved.');
  } else {
    e.target.value = current.lock.timeout;
  }
});

// ---- front display (RM4PE) ----

const MAX_DIM = 8;

function fillSelect(sel, choices, value) {
  if (sel.options.length !== choices.length) {
    sel.replaceChildren(...choices.map((c) => {
      const o = document.createElement('option');
      o.value = c.id;
      o.textContent = c.example;
      return o;
    }));
  }
  sel.value = value;
}

function brightnessText(v) { return Number(v) === 0 ? 'off' : v + '%'; }

function dimRow(p) {
  const tr = document.createElement('tr');
  const cell = (el) => { const td = document.createElement('td'); td.append(el); tr.append(td); return el; };
  const from = cell(Object.assign(document.createElement('input'), { type: 'time', value: p.from, required: true }));
  from.setAttribute('aria-label', 'From');
  from.className = 'dim-from';
  const to = cell(Object.assign(document.createElement('input'), { type: 'time', value: p.to, required: true }));
  to.setAttribute('aria-label', 'To');
  to.className = 'dim-to';
  const span = document.createElement('span');
  span.className = 'row';
  const lvl = Object.assign(document.createElement('input'), { type: 'range', min: 0, max: 100, step: 5, value: p.level });
  lvl.className = 'dim-level';
  lvl.setAttribute('aria-label', 'Brightness');
  const out = document.createElement('output');
  out.textContent = brightnessText(p.level);
  lvl.addEventListener('input', () => { out.textContent = brightnessText(lvl.value); });
  span.append(lvl, out);
  cell(span);
  const del = Object.assign(document.createElement('button'), { type: 'button', className: 'secondary', textContent: 'Remove' });
  del.addEventListener('click', () => { tr.remove(); updateDimAdd(); });
  const td = document.createElement('td');
  td.className = 'actions';
  td.append(del);
  tr.append(td);
  return tr;
}

function updateDimAdd() {
  const n = $('screen-dim').tBodies[0].rows.length;
  $('screen-add').disabled = n >= MAX_DIM;
  $('screen-dim').hidden = n === 0;
}

function renderScreen(s) {
  const form = $('screen-form');
  form.hidden = !s || !s.present;
  if (form.hidden || form.contains(document.activeElement)) return;
  const c = s.config;
  fillSelect($('screen-time'), s.time_formats, c.time_format);
  fillSelect($('screen-date'), s.date_formats, c.date_format);
  $('screen-brightness').value = c.brightness;
  $('screen-brightness-out').textContent = brightnessText(c.brightness);
  $('screen-touch-row').hidden = !s.touch;
  $('screen-touch').checked = c.touch_switch;
  $('screen-scramble').checked = c.scramble_pin;
  $('screen-picker').value = c.picker_seconds;
  $('screen-picker-out').textContent = pickerText(c.picker_seconds);
  $('screen-rotation').value = String(c.rotation || 0);
  $('screen-off').value = String(c.off_after || 0);
  for (const id of ['rotation', 'rotation-label', 'off', 'off-label', 'off-hint']) $(`screen-${id}`).hidden = !s.round;
  $('screen-dim').tBodies[0].replaceChildren(...(c.dim || []).map(dimRow));
  updateDimAdd();
  renderScreenController(s.controller);
}

const CTL_STATE = { starting: 'Starting', ok: 'Working', 'no answer': 'Not answering' };

function renderScreenController(c) {
  $('screen-ctl').hidden = !c;
  if (!c) return;
  let t = `${CTL_STATE[c.state] || c.state}. Repairs since start-up: ${c.repairs}.`;
  if (c.last_repair) {
    t += ` Last repair ${fmtDate(c.last_repair)}: ${c.last_reason}`;
    t += c.last_code ? ` (fault code ${c.last_code}).` : '.';
  }
  if (c.firmware) t += ` Controller firmware ${c.firmware}.`;
  $('screen-ctl-status').textContent = t;
}

$('screen-brightness').addEventListener('input', (e) => {
  $('screen-brightness-out').textContent = brightnessText(e.target.value);
});
$('screen-add').addEventListener('click', () => {
  $('screen-dim').tBodies[0].append(dimRow({ from: '22:00', to: '07:00', level: 10 }));
  updateDimAdd();
});
const pickerText = (n) => `${n} seconds`; // 3 to 60
$('screen-picker').addEventListener('input', (e) => { $('screen-picker-out').textContent = pickerText(e.target.value); });

// The round screen's rotation and timeout apply as soon as they are chosen, as
// on the device. The other fields wait for Save, so everything else is sent
// as it is saved now, not as it is on the page.
for (const [id, field] of [['screen-rotation', 'rotation'], ['screen-off', 'off_after']]) {
  $(id).addEventListener('change', async () => {
    const value = Number($(id).value);
    const msg = $('screen-now-msg');
    const r = await api('/api/settings');
    const saved = r.ok ? (await r.json()).screen.config : current.screen.config;
    if (await call('/api/settings/screen', { ...saved, [field]: value }, msg)) {
      said(msg, 'Saved.');
    } else {
      $(id).value = String(saved[field] || 0);
    }
  });
}
$('screen-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const dim = [...$('screen-dim').tBodies[0].rows].map((tr) => ({
    from: tr.querySelector('.dim-from').value,
    to: tr.querySelector('.dim-to').value,
    level: Number(tr.querySelector('.dim-level').value),
  }));
  const body = {
    time_format: $('screen-time').value,
    date_format: $('screen-date').value,
    brightness: Number($('screen-brightness').value),
    touch_switch: $('screen-touch').checked,
    scramble_pin: $('screen-scramble').checked,
    picker_seconds: Number($('screen-picker').value),
    rotation: Number($('screen-rotation').value),
    off_after: Number($('screen-off').value),
    dim,
  };
  if (await call('/api/settings/screen', body, $('screen-msg'))) {
    said($('screen-msg'), 'Saved.');
    document.activeElement?.blur();
    loadSettings();
  }
});

// ---- video & audio ----

const AUDIO_STATUS = {
  unavailable: 'not available on this device', idle: 'no viewer connected', off: 'off',
  'no audio': 'no sound from the managed computer', live: 'playing',
};

function renderVideo(v) {
  kv($('video-status'), [
    ['HDMI input', v.input || 'unknown'],
    ['Stream', v.stream],
    ['Viewers', String(v.viewers)],
    ['Audio', AUDIO_STATUS[v.audioStatus] || v.audioStatus],
  ]);
  $('audio-enabled').checked = v.audio;
  renderDisplay(v.display);
}

// Display mode: the EDID, i.e. which resolutions the computer offers. One
// per computer on the four-port model; written to the HDMI bridge's flash
// on the one-port model (only when changed).
function renderDisplay(d) {
  $('display-section').hidden = !d || !d.present;
  if (!d || !d.present) return;
  $('display-flash-note').hidden = !d.flash;
  $('display-switch-note').hidden = d.modes.length < 2;
  const box = $('display-modes');
  if (box.contains(document.activeElement)) return; // don't disturb a choice in progress
  box.replaceChildren();
  d.modes.forEach((mode, i) => {
    const port = i + 1;
    const row = document.createElement('div');
    row.className = 'inline-form';
    const label = document.createElement('label');
    label.htmlFor = `display-mode-${port}`;
    label.textContent = d.modes.length > 1 ? computerTitle(port) : 'Resolution';
    const sel = document.createElement('select');
    sel.id = `display-mode-${port}`;
    const opt = (value, text) => {
      const o = document.createElement('option');
      o.value = value;
      o.textContent = text;
      sel.append(o);
    };
    if (!mode) opt('', 'As it was set before SecureKVM');
    opt('auto', "Let the computer choose (all resolutions; 1920 × 1080, 60 Hz preferred)");
    for (const c of d.choices) opt(c.id, c.label);
    sel.value = mode || '';
    sel.dataset.saved = sel.value;
    sel.addEventListener('change', () => saveDisplayMode(port, sel, d.flash));
    row.append(label, sel);
    box.append(row);
  });
}

async function saveDisplayMode(port, sel, flash) {
  const mode = sel.value;
  if (!mode) return;
  if (flash && !window.confirm('Write this display mode to the HDMI bridge? The screen goes blank for about 10 seconds.')) {
    sel.value = sel.dataset.saved;
    return;
  }
  for (const s of $('display-modes').querySelectorAll('select')) s.disabled = true;
  $('display-msg').textContent = flash ? 'Writing to the HDMI bridge…' : 'Saving…';
  try {
    const res = await call('/api/settings/display', { port, mode }, $('display-msg'));
    if (!res) { sel.value = sel.dataset.saved; return; }
    sel.dataset.saved = mode;
    said($('display-msg'), res.redetect
      ? 'Saved. The computer is detecting the new display mode; its picture returns in a few seconds.'
      : (flash ? 'Saved; the HDMI bridge already had it.' : manyComputers() ? `Saved. ${computerTitle(port)} gets it when you switch to it.` : 'Saved.'));
  } finally {
    for (const s of $('display-modes').querySelectorAll('select')) s.disabled = false;
  }
}

$('audio-enabled').addEventListener('change', async (e) => {
  const on = e.target.checked;
  if (await call('/api/settings/audio', { enabled: on }, $('audio-msg'))) {
    said($('audio-msg'), on ? 'On.' : 'Off.');
  } else {
    e.target.checked = !on;
  }
});

// ---- network ----

function renderNetwork(n) {
  const st = n.status;
  kv($('net-status'), [
    ['Hostname', st.hostname],
    ['Link', st.link ? 'up' : 'down'],
    ['MAC address', st.mac],
    ['IPv4 address', (st.addresses || []).join(', ')],
    ['Gateway', st.gateway],
    ['DNS servers', (st.dns || []).join(', ')],
  ]);
  const form = n.pending || n.saved;
  if (!$('net-form').dataset.dirty) {
    $('net-hostname').value = form.hostname;
    for (const r of document.getElementsByName('net-mode')) r.checked = r.value === form.mode;
    $('net-address').value = form.address || '';
    $('net-gateway').value = form.gateway || '';
    $('net-dns').value = (form.dns || []).join(', ');
  }
  netModeChanged();
  renderNetBanner(n.pending ? new Date(n.deadline) : null);
}

function netMode() {
  const r = [...document.getElementsByName('net-mode')].find((x) => x.checked);
  return r ? r.value : 'dhcp';
}

function netModeChanged() {
  const stat = netMode() === 'static';
  for (const el of document.querySelectorAll('.static-only')) el.hidden = !stat;
  $('net-address').required = stat;
  $('net-dns-hint').textContent = stat
    ? 'Required for a static address.'
    : 'Optional: replaces the DNS servers the DHCP server hands out.';
}

// ---- Wi-Fi (RMQ1) ----

const HIDDEN_NET = 'hidden';
let wifiNets = null; // the last scan
let wifiTimer = null;
let wifiPoll = null;

function wifiChoice() {
  const v = $('wifi-net').value;
  if (v === HIDDEN_NET) return { hidden: true, security: $('wifi-security').value };
  return v === '' ? null : wifiNets[Number(v)];
}

function wifiChoiceChanged() {
  const c = wifiChoice();
  for (const el of document.querySelectorAll('.wifi-hidden-only')) el.hidden = !c?.hidden;
  $('wifi-name').required = !!c?.hidden;
  const pw = c?.security === 'wpa2' || c?.security === 'wpa3';
  for (const el of document.querySelectorAll('.wifi-pw-only')) el.hidden = !pw;
  $('wifi-pw').required = pw;
}

function renderWifiList() {
  const opt = (value, text, disabled) => {
    const o = document.createElement('option');
    o.value = value;
    o.textContent = text;
    o.disabled = !!disabled;
    return o;
  };
  const kinds = { open: 'open', owe: 'open, encrypted', wpa3: 'WPA3', wpa2: 'WPA2', unsupported: 'not supported' };
  $('wifi-net').replaceChildren(
    opt('', wifiNets ? (wifiNets.length ? 'Choose a network' : 'No networks found') : 'Scan to list networks'),
    ...(wifiNets || []).map((n, i) => opt(String(i), `${n.name} (${kinds[n.security]}, signal ${n.bars} of 4)`,
      n.security === 'unsupported')),
    opt(HIDDEN_NET, 'Hidden network…'));
  wifiChoiceChanged();
}

function renderWifi(w) {
  $('wifi-section').hidden = !w.present;
  if (!w.present) return;
  if (!$('wifi-net').options.length) renderWifiList();
  let text = w.connected ? `Connected to ${w.name}` + (w.bars ? `, signal ${w.bars} of 4.` : '.') : 'Not connected.';
  if (w.joining) text = `Joining ${w.joining}…`;
  else if (w.saved && w.saved !== w.name && !w.trial) text += ` Saved network: ${w.saved}.`;
  if (w.error) text += ` Last problem: ${w.error}.`;
  $('wifi-state').textContent = text;
  if (document.activeElement !== $('wifi-country') && !$('wifi-form').dataset.dirty) $('wifi-country').value = w.country || '';
  clearInterval(wifiTimer);
  $('wifi-banner').hidden = !w.trial;
  if (w.trial) {
    const deadline = new Date(w.deadline);
    const tick = () => {
      const left = Math.max(0, Math.round((deadline - Date.now()) / 1000));
      $('wifi-banner-text').textContent = `The KVM is trying the Wi-Fi network ${w.trial}. Keep it within ${left} s, or the previous network comes back.`;
      if (left === 0) { clearInterval(wifiTimer); setTimeout(loadSettings, 3000); }
    };
    tick();
    wifiTimer = setInterval(tick, 1000);
  }
  // While it joins, follow it as far as this browser can still reach it.
  clearTimeout(wifiPoll);
  if (w.joining) wifiPoll = setTimeout(pollWifi, 2000);
}

async function pollWifi() {
  if (!current?.wifi?.joining) return;
  try {
    const r = await api('/api/settings/wifi', { signal: AbortSignal.timeout(4000) });
    if (r.status === 401) { stopViewer(); show('login'); return; }
    if (r.ok) {
      current.wifi = await r.json();
      if (!current.wifi.joining) $('wifi-msg').textContent = current.wifi.trial ? '' : 'Not joined; nothing was changed.';
      renderWifi(current.wifi);
      return;
    }
  } catch { /* the device is changing networks */ }
  wifiPoll = setTimeout(pollWifi, 2000);
}

$('wifi-net').addEventListener('change', wifiChoiceChanged);
$('wifi-security').addEventListener('change', wifiChoiceChanged);
$('wifi-form').addEventListener('input', () => { $('wifi-form').dataset.dirty = '1'; });

$('wifi-scan').addEventListener('click', async () => {
  $('wifi-scan').disabled = true;
  try {
    const res = await call('/api/settings/wifi/scan', {}, $('wifi-msg'));
    if (res) { wifiNets = res.networks || []; renderWifiList(); }
  } finally {
    $('wifi-scan').disabled = false;
  }
});

$('wifi-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const c = wifiChoice();
  if (!c) { $('wifi-msg').textContent = 'Choose a network first.'; return; }
  const pw = c.security === 'wpa2' || c.security === 'wpa3';
  const name = c.hidden ? $('wifi-name').value : c.name;
  const body = {
    ssid: c.hidden ? btoa(String.fromCharCode(...new TextEncoder().encode(name))) : c.ssid,
    security: c.security,
    hidden: !!c.hidden,
    country: $('wifi-country').value.trim().toUpperCase(),
  };
  if (pw) body.password = $('wifi-pw').value;
  if (c.security === 'open' &&
      !window.confirm(`${name} has no password: others nearby can see which devices the KVM talks to. Join it?`)) return;
  if (!await call('/api/settings/wifi', body, $('wifi-msg'))) return;
  $('wifi-pw').value = '';
  delete $('wifi-form').dataset.dirty;
  $('wifi-msg').textContent = 'If the KVM gets a new address, its screen shows it: open it there, log in and keep the network.';
  current.wifi = { ...current.wifi, joining: name, trial: '', error: '' };
  renderWifi(current.wifi);
});

$('wifi-confirm').addEventListener('click', async () => {
  if (await call('/api/settings/wifi/confirm', {}, $('wifi-msg'))) {
    await loadSettings();
    $('wifi-msg').textContent = 'Network saved.';
  }
});
$('wifi-revert').addEventListener('click', async () => {
  if (await call('/api/settings/wifi/revert', {}, $('wifi-msg'))) {
    $('wifi-msg').textContent = 'Going back to the previous network…';
    setTimeout(loadSettings, 5000);
  }
});

function renderNetBanner(deadline) {
  if (netTimer) { clearInterval(netTimer); netTimer = null; }
  if (!deadline) { $('net-banner').hidden = true; return; }
  $('net-banner').hidden = false;
  const tick = () => {
    const left = Math.max(0, Math.round((deadline - Date.now()) / 1000));
    $('net-banner-text').textContent =
      `New network settings are on trial. Keep them within ${left} s, or the previous settings come back.`;
    if (left === 0) { clearInterval(netTimer); netTimer = null; setTimeout(loadSettings, 3000); }
  };
  tick();
  netTimer = setInterval(tick, 1000);
}

$('net-form').addEventListener('input', () => { $('net-form').dataset.dirty = '1'; });
for (const r of document.getElementsByName('net-mode')) r.addEventListener('change', netModeChanged);

$('net-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const body = {
    hostname: $('net-hostname').value.trim(),
    mode: netMode(),
    dns: lines($('net-dns').value),
  };
  if (body.mode === 'static') {
    body.address = $('net-address').value.trim();
    body.gateway = $('net-gateway').value.trim();
  }
  const res = await call('/api/settings/network', body, $('net-msg'));
  if (!res) return;
  delete $('net-form').dataset.dirty;
  if (!res.trial) { said($('net-msg'), 'Saved.'); return loadSettings(); }
  // The address may be about to change: tell the user where to go.
  const sameAddr = body.mode === 'static' && body.address.split('/')[0] === location.hostname;
  let where;
  if (body.mode === 'static' && !sameAddr) {
    const url = 'https://' + body.address.split('/')[0] + '/';
    where = `Open ${url} , log in, and choose "Keep these settings".`;
  } else if (body.mode === 'dhcp') {
    where = `If the address changes, find "${body.hostname}" on your DHCP server, open it, log in and keep the settings.`;
  } else {
    where = 'Choose "Keep these settings" once the page responds again.';
  }
  $('net-msg').textContent = where;
  renderNetBanner(new Date(res.deadline));
});

$('net-confirm').addEventListener('click', async () => {
  if (await call('/api/settings/network/confirm', {}, $('net-msg'))) {
    said($('net-msg'), 'Network settings saved.');
    loadSettings();
  }
});
$('net-revert').addEventListener('click', async () => {
  if (await call('/api/settings/network/revert', {}, $('net-msg'))) {
    $('net-msg').textContent = 'Reverting to the previous settings…';
    setTimeout(loadSettings, 3000);
  }
});

// ---- time ----

function serversToText(list) {
  return (list || []).map((s) => s.host + (s.nts ? ' nts' : '')).join('\n');
}

function textToServers(text) {
  return text.split('\n').map((l) => l.trim()).filter((l) => l && !l.startsWith('#')).map((l) => {
    const f = l.split(/\s+/);
    return { host: f[0], nts: f.slice(1).includes('nts') };
  });
}

const browserTZ = (() => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone; } catch { return ''; } })();

function renderTimezone(tz) {
  const sel = $('tz-select');
  if (document.activeElement === sel) return;
  if (sel.options.length < 2) {
    let zones = [];
    try { zones = Intl.supportedValuesOf('timeZone'); } catch { /* old browser: UTC and the current zone */ }
    for (const z of ['UTC', ...zones.filter((z) => z !== 'UTC')]) {
      const o = document.createElement('option');
      o.value = z;
      o.textContent = z.replaceAll('_', ' ');
      sel.append(o);
    }
  }
  if (![...sel.options].some((o) => o.value === tz)) {
    const o = document.createElement('option');
    o.value = tz;
    o.textContent = tz.replaceAll('_', ' ');
    sel.append(o);
  }
  sel.value = tz;
  const useBrowser = $('tz-browser');
  useBrowser.hidden = !browserTZ || browserTZ === tz;
  useBrowser.textContent = `Use this browser's zone (${(browserTZ || '').replaceAll('_', ' ')})`;
}

async function saveTimezone(zone) {
  if (!await call('/api/settings/timezone', { zone }, $('tz-msg'))) {
    $('tz-select').value = deviceTZ;
    return;
  }
  said($('tz-msg'), 'Saved.');
  deviceTZ = zone;
  loadSettings();
}
$('tz-select').addEventListener('change', (e) => saveTimezone(e.target.value));
$('tz-browser').addEventListener('click', () => saveTimezone(browserTZ));

function renderTime(t) {
  const s = t.sync;
  kv($('time-status'), [
    ['Device time', fmtDate(t.now)],
    ['Status', s.synced ? `synchronised to ${s.source} (stratum ${s.stratum})` : (s.leap || 'not synchronised')],
    ['Offset', s.synced ? (s.offset * 1000).toFixed(3) + ' ms' : ''],
  ]);
  renderTimezone(t.timezone || 'UTC');
  $('ntp-defaults').textContent = t.ntp.defaults.map((d) => d.host).join(', ');
  if (document.activeElement !== $('ntp-servers')) {
    $('ntp-servers').value = t.ntp.custom ? serversToText(t.ntp.servers) : '';
  }
  if (!$('ntp-msg').textContent) $('ntp-msg').textContent = t.ntp.custom ? 'Using custom servers.' : 'Using the defaults.';
}

async function saveNTP(servers) {
  if (!await call('/api/settings/ntp', { servers }, $('ntp-msg'))) return;
  said($('ntp-msg'), servers.length ? 'Saved. Time sync restarted with your servers.' : 'Back to the defaults.',
    servers.length ? 'Using custom servers.' : 'Using the defaults.');
  loadSettings();
}

$('ntp-form').addEventListener('submit', (e) => { e.preventDefault(); saveNTP(textToServers($('ntp-servers').value)); });
$('ntp-reset').addEventListener('click', () => saveNTP([]));

// ---- security ----

function renderSecurity(s) {
  const c = s.certificate;
  kv($('cert-info'), [
    ['Type', c.selfSigned ? 'Self-signed (browsers will warn)' : 'Issued by ' + c.issuer],
    ['Subject', c.subject],
    ['Valid for', (c.names || []).join(', ')],
    ['Valid until', fmtDate(c.notAfter)],
    ['Key', c.keyType + (c.chainLength > 1 ? `, chain of ${c.chainLength}` : '')],
    ['SHA-256 fingerprint', (c.fingerprint || '').match(/.{2}/g)?.join(':')],
  ]);
  const unc = s.uncovered || [];
  $('cert-warn').hidden = unc.length === 0;
  $('cert-warn').textContent = unc.length
    ? 'The certificate does not cover: ' + unc.join(', ') + '. Browsers will warn when you use those names.'
    : '';
  $('csr-cancel').hidden = !c.pendingCSR;
  if (!$('csr-names').value) {
    const st = current.network.status;
    $('csr-names').value = [st.hostname, ...(st.addresses || []).map((a) => a.split('/')[0])].filter(Boolean).join('\n');
  }
  $('http-redirect').checked = s.httpRedirect;

  $('totp-status').textContent = s.totp
    ? 'On: logging in needs the password and a code from your authenticator app.'
    : 'Off: logging in needs only the password.';
  $('totp-off').hidden = s.totp;
  $('totp-on').hidden = !s.totp;
  for (const el of document.querySelectorAll('.totp-only')) el.hidden = !s.totp;
  for (const id of ['pw-code', 'ssh-auth-code', 'root-code', 'reset-code', 'lock-code']) $(id).required = s.totp;

  const ssh = { ...s.ssh, keys: s.ssh.keys || [] };
  kv($('ssh-info'), [
    ['SSH', ssh.enabled ? 'on (port 22 open)' : 'off'],
    ['Public key login', ssh.pubkeyAuth ? `on (${ssh.keys.length} key${ssh.keys.length === 1 ? '' : 's'})` : 'off'],
    ['Password login', ssh.passwordAuth ? 'on' : 'off'],
    ['Keys', ssh.keysCustom ? 'set in these settings' : (ssh.imageKeys ? 'built into the image' : 'none yet: add one below')],
    ['Root password', ssh.rootPasswordCustom
      ? 'set in these settings'
      : (ssh.buildRootPassword
        ? 'not set here (the serial console uses the build-time password); set one below to allow password login'
        : 'not set: there is no root login, on SSH or the serial console, until you set one below')],
  ]);
  $('ssh-pw-login').disabled = !ssh.rootPasswordCustom;
  $('ssh-pw-login').title = $('ssh-pw-login').disabled ? 'Set a root password first' : '';
  if (!$('ssh-auth-form').dataset.dirty) {
    $('ssh-enabled').checked = ssh.enabled;
    $('ssh-key-login').checked = ssh.pubkeyAuth;
    $('ssh-pw-login').checked = ssh.passwordAuth;
  }
  $('ssh-keys-none').hidden = ssh.keys.length > 0;
  $('ssh-key-table').hidden = ssh.keys.length === 0;
  $('ssh-key-table').tBodies[0].replaceChildren(...ssh.keys.map((k) => {
    const tr = document.createElement('tr');
    for (const v of [k.type, k.fingerprint, k.comment]) {
      const td = document.createElement('td');
      td.textContent = v;
      tr.append(td);
    }
    const td = document.createElement('td');
    const b = document.createElement('button');
    b.type = 'button';
    b.className = 'secondary small-button';
    b.textContent = 'Remove';
    b.addEventListener('click', () => askRemoveKey(tr, k));
    td.append(b);
    tr.append(td);
    return tr;
  }));
}

function readFileInto(input, textarea) {
  input.addEventListener('change', async () => {
    const f = input.files[0];
    if (f && f.size < 64 * 1024) textarea.value = await f.text();
    input.value = '';
  });
}
readFileInto($('inst-cert-file'), $('inst-cert'));
readFileInto($('inst-key-file'), $('inst-key'));

$('csr-create').addEventListener('click', async () => {
  const res = await call('/api/settings/tls/request', { names: lines($('csr-names').value) }, $('csr-msg'));
  if (!res) return;
  $('csr-pem').value = res.csr;
  $('csr-out').hidden = false;
  $('csr-msg').textContent = 'Request created. After signing, paste the certificate under "Install a certificate".';
  loadSettings();
});
$('csr-cancel').addEventListener('click', async () => {
  if (await call('/api/settings/tls/request/cancel', {}, $('csr-msg'))) {
    $('csr-out').hidden = true;
    said($('csr-msg'), 'Pending request discarded.');
    loadSettings();
  }
});
$('csr-copy').addEventListener('click', async () => {
  await navigator.clipboard.writeText($('csr-pem').value);
  said($('csr-msg'), 'Copied.');
});
$('csr-download').addEventListener('click', () => {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(new Blob([$('csr-pem').value], { type: 'application/pkcs10' }));
  a.download = (current.network.status.hostname || 'securekvm') + '.csr';
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
});
$('inst-go').addEventListener('click', async () => {
  const res = await call('/api/settings/tls/install',
    { certificate: $('inst-cert').value, key: $('inst-key').value }, $('inst-msg'));
  if (!res) return;
  $('inst-cert').value = '';
  $('inst-key').value = '';
  $('inst-msg').textContent = 'Installed. Reload the page to connect with the new certificate.';
  loadSettings();
});
$('self-go').addEventListener('click', async () => {
  const res = await call('/api/settings/tls/self-signed', { names: lines($('self-names').value) }, $('self-msg'));
  if (res) { $('self-msg').textContent = 'Generated. Reload the page and accept the new certificate.'; loadSettings(); }
});
$('http-redirect').addEventListener('change', async (e) => {
  const on = e.target.checked;
  if (await call('/api/settings/http-redirect', { enabled: on }, $('redir-msg'))) {
    said($('redir-msg'), on ? 'On.' : 'Off.');
  } else {
    e.target.checked = !on;
  }
});

$('totp-begin-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const res = await call('/api/settings/totp/begin', { password: $('totp-begin-pw').value }, $('totp-msg'));
  $('totp-begin-pw').value = '';
  if (!res) return;
  $('totp-secret').textContent = res.secret.match(/.{1,4}/g).join(' ');
  $('totp-qr').src = '/api/settings/totp/qr.png?t=' + Date.now();
  $('totp-enroll').hidden = false;
  $('totp-begin-form').hidden = true;
  $('totp-confirm-code').focus();
});
$('totp-confirm-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const res = await call('/api/settings/totp/confirm', { code: $('totp-confirm-code').value.trim() }, $('totp-msg'));
  $('totp-confirm-code').value = '';
  if (!res) return;
  $('totp-enroll').hidden = true;
  $('totp-begin-form').hidden = false;
  $('totp-qr').removeAttribute('src');
  $('totp-secret').textContent = '';
  said($('totp-msg'), 'Two-factor login is on.');
  loadSettings();
});
$('totp-on').addEventListener('submit', async (e) => {
  e.preventDefault();
  const res = await call('/api/settings/totp/disable',
    { password: $('totp-off-pw').value, code: $('totp-off-code').value.trim() }, $('totp-msg'));
  $('totp-off-pw').value = '';
  $('totp-off-code').value = '';
  if (res) { said($('totp-msg'), 'Two-factor login is off.'); loadSettings(); }
});

$('pw-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if ($('pw-new').value !== $('pw-again').value) { $('pw-msg').textContent = 'The new passwords do not match.'; return; }
  const res = await call('/api/settings/password',
    { current: $('pw-current').value, code: $('pw-code').value.trim(), new: $('pw-new').value }, $('pw-msg'));
  for (const id of ['pw-current', 'pw-code', 'pw-new', 'pw-again']) $(id).value = '';
  if (res) said($('pw-msg'), 'Password changed; other sessions were logged out.');
});

for (const id of ['ssh-enabled', 'ssh-key-login', 'ssh-pw-login']) {
  $(id).addEventListener('change', () => { $('ssh-auth-form').dataset.dirty = '1'; });
}
$('ssh-auth-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const body = {
    enabled: $('ssh-enabled').checked,
    keyLogin: $('ssh-key-login').checked,
    passwordLogin: $('ssh-pw-login').checked,
    webPassword: $('ssh-auth-pw').value,
    code: $('ssh-auth-code').value.trim(),
  };
  const res = await call('/api/settings/ssh/auth', body, $('ssh-auth-msg'));
  $('ssh-auth-pw').value = '';
  $('ssh-auth-code').value = '';
  if (!res) return;
  delete $('ssh-auth-form').dataset.dirty;
  $('ssh-auth-msg').textContent = !body.enabled ? ['SSH is off.', res.note].filter(Boolean).join(' ') : 'SSH is on and accepts: ' +
    [body.keyLogin && 'public keys', body.passwordLogin && 'the root password'].filter(Boolean).join(' and ') + '.';
  loadSettings();
});

async function addKeys() {
  const res = await call('/api/settings/ssh/keys/add', {
    keys: $('ssh-keys-text').value,
    webPassword: $('ssh-keys-pw').value,
    code: $('ssh-keys-code').value.trim(),
  }, $('ssh-keys-msg'));
  $('ssh-keys-pw').value = '';
  $('ssh-keys-code').value = '';
  if (!res) return;
  $('ssh-keys-text').value = '';
  const added = Array.isArray(res) ? res.length : 0;
  said($('ssh-keys-msg'), added === 1 ? 'Key added.' : `${added} keys added.`);
  loadSettings();
}
// Remove one key: a dialog asks for the web password (and code); on
// success the key's row goes at once.
let keyRemoval = null;
function askRemoveKey(tr, k) {
  keyRemoval = { tr, k };
  $('key-dlg-name').textContent = k.comment || k.type;
  $('key-dlg-fp').textContent = k.fingerprint;
  $('key-dlg-pw').value = '';
  $('key-dlg-code').value = '';
  $('key-dlg-code').required = !!current.security.totp;
  $('key-dlg-msg').textContent = '';
  $('key-dlg').showModal();
  $('key-dlg-pw').focus();
}
$('key-dlg-cancel').addEventListener('click', () => $('key-dlg').close());
$('key-dlg-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (!keyRemoval) return;
  const { tr, k } = keyRemoval;
  const btn = e.submitter;
  if (btn) btn.disabled = true;
  const res = await call('/api/settings/ssh/keys/remove', {
    fingerprint: k.fingerprint,
    webPassword: $('key-dlg-pw').value,
    code: $('key-dlg-code').value.trim(),
  }, $('key-dlg-msg'));
  if (btn) btn.disabled = false;
  $('key-dlg-pw').value = '';
  $('key-dlg-code').value = '';
  if (!res) return;
  keyRemoval = null;
  $('key-dlg').close();
  tr.remove();
  said($('ssh-keys-msg'), `Removed ${k.comment || k.fingerprint}.`);
  loadSettings();
});
$('ssh-keys-save').addEventListener('click', addKeys);

$('root-pw-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if ($('root-new').value !== $('root-again').value) { $('root-msg').textContent = 'The new passwords do not match.'; return; }
  const res = await call('/api/settings/ssh/root-password',
    { current: $('root-current').value, code: $('root-code').value.trim(), new: $('root-new').value }, $('root-msg'));
  for (const id of ['root-current', 'root-code', 'root-new', 'root-again']) $(id).value = '';
  if (res) { said($('root-msg'), 'Root password set (SSH and serial console).'); loadSettings(); }
});

// ---- audit and system ----

async function loadAudit() {
  const r = await api('/api/audit');
  if (!r.ok) return;
  const rows = await r.json();
  $('audit').tBodies[0].replaceChildren(...rows.map((e) => {
    const tr = document.createElement('tr');
    const when = e.uptime
      ? `before time sync (${Math.round(e.uptime)} s after boot)`
      : fmtDate(e.time);
    for (const v of [when, e.event, e.addr || '', e.detail || '']) {
      const td = document.createElement('td');
      td.textContent = v;
      tr.append(td);
    }
    return tr;
  }));
}
$('audit-refresh').addEventListener('click', loadAudit);

function renderSystem(s) {
  kv($('sys-info'), [
    ['Board', s.board],
    ['Kernel', s.kernel],
    ['Uptime', fmtDuration(s.uptime)],
  ]);
}

// ---- navigation ----

$('settings-close').addEventListener('click', () => { location.hash = ''; });
$('setup-finish').addEventListener('click', () => {
  sessionStorage.removeItem('skvm-setup');
  location.hash = '';
});
window.addEventListener('hashchange', () => {
  if ($('login').hidden === false || $('setup').hidden === false) return;
  if (location.hash.startsWith('#settings')) { openSettings(); return; }
  if (pc) show('viewer'); else startViewer();
});

// ---- about ----

let aboutData = null;

async function loadAbout() {
  const r = await api('/api/about');
  if (!r.ok) return;
  aboutData = await r.json();
  const a = aboutData;
  kv($('about-info'), [['Version', a.version], ['License', a.license]]);
  $('about-copyright').textContent = a.copyright + '.';
  $('about-source').href = a.sourceURL;
  $('about-support').href = a.supportURL;
  const tb = $('about-table').tBodies[0];
  tb.replaceChildren();
  for (const c of a.components || []) {
    const tr = document.createElement('tr');
    const name = document.createElement('td');
    name.className = 'comp';
    name.textContent = c.name;
    if (c.version) {
      const v = document.createElement('div');
      v.className = 'muted small';
      v.textContent = c.version;
      name.append(v);
    }
    const lic = document.createElement('td');
    lic.className = 'lic';
    // One span per word so identifiers like GCC-exception-3.1 wrap only at spaces
    (c.license || '—').split(' ').forEach((w, i) => {
      if (i) lic.append(' ');
      const s = document.createElement('span');
      s.className = 'nowrap';
      s.textContent = w;
      lic.append(s);
    });
    const texts = document.createElement('td');
    texts.className = 'texts';
    for (const t of c.texts || []) {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'linklike';
      // Paths wrap after each "/" rather than mid-name.
      t.name.split('/').forEach((part, i, all) => {
        b.append(part + (i < all.length - 1 ? '/' : ''));
        if (i < all.length - 1) b.append(document.createElement('wbr'));
      });
      b.addEventListener('click', () => showLicense(c.name + ': ' + t.name, t.id));
      texts.append(b);
    }
    if (!texts.childElementCount) texts.textContent = '—';
    tr.append(name, lic, texts);
    tb.append(tr);
  }
}

async function showLicense(title, id) {
  const r = await api('/api/about/text/' + encodeURIComponent(id));
  $('about-text-title').textContent = title;
  $('about-text').textContent = r.ok ? await r.text() : 'Could not load this license text.';
  $('about-text-box').hidden = false;
  $('about-text-box').scrollIntoView({ block: 'start' });
}

$('about-text-close').addEventListener('click', () => { $('about-text-box').hidden = true; });
$('about-own-license').addEventListener('click', () => {
  const own = aboutData && (aboutData.components || []).find((c) => c.name === 'SecureKVM');
  if (own && own.texts.length) showLicense('SecureKVM: ' + own.texts[0].name, own.texts[0].id);
});
