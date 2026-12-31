'use strict';
// Paste text: the device types it on the managed computer (see
// skvmd/hid/typer.go). Uses $ and api() from app.js.
(() => {
  const MAX = 20000;
  const dlg = $('paste-dlg');
  const text = $('paste-text');
  let poll = 0;

  // The text as it is typed: characters the layout doesn't have are replaced
  // by the plain ones they stand for (SMART in app.js).
  function plain() {
    const ok = chars.get(layout.value);
    const swapped = new Set();
    const s = [...text.value.replace(/\r\n?/g, '\n')].map((c) => {
      if (!ok || ok.has(c) || !SMART[c]) return c;
      swapped.add(c);
      return SMART[c];
    }).join('');
    return { s, swapped: [...swapped] };
  }

  // The layouts and the characters each can type (viewer.js).
  const layout = $('paste-layout');
  const chars = new Map();
  window.renderLayouts = (list, saved) => {
    for (const l of list) chars.set(l.id, new Set(l.chars));
    fillChoices(layout, list, (l) => l.name, saved);
    if (dlg.open) check();
  };

  // Characters the layout can't type (mirrors the device's check).
  function unsupported(s) {
    const ok = chars.get(layout.value);
    const out = [];
    if (!ok) return out; // not loaded: the device checks
    for (const c of s) {
      if (!ok.has(c) && !out.includes(c)) out.push(c);
    }
    return out.map((c) => (c.codePointAt(0) < 0x20 || c === '\x7f'
      ? 'U+' + c.codePointAt(0).toString(16).toUpperCase().padStart(4, '0') : c));
  }

  function msg(t, isErr) {
    $('paste-msg').textContent = t;
    $('paste-msg').className = isErr ? 'error' : 'muted';
  }

  function check() {
    const { s, swapped } = plain();
    const n = [...s].length;
    $('paste-count').textContent = n === 1 ? '1 character' : `${n} characters`;
    const bad = unsupported(s);
    let err = '';
    if (n > MAX) err = `That's more than ${MAX} characters.`;
    else if (bad.length) err = `These characters can't be typed: ${bad.slice(0, 12).join(' ')}${bad.length > 12 ? ' …' : ''}`;
    const name = (c) => (/\s/.test(c) ? 'special spaces' : c);
    const as = (c) => (SMART[c] === ' ' ? 'normal ones' : SMART[c]);
    if (!poll) msg(err || (swapped.length ? `Typed as plain characters: ${swapped.map((c) => `${name(c)} as ${as(c)}`).join(', ')}` : ''), !!err);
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
    layout.disabled = active;
    const pct = st.total ? Math.floor((100 * st.done) / st.total) : 0;
    setLabel($('paste-btn'), active ? `Typing… ${pct}%` : 'Paste text');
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
    const { s } = plain();
    if (!s || poll) return;
    $('paste-send').disabled = true;
    const r = await api('/api/type', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text: s, layout: layout.value, slow: $('paste-slow').checked }),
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

  window.isTyping = () => !!poll;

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
    if (!dlg.open) dlg.show(); // not modal: the screen and the computers can still be clicked
    check();
    refresh();
    if (!poll) text.focus();
  });
  $('paste-close').addEventListener('click', () => dlg.close());
  dlg.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.preventDefault(); dlg.close(); } });

  // Drag it by its title, away from where the text should go.
  const title = $('paste-title');
  title.addEventListener('pointerdown', (e) => {
    e.preventDefault();
    const r = dlg.getBoundingClientRect();
    const dx = e.clientX - r.left, dy = e.clientY - r.top;
    title.setPointerCapture(e.pointerId);
    title.onpointermove = (m) => {
      const x = Math.max(0, Math.min(m.clientX - dx, window.innerWidth - r.width));
      const y = Math.max(0, Math.min(m.clientY - dy, window.innerHeight - 60));
      Object.assign(dlg.style, { left: `${x}px`, top: `${y}px`, right: 'auto', bottom: 'auto' });
    };
  });
  title.addEventListener('lostpointercapture', () => { title.onpointermove = null; });
  $('paste-send').addEventListener('click', send);
  $('paste-stop').addEventListener('click', () => api('/api/type/cancel', { method: 'POST' }).then(refresh));
  text.addEventListener('input', check);
  layout.addEventListener('change', check);
  text.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); send(); }
  });
})();
