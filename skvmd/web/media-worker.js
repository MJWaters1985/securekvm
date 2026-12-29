'use strict';
// Provides a disk image to the KVM: answers its requests for parts of the
// file over a WebSocket. A worker, so that a page in the background keeps up.
// Messages: see mediastream.go.

const EJECTED = 4000; // close code: do not connect again
const GIVE_UP_MS = 25000; // the KVM waits 20 s for a lost connection

let file, name, id, lostAt;

function finish(error) {
  postMessage({ state: 'ended', error });
  close();
}

function connect() {
  const ws = new WebSocket(`wss://${location.host}/api/media/stream`);
  ws.binaryType = 'arraybuffer';
  let error = '';
  ws.onopen = () => {
    ws.send(JSON.stringify({ name, size: file.size, modified: file.lastModified, resume: id || '' }));
  };
  ws.onmessage = (e) => {
    if (typeof e.data === 'string') {
      const m = JSON.parse(e.data);
      if (m.error) error = m.error;
      if (m.attached) { id = m.attached; lostAt = 0; postMessage({ state: 'attached' }); }
      return;
    }
    answer(ws, new DataView(e.data));
  };
  ws.onclose = (e) => {
    if (error || e.code === EJECTED) { finish(error); return; }
    if (!id) { finish('Could not connect to the KVM.'); return; }
    if (!lostAt) { lostAt = Date.now(); postMessage({ state: 'reconnecting' }); }
    if (Date.now() - lostAt > GIVE_UP_MS) { finish('The connection to the KVM was lost.'); return; }
    setTimeout(connect, 1000);
  };
}

async function answer(ws, req) {
  const n = req.getUint32(4);
  const off = Number(req.getBigUint64(8));
  let data = new ArrayBuffer(0); // empty: cannot be read
  try {
    const b = await file.slice(off, off + n).arrayBuffer();
    if (b.byteLength === n) data = b;
  } catch (e) { /* changed, moved or on a disk that is gone */ }
  if (ws.readyState !== WebSocket.OPEN) return;
  const out = new Uint8Array(4 + data.byteLength);
  new DataView(out.buffer).setUint32(0, req.getUint32(0));
  out.set(new Uint8Array(data), 4);
  ws.send(out);
}

onmessage = (e) => {
  ({ file, name } = e.data);
  connect();
};
