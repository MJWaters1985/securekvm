'use strict';
// Key combinations the viewer's browser or computer would otherwise keep:
// the device presses and releases them (POST /api/keys, skvmd/hid/typer.go).
// Uses $ and api() from app.js, isFull() from viewer.js.
(() => {
  const CTRL = 0xe0, SHIFT = 0xe1, ALT = 0xe2, META = 0xe3;
  const F = (n) => 0x39 + n; // F1 = 0x3a
  const GROUPS = [
    ['Windows and Linux', [
      ['Ctrl+Alt+Delete', [CTRL, ALT, 0x4c]],
      ['Alt+Tab', [ALT, 0x2b]],
      ['Alt+F4', [ALT, F(4)]],
      ['Windows key', [META]],
      ['Windows+L', [META, 0x0f]],
      ['Windows+R', [META, 0x15]],
      ['Windows+D', [META, 0x07]],
      ['Ctrl+Shift+Esc', [CTRL, SHIFT, 0x29]],
      ['Print Screen', [0x46]],
    ]],
    ['macOS', [
      ['⌘+Tab', [META, 0x2b]],
      ['⌘+Space', [META, 0x2c]],
      ['⌘+Q', [META, 0x14]],
      ['⌘+⌥+Esc', [META, ALT, 0x29]],
    ]],
    ['Keys browsers keep', [
      ['Esc', [0x29]],
      ['F11', [F(11)]],
      ['F12', [F(12)]],
      ['Ctrl+W', [CTRL, 0x1a]],
      ['Ctrl+T', [CTRL, 0x17]],
      ['Ctrl+N', [CTRL, 0x11]],
      ['Ctrl+Tab', [CTRL, 0x2b]],
    ]],
    ['Linux text consoles', [
      ['Ctrl+Alt+F1', [CTRL, ALT, F(1)]],
      ['Ctrl+Alt+F2', [CTRL, ALT, F(2)]],
      ['Ctrl+Alt+F3', [CTRL, ALT, F(3)]],
      ['Ctrl+Alt+F7', [CTRL, ALT, F(7)]],
    ]],
  ];

  const menu = $('keys-menu');
  const msg = $('keys-msg');
  const groups = $('keys-groups');
  const own = document.createElement('div');
  groups.append(own);

  function addGroup(box, title, combos) {
    const h = document.createElement('h3');
    h.textContent = title;
    const row = document.createElement('div');
    row.className = 'keys';
    for (const [label, keys] of combos) {
      const b = document.createElement('button');
      b.type = 'button';
      b.textContent = label;
      b.addEventListener('click', () => send(b, keys));
      row.append(b);
    }
    box.append(h, row);
  }
  for (const [title, combos] of GROUPS) addGroup(groups, title, combos);

  // The owner's combinations, above the built-in ones (viewer.js).
  window.renderShortcuts = (list) => {
    own.replaceChildren();
    if (list.length) addGroup(own, 'Your shortcuts', list.map((s) => [s.name, s.keys]));
  };

  async function send(btn, keys) {
    msg.textContent = '';
    btn.disabled = true;
    try {
      const r = await api('/api/keys', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ keys }),
      });
      if (!r.ok) {
        const body = await r.json().catch(() => ({}));
        msg.textContent = body.error || `Couldn't send the keys (${r.status}).`;
        return;
      }
      menu.hidePopover();
      input.focus(); // carry on typing on the managed computer
    } finally {
      btn.disabled = false;
    }
  }

  // Closed without sending, in full screen: back to the managed computer.
  menu.addEventListener('toggle', (e) => {
    if (e.newState === 'closed' && isFull()) input.focus();
  });

  // Open below the Keys button that is shown.
  menu.addEventListener('beforetoggle', (e) => {
    if (e.newState !== 'open') return;
    msg.textContent = '';
    placeMenu(menu, $(isFull() ? 'full-keys' : 'keys-btn'), 384); // app.js
  });
})();
