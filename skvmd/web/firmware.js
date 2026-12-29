'use strict';
// Firmware update (Settings → System): upload a signed bundle, which the
// device checks and describes; installing it takes the web password (and
// code). Uses $, call, kv, fmtDate, current (settings.js) and fmtBytes
// (media.js). Text from the device goes in with textContent only.

let fwXHR = null;
let fwBundle = null; // the checked bundle: version, signer, created, rollback, digest

function renderFirmware(sys, fw) {
  const pairs = [['Installed version', sys.version], ['Security level', fw.rollback]];
  if (fw.start?.present) pairs.push(['Start program', fw.start.number ? 'number ' + fw.start.number : 'unknown']);
  if (fw.last) {
    const e = fw.last;
    const when = e.uptime ? '' : fmtDate(e.time);
    pairs.push(['Last update', (e.event === 'update_installed' ? 'installed' : 'failed') +
      (when ? ' ' + when : '') + ': ' + (e.detail || '')]);
  }
  if (fw.lastStart) {
    const e = fw.lastStart;
    const when = e.uptime ? '' : fmtDate(e.time);
    pairs.push(['Last start program', (e.event === 'start_program_replaced' ? 'installed' : 'failed') +
      (when ? ' ' + when : '') + ': ' + (e.detail || '')]);
  }
  kv($('fw-info'), pairs);
  $('fw-none').hidden = !!fw.acceptsUpdates;
  $('fw-upload-row').hidden = !fw.acceptsUpdates;
  showUpdateResult(sys, fw);
}

function fwReady(b) {
  fwBundle = b;
  $('fw-ready').hidden = !b;
  if (!b) return;
  $('fw-start-note').hidden = !b.start;
  kv($('fw-bundle'), [
    ...(b.start ? [['Start program', 'number ' + b.rollback]] : []),
    ['Version', b.version],
    ['Signed by', b.signer],
    ['Built', fmtDate(b.created)],
    ...(b.start ? [] : [['Security level', String(b.rollback)]]),
  ]);
}

function uploadFirmware() {
  const f = $('fw-file').files[0];
  if (!f) { $('fw-msg').textContent = 'Choose a .skvm file first.'; return; }
  fwReady(null);
  const xhr = new XMLHttpRequest();
  fwXHR = xhr;
  $('fw-upload').disabled = true;
  $('fw-cancel').hidden = false;
  $('fw-progress-row').hidden = false;
  $('fw-progress').value = 0;
  $('fw-msg').textContent = '';
  xhr.upload.onprogress = (e) => {
    if (!e.lengthComputable) return;
    $('fw-progress').value = Math.floor(e.loaded * 100 / e.total);
    $('fw-progress-text').textContent = e.loaded < e.total
      ? `${fmtBytes(e.loaded)} of ${fmtBytes(e.total)}`
      : 'Checking the signature…';
  };
  const done = (msg) => {
    fwXHR = null;
    $('fw-upload').disabled = false;
    $('fw-cancel').hidden = true;
    $('fw-progress-row').hidden = true;
    $('fw-msg').textContent = msg;
  };
  xhr.onload = () => {
    let body = {};
    try { body = JSON.parse(xhr.responseText); } catch (e) { /* ignore */ }
    if (xhr.status === 401) { done(''); stopViewer(); show('login'); return; }
    if (xhr.status !== 200) { done('Not installed: ' + (body.error || 'failed (' + xhr.status + ')')); return; }
    done('');
    $('fw-file').value = '';
    fwReady(body);
  };
  xhr.onerror = () => done('Upload failed: connection lost.');
  xhr.onabort = () => done('Upload cancelled.');
  xhr.open('PUT', '/api/settings/firmware');
  xhr.setRequestHeader('X-Requested-With', 'skvm');
  xhr.setRequestHeader('Content-Type', 'application/octet-stream');
  xhr.send(f); // streamed from disk, not read into memory
}

// After an install the device restarts twice: into the new version to test
// it, then into whichever version stays. Restarting ends every session, so
// the progress is its own view that needs none: it counts the restarts
// from whether the device answers at all, and keeps its state in
// sessionStorage so a reload resumes it. When the device is back, logging
// in opens System with the result.
const UPD_KEY = 'skvm-update';
const UPD_LIMIT = 8 * 60 * 1000; // a trial takes ~2 min; give up waiting after this

function updateState() {
  let st = null;
  try { st = JSON.parse(sessionStorage.getItem(UPD_KEY) || 'null'); } catch (e) { /* ignore */ }
  if (!st || typeof st.version !== 'string') return null;
  if (!st.done && Date.now() - st.start > UPD_LIMIT) {
    st.done = true;
    sessionStorage.setItem(UPD_KEY, JSON.stringify(st));
  }
  return st;
}

let updTimer = null;

// once: this model starts the new version in its spare slot and stays there
// (GL-RMQ1); the others copy it and restart a second time. start: the start
// program is replaced; the web page is away once, until that is done.
function waitForUpdate(version, once, start) {
  let st = updateState();
  if (!st || st.version !== version || st.done) st = { version, once: !!once, program: !!start, start: Date.now(), downs: 0, up: true };
  const save = () => sessionStorage.setItem(UPD_KEY, JSON.stringify(st));
  save();
  stopViewer();
  show('updating');
  $('upd-version').textContent = version;
  $('upd-title').textContent = st.program ? 'Replacing the start program' : 'Installing an update';
  $('upd-what').textContent = st.program ? 'Version' : 'SecureKVM';
  $('upd-steps').hidden = $('upd-note').hidden = !!st.program;
  $('upd-start-steps').hidden = $('upd-start-note').hidden = !st.program;
  $('upd-second').hidden = st.once;
  $('upd-times').textContent = st.once ? 'once' : 'twice';
  const render = () => {
    // 0 written; 1 restarting into it; 2 testing; 3 restarting into the result
    const now = st.downs === 0 ? 1 : st.downs === 1 || st.once ? (st.up ? 2 : 1) : 3;
    $(st.program ? 'upd-start-steps' : 'upd-steps').querySelectorAll('li').forEach((li, i) => {
      li.className = i < now ? 'done' : i === now ? 'now' : '';
    });
    const secs = Math.round((Date.now() - st.start) / 1000);
    $('upd-status').textContent = (st.up ? 'The device is answering' : 'The device is restarting') + ` (${secs} s).`;
  };
  render();
  clearTimeout(updTimer);
  const tick = async () => {
    let ok = false;
    let testing = false;
    try {
      const r = await fetch('/api/session', { cache: 'no-store', signal: AbortSignal.timeout(5000) });
      ok = r.ok;
      testing = ok && (await r.json()).updateTesting === true;
    } catch (e) { /* down, or not answering yet */ }
    if (!ok && st.up) st.downs++;
    st.up = ok;
    if ((ok && st.downs >= (st.once ? 1 : 2) && !testing) || Date.now() - st.start > UPD_LIMIT) st.done = true;
    save();
    if (st.done) { init().catch(() => location.reload()); return; }
    render();
    updTimer = setTimeout(tick, 2000);
  };
  updTimer = setTimeout(tick, 2000);
}

// Once logged in again: say how the update ended, then forget it.
function showUpdateResult(sys, fw) {
  const st = updateState();
  if (!st || !st.done) return;
  sessionStorage.removeItem(UPD_KEY);
  if (st.program) {
    $('fw-msg').textContent = fw.lastStart?.event === 'start_program_replaced'
      ? 'The start program was replaced. You can unplug the KVM again.'
      : 'The start program was not replaced; the KVM still uses the previous one. "Last start program" above says why.';
    return;
  }
  $('fw-msg').textContent = sys.version === st.version
    ? `Update installed: SecureKVM ${st.version} is running.`
    : `SecureKVM ${st.version} was not installed; the device is running ${sys.version}. "Last update" above says why.`;
}

$('fw-upload').addEventListener('click', uploadFirmware);
$('fw-cancel').addEventListener('click', () => { if (fwXHR) fwXHR.abort(); });
$('fw-discard').addEventListener('click', async () => {
  if (await call('/api/settings/firmware/discard', {}, $('fw-msg'))) {
    fwReady(null);
    $('fw-msg').textContent = 'Discarded.';
  }
});
$('fw-install').addEventListener('click', () => {
  if (!fwBundle) return;
  $('fw-dlg-version').textContent = fwBundle.version;
  $('fw-dlg-title').textContent = fwBundle.start ? 'Replace the start program' : 'Install update';
  $('fw-dlg-start').hidden = !fwBundle.start;
  $('fw-dlg-form').querySelectorAll('.fw-dlg-update').forEach((p) => { p.hidden = !!fwBundle.start; });
  $('fw-dlg-pw').value = '';
  $('fw-dlg-code').value = '';
  $('fw-dlg-code').required = !!(current && current.security.totp);
  $('fw-dlg-msg').textContent = '';
  $('fw-dlg').showModal();
  $('fw-dlg-pw').focus();
});
$('fw-dlg-cancel').addEventListener('click', () => $('fw-dlg').close());
$('fw-dlg-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (!fwBundle) return;
  const btn = e.submitter;
  if (btn) btn.disabled = true;
  const res = await call('/api/settings/firmware/install', {
    digest: fwBundle.digest,
    webPassword: $('fw-dlg-pw').value,
    code: $('fw-dlg-code').value.trim(),
  }, $('fw-dlg-msg'));
  if (btn) btn.disabled = false;
  $('fw-dlg-pw').value = '';
  $('fw-dlg-code').value = '';
  if (!res) {
    // A refused bundle is gone from the device; a wrong password is not.
    if (!/password|code|attempts|clock|confirmed in time|cancelled|few minutes/i.test($('fw-dlg-msg').textContent)) fwReady(null);
    return;
  }
  $('fw-dlg').close();
  const start = !!fwBundle?.start;
  fwReady(null);
  waitForUpdate(res.version, current?.system.board === 'rmq1', start);
});
