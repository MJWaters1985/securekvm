'use strict';
// Port selector for the RM4PE's four-port switch: which computer the screen,
// keyboard and mouse belong to (POST /api/switch). /api/status carries the
// switch's state; pollStatus (app.js) calls renderSwitch with it, and on
// boards without a switch the selector stays hidden. Uses $ and api() from
// app.js.
let switchBusy = false;

function portTitle(p, selected) {
  const what = [p.hdmi ? 'video connected' : 'no video', p.usb ? 'USB connected' : 'no USB'].join(', ');
  const name = computerNames[p.port - 1];
  return `Computer ${p.port}${name ? ` (${name})` : ''}: ${what}${selected ? ', selected' : ''}`;
}

let lastSwitch = null;
let computerNames = []; // the owner's names, '' for none

// The names come with the switch's state, and from the settings.
function setComputerNames(names) {
  if (JSON.stringify(names || []) === JSON.stringify(computerNames)) return;
  computerNames = names || [];
  window.renderNames?.(); // viewer.js
}

function renderSwitch(sw) {
  // Switched on the front display or in another browser: say so here too,
  // unless the new computer's picture is already there.
  const moved = lastSwitch?.present && sw?.present && lastSwitch.port !== sw.port;
  lastSwitch = sw;
  if (sw?.present) setComputerNames(sw.names);
  if (moved && !switchBusy && !switching && !$('viewer').hidden && !lastVideo.startsWith('streaming')) beginSwitch(sw.port);
  window.applyMouse?.(); // viewer.js
  window.showWake?.();
  window.showTitle?.();
  const box = $('ports');
  if (!sw || !sw.present || $('viewer').hidden) { box.hidden = true; return; }
  if (!box.childElementCount) {
    for (const p of sw.ports) {
      const b = document.createElement('button');
      b.type = 'button';
      b.dataset.port = p.port;
      b.addEventListener('click', () => selectPort(p.port));
      box.append(b);
    }
  }
  for (const p of sw.ports) {
    const b = box.querySelector(`button[data-port="${p.port}"]`);
    if (!b) continue;
    const selected = p.port === sw.port;
    b.textContent = computerNames[p.port - 1] || p.port;
    b.setAttribute('aria-pressed', selected ? 'true' : 'false');
    b.classList.toggle('empty', !p.hdmi && !p.usb);
    b.title = portTitle(p, selected);
    b.setAttribute('aria-label', portTitle(p, selected));
    b.disabled = switchBusy;
  }
  box.hidden = false;
}

// While switching, a cover says so until the browser has drawn the new
// computer's picture. The KVM sends none of the
// old one's after a switch. The HDMI input takes about three seconds, longer
// when the computer's display mode (EDID) was loaded and it detects the
// display again.
let switching = null; // { port, start, liveSince, timer, begun, clicked, reply }
const SWITCH_EMPTY_MS = 1000; // nothing connected: say so after this
const SWITCH_STABLE_MS = 500; // browsers that can't tell when a picture is drawn
const SWITCH_GIVE_UP_MS = 12000;

function beginSwitch(port, clicked = false) {
  endSwitch();
  clearInterval(brightTimer);
  switching = { port, start: Date.now(), liveSince: 0, timer: setInterval(pollStatus, 500), begun: performance.now(), clicked, reply: 0 };
  $('switching-text').textContent = `Switching to ${portName(port)}…`;
  $('switching-sub').textContent = '';
  $('switching').hidden = false;
}

function endSwitch() {
  if (!switching) return;
  clearInterval(switching.timer);
  switching = null;
  $('switching').hidden = true;
}

// Tells the KVM's log how long the switch took here, in milliseconds. A
// computer may send black for a while first, so it waits for something else.
let brightTimer = 0;
const BRIGHT_WAIT_MS = 10000;

function notBlack() {
  const c = document.createElement('canvas');
  c.width = 64; c.height = 36;
  const g = c.getContext('2d', { willReadFrequently: true });
  g.drawImage($('screen'), 0, 0, c.width, c.height);
  return g.getImageData(0, 0, c.width, c.height).data.some((x, i) => i % 4 !== 3 && x > 24);
}

function reportSwitch(s) {
  const at = (t) => (t > s.begun ? Math.round(t - s.begun) : 0);
  const shown = performance.now();
  const times = { port: s.port, clicked: s.clicked, reply: at(s.reply), received: at(pictureReceived), shown: at(shown), bright: 0 };
  const check = () => {
    if (!pc) { clearInterval(brightTimer); return; } // logged out
    const bright = notBlack();
    if (!bright && performance.now() - shown < BRIGHT_WAIT_MS) return;
    clearInterval(brightTimer);
    if (bright) times.bright = at(performance.now());
    api('/api/switch/shown', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(times) }).catch(() => {});
  };
  clearInterval(brightTimer);
  brightTimer = setInterval(check, 100);
  check();
}

// Called by pollStatus (app.js) with the video status.
function switchProgress(video) {
  if (!switching || switchBusy) return; // before the reply it is the old computer's
  const now = Date.now();
  if (String(video).startsWith('streaming')) {
    if (!switching.liveSince) switching.liveSince = now;
  } else {
    switching.liveSince = 0;
  }
  const waited = now - switching.start;
  const target = lastSwitch?.ports?.find((p) => p.port === switching.port);
  if (switching.liveSince && (canWatchPicture() ? freshPicture : now - switching.liveSince >= SWITCH_STABLE_MS)) {
    const s = switching;
    endSwitch();
    reportSwitch(s);
  } else if (waited >= SWITCH_EMPTY_MS && target && !target.hdmi && !switching.liveSince && video !== 'switching') {
    endSwitch(); // pictureProgress (viewer.js) says that there is no picture
  } else if (waited >= SWITCH_GIVE_UP_MS) {
    endSwitch();
  } else if (waited >= 6000) {
    $('switching-sub').textContent = 'Waiting for the computer to send a picture.';
  }
}

async function selectPort(port) {
  if (switchBusy) return;
  switchBusy = true;
  input.releaseAll(); // held keys, and text that is still being sent, stay behind
  for (const b of $('ports').querySelectorAll('button')) b.disabled = true;
  beginSwitch(port, true);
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
      notify(`Switching to ${portName(port)} failed: ${body.error || r.status}`);
    } else if (switching) {
      // Measured from the reply: the switch itself takes a moment.
      switching.start = Date.now();
      switching.reply = performance.now();
      switching.liveSince = 0;
      if (body.redetect) {
        $('switching-sub').textContent = `Waiting for ${portName(port)} to detect its display mode.`;
      }
    }
  } catch {
    endSwitch();
    notify(`Switching to ${portName(port)} failed: the KVM didn't answer.`);
  } finally {
    switchBusy = false;
    pollStatus();
  }
}
