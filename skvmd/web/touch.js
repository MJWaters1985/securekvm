'use strict';
// Touch control of the remote screen, and zooming the picture on this device.
// Tap: left click. Hold, then lift, or tap with two fingers: right click.
// Hold, then move: drag. One finger moves the pointer, or the zoomed picture;
// two fingers scroll; pinching zooms. With the touchpad option a finger moves
// the pointer from where it is, and taps click there. So it does with the
// relative mouse, which can't go to a place. Uses RemoteInput (input.js),
// which sends the reports.

const TAP_PX = 10; // a finger that moves less than this is holding still
const HOLD_MS = 450;
const CLICK_MS = 50; // how long a tap holds the button
const DOUBLE_MS = 400, DOUBLE_PX = 28; // a second tap this close is a double click
const PINCH_PX = 24; // the fingers move apart or together by this: a pinch
const SCROLL_PX = 24; // one wheel step
const MAX_ZOOM = 6;

class TouchControl {
  constructor(video, input, mark, reset) {
    this.video = video;
    this.stage = video.parentElement;
    this.input = input;
    this.mark = mark; // the ring that shows a hold
    this.reset = reset; // the button that ends the zoom
    this.touchpad = false; // viewer.js
    this.touches = new Map();
    this.mode = ''; // '', wait, move, pan, hold, drag, two, scroll, zoom, done
    this.timer = 0;
    this.lastTap = null;
    this.zoom = 1;
    this.tx = 0;
    this.ty = 0;

    const touch = (f) => (e) => { if (e.pointerType === 'touch') { e.preventDefault(); f.call(this, e); } };
    video.addEventListener('pointerdown', touch(this.down));
    video.addEventListener('pointermove', touch(this.move));
    video.addEventListener('pointerup', touch(this.up));
    video.addEventListener('pointercancel', touch(this.cancel));
    // Safari: no magnifier, callout or page zoom on the picture.
    for (const t of ['touchstart', 'gesturestart']) video.addEventListener(t, (e) => e.preventDefault(), { passive: false });
    reset.addEventListener('click', () => { this.setView(1, 0, 0); input.focus(); });
    new ResizeObserver(() => this.setView(this.zoom, this.tx, this.ty)).observe(this.stage);
    video.addEventListener('resize', () => this.setView(this.zoom, this.tx, this.ty));
  }

  // A finger moves the pointer from where it is.
  pad() { return this.touchpad || this.input.relative; }

  // ---- fingers ----

  down(e) {
    this.input.focus();
    const t = { x: e.clientX, y: e.clientY, x0: e.clientX, y0: e.clientY };
    this.touches.set(e.pointerId, t);
    if (this.touches.size === 1) {
      this.start = Date.now();
      this.moved = e.timeStamp;
      // On the black bars there is nothing to touch, except as a touchpad.
      this.onPicture = this.pad() || this.input.toAbs(e)[2];
      this.mode = 'wait';
      clearTimeout(this.timer);
      this.timer = setTimeout(() => this.hold(t), HOLD_MS);
      return;
    }
    clearTimeout(this.timer);
    if (this.touches.size === 2 && ['wait', 'move', 'pan'].includes(this.mode)) {
      const [a, b] = this.touches.values();
      for (const f of [a, b]) { f.x0 = f.x; f.y0 = f.y; }
      this.pair = { dist: Math.hypot(a.x - b.x, a.y - b.y), ...middle(a, b) };
      this.mode = 'two';
      this.rest = 0;
    } else if (this.mode !== 'drag') {
      this.mode = 'done';
    }
  }

  move(e) {
    const t = this.touches.get(e.pointerId);
    if (!t) return;
    const dx = e.clientX - t.x;
    const dy = e.clientY - t.y;
    t.x = e.clientX;
    t.y = e.clientY;
    const far = Math.hypot(t.x - t.x0, t.y - t.y0) > TAP_PX;
    switch (this.mode) {
      case 'wait':
        if (!far) return;
        clearTimeout(this.timer);
        if (this.zoom > 1 && !this.pad()) this.mode = 'pan';
        else this.mode = this.onPicture ? 'move' : 'done';
        return this.move1(e, t.x - t.x0, t.y - t.y0);
      case 'hold':
        if (!far) return;
        this.showMark(null);
        this.press(t.x0, t.y0, 1);
        this.mode = 'drag';
        return this.move1(e, t.x - t.x0, t.y - t.y0);
      case 'two': case 'scroll': case 'zoom':
        return this.moveTwo();
      default:
        return this.move1(e, dx, dy);
    }
  }

  // One finger, moved by dx, dy.
  move1(e, dx, dy) {
    if (this.mode === 'pan') return this.setView(this.zoom, this.tx + dx, this.ty + dy);
    if (this.mode !== 'move' && this.mode !== 'drag') return;
    const buttons = this.mode === 'drag' ? 1 : 0;
    if (!this.pad()) {
      const [x, y] = this.input.toAbs(e);
      return this.input.report(x, y, buttons);
    }
    const p = this.picture();
    const dt = Math.max(1, e.timeStamp - this.moved);
    this.moved = e.timeStamp;
    // Slow for small movements, faster for a swipe across.
    const speed = Math.min(2.5, 0.6 + (1.2 * Math.hypot(dx, dy)) / dt) / this.zoom;
    if (this.input.relative) {
      const k = (speed * (this.video.videoWidth || p.w)) / p.w; // the computer's pixels
      return this.input.reportMove(dx * k, dy * k, buttons);
    }
    const gain = speed * MAX_ABS;
    const x = clampTo(this.input.x + (dx / p.w) * gain);
    const y = clampTo(this.input.y + (dy / p.h) * gain);
    this.input.report(x, y, buttons);
    this.follow(x, y);
  }

  moveTwo() {
    if (this.touches.size < 2) return;
    const [a, b] = this.touches.values();
    const dist = Math.hypot(a.x - b.x, a.y - b.y);
    const m = middle(a, b);
    const p = this.pair;
    if (this.mode === 'two') {
      if (Math.abs(dist - p.dist) > PINCH_PX) {
        this.mode = 'zoom';
        const r = this.stage.getBoundingClientRect();
        // The spot under the fingers stays under them.
        this.from = { dist, zoom: this.zoom, x: (m.x - r.left - this.tx) / this.zoom, y: (m.y - r.top - this.ty) / this.zoom };
      } else if (Math.hypot(m.x - p.x, m.y - p.y) > TAP_PX) {
        this.mode = 'scroll';
      } else {
        return;
      }
    }
    if (this.mode === 'zoom') {
      const f = this.from;
      const r = this.stage.getBoundingClientRect();
      const z = Math.min(MAX_ZOOM, Math.max(1, (f.zoom * dist) / f.dist));
      this.setView(z, m.x - r.left - f.x * z, m.y - r.top - f.y * z);
      return;
    }
    // The content follows the fingers, as on a phone.
    this.rest += (m.y - p.y) * this.input.opts.speed * (this.input.opts.reverse ? -1 : 1);
    p.x = m.x;
    p.y = m.y;
    const n = Math.trunc(this.rest / SCROLL_PX);
    if (!n) return;
    this.rest -= n * SCROLL_PX;
    this.input.wheel(n);
  }

  up(e) {
    const t = this.touches.get(e.pointerId);
    if (!t) return;
    this.touches.delete(e.pointerId);
    clearTimeout(this.timer);
    this.showMark(null);
    if (this.mode === 'drag') {
      this.input.report(this.input.x, this.input.y, 0);
      this.input.afterReports(() => this.input.onClick?.());
      this.mode = 'done';
    } else if (this.mode === 'wait') {
      if (this.onPicture) this.tap(t.x0, t.y0);
    } else if (this.mode === 'hold') {
      this.click(t.x0, t.y0, 2);
    } else if (this.mode === 'two') {
      if (Date.now() - this.start < HOLD_MS && this.onPicture) this.click(this.pair.x, this.pair.y, 2);
      this.mode = 'done';
    } else if (this.touches.size) {
      this.mode = 'done'; // the finger left over does nothing
    }
    if (!this.touches.size) this.mode = '';
  }

  cancel(e) {
    this.touches.delete(e.pointerId);
    clearTimeout(this.timer);
    this.showMark(null);
    if (this.mode === 'drag') this.input.report(this.input.x, this.input.y, 0);
    this.mode = this.touches.size ? 'done' : '';
  }

  hold(t) {
    if (this.mode !== 'wait' || !this.onPicture) return;
    this.mode = 'hold';
    this.showMark(t);
    navigator.vibrate?.(15);
  }

  // ---- clicks ----

  // Two taps never hit the same spot, and computers ignore a double click
  // whose clicks are apart: the second one uses the place of the first.
  tap(x, y) {
    const l = this.lastTap;
    const now = Date.now();
    if (l && now - l.time < DOUBLE_MS && Math.hypot(x - l.x, y - l.y) < DOUBLE_PX) {
      this.lastTap = null;
      ({ x, y } = l);
    } else {
      this.lastTap = { x, y, time: now };
    }
    this.click(x, y, 1);
  }

  // Moves to the place first, then presses there.
  press(x, y, button) {
    if (!this.pad()) this.input.report(...this.input.toAbs({ clientX: x, clientY: y }).slice(0, 2), 0);
    this.input.report(this.input.x, this.input.y, button);
  }

  click(x, y, button) {
    if (!this.input.ready()) return;
    this.press(x, y, button);
    setTimeout(() => {
      this.input.report(this.input.x, this.input.y, 0);
      this.input.afterReports(() => this.input.onClick?.());
    }, CLICK_MS);
  }

  showMark(t) {
    this.mark.hidden = !t;
    if (!t) return;
    const r = this.stage.getBoundingClientRect();
    this.mark.style.left = `${t.x - r.left}px`;
    this.mark.style.top = `${t.y - r.top}px`;
  }

  // ---- zoom ----

  // Where the picture is in the stage, without zoom.
  picture() {
    const W = this.stage.clientWidth, H = this.stage.clientHeight;
    const vw = this.video.videoWidth || W, vh = this.video.videoHeight || H;
    const k = Math.min(W / vw, H / vh);
    return { W, H, w: vw * k, h: vh * k, left: (W - vw * k) / 2, top: (H - vh * k) / 2 };
  }

  setView(zoom, tx, ty) {
    const p = this.picture();
    this.zoom = zoom < 1.02 ? 1 : zoom;
    this.tx = axis(tx, this.zoom, p.W, p.left, p.w);
    this.ty = axis(ty, this.zoom, p.H, p.top, p.h);
    const on = this.zoom > 1;
    this.video.classList.toggle('zoomed', on);
    this.video.style.transform = on ? `translate(${this.tx}px, ${this.ty}px) scale(${this.zoom})` : '';
    this.reset.hidden = !on;
    this.reset.textContent = `${this.zoom.toFixed(1)}× Reset`;
  }

  // Keeps the pointer in view while it moves in a zoomed picture.
  follow(x, y) {
    if (this.zoom === 1) return;
    const p = this.picture();
    const shift = (at, size) => Math.max(0, size * 0.15 - at) - Math.max(0, at - size * 0.85);
    const px = this.tx + this.zoom * (p.left + (x / MAX_ABS) * p.w);
    const py = this.ty + this.zoom * (p.top + (y / MAX_ABS) * p.h);
    this.setView(this.zoom, this.tx + shift(px, p.W), this.ty + shift(py, p.H));
  }
}

function middle(a, b) { return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 }; }
function clampTo(v) { return Math.round(Math.min(MAX_ABS, Math.max(0, v))); }

// The offset along one axis that keeps the picture (at off, len long) covering
// the stage, or centred while it is smaller.
function axis(t, zoom, size, off, len) {
  if (len * zoom <= size) return (size - len * zoom) / 2 - off * zoom;
  return Math.min(0, Math.max(size - len * zoom, off * zoom + t)) - off * zoom;
}
