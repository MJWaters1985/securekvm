'use strict';
// Virtual media: upload (with progress), list, delete, attach and detach.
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
  const r = await api('/api/media');
  if (r.status === 401) { stopViewer(); show('login'); return; }
  if (!r.ok) return;
  const m = await r.json();
  $('vm-unavailable').hidden = m.available;
  const sp = m.space;
  kv($('vm-status'), [
    ['Attached', m.attached ? m.attached + (m.attached.toLowerCase().endsWith('.iso') ? ' (CD/DVD, read-only)' : ' (USB disk, read-only)') : 'nothing'],
    ['Storage', sp ? `${fmtBytes(sp.total - sp.free)} used of ${fmtBytes(sp.total)}` : ''],
    ['Room for uploads', sp ? `${fmtBytes(sp.available)} (${fmtBytes(sp.reserve)} always kept free)` : ''],
  ]);
  $('vm-detach').hidden = !m.attached;
  $('vm-upload').disabled = !m.available || !!vmXHR;
  $('vm-table').tBodies[0].replaceChildren(...m.images.map((img) => {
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
  $('vm-empty').hidden = m.images.length > 0;
}

async function attachMedia(name) {
  $('vm-msg').textContent = 'Attaching…';
  if (await call('/api/media/attach', { name }, $('vm-msg'))) $('vm-msg').textContent = 'Attached ' + name + '.';
  loadMedia();
}

async function detachMedia() {
  $('vm-msg').textContent = 'Detaching…';
  if (await call('/api/media/detach', {}, $('vm-msg'))) $('vm-msg').textContent = 'Detached.';
  loadMedia();
}

async function deleteMedia(name) {
  if (!confirm(`Delete ${name} from the KVM? This cannot be undone.`)) return;
  const r = await api('/api/media/files/' + encodeURIComponent(name), { method: 'DELETE' });
  const body = await r.json().catch(() => ({}));
  $('vm-msg').textContent = r.ok ? 'Deleted ' + name + '.' : (body.error || 'Delete failed');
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

$('vm-upload').addEventListener('click', uploadMedia);
$('vm-cancel').addEventListener('click', () => { if (vmXHR) vmXHR.abort(); });
$('vm-detach').addEventListener('click', detachMedia);
window.addEventListener('beforeunload', (e) => {
  if (vmXHR) { e.preventDefault(); e.returnValue = ''; }
});
