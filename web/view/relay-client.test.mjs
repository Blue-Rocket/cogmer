// Tests of the page's relay client, run with `node --test web/view/relay-client.test.mjs`. The tests
// that read a room need a relay and a machine serving the page's lines, which
// TestThePagesRelayClientReadsTheRoomInNode in cmd/cogmer/noise_test.go starts and names in the
// environment, and they skip without them. The others run the client against a stub WebSocket that
// plays the relay and the machine from the known-answer vector in
// cmd/cogmer/testdata/noise_nk_vector.json, which noise.go's tests check against
// github.com/flynn/noise.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { x25519FromEd25519, fromBase64url, dialURL, dial, connect, supported, HandshakeError, SessionError } from './relay-client.js';

const hex = s => Uint8Array.from(s.match(/../g), b => parseInt(b, 16));

// RFC 8032's first Ed25519 key, and the X25519 public key of SHA-512 of its seed, computed with
// another library's X25519 from the private scalar rather than with this formula.
test('the X25519 form of a machine key is the one its seed gives', () => {
  const ed = hex('d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a');
  assert.deepEqual(x25519FromEd25519(ed), hex('d85e07ec22b0ad881537c2f44d662d1a143cf830c57aca4305d85c7a90f6b62e'));
  assert.throws(() => x25519FromEd25519(new Uint8Array(31)));
});

// A key no machine can have is refused rather than converted: a y of p or more, a y with no point on
// the curve, and the points of small order (y = 1, y = p - 1, y = 0 and the two of order 8), with
// either sign bit.
test('a machine key no machine can have is refused', () => {
  const P = (1n << 255n) - 19n;
  const le = (v, top = 0) => { const o = new Uint8Array(32); for (let i = 0; i < 32; i++) { o[i] = Number(v & 0xffn); v >>= 8n; } o[31] |= top; return o; };
  const refused = {
    'not a canonical encoding': [P, P + 1n, P + 2n, P + 18n].map(y => le(y)),
    'not a point on the curve': [2n, 7n, 8n].map(y => le(y)),
    'a point of small order': [le(1n), le(P - 1n), le(0n),
      hex('26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05'),
      hex('c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a')],
  };
  for (const [why, keys] of Object.entries(refused)) {
    for (const k of keys) {
      for (const sign of [0, 0x80]) {
        const key = Uint8Array.from(k); key[31] |= sign;
        assert.throws(() => x25519FromEd25519(key), { message: 'the machine key is ' + why }, Buffer.from(key).toString('hex'));
      }
    }
  }
  assert.doesNotThrow(() => x25519FromEd25519(le(3n)), 'a y on the curve of large order converts');
});

test('a key in a relay address reads back as its bytes', () => {
  const key = '11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo';
  assert.deepEqual(fromBase64url(key), hex('d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a'));
});

test('a page dials the key with the noise1 protocol', () => {
  assert.equal(dialURL('wss://relay.cogmer.ai/', 'abc'), 'wss://relay.cogmer.ai/dial?key=abc&proto=noise1');
});

test('this runtime has X25519 in WebCrypto', async () => {
  assert.equal(await supported(), true);
});

// readReply reads one answer of the page's lines: a status line, then a body of the length it names.
async function readReply(conn) {
  let buf = new Uint8Array(0);
  const more = async () => {
    const chunk = await conn.read();
    if (chunk === null) throw new Error('the connection closed');
    const out = new Uint8Array(buf.length + chunk.length);
    out.set(buf); out.set(chunk, buf.length);
    buf = out;
  };
  let nl;
  while ((nl = buf.indexOf(10)) < 0) await more();
  const [status, , length] = new TextDecoder().decode(buf.subarray(0, nl)).split(' ');
  while (buf.length < nl + 1 + Number(length)) await more();
  return { status, body: new TextDecoder().decode(buf.subarray(nl + 1, nl + 1 + Number(length))) };
}

const env = process.env;
test('a page reads a room through the relay', { skip: !env.COGMER_TEST_RELAY && 'no relay named' }, async () => {
  const enc = new TextEncoder();
  const conn = await dial(env.COGMER_TEST_RELAY, env.COGMER_TEST_KEY);
  await conn.write(enc.encode(env.COGMER_TEST_TOKEN + '\n'));
  const snapshot = enc.encode('/snapshot?room=' + encodeURIComponent(env.COGMER_TEST_ROOM) + '\n');
  // The token alone reads nothing, and the page signs the session in with the key the session admitted,
  // by its signature over this session's handshake hash.
  await conn.write(snapshot);
  assert.equal((await readReply(conn)).status, '401');
  const subtle = globalThis.crypto.subtle;
  const unb64u = (s) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));
  const b64u = (b) => btoa(String.fromCharCode(...b)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const pageKey = await subtle.importKey('pkcs8', unb64u(env.COGMER_TEST_PAGE_KEY), { name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign']);
  const label = enc.encode('peer-room/page-session/v1');
  const msg = new Uint8Array(label.length + conn.handshakeHash.length);
  msg.set(label); msg.set(conn.handshakeHash, label.length);
  const proof = b64u(new Uint8Array(await subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, pageKey, msg)));
  const signIn = enc.encode(JSON.stringify({ key: env.COGMER_TEST_PAGE_PUBLIC, proof }));
  await conn.write(enc.encode('POST /signin/key ' + signIn.length + '\n'));
  await conn.write(signIn);
  assert.equal((await readReply(conn)).status, '200');
  await conn.write(snapshot);
  const { status, body } = await readReply(conn);
  assert.equal(status, '200');
  assert.ok(body.includes(env.COGMER_TEST_TEXT), 'the room holds the turn the test wrote');
  conn.close();
});

test('a dial to a key no machine has registered is refused at once', { skip: !env.COGMER_TEST_RELAY && 'no relay named' }, async () => {
  const start = performance.now();
  await assert.rejects(dial(env.COGMER_TEST_RELAY, env.COGMER_TEST_ABSENT_KEY));
  assert.ok(performance.now() - start < 2000);
});

// The known-answer vector, and a page whose ephemeral key is the vector's, so that the stub machine's
// bytes are the ones the vector holds.
const vector = JSON.parse(readFileSync(new URL('../../cmd/cogmer/testdata/noise_nk_vector.json', import.meta.url), 'utf8'));
const b64u = b => Buffer.from(b).toString('base64url');
const machineKey = b64u(hex(vector.machineKey));
const subtle = globalThis.crypto.subtle;

async function withVectorEphemeral(f) {
  const generate = subtle.generateKey;
  const pkcs8 = hex('302e020100300506032b656e04220420' + vector.pageEphemeral);
  subtle.generateKey = async (alg, ...rest) => alg.name !== 'X25519' ? generate.call(subtle, alg, ...rest) : {
    privateKey: await subtle.importKey('pkcs8', pkcs8, { name: 'X25519' }, false, ['deriveBits']),
    publicKey: await subtle.importKey('raw', hex(vector.pageEphemeralPublic), { name: 'X25519' }, true, []),
  };
  try { return await f(); } finally { subtle.generateKey = generate; }
}

// stubSocket is a WebSocket class whose other end is answer, called with each message the page
// sends and the socket, and which records what the page sent and whether it closed.
function stubSocket(answer) {
  return class {
    constructor(url) {
      this.url = url; this.sent = []; this.closed = false;
      setTimeout(() => this.onopen(), 0);
    }
    send(b) { this.sent.push(Uint8Array.from(b)); answer(this.sent.at(-1), this); }
    close() {
      if (this.closed) return;
      this.closed = true;
      setTimeout(() => this.onclose({ reason: '' }), 0);
    }
    deliver(b) { if (!this.closed) this.onmessage({ data: Uint8Array.from(b).buffer }); }
  };
}

// vectorSession opens a session with a stub machine that answers the first message with the vector's
// second, and gives the connection and the socket.
async function vectorSession() {
  let socket;
  const WebSocketImpl = stubSocket((m, ws) => {
    socket = ws;
    if (ws.sent.length === 1) ws.deliver(hex(vector.message2));
  });
  const conn = await withVectorEphemeral(() => connect('wss://relay.example/dial', machineKey, { WebSocketImpl }));
  return { conn, socket };
}

test('the page reproduces the known-answer vector', { timeout: 10000 }, async () => {
  const { conn, socket } = await vectorSession();
  assert.deepEqual(socket.sent[0], hex(vector.message1));
  assert.deepEqual(conn.handshakeHash, hex(vector.handshakeHash));
  for (const m of vector.toMachine) await conn.write(hex(m.plain));
  assert.deepEqual(socket.sent.slice(1), vector.toMachine.map(m => hex(m.cipher)));
  for (const m of vector.toPage) {
    socket.deliver(hex(m.cipher));
    assert.deepEqual(await conn.read(), hex(m.plain));
  }
});

// endsTheSession checks that a session that failed stays failed: the socket is closed, and a later
// valid message, a write and a read waiting when it failed each reject.
async function endsTheSession(conn, socket, valid, pending = []) {
  for (const p of pending) await assert.rejects(p, SessionError, 'a read waiting when the session failed');
  assert.equal(socket.closed, true, 'the socket is closed');
  socket.closed = false; // the relay delivers a valid message after the failure all the same
  socket.deliver(valid);
  await assert.rejects(conn.read(), SessionError, 'a valid message after the failure');
  await assert.rejects(conn.write(new Uint8Array(1)), SessionError, 'a write after the failure');
}

test('a relay that replaces, replays or swaps a message ends the session for good', { timeout: 10000 }, async () => {
  const [c0, c1] = vector.toPage.map(m => hex(m.cipher));
  {
    const { conn, socket } = await vectorSession();
    const waiting = [conn.read(), conn.read()];
    socket.deliver(globalThis.crypto.getRandomValues(new Uint8Array(40)));
    await endsTheSession(conn, socket, c0, waiting);
  }
  {
    const { conn, socket } = await vectorSession();
    socket.deliver(c0);
    assert.deepEqual(await conn.read(), hex(vector.toPage[0].plain));
    socket.deliver(c0);
    await assert.rejects(conn.read(), SessionError, 'a replayed message');
    await endsTheSession(conn, socket, c1);
  }
  {
    const { conn, socket } = await vectorSession();
    socket.deliver(c1);
    await assert.rejects(conn.read(), SessionError, 'the second message first');
    await endsTheSession(conn, socket, c0);
  }
  {
    const { conn, socket } = await vectorSession();
    socket.deliver(new Uint8Array(65536));
    await assert.rejects(conn.read(), SessionError, 'a message longer than a Noise message');
    await endsTheSession(conn, socket, c0);
  }
});

test('a handshake answered with a key of small order or the wrong tag closes the socket', { timeout: 10000 }, async () => {
  // A key of small order makes WebCrypto's Diffie-Hellman throw before the tag is checked.
  for (const [why, m2, message] of [
    ['a key of small order', new Uint8Array(48), /^the handshake with the machine failed: /],
    ['the wrong tag', Uint8Array.from(hex(vector.message2), (b, i) => i === 47 ? b ^ 1 : b), /does not hold the key/],
    ['a short answer', hex(vector.message2).subarray(0, 47), /sent no handshake/],
  ]) {
    let socket;
    const WebSocketImpl = stubSocket((m, ws) => { socket = ws; ws.deliver(m2); });
    await assert.rejects(withVectorEphemeral(() => connect('wss://relay.example/dial', machineKey, { WebSocketImpl })),
      e => e instanceof HandshakeError && message.test(e.message), why);
    assert.equal(socket.closed, true, why + ': the socket is closed');
  }
});
