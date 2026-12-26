'use strict';
// Port selector for the RM4PE's four-port switch: which computer the screen,
// keyboard and mouse belong to (POST /api/switch). /api/status carries the
// switch's state; pollStatus (app.js) calls renderSwitch with it, and on
// boards without a switch the selector stays hidden. Uses $ and api() from
// app.js.
let switchBusy = false;

let lastSwitch = null;
let computerNames = []; // the owner's names (Settings), '' for none

function setComputerNames(names) { computerNames = names || []; }
function portName(port) { return computerNames[port - 1] || `Computer ${port}`; }

// "Media server (3)", so the socket on the device can be found; and whether
// anything is connected.
function portOption(p) {
  const name = computerNames[p.port - 1] ? `${portName(p.port)} (${p.port})` : portName(p.port);
  if (!p.hdmi && !p.usb) return `${name}: not connected`;
  if (!p.hdmi) return `${name}: no video`;
  if (!p.usb) return `${name}: no USB`;
  return name;
}

function renderSwitch(sw) {
  // Switched with the button on the device or in another browser: cover the
  // old computer's picture here too.
  const moved = lastSwitch?.present && sw?.present && lastSwitch.port !== sw.port;
  lastSwitch = sw;
  if (sw?.present) setComputerNames(sw.names);
  if (moved && !switchBusy && !switching && !$('viewer').hidden) beginSwitch(sw.port);
  const sel = $('port-select');
  if (!sw || !sw.present || $('viewer').hidden) { sel.hidden = true; return; }
  // Changed only where needed: the menu can be open.
  sw.ports.forEach((p, i) => {
    const o = sel.options[i] || sel.appendChild(new Option('', p.port));
    const text = portOption(p);
    if (o.textContent !== text) o.textContent = text;
  });
  if (!switchBusy && sel.value !== String(sw.port)) sel.value = sw.port;
  if (sel.disabled !== switchBusy) sel.disabled = switchBusy;
  sel.hidden = false;
}

$('port-select').addEventListener('change', (e) => {
  const port = Number(e.target.value);
  e.target.blur(); // or the next key typed would choose another computer
  selectPort(port);
});

// While switching, the screen shows "SecureKVM is switching sources" until
// the new computer's picture is back: the HDMI input re-locks in about three
// seconds, longer when the computer's display mode (EDID) was loaded and it
// detects the display again.
let switching = null; // { port, start, minMs, liveSince, timer }
const SWITCH_MIN_MS = 2500;
const REDETECT_MIN_MS = 6000;
const SWITCH_STABLE_MS = 1500;
const SWITCH_GIVE_UP_MS = 12000;

function beginSwitch(port) {
  endSwitch();
  switching = { port, start: Date.now(), minMs: SWITCH_MIN_MS, liveSince: 0, timer: setInterval(pollStatus, 500) };
  $('switching-text').textContent = `SecureKVM is switching sources to ${portName(port)}…`;
  $('switching-sub').textContent = '';
  $('switching').hidden = false;
}

function endSwitch() {
  if (!switching) return;
  clearInterval(switching.timer);
  switching = null;
  $('switching').hidden = true;
}

// Called by pollStatus (app.js) with the video status.
function switchProgress(video) {
  if (!switching) return;
  const now = Date.now();
  if (String(video).startsWith('streaming')) {
    if (!switching.liveSince) switching.liveSince = now;
  } else {
    switching.liveSince = 0;
  }
  const waited = now - switching.start;
  const target = lastSwitch?.ports?.find((p) => p.port === switching.port);
  if (waited >= switching.minMs && switching.liveSince && now - switching.liveSince >= SWITCH_STABLE_MS) {
    endSwitch();
  } else if (waited >= switching.minMs && target && !target.hdmi && !switching.liveSince) {
    endSwitch(); // pictureProgress says that there is no picture
  } else if (waited >= SWITCH_GIVE_UP_MS) {
    endSwitch();
  } else if (waited >= 6000) {
    $('switching-sub').textContent = 'Waiting for the computer to send a picture.';
  }
}

// ---- no picture ----

// Without a signal the KVM sends no video, and the browser keeps showing the
// last picture, which can be another computer's. A cover hides it until the
// browser has drawn a new one.
let freshPicture = false, watchingPicture = false;

function coverPicture(on, text = '', sub = '') {
  for (const [id, t] of [['no-picture-text', text], ['no-picture-sub', sub]]) {
    if ($(id).textContent !== t) $(id).textContent = t; // read aloud once
  }
  $('no-picture').hidden = !on;
}

function watchPicture() {
  if (watchingPicture || !$('screen').requestVideoFrameCallback) return;
  watchingPicture = true;
  $('screen').requestVideoFrameCallback(() => {
    watchingPicture = false;
    freshPicture = true;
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

// Called by pollStatus (app.js) with the video status.
function pictureProgress(video) {
  const v = String(video);
  if (v.startsWith('streaming')) {
    if (freshPicture || !$('screen').requestVideoFrameCallback) coverPicture(false);
    return;
  }
  freshPicture = false;
  coverPicture(true, ...whyNoPicture(v));
  watchPicture();
}

async function selectPort(port) {
  if (switchBusy) return;
  switchBusy = true;
  $('port-select').disabled = true;
  setStatus(`switching to ${portName(port)}…`);
  beginSwitch(port);
  try {
    const r = await api('/api/switch', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ port }),
    });
    if (r.status === 401) { endSwitch(); stopViewer(); show('login'); return; }
    const body = await r.json().catch(() => ({}));
    if (!r.ok) {
      endSwitch();
      setStatus('switching failed: ' + (body.error || r.status));
    } else if (switching) {
      // Measured from the reply: the switch itself takes a moment.
      switching.start = Date.now();
      switching.liveSince = 0;
      if (body.redetect) {
        switching.minMs = REDETECT_MIN_MS;
        $('switching-sub').textContent = `${portName(port)} is detecting its display mode.`;
      }
    }
  } finally {
    switchBusy = false;
    pollStatus();
  }
}
