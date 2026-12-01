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

class RemoteInput {
  constructor(video, onState) {
    this.video = video;
    this.onState = onState;
    this.chan = null;
    this.active = false;
    this.pending = null; // latest pointer state not yet sent
    this.raf = 0;
    this.buttons = 0;
    this.wheel = 0;
    this.x = 0;
    this.y = 0;

    video.tabIndex = 0;
    video.addEventListener('focus', () => this.setActive(true));
    video.addEventListener('blur', () => this.setActive(false));
    video.addEventListener('keydown', (e) => this.key(e, true));
    video.addEventListener('keyup', (e) => this.key(e, false));
    video.addEventListener('pointermove', (e) => this.pointer(e));
    video.addEventListener('pointerdown', (e) => { video.focus(); video.setPointerCapture(e.pointerId); this.pointer(e); e.preventDefault(); });
    video.addEventListener('pointerup', (e) => this.pointer(e));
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
    this.send(new Uint8Array([0x03]));
  }

  key(e, down) {
    if (!this.active) return;
    const usage = HID_USAGE[e.code];
    // Keep keys away from the browser while the remote screen has focus.
    e.preventDefault();
    e.stopPropagation();
    if (usage === undefined || (down && e.repeat)) return;
    this.send(new Uint8Array([0x01, down ? 1 : 0, usage]));
  }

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
  // the black bars or when input is not connected.
  setLocalCursor(hidden) { this.video.classList.toggle('remote-cursor', hidden); }

  pointer(e) {
    if (!this.ready()) { this.setLocalCursor(false); return; }
    let inside;
    [this.x, this.y, inside] = this.toAbs(e);
    this.setLocalCursor(inside);
    this.buttons = e.buttons & 0x1f; // left 1, right 2, middle 4, back 8, forward 16 = HID bit order
    this.schedule();
  }

  scroll(e) {
    if (!this.ready()) return;
    e.preventDefault();
    if (e.deltaY !== 0) this.wheel += e.deltaY > 0 ? -1 : 1;
    this.schedule();
  }

  schedule() {
    if (this.raf) return;
    this.raf = requestAnimationFrame(() => {
      this.raf = 0;
      const wheel = Math.max(-127, Math.min(127, this.wheel));
      this.wheel = 0;
      const b = new Uint8Array(7);
      const dv = new DataView(b.buffer);
      b[0] = 0x02;
      b[1] = this.buttons;
      dv.setUint16(2, this.x, true);
      dv.setUint16(4, this.y, true);
      dv.setInt8(6, wheel);
      this.send(b);
    });
  }
}
