'use strict';
// Port selector for the RM4PE's four-port switch: which computer the screen,
// keyboard and mouse belong to (POST /api/switch). /api/status carries the
// switch's state; pollStatus (app.js) calls renderSwitch with it, and on
// boards without a switch the selector stays hidden. Uses $ and api() from
// app.js.
let switchBusy = false;

function portTitle(p, selected) {
  const what = [p.hdmi ? 'video connected' : 'no video', p.usb ? 'USB connected' : 'no USB'].join(', ');
  return `Computer ${p.port}: ${what}${selected ? ' (selected)' : ''}`;
}

let lastSwitch = null;

function renderSwitch(sw) {
  lastSwitch = sw;
  const box = $('ports');
  if (!sw || !sw.present || $('viewer').hidden) { box.hidden = true; return; }
  if (!box.childElementCount) {
    const label = document.createElement('span');
    label.textContent = 'Computer';
    box.append(label);
    for (const p of sw.ports) {
      const b = document.createElement('button');
      b.type = 'button';
      b.dataset.port = p.port;
      b.textContent = p.port;
      b.addEventListener('click', () => selectPort(p.port));
      box.append(b);
    }
  }
  for (const p of sw.ports) {
    const b = box.querySelector(`button[data-port="${p.port}"]`);
    if (!b) continue;
    const selected = p.port === sw.port;
    b.setAttribute('aria-pressed', selected ? 'true' : 'false');
    b.classList.toggle('empty', !p.hdmi && !p.usb);
    b.title = portTitle(p, selected);
    b.setAttribute('aria-label', portTitle(p, selected));
    b.disabled = switchBusy;
  }
  box.hidden = false;
}

// While switching, the screen shows "SecureKVM is switching sources" until
// the new computer's picture is back: the HDMI input re-locks in about three
// seconds, longer when the computer's display mode (EDID) was loaded and it
// detects the display again.
let switching = null; // { port, start, minMs, liveSince, timer }
const SWITCH_MIN_MS = 2500;
const REDETECT_MIN_MS = 6000;
const SWITCH_STABLE_MS = 1500;
const SWITCH_GIVE_UP_MS = 30000;

function beginSwitch(port) {
  endSwitch();
  switching = { port, start: Date.now(), minMs: SWITCH_MIN_MS, liveSince: 0, timer: setInterval(pollStatus, 500) };
  $('switching-text').textContent = `SecureKVM is switching sources to computer ${port}…`;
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
    const port = switching.port;
    endSwitch();
    setStatus(`computer ${port}: no video connected`);
  } else if (waited >= SWITCH_GIVE_UP_MS) {
    const port = switching.port;
    endSwitch();
    setStatus(`no picture from computer ${port}: is it on and connected?`);
  } else if (waited >= 10000) {
    $('switching-sub').textContent = 'Waiting for the computer to send a picture.';
  }
}

async function selectPort(port) {
  if (switchBusy) return;
  switchBusy = true;
  for (const b of $('ports').querySelectorAll('button')) b.disabled = true;
  setStatus(`switching to computer ${port}…`);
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
        $('switching-sub').textContent = `Computer ${port} is detecting its display mode.`;
      }
    }
  } finally {
    switchBusy = false;
    pollStatus();
  }
}
