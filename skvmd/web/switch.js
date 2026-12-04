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

function renderSwitch(sw) {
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

async function selectPort(port) {
  if (switchBusy) return;
  switchBusy = true;
  for (const b of $('ports').querySelectorAll('button')) b.disabled = true;
  setStatus(`switching to computer ${port}…`);
  try {
    const r = await api('/api/switch', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ port }),
    });
    if (r.status === 401) { stopViewer(); show('login'); return; }
    if (!r.ok) {
      const body = await r.json().catch(() => ({}));
      setStatus('switching failed: ' + (body.error || r.status));
    }
  } finally {
    switchBusy = false;
    pollStatus();
  }
}
