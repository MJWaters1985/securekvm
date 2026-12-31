'use strict';
// Keyboard and mouse capture for the remote screen. Sends binary messages on
// the WebRTC "hid" data channel (format documented in skvmd/hid/input.go).

// KeyboardEvent.code -> USB HID usage (Keyboard/Keypad page 0x07).
const HID_USAGE = (() => {
  const m = {};
  for (let i = 0; i < 26; i++) m['Key' + String.fromCharCode(65 + i)] = 0x04 + i;
  for (let i = 1; i <= 9; i++) m['Digit' + i] = 0x1d + i;
  m.Digit0 = 0x27;
  Object.assign(m, {
    Enter: 0x28, Escape: 0x29, Backspace: 0x2a, Tab: 0x2b, Space: 0x2c,
    Minus: 0x2d, Equal: 0x2e, BracketLeft: 0x2f, BracketRight: 0x30, Backslash: 0x31,
    IntlHash: 0x32, Semicolon: 0x33, Quote: 0x34, Backquote: 0x35, Comma: 0x36,
    Period: 0x37, Slash: 0x38, CapsLock: 0x39,
    PrintScreen: 0x46, ScrollLock: 0x47, Pause: 0x48, Insert: 0x49, Home: 0x4a,
    PageUp: 0x4b, Delete: 0x4c, End: 0x4d, PageDown: 0x4e,
    ArrowRight: 0x4f, ArrowLeft: 0x50, ArrowDown: 0x51, ArrowUp: 0x52,
    NumLock: 0x53, NumpadDivide: 0x54, NumpadMultiply: 0x55, NumpadSubtract: 0x56,
    NumpadAdd: 0x57, NumpadEnter: 0x58, NumpadDecimal: 0x63,
    IntlBackslash: 0x64, ContextMenu: 0x65,
    ControlLeft: 0xe0, ShiftLeft: 0xe1, AltLeft: 0xe2, MetaLeft: 0xe3,
    ControlRight: 0xe4, ShiftRight: 0xe5, AltRight: 0xe6, MetaRight: 0xe7,
  });
  for (let i = 1; i <= 12; i++) m['F' + i] = 0x39 + i;
  for (let i = 1; i <= 9; i++) m['Numpad' + i] = 0x58 + i;
  m.Numpad0 = 0x62;
  return m;
})();

const MAX_ABS = 32767;
// Scrolling: one wheel step for this many pixels, and the smallest event that
// counts as a whole step of a mouse wheel (browsers send 53 to 120 pixels for
// one). Touchpads send many smaller events, which are added up.
const STEP_PX = 100;
const NOTCH_PX = 50;

class RemoteInput {
  constructor(video, entry, onState) {
    this.video = video;
    this.entry = entry; // has the focus while the phone's keyboard is open (osk.js)
    this.typing = false;
    this.onState = onState;
    this.chan = null;
    this.active = false;
    this.queue = []; // pointer reports not yet sent, one goes out per frame
    this.raf = 0;
    this.buttons = 0;
    this.swipe = 0; // touchpad pixels that don't make a whole step yet
    this.opts = { reverse: false, speed: 1, pointer: false }; // viewer.js
    // Like the device, take the pointer as centred until it first moves.
    this.x = this.y = MAX_ABS >> 1;
    // Relative mouse (viewer.js sets it for the computer in use): movements
    // go out instead of positions, and the browser hides and holds its own
    // pointer meanwhile (pointer lock).
    this.relative = false;
    this.onLockError = null;
    this.onRelease = null; // the on-screen keyboard (osk.js) lets go of its keys
    this.onClick = null; // and of Ctrl or Shift after a click by touch

    video.tabIndex = 0;
    video.addEventListener('focus', () => this.setActive(true));
    entry.addEventListener('focus', () => this.setActive(true));
    // Between the two the remote screen stays active.
    for (const el of [video, entry]) {
      el.addEventListener('blur', (e) => { if (![video, entry].includes(e.relatedTarget)) this.setActive(false); });
    }
    video.addEventListener('keydown', (e) => this.key(e, true));
    video.addEventListener('keyup', (e) => this.key(e, false));
    // Touch has its own handling (touch.js); a pen works like a mouse.
    const mouse = (f) => (e) => { if (e.pointerType !== 'touch') f(e); };
    video.addEventListener('pointermove', mouse((e) => this.pointer(e)));
    video.addEventListener('pointerdown', mouse((e) => {
      this.focus();
      e.preventDefault();
      if (this.relative && !this.locked()) return; // this click only takes the pointer
      if (!this.relative) video.setPointerCapture(e.pointerId);
      this.pointer(e);
    }));
    video.addEventListener('pointerup', mouse((e) => this.pointer(e)));
    video.addEventListener('click', () => { if (this.relative && !this.locked()) this.lock(); });
    document.addEventListener('pointerlockchange', () => { if (!this.locked()) this.releaseAll(); this.onState(); });
    document.addEventListener('pointerlockerror', () => this.onLockError?.());
    video.addEventListener('pointerleave', () => this.setLocalCursor(false));
    video.addEventListener('wheel', (e) => this.scroll(e), { passive: false });
    video.addEventListener('contextmenu', (e) => e.preventDefault());
    window.addEventListener('blur', () => this.releaseAll());
    document.addEventListener('visibilitychange', () => { if (document.hidden) this.releaseAll(); });
  }

  attach(chan) {
    this.chan = chan;
    chan.binaryType = 'arraybuffer';
    chan.onopen = () => this.onState();
    // Ignore a stale channel closing after a reconnect replaced it.
    chan.onclose = () => { if (this.chan === chan) { this.chan = null; this.setLocalCursor(false); this.onState(); } };
  }

  setOptions(o) {
    this.opts = { reverse: o.reverse, speed: o.speed, pointer: o.pointer };
    if (o.pointer) this.setLocalCursor(false);
  }

  locked() { return document.pointerLockElement === this.video; }

  // Browsers allow this after a click only, and not within about a second of
  // leaving it with Esc.
  lock() { this.video.requestPointerLock()?.catch?.(() => {}); }

  setRelative(on) {
    if (this.relative === on) return;
    this.releaseAll(); // buttons held on the other mouse
    this.relative = on;
    if (!on && this.locked()) document.exitPointerLock();
    this.setLocalCursor(false);
    this.onState();
  }

  // Gives the remote screen the keyboard, without closing the phone's one.
  focus() { (this.typing ? this.entry : this.video).focus({ preventScroll: true }); }

  ready() { return this.chan && this.chan.readyState === 'open'; }

  send(bytes) { if (this.ready()) this.chan.send(bytes); }

  setActive(on) {
    if (this.active === on) return;
    this.active = on;
    if (!on) this.releaseAll();
    this.onState();
  }

  releaseAll() {
    this.buttons = 0;
    this.queue = [];
    this.send(new Uint8Array([0x03]));
    this.onRelease?.();
  }

  key(e, down) {
    if (!this.active) return;
    const usage = HID_USAGE[e.code];
    // Keep keys away from the browser while the remote screen has focus.
    e.preventDefault();
    e.stopPropagation();
    if (usage === undefined || (down && e.repeat)) return;
    this.sendKey(usage, down);
  }

  sendKey(usage, down) { this.send(new Uint8Array([0x01, down ? 1 : 0, usage])); }

  // Map a client position to 0..MAX_ABS over the visible picture
  // (the video is letterboxed with object-fit: contain).
  toAbs(e) {
    const v = this.video;
    const r = v.getBoundingClientRect();
    const vw = v.videoWidth || r.width;
    const vh = v.videoHeight || r.height;
    const scale = Math.min(r.width / vw, r.height / vh);
    const w = vw * scale;
    const h = vh * scale;
    const left = r.left + (r.width - w) / 2;
    const top = r.top + (r.height - h) / 2;
    const rx = (e.clientX - left) / w;
    const ry = (e.clientY - top) / h;
    const inside = rx >= 0 && rx <= 1 && ry >= 0 && ry <= 1;
    const fx = Math.min(1, Math.max(0, rx));
    const fy = Math.min(1, Math.max(0, ry));
    return [Math.round(fx * MAX_ABS), Math.round(fy * MAX_ABS), inside];
  }

  // Over the picture, only the managed computer's own pointer is shown: the
  // local one is hidden while it drives the remote one, and comes back over
  // the black bars or when input is not connected. With the pointer option it
  // always stays visible.
  setLocalCursor(hidden) { this.video.classList.toggle('remote-cursor', hidden && !this.opts.pointer); }

  pointer(e) {
    if (!this.ready()) { this.setLocalCursor(false); return; }
    if (this.relative) {
      if (this.locked()) this.reportMove(e.movementX, e.movementY, e.buttons & 0x1f);
      return;
    }
    const [x, y, inside] = this.toAbs(e);
    this.setLocalCursor(inside);
    this.report(x, y, e.buttons & 0x1f); // left 1, right 2, middle 4, back 8, forward 16 = HID bit order
  }

  scroll(e) {
    if (!this.ready()) return;
    e.preventDefault();
    if (this.relative && !this.locked()) return;
    const steps = this.steps(e) * this.opts.speed;
    if (!steps) return;
    this.wheel(this.opts.reverse ? steps : -steps); // HID: down is negative
  }

  // Whole wheel steps in a wheel event, down positive.
  steps(e) {
    const dir = Math.sign(e.deltaY);
    const size = Math.abs(e.deltaY);
    if (e.deltaMode !== 0) { this.swipe = 0; return dir; } // lines or pages: a mouse wheel
    if (size >= NOTCH_PX) { this.swipe = 0; return dir * Math.max(1, Math.round(size / 120)); }
    if (dir && dir !== Math.sign(this.swipe)) this.swipe = 0; // turned round
    this.swipe += e.deltaY;
    const n = Math.trunc(this.swipe / STEP_PX);
    this.swipe -= n * STEP_PX;
    return n;
  }

  // The pointer at x, y with these buttons. Movements are merged into one
  // report per frame, but a press and a release always go out on their own:
  // merged, a quick tap would be no click at all.
  report(x, y, buttons) {
    if (this.relative) { this.reportMove(0, 0, buttons); return; }
    const change = buttons !== this.buttons;
    this.x = x;
    this.y = y;
    this.buttons = buttons;
    this.enqueue({ x, y, buttons, wheel: 0, change });
  }

  // The relative mouse moved by dx, dy.
  reportMove(dx, dy, buttons) {
    const change = buttons !== this.buttons;
    if (!change && !dx && !dy) return;
    this.buttons = buttons;
    this.enqueue({ dx, dy, buttons, wheel: 0, change });
  }

  wheel(steps) {
    const at = this.relative ? { dx: 0, dy: 0 } : { x: this.x, y: this.y };
    this.enqueue({ ...at, buttons: this.buttons, wheel: steps, change: false });
  }

  // Runs f once the reports before it are sent.
  afterReports(f) {
    this.queue.push({ change: true, f });
    this.schedule();
  }

  enqueue(r) {
    const last = this.queue[this.queue.length - 1];
    if (last && !last.change && !r.change) {
      r.wheel += last.wheel;
      if (this.relative) { r.dx += last.dx; r.dy += last.dy; } // movements add up
      this.queue[this.queue.length - 1] = r;
    } else {
      this.queue.push(r);
    }
    this.schedule();
  }

  schedule() {
    if (this.raf) return;
    this.raf = requestAnimationFrame(() => {
      this.raf = 0;
      const r = this.queue.shift();
      if (!r) return;
      if (r.f) r.f();
      else this.sendPointer(r);
      if (this.queue.length) this.schedule();
    });
  }

  // Whole steps of a movement. The rest, from a slow finger or a scaled
  // screen, is kept for the next one.
  whole(rest, d) {
    const v = d + (this[rest] || 0);
    const n = Math.trunc(v);
    this[rest] = v - n;
    return Math.max(-32768, Math.min(32767, n));
  }

  sendPointer(r) {
    const b = new Uint8Array(7);
    const dv = new DataView(b.buffer);
    b[1] = r.buttons;
    if (r.dx === undefined) {
      b[0] = 0x02;
      dv.setUint16(2, r.x, true);
      dv.setUint16(4, r.y, true);
    } else {
      b[0] = 0x04;
      dv.setInt16(2, this.whole('restX', r.dx), true);
      dv.setInt16(4, this.whole('restY', r.dy), true);
    }
    dv.setInt8(6, Math.max(-127, Math.min(127, r.wheel)));
    this.send(b);
  }
}
