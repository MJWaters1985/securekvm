'use strict';
// Paste text: the device types it on the managed computer (see
// skvmd/hid/typer.go). Uses $ and api() from app.js.
(() => {
  const MAX = 20000;
  const dlg = $('paste-dlg');
  const text = $('paste-text');
  let poll = 0;

  const normalized = () => text.value.replace(/\r\n?/g, '\n');

  // Characters a US layout can't type (mirrors the device's check).
  function unsupported(s) {
    const out = [];
    for (const c of s) {
      if (!/[\x20-\x7e\t\n]/.test(c) && !out.includes(c)) out.push(c);
    }
    return out.map((c) => (c.codePointAt(0) < 0x20 || c === '\x7f'
      ? 'U+' + c.codePointAt(0).toString(16).toUpperCase().padStart(4, '0') : c));
  }

  function msg(t, isErr) {
    $('paste-msg').textContent = t;
    $('paste-msg').className = isErr ? 'error' : 'muted';
  }

  function check() {
    const s = normalized();
    const n = [...s].length;
    $('paste-count').textContent = n === 1 ? '1 character' : `${n} characters`;
    const bad = unsupported(s);
    let err = '';
    if (n > MAX) err = `That's more than ${MAX} characters.`;
    else if (bad.length) err = `These characters can't be typed: ${bad.slice(0, 12).join(' ')}${bad.length > 12 ? ' …' : ''}`;
    if (!poll) msg(err, !!err);
    $('paste-send').disabled = !!poll || n === 0 || !!err;
  }

  function render(st) {
    const active = !!st.active;
    $('paste-progress-row').hidden = !active && !st.total;
    $('paste-progress').max = st.total || 1;
    $('paste-progress').value = st.done || 0;
    $('paste-progress-text').textContent = st.total ? `${st.done} of ${st.total}` : '';
    $('paste-stop').hidden = !active;
    text.disabled = active;
    $('paste-slow').disabled = active;
    const pct = st.total ? Math.floor((100 * st.done) / st.total) : 0;
    $('paste-btn').textContent = active ? `Typing… ${pct}%` : 'Paste text';
    if (active) msg('Typing. Keep your hands off the keyboard on the screen until it finishes.');
  }

  function finish(st) {
    clearInterval(poll);
    poll = 0;
    render(st);
    if (!st.cancelled && !st.error) text.value = ''; // often a password: don't keep it in the page
    check(); // before the messages: it clears them
    if (st.cancelled) msg(`Stopped after ${st.done} of ${st.total} characters.`);
    else if (st.error) msg(`Typing stopped after ${st.done} of ${st.total} characters: ${st.error}`, true);
    else {
      msg(`Typed ${st.total} characters.`);
      $('paste-progress-row').hidden = true;
    }
  }

  async function refresh() {
    try {
      const r = await api('/api/type');
      if (!r.ok) return;
      const st = await r.json();
      if (st.unavailable) { $('paste-btn').hidden = true; return; }
      if (st.active) {
        render(st);
        if (!poll) poll = setInterval(refresh, 250);
      } else if (poll) {
        finish(st);
      }
    } catch (_) { /* connection blip: next poll */ }
  }

  async function send() {
    const s = normalized();
    if (!s || poll) return;
    $('paste-send').disabled = true;
    const r = await api('/api/type', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text: s, slow: $('paste-slow').checked }),
    });
    const body = await r.json().catch(() => ({}));
    if (!r.ok) {
      msg(body.error || `Couldn't start typing (${r.status}).`, true);
      check();
      return;
    }
    render(body);
    poll = setInterval(refresh, 250);
  }

  // Logged out: whoever uses the browser next must not find the text.
  window.clearPaste = () => {
    clearInterval(poll);
    poll = 0;
    text.value = '';
    render({});
    msg('');
    if (dlg.open) dlg.close();
  };

  $('paste-btn').addEventListener('click', () => {
    dlg.showModal();
    check();
    refresh();
    if (!poll) text.focus();
  });
  $('paste-close').addEventListener('click', () => dlg.close());
  $('paste-send').addEventListener('click', send);
  $('paste-stop').addEventListener('click', () => api('/api/type/cancel', { method: 'POST' }).then(refresh));
  text.addEventListener('input', check);
  text.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); send(); }
  });
})();
