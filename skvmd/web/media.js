'use strict';
// Virtual media: upload (with progress), list, delete, attach and detach;
// or, on devices without storage, images that stay on this computer.
// Uses $, api, call, show, stopViewer from app.js and settings.js.

let vmXHR = null;

function fmtBytes(n) {
  if (n < 1024) return n + ' B';
  const u = ['KiB', 'MiB', 'GiB', 'TiB'];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
  return n.toFixed(n < 10 ? 2 : 1) + ' ' + u[i];
}

async function loadMedia() {
  clearTimeout(vmPoll);
  let m;
  try {
    const r = await api('/api/media');
    if (r.status === 401) { stopViewer(); show('login'); return; }
    if (!r.ok) throw new Error('status ' + r.status);
    m = await r.json();
  } catch (e) {
    // Which of the two forms belongs here is not known until the KVM answers.
    $('vm-loading').textContent = 'The KVM is not answering. Trying again…';
    $('vm-loading').hidden = false;
    clearTimeout(vmPoll);
    if (location.hash === '#settings/media' || vmWorker) vmPoll = setTimeout(loadMedia, 3000);
    return;
  }
  $('vm-loading').hidden = true;
  $('vm-stream').hidden = !m.streaming;
  $('vm-stored').hidden = m.streaming;
  $('vm-unavailable').hidden = m.available;
  $('vm-stream-file').disabled = !m.available;
  if (m.streaming) { showStream(m.stream, m.available); return; }
  const images = m.images || []; // null when there are none
  const sp = m.space;
  kv($('vm-status'), [
    ['Attached', m.attached ? m.attached + (m.attached.toLowerCase().endsWith('.iso') ? ' (CD/DVD, read-only)' : ' (USB disk, read-only)') : 'nothing'],
    ['Storage', sp ? `${fmtBytes(sp.total - sp.free)} used of ${fmtBytes(sp.total)}` : ''],
    ['Room for uploads', sp ? `${fmtBytes(sp.available)} (${fmtBytes(sp.reserve)} always kept free)` : ''],
  ]);
  $('vm-detach').hidden = !m.attached;
  $('vm-upload').disabled = !m.available || !!vmXHR;
  $('vm-table').tBodies[0].replaceChildren(...images.map((img) => {
    const tr = document.createElement('tr');
    for (const v of [img.name, img.cdrom ? 'CD/DVD' : 'Disk', fmtBytes(img.size), fmtDate(img.modified)]) {
      const td = document.createElement('td');
      td.textContent = v;
      tr.append(td);
    }
    const td = document.createElement('td');
    td.className = 'actions';
    if (img.attached) {
      const b = document.createElement('button');
      b.type = 'button'; b.className = 'secondary'; b.textContent = 'Detach';
      b.addEventListener('click', detachMedia);
      td.append(b);
    } else {
      const a = document.createElement('button');
      a.type = 'button'; a.textContent = 'Attach';
      a.addEventListener('click', () => attachMedia(img.name));
      const d = document.createElement('button');
      d.type = 'button'; d.className = 'danger'; d.textContent = 'Delete';
      d.addEventListener('click', () => deleteMedia(img.name));
      td.append(a, d);
    }
    tr.append(td);
    return tr;
  }));
  $('vm-empty').hidden = images.length > 0;
}

async function attachMedia(name) {
  $('vm-msg').textContent = 'Attaching…';
  if (await call('/api/media/attach', { name }, $('vm-msg'))) said($('vm-msg'), 'Attached ' + name + '.');
  loadMedia();
}

async function detachMedia() {
  $('vm-msg').textContent = 'Detaching…';
  if (await call('/api/media/detach', {}, $('vm-msg'))) said($('vm-msg'), 'Detached.');
  loadMedia();
}

async function deleteMedia(name) {
  if (!confirm(`Delete ${name} from the KVM? This cannot be undone.`)) return;
  const r = await api('/api/media/files/' + encodeURIComponent(name), { method: 'DELETE' });
  const body = await r.json().catch(() => ({}));
  if (r.ok) said($('vm-msg'), 'Deleted ' + name + '.');
  else $('vm-msg').textContent = body.error || 'Delete failed';
  loadMedia();
}

function uploadMedia() {
  const f = $('vm-file').files[0];
  if (!f) { $('vm-upload-msg').textContent = 'Choose a file first.'; return; }
  const xhr = new XMLHttpRequest();
  vmXHR = xhr;
  const started = Date.now();
  $('vm-progress-row').hidden = false;
  $('vm-progress').value = 0;
  $('vm-upload').disabled = true;
  $('vm-cancel').hidden = false;
  $('vm-upload-msg').textContent = '';

  xhr.upload.onprogress = (e) => {
    if (!e.lengthComputable) return;
    const pct = (e.loaded / e.total) * 100;
    const secs = (Date.now() - started) / 1000;
    const rate = secs > 0 ? e.loaded / secs : 0;
    const eta = rate > 0 ? Math.round((e.total - e.loaded) / rate) : 0;
    $('vm-progress').value = pct;
    $('vm-progress-text').textContent =
      `${pct.toFixed(1)}% · ${fmtBytes(e.loaded)} of ${fmtBytes(e.total)} · ${fmtBytes(rate)}/s` +
      (e.loaded < e.total ? ` · about ${eta < 90 ? eta + ' s' : Math.round(eta / 60) + ' min'} left` : ' · finishing…');
  };
  const done = (msg) => {
    vmXHR = null;
    $('vm-cancel').hidden = true;
    $('vm-upload').disabled = false;
    $('vm-progress-row').hidden = true;
    $('vm-upload-msg').textContent = msg;
    loadMedia();
  };
  xhr.onload = () => {
    let body = {};
    try { body = JSON.parse(xhr.responseText); } catch (e) { /* ignore */ }
    if (xhr.status === 401) { done(''); stopViewer(); show('login'); return; }
    done(xhr.status === 200 ? `Uploaded ${f.name}.` : 'Upload failed: ' + (body.error || xhr.status));
    if (xhr.status === 200) $('vm-file').value = '';
  };
  xhr.onerror = () => done('Upload failed: connection lost.');
  xhr.onabort = () => done('Upload cancelled.');
  xhr.open('PUT', '/api/media/files/' + encodeURIComponent(f.name));
  xhr.setRequestHeader('X-Requested-With', 'skvm');
  xhr.setRequestHeader('Content-Type', 'application/octet-stream');
  xhr.send(f); // streamed from disk, not read into memory
}

// ---- images that stay on this computer (devices without storage) ----

let vmWorker = null; // set while this page provides an image
let vmPoll = null;
let vmSeen = null; // { bytes, time } at the last poll, for the speed

function showStream(st, available) {
  const now = Date.now();
  let speed = '';
  if (st && vmSeen && now > vmSeen.time && st.fetched >= vmSeen.bytes) {
    speed = fmtBytes((st.fetched - vmSeen.bytes) * 1000 / (now - vmSeen.time)) + '/s';
  }
  vmSeen = st ? { bytes: st.fetched, time: now } : null;
  kv($('vm-status'), [
    ['Attached', st ? st.name + (st.cdrom ? ' (CD/DVD, read-only)' : ' (USB disk, read-only)') : 'nothing'],
    ['Size', st ? fmtBytes(st.size) : ''],
    ['Read so far', st ? fmtBytes(st.fetched) + (speed ? ' · ' + speed : '') : ''],
    ['Provided by', !st ? '' : !st.connected ? 'a browser that is not answering' : vmWorker ? 'this page' : 'another page'],
  ]);
  $('vm-detach').hidden = !st;
  $('vm-stream-start').disabled = !available || !!st || !!vmWorker;
  clearTimeout(vmPoll);
  if (st) vmPoll = setTimeout(loadMedia, 2000);
}

function endStream(msg) {
  if (vmWorker) vmWorker.terminate();
  vmWorker = null;
  $('vm-stream-msg').textContent = msg;
  loadMedia();
}

function streamMedia() {
  const f = $('vm-stream-file').files[0];
  if (!f) { $('vm-stream-msg').textContent = 'Choose a file first.'; return; }
  const w = new Worker('/media-worker.js');
  vmWorker = w;
  $('vm-stream-start').disabled = true;
  $('vm-stream-msg').textContent = 'Attaching…';
  w.onmessage = (e) => {
    if (vmWorker !== w) return;
    const m = e.data;
    if (m.state === 'attached') { $('vm-stream-msg').textContent = 'Attached. Keep this page open.'; loadMedia(); }
    if (m.state === 'reconnecting') $('vm-stream-msg').textContent = 'Connection lost, reconnecting…';
    if (m.state === 'ended') endStream(m.error || 'Detached.');
  };
  w.onerror = () => { if (vmWorker === w) endStream('The page could not read the file.'); };
  // Names on the KVM are plain ASCII; the file itself keeps its name.
  const name = f.name.replace(/[^A-Za-z0-9 ._+()[\]-]/g, '_').replace(/\.{2,}/g, '.').replace(/^[ .]+/, '_').slice(-200);
  w.postMessage({ file: f, name });
}

$('vm-stream-start').addEventListener('click', streamMedia);

$('vm-upload').addEventListener('click', uploadMedia);
$('vm-cancel').addEventListener('click', () => { if (vmXHR) vmXHR.abort(); });
$('vm-detach').addEventListener('click', detachMedia);
window.addEventListener('beforeunload', (e) => {
  if (vmXHR || vmWorker) { e.preventDefault(); e.returnValue = ''; }
});
