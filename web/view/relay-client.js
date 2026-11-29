// A page's connection to a machine through cogmer's relay (D-341, a page uses the same relay and
// dial, with a Noise handshake to the machine key's X25519 form). It dials the machine's key with
// the noise1 protocol, runs Noise_NK_25519_AESGCM_SHA256 to the X25519 form of the key the link
// names, and returns a connection with read() and write() that carries the page's lines, as the
// view's ViewConn reads any connection. WebCrypto and no library. The machine's side is
// cmd/cogmer/noise.go, and relay-client.test.mjs runs this module against it.

const NAME = 'Noise_NK_25519_AESGCM_SHA256';
// A Noise message is at most 65535 bytes, and the tag takes 16.
const MAX_PLAIN = 65535 - 16;
const subtle = globalThis.crypto.subtle;

const cat = (...parts) => {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let i = 0;
  for (const p of parts) { out.set(p, i); i += p.length; }
  return out;
};
const sha256 = async d => new Uint8Array(await subtle.digest('SHA-256', d));
const hmac = async (k, d) => new Uint8Array(await subtle.sign('HMAC',
  await subtle.importKey('raw', k, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']), d));
async function hkdf2(ck, ikm) {
  const t = await hmac(ck, ikm);
  const a = await hmac(t, Uint8Array.of(1));
  const b = await hmac(t, cat(a, Uint8Array.of(2)));
  return [a, b];
}
const nonce = n => { const b = new Uint8Array(12); new DataView(b.buffer).setBigUint64(4, BigInt(n)); return b; };
const aesKey = k => subtle.importKey('raw', k, 'AES-GCM', false, ['encrypt', 'decrypt']);
async function seal(k, n, ad, p) {
  return new Uint8Array(await subtle.encrypt({ name: 'AES-GCM', iv: nonce(n), additionalData: ad }, k, p));
}
async function open(k, n, ad, c) {
  return new Uint8Array(await subtle.decrypt({ name: 'AES-GCM', iv: nonce(n), additionalData: ad }, k, c));
}

// The link names a machine by its Ed25519 public key, and the handshake is to that key's X25519
// form, u = (1 + y) / (1 - y) mod 2^255 - 19, where y is the Edwards point's y coordinate.
const P = (1n << 255n) - 19n;
const modpow = (b, e) => { let r = 1n; b %= P; while (e > 0n) { if (e & 1n) r = r * b % P; b = b * b % P; e >>= 1n; } return r; };
export function x25519FromEd25519(pub) {
  if (pub.length !== 32) throw new Error('a machine key is 32 bytes');
  let y = 0n;
  for (let i = 31; i >= 0; i--) y = (y << 8n) | BigInt(i === 31 ? pub[i] & 0x7f : pub[i]);
  const u = (1n + y) * modpow((1n - y + P) % P, P - 2n) % P;
  const out = new Uint8Array(32);
  let v = u;
  for (let i = 0; i < 32; i++) { out[i] = Number(v & 0xffn); v >>= 8n; }
  return out;
}

// fromBase64url reads a key as a relay address writes it.
export function fromBase64url(s) {
  s = s.replace(/-/g, '+').replace(/_/g, '/');
  while (s.length % 4) s += '=';
  return Uint8Array.from(atob(s), c => c.charCodeAt(0));
}

// supported says whether this browser's WebCrypto has X25519, which the handshake needs.
export async function supported() {
  try { await subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']); return true; } catch { return false; }
}

// dialURL is where a page dials the machine whose key is given, at the relay whose base URL is given.
export function dialURL(relay, key) {
  return relay.replace(/\/+$/, '') + '/dial?' + new URLSearchParams({ key, proto: 'noise1' });
}

// dial opens a session with the machine whose key, in base64url, the link names, through the relay
// at relay, such as wss://relay.cogmer.ai. It resolves once the handshake is complete, and rejects
// when the relay refuses the dial, which it does at once for a machine that is not connected, or when
// the machine does not hold the key. The connection's read() resolves to the next bytes, or to null
// once the connection is closed, and write() sends bytes.
export function dial(relay, key, opts = {}) {
  return connect(dialURL(relay, key), key, opts);
}

// RefusedError is a connection refused before the handshake began: the WebSocket did not open, as
// when the relay has no machine at the key or whatever stands in front of a stopped machine refuses
// it. A hosted page takes it to mean that its machine is asleep.
export class RefusedError extends Error {}

// connect opens a session with the machine whose key is given over a WebSocket at url, which is the
// relay's dial or a hosted machine's own address, https://<id>.cogmer.ai/session, that the proxy in
// front of hosted machines relays to the machine (D-345). The connection it resolves to also carries
// the session's handshake hash, which a hosted page's key signs to prove it holds this session.
export async function connect(url, key, { WebSocketImpl = globalThis.WebSocket } = {}) {
  const rs = x25519FromEd25519(fromBase64url(key));
  const ws = new WebSocketImpl(url);
  ws.binaryType = 'arraybuffer';
  const inbox = [];
  const waiters = [];
  let closed = null;
  ws.onmessage = ev => {
    if (typeof ev.data === 'string') return; // a relay's own word, never part of the session
    const m = new Uint8Array(ev.data);
    if (waiters.length) waiters.shift()(m); else inbox.push(m);
  };
  ws.onclose = ev => {
    closed = new Error('the relay closed the connection' + (ev.reason ? ': ' + ev.reason : ''));
    while (waiters.length) waiters.shift()(null);
  };
  const next = () => inbox.length ? Promise.resolve(inbox.shift())
    : closed ? Promise.resolve(null) : new Promise(r => waiters.push(r));
  await new Promise((resolve, reject) => {
    ws.onopen = resolve;
    ws.onerror = () => reject(new RefusedError('the machine was refused or could not be reached'));
  });

  let h = new Uint8Array(32);
  h.set(new TextEncoder().encode(NAME));
  let ck = h;
  let k = null;
  let n = 0;
  const mixHash = async d => { h = await sha256(cat(h, d)); };
  const mixKey = async ikm => { let raw; [ck, raw] = await hkdf2(ck, ikm); k = await aesKey(raw); n = 0; };
  await mixHash(new Uint8Array(0));
  await mixHash(rs);
  const e = await subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
  const epub = new Uint8Array(await subtle.exportKey('raw', e.publicKey));
  await mixHash(epub);
  const rsKey = await subtle.importKey('raw', rs, { name: 'X25519' }, false, []);
  await mixKey(new Uint8Array(await subtle.deriveBits({ name: 'X25519', public: rsKey }, e.privateKey, 256)));
  const c1 = await seal(k, n++, h, new Uint8Array(0));
  await mixHash(c1);
  ws.send(cat(epub, c1));

  const m2 = await next();
  if (!m2 || m2.length !== 48) { ws.close(); throw closed || new Error('the machine sent no handshake'); }
  const re = m2.slice(0, 32);
  await mixHash(re);
  const reKey = await subtle.importKey('raw', re, { name: 'X25519' }, false, []);
  await mixKey(new Uint8Array(await subtle.deriveBits({ name: 'X25519', public: reKey }, e.privateKey, 256)));
  try {
    await open(k, n++, h, m2.slice(32));
  } catch {
    ws.close();
    throw new Error('the machine does not hold the key the link names');
  }
  await mixHash(m2.slice(32));
  const handshakeHash = h;
  const [sendRaw, recvRaw] = await hkdf2(ck, new Uint8Array(0));
  const sendKey = await aesKey(sendRaw);
  const recvKey = await aesKey(recvRaw);
  const none = new Uint8Array(0);
  let sn = 0;
  let rn = 0;
  let sending = Promise.resolve();
  return {
    handshakeHash,
    async read() {
      const m = await next();
      if (m === null) return null;
      return open(recvKey, rn++, none, m);
    },
    write(bytes) {
      // Sealed in order, since each message's nonce is the next number.
      sending = sending.then(async () => {
        for (let i = 0; i < bytes.length || i === 0; i += MAX_PLAIN) {
          ws.send(await seal(sendKey, sn++, none, bytes.subarray(i, i + MAX_PLAIN)));
          if (bytes.length === 0) break;
        }
      });
      return sending;
    },
    close() { ws.close(); },
  };
}
