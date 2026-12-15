// Tests of a hosted user's page, run with `node --test` in a directory scripts/build-hosted.sh built,
// beside the signing page's record.js, so that they run the page's own files. The tests that reach a
// machine need a hosted daemon, a relay and a stand-in for the wake endpoint, which
// TestTheHostedPagesScriptsSignInReadAndActInNode in cmd/cogmer/hostedpage_test.go starts and names
// in the environment, and they skip without them.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  RefusedError, makePageKey, proof, keyLine, signInRecord, signURL, signInLine, openMachine, wake, retryDelay, b64u,
  claimLine, createURL, claimMachine, finishClaim, CertifiedError, ACCOUNT_CLAIM_BEGIN, ACCOUNT_CLAIM_PASSKEY,
  pageMachine, MACHINE_PATH,
} from './session.js';
import { dialURL } from './relay-client.js';
import { recordHash, unb64u, userFromSPKI, completeTemplate, firstRun } from './record.js';
import { mine, begin, compare, confirm, joinInClaude } from './pairing.js';
import { writeFileSync } from 'node:fs';

globalThis.window = globalThis;
await import('./poll.js');
const { ViewConn, stream } = window.cogmerPoll;
const enc = new TextEncoder();
const dec = new TextDecoder();
const subtle = globalThis.crypto.subtle;

test('a page key proves a session with a signature over its handshake hash and nothing else', async () => {
  const k = await makePageKey();
  assert.equal(unb64u(k.publicKey).length, 65);
  await assert.rejects(subtle.exportKey('pkcs8', k.privateKey), 'the page key cannot be exported');
  const hash = crypto.getRandomValues(new Uint8Array(32));
  const sig = unb64u(await proof(k, hash));
  const pub = await subtle.importKey('raw', unb64u(k.publicKey), { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify']);
  const label = enc.encode('peer-room/page-session/v1');
  const signed = new Uint8Array(label.length + 32);
  signed.set(label); signed.set(hash, label.length);
  assert.equal(await subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, pub, sig, signed), true);
  const other = new Uint8Array(signed); other[other.length - 1] ^= 1;
  assert.equal(await subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, pub, sig, other), false);
  assert.match(await keyLine(k, hash), /^key [A-Za-z0-9_-]{87} [A-Za-z0-9_-]{86}$/);
});

test('the page sends the user to the signing page with the record, the credential and its own address', () => {
  const record = signInRecord({ user: 'p256:u', machine: 'm', challenge: 'c' }, 'https://abc.example.test', { publicKey: 'K' });
  assert.deepEqual(record, { scheme: 5, user: 'p256:u', machine: 'm', page: 'https://abc.example.test', pageKey: 'K', challenge: 'c' });
  const u = new URL(signURL('https://sign.cogmer.ai/sign/', record, 'cred', 'https://abc.example.test/'));
  const p = new URLSearchParams(u.hash.slice(1));
  assert.equal(u.origin + u.pathname, 'https://sign.cogmer.ai/sign/');
  assert.equal(p.get('mode'), 'sign');
  assert.equal(p.get('id'), 'cred');
  assert.equal(p.get('return'), 'https://abc.example.test/');
  assert.deepEqual(JSON.parse(dec.decode(unb64u(p.get('record')))), record);
});

test('a page claims a new machine with the token and its key, and sends the account service the token, the chains and the credential', async () => {
  const k = await makePageKey();
  const hash = crypto.getRandomValues(new Uint8Array(32));
  const l = await claimLine('tok', 'https://abc.example.test', k, hash);
  assert.ok(l.startsWith('claim '));
  const c = JSON.parse(l.slice(6));
  assert.deepEqual(Object.keys(c).sort(), ['claim', 'page', 'pageKey', 'proof']);
  assert.deepEqual([c.claim, c.page, c.pageKey], ['tok', 'https://abc.example.test', k.publicKey]);
  assert.equal(c.proof.length, 86);

  const u = new URL(createURL('https://sign.cogmer.ai/sign/', 'Ann', 'https://abc.example.test/'));
  const p = new URLSearchParams(u.hash.slice(1));
  assert.deepEqual([p.get('mode'), p.get('name'), p.get('return')], ['create', 'Ann', 'https://abc.example.test/']);
  const withTemplates = new URLSearchParams(new URL(createURL('https://sign.cogmer.ai/sign/', 'Ann', 'https://abc.example.test/', [{ scheme: 6 }])).hash.slice(1));
  assert.deepEqual(JSON.parse(new TextDecoder().decode(unb64u(withTemplates.get('templates')))), [{ scheme: 6 }]);

  const sent = [];
  const ok = (url, init) => { sent.push([url, init.method, init.credentials, JSON.parse(init.body)]); return Promise.resolve({ ok: true, status: 200, json: async () => ({ status: 'claimed' }) }); };
  // What the machine answers once the identity is made, of which the account service is sent all
  // but the status and the user.
  const made = { status: 'created', user: 'p256:u', chain: { custody: {} }, custody: { serial: 1 }, credential: 'Y3JlZA' };
  assert.deepEqual(await claimMachine('https://account.cogmer.ai/', 'tok', made, ok), { status: 'claimed' });
  assert.deepEqual(sent, [['https://account.cogmer.ai/api/claim', 'POST', 'omit',
    { claim: 'tok', chain: { custody: {} }, custody: { serial: 1 }, credential: 'Y3JlZA' }]]);
  const no = () => Promise.resolve({ ok: false, status: 403, json: async () => ({ error: 'that claim was used' }) });
  await assert.rejects(claimMachine('https://account.cogmer.ai', 'tok', made, no), /that claim was used/);
});

test('a page finishes a claim with the machine\'s chains and an assertion over the account service\'s challenge', async () => {
  assert.deepEqual([ACCOUNT_CLAIM_BEGIN, ACCOUNT_CLAIM_PASSKEY], ['/api/claim/begin', '/api/claim/passkey']);
  const read = { hosted: false, user: 'p256:u', chain: { custody: {} }, custody: { serial: 1 }, credential: 'Y3JlZA' };
  const sent = [];
  const account = (answers) => (url, init) => {
    sent.push([url, init.method, init.credentials, init.body === undefined ? undefined : JSON.parse(init.body)]);
    const [status, body] = answers[new URL(url).pathname];
    return Promise.resolve({ ok: status < 300, status, json: async () => body });
  };
  const asked = [];
  const assertWith = async (challenge, rpId, credential) => { asked.push([challenge, rpId, credential]); return { authenticatorData: 'A', clientDataJSON: 'C', signature: 'S' }; };
  const ok = account({ '/api/claim/begin': [200, { challenge: 'Q2g', rpId: 'cogmer.ai' }], '/api/claim/passkey': [200, { status: 'claimed' }] });
  assert.deepEqual(await finishClaim('https://account.cogmer.ai/', read, { fetchImpl: ok, assert: assertWith }), { status: 'claimed' });
  assert.deepEqual(asked, [['Q2g', 'cogmer.ai', 'Y3JlZA']]);
  assert.deepEqual(sent, [
    ['https://account.cogmer.ai/api/claim/begin', 'POST', 'omit', undefined],
    ['https://account.cogmer.ai/api/claim/passkey', 'POST', 'omit',
      { chain: { custody: {} }, custody: { serial: 1 }, credential: 'Y3JlZA', assertion: { authenticatorData: 'A', clientDataJSON: 'C', signature: 'S' } }],
  ]);
  const certified = account({ '/api/claim/begin': [409, { error: 'certified' }] });
  await assert.rejects(finishClaim('https://account.cogmer.ai', read, { fetchImpl: certified, assert: assertWith }), (err) => err instanceof CertifiedError);
  const refused = account({ '/api/claim/begin': [200, { challenge: 'Q2g', rpId: 'cogmer.ai' }], '/api/claim/passkey': [403, { error: 'not this page' }] });
  await assert.rejects(finishClaim('https://account.cogmer.ai', read, { fetchImpl: refused, assert: assertWith }),
    (err) => !(err instanceof CertifiedError) && /not this page/.test(err.message));
});

test('a page whose machine is asleep waits 30 to 60 seconds before it tries again', () => {
  assert.equal(retryDelay(() => 0), 30000);
  assert.ok(retryDelay(() => 0.999999) < 60000);
});

test('the wake ping is a plain POST to the machine, and a failed one is no error', async () => {
  const calls = [];
  await wake('https://wake.cogmer.ai/', 'k-y_', (url, init) => { calls.push([url, init.method, init.body]); return Promise.resolve({}); });
  assert.deepEqual(calls, [['https://wake.cogmer.ai/k-y_', 'POST', undefined]]);
  await wake('https://wake.cogmer.ai', 'k', () => Promise.reject(new Error('offline')));
});

test('a page takes its machine only from its own server, and only for its own name', async () => {
  const key = await machineKey();
  const asked = [];
  const answering = (status, body) => (url, init) => {
    asked.push([url, init.cache, init.credentials]);
    return Promise.resolve({ ok: status < 300, status, json: async () => body });
  };
  assert.equal(await pageMachine('https://abc.example.test', 'abc.example.test', answering(200, { machine: key, name: 'abc.example.test' })), key);
  assert.deepEqual(asked, [['https://abc.example.test' + MACHINE_PATH, 'no-store', 'omit']]);
  assert.equal(MACHINE_PATH, '/.well-known/cogmer-machine');
  await assert.rejects(pageMachine('https://abc.example.test', 'abc.example.test', answering(200, { machine: key, name: 'xyz.cogmer.ai' })), /another page/);
  await assert.rejects(pageMachine('https://abc.example.test', 'abc.example.test', answering(200, { machine: key })), /another page/);
  await assert.rejects(pageMachine('https://abc.example.test', 'abc.example.test', answering(404, {})), /no machine/);
  await assert.rejects(pageMachine('https://abc.example.test', 'abc.example.test', answering(200, { machine: 'not a key', name: 'abc.example.test' })), /no machine key/);
  // A key of small order, which any party can complete a handshake with, is no machine's.
  await assert.rejects(pageMachine('https://abc.example.test', 'abc.example.test', answering(200, { machine: b64u(Uint8Array.of(1, ...new Uint8Array(31))), name: 'abc.example.test' })), /small order/);
});

// machineKey makes an Ed25519 public key in base64url, as a machine's key is written.
async function machineKey() {
  const k = await subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  return b64u(new Uint8Array(await subtle.exportKey('raw', k.publicKey)));
}

// loadPage runs the page's own script, hosted.js, as a browser would at https://abc.example.test with
// hash as its address, with as much of a browser as the script touches. The page's server answers
// its machine with answer, and every WebSocket the page opens is recorded and ends its handshake
// unanswered. Each call loads a new instance of the script, and the test's end puts back the
// globals it replaced, so that the tests against a hosted daemon use the real fetch and WebSocket.
let loads = 0;
async function loadPage(t, { hash, kept = {}, answer }) {
  const listeners = {};
  const said = [];
  const element = () => ({
    style: {}, hidden: false, append() {}, appendChild() {}, prepend() {}, replaceChildren() {}, addEventListener() {},
    set textContent(v) { said.push(String(v)); },
  });
  const storage = { getItem: (k) => kept[k] ?? null, setItem: (k, v) => { kept[k] = String(v); }, removeItem: (k) => { delete kept[k]; } };
  const fetched = [];
  const dialed = [];
  class StandInSocket {
    constructor(url) { dialed.push(url); setTimeout(() => this.onopen && this.onopen(), 0); }
    send() { setTimeout(() => this.onclose && this.onclose({ reason: 'a stand-in' }), 0); }
    close() {}
  }
  const replaced = ['location', 'history', 'localStorage', 'sessionStorage', 'document', 'addEventListener', 'WebSocket', 'fetch'];
  const before = Object.fromEntries(replaced.map((k) => [k, Object.getOwnPropertyDescriptor(globalThis, k)]));
  t.after(() => {
    for (const k of replaced) {
      if (before[k]) Object.defineProperty(globalThis, k, before[k]); else delete globalThis[k];
    }
  });
  Object.assign(globalThis, {
    location: { hash, pathname: '/', protocol: 'https:', origin: 'https://abc.example.test', host: 'abc.example.test', hostname: 'abc.example.test', assign() {}, reload() {} },
    history: { replaceState() {} },
    localStorage: storage,
    sessionStorage: storage,
    document: {
      hidden: false, createElement: element, addEventListener: (ev, f) => { (listeners[ev] ||= []).push(f); },
      body: element(), getElementById: () => null, querySelector: () => null,
    },
    addEventListener() {},
    WebSocket: StandInSocket,
    fetch: (url, init) => {
      fetched.push([url, init.cache]);
      if (url.endsWith(MACHINE_PATH)) return Promise.resolve({ ok: true, status: 200, json: async () => answer });
      return Promise.resolve({ ok: true, status: 200 });
    },
  });
  await import('./hosted.js?' + ++loads);
  const ready = async () => { for (const f of listeners.DOMContentLoaded || []) await f(); };
  return { kept, said, fetched, dialed, ready };
}

const until = async (done, what) => {
  for (const end = Date.now() + 5000; !done();) {
    if (Date.now() > end) assert.fail(what);
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
};

test('a machine key in a link changes nothing, and the page keeps no machine key', async (t) => {
  const theirs = await machineKey();
  const ours = await machineKey();
  const page = await loadPage(t, { hash: '#m=' + theirs + '&r=misty-canyon', kept: { 'cogmer.machine': theirs }, answer: { machine: ours, name: 'abc.example.test' } });
  assert.equal(window.cogmerView.room, 'misty-canyon');
  assert.equal(typeof window.cogmerView.stream, 'function');
  assert.equal(typeof window.cogmerView.post, 'function');
  assert.equal(window.cogmerView.roomHref('a b'), '/#r=a+b');
  assert.equal(page.kept['cogmer.machine'], undefined, 'a key an earlier page kept is removed');
  assert.deepEqual(page.fetched, [['https://abc.example.test' + MACHINE_PATH, 'no-store']]);
  await page.ready();
  assert.ok(!Object.values(page.kept).some((v) => v.includes(theirs)), 'the link\'s key is kept nowhere');
});

test('a claim goes only to the machine the page\'s own server names, whatever key the link carries', async (t) => {
  const theirs = await machineKey();
  const ours = await machineKey();
  const page = await loadPage(t, {
    hash: '#m=' + theirs + '&mode=created&id=Y3JlZA&publicKey=UEs',
    kept: { 'cogmer.claim': JSON.stringify({ token: 'the token from the sign-up' }) },
    answer: { machine: ours, name: 'abc.example.test' },
  });
  await page.ready();
  await until(() => page.dialed.length === 2, 'the page dialed ' + JSON.stringify(page.dialed));
  assert.deepEqual(page.dialed, ['wss://abc.example.test/session', dialURL('wss://abc.example.test/.cogmer/relay', ours)]);
  assert.ok(!page.dialed.some((u) => u.includes(theirs)), 'the link\'s key was dialed');
  // The claim ends by offering to try again once the second handshake has failed. The test's end
  // takes the page's globals away, and a claim still running then fails on them after the test.
  await until(() => page.said.includes('Try again'), 'the claim did not end: ' + JSON.stringify(page.said));
});

test('a page whose server names another page\'s machine dials nothing and says so', async (t) => {
  const page = await loadPage(t, {
    hash: '#mode=created&id=Y3JlZA&publicKey=UEs',
    kept: { 'cogmer.claim': JSON.stringify({ token: 'the token from the sign-up' }) },
    answer: { machine: await machineKey(), name: 'xyz.cogmer.ai' },
  });
  await page.ready();
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.deepEqual(page.dialed, []);
  assert.ok(page.said.some((t) => t.includes('could not learn which machine is yours')), JSON.stringify(page.said));
  assert.equal(page.fetched.length, 1, 'the page sent a wake ping or another request: ' + JSON.stringify(page.fetched));
});

// ---- against a hosted daemon ----------------------------------------------------------------

const env = process.env;
const live = { skip: !env.COGMER_TEST_RELAY && 'no hosted machine named' };

// softPasskey signs as navigator.credentials.get does on the signing page at https://example.test, with a
// P-256 key the test was given: over the authenticator data and the SHA-256 of the client data.
async function softAssert(challenge, passkey, origin = 'https://sign.example.test') {
  const key = passkey || await subtle.importKey('pkcs8', unb64u(env.COGMER_TEST_PASSKEY), { name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign']);
  const site = new Uint8Array(await subtle.digest('SHA-256', enc.encode('example.test')));
  const authData = new Uint8Array(37);
  authData.set(site); authData[32] = 0x05;
  const cdj = enc.encode(JSON.stringify({ type: 'webauthn.get', challenge: b64u(challenge), origin, crossOrigin: false }));
  const cdHash = new Uint8Array(await subtle.digest('SHA-256', cdj));
  const msg = new Uint8Array(37 + 32); msg.set(authData); msg.set(cdHash, 37);
  const raw = new Uint8Array(await subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, key, msg));
  return { mode: 'signed', authenticatorData: b64u(authData), clientDataJSON: b64u(cdj), signature: b64u(der(raw)) };
}

// der writes WebCrypto's r and s as the ASN.1 signature a passkey gives.
function der(raw) {
  const int = (b) => {
    let i = 0;
    while (i < b.length - 1 && b[i] === 0) i++;
    b = b.slice(i);
    if (b[0] & 0x80) b = Uint8Array.of(0, ...b);
    return Uint8Array.of(2, b.length, ...b);
  };
  const r = int(raw.slice(0, 32)); const s = int(raw.slice(32));
  return Uint8Array.of(0x30, r.length + s.length, ...r, ...s);
}

const line = (l) => enc.encode(l + '\n');
// The page key the sign-in test admits, which the pairing test signs in with.
let signedKey = null;

// session opens a session signed in with the page's key, as the page does after its first sign-in.
async function session(key, path) {
  const conn = await openMachine({ ...path, key: env.COGMER_TEST_KEY });
  const vc = new ViewConn(conn, null);
  const r = await vc.ask(line(await keyLine(key, conn.handshakeHash)));
  assert.equal(r.status, 200, dec.decode(r.body));
  return vc;
}

test('a page that proves nothing is refused, and one whose machine is not there is told it is asleep', live, async () => {
  const conn = await openMachine({ direct: env.COGMER_TEST_DIRECT, key: env.COGMER_TEST_KEY });
  const r = await new ViewConn(conn, null).get('/rooms');
  assert.equal(r.status, 401);
  const start = performance.now();
  await assert.rejects(openMachine({ direct: env.COGMER_TEST_DEAD, relay: env.COGMER_TEST_RELAY, key: env.COGMER_TEST_ABSENT_KEY }),
    (err) => err instanceof RefusedError);
  assert.ok(performance.now() - start < 5000, 'a refusal takes no longer than the dials');
});

// The page's server, a stand-in for the proxy in front of hosted machines, names the machine for the
// page's host name, and the page opens a session with the machine at that key.
test('a page learns its machine from its own server and opens a session with it', { skip: !env.COGMER_TEST_PAGE && 'no page server named' }, async () => {
  const key = await pageMachine(env.COGMER_TEST_PAGE, new URL(env.COGMER_TEST_PAGE).host);
  assert.equal(key, env.COGMER_TEST_KEY);
  const conn = await openMachine({ direct: env.COGMER_TEST_DIRECT, key });
  const r = await new ViewConn(conn, null).get('/rooms');
  assert.equal(r.status, 401, 'the machine answered, and asked for the proof');
  conn.close();
  await assert.rejects(pageMachine(env.COGMER_TEST_PAGE, 'abc.example.test'), /another page/);
});

test('a page signs in with the passkey, reads the room, acts, and signs in again with its key', live, async () => {
  await wake(env.COGMER_TEST_WAKE, env.COGMER_TEST_KEY);
  const key = await makePageKey();
  const asked = new ViewConn(await openMachine({ direct: env.COGMER_TEST_DIRECT, relay: env.COGMER_TEST_RELAY, key: env.COGMER_TEST_KEY }), null);
  const ch = await asked.ask(line('challenge'));
  assert.equal(ch.status, 200);
  asked.close();
  const challenge = JSON.parse(dec.decode(ch.body));
  const record = signInRecord(challenge, 'https://abc.example.test', key);
  // What the signing page computes from the record it shows, and has the passkey sign.
  const signed = await softAssert(await recordHash(record));

  const conn = await openMachine({ direct: env.COGMER_TEST_DIRECT, key: env.COGMER_TEST_KEY });
  const vc = new ViewConn(conn, null);
  const r = await vc.ask(line(await signInLine(record, signed, key, conn.handshakeHash)));
  assert.equal(r.status, 200, dec.decode(r.body));
  const snap = await vc.get('/snapshot?room=' + encodeURIComponent(env.COGMER_TEST_ROOM));
  assert.equal(snap.status, 200);
  assert.ok(dec.decode(snap.body).includes(env.COGMER_TEST_TEXT));
  const act = await vc.post('/pair/new', JSON.stringify({ peer: env.COGMER_TEST_PEER, name: 'Cleo' }));
  assert.equal(act.status, 200);
  assert.match(dec.decode(act.body), /"url":"\/pair\//);

  // The view's polling, over the session, as the page draws the room.
  const got = await new Promise((resolve, reject) => {
    const es = stream('/stream?room=' + encodeURIComponent(env.COGMER_TEST_ROOM), (p) => vc.get(p), {});
    es.onmessage = (m) => { es.close(); resolve(JSON.parse(m.data)); };
    es.onerror = (e) => { es.close(); reject(e); };
  });
  assert.ok(got.events.some((e) => (e.html || '').includes(env.COGMER_TEST_TEXT)));
  vc.close();

  signedKey = key;
  const again = await openMachine({ relay: env.COGMER_TEST_RELAY, key: env.COGMER_TEST_KEY });
  const vc2 = new ViewConn(again, null);
  assert.equal((await vc2.ask(line(await keyLine(key, again.handshakeHash)))).status, 200);
  const rooms = await vc2.get('/rooms');
  assert.equal(rooms.status, 200);
  assert.ok(dec.decode(rooms.body).includes(env.COGMER_TEST_ROOM));
  vc2.close();
});

test('a hosted user pairs with a colleague on the page', live, async () => {
  assert.ok(signedKey, 'the sign-in test ran first');
  const vc = await session(signedKey, { direct: env.COGMER_TEST_DIRECT });
  const json = (r) => JSON.parse(dec.decode(r.body));
  // The calls pairing.js makes, as hosted.js gives them: the exchange, which waits for the
  // colleague, on a session of its own.
  const api = {
    get: async (p) => json(await vc.get(p)),
    post: async (p, b) => json(await vc.post(p, JSON.stringify(b))),
    postLong: async (p, b) => {
      const own = await session(signedKey, { relay: env.COGMER_TEST_RELAY });
      try { return json(await own.post(p, JSON.stringify(b))); } finally { own.close(); }
    },
  };
  assert.ok((await mine(api)).startsWith(env.COGMER_TEST_SELF));
  const asked = await begin(api, env.COGMER_TEST_PAIR_STRING, '');
  assert.deepEqual([asked.needName, asked.claim], [true, 'Bob']);
  await assert.rejects(begin(api, 'not a pairing string', 'Bob'));
  const p = await begin(api, env.COGMER_TEST_PAIR_STRING, 'Bob');
  assert.equal(p.peer, 'Bob');
  const words = await compare(api, p.pairId);
  assert.equal(words.split(' ').length >= 2, true, words);
  writeFileSync(env.COGMER_TEST_WORDS, words);
  assert.equal((await confirm(api, p.pairId, true)).status, 'verified');
  vc.close();
});

// ---- against a new hosted machine, which has no user yet ---------------------------------------

const claimEnv = { skip: !env.COGMER_TEST_CLAIM_DIRECT && 'no new hosted machine named' };

// claimStep is one step of making the identity, on a session of its own that opens with the claim,
// as the page takes it after each return from the signing page.
async function claimStep(token, key, path, body) {
  const conn = await openMachine({ direct: env.COGMER_TEST_CLAIM_DIRECT, key: env.COGMER_TEST_CLAIM_KEY });
  const vc = new ViewConn(conn, null);
  try {
    const r = await vc.ask(line(await claimLine(token, 'https://abc.example.test', key, conn.handshakeHash)));
    if (r.status !== 200) return { refused: dec.decode(r.body).trim() };
    const a = await vc.post(path, JSON.stringify(body));
    return JSON.parse(dec.decode(a.body));
  } finally {
    vc.close();
  }
}

test('a page claims a new machine: it makes the identity with a passkey and has the account service certify the machine', claimEnv, async () => {
  const token = env.COGMER_TEST_CLAIM_TOKEN;
  const key = await makePageKey();
  assert.ok((await claimStep('not the token', key, '/identity/passkey/create', {})).refused, 'a wrong token is refused');

  const start = await claimStep(token, key, '/identity/passkey/create', { displayName: 'Ann', machineName: 'hosted' });
  assert.equal(start.status, 'create', JSON.stringify(start));
  // What the signing page does in mode=create: the authenticator makes a P-256 key, the page fills
  // the new user into the custody record the machine sent, and the passkey signs the first-run
  // record that names it, with one assertion, in the same visit (D-397).
  assert.equal((start.templates || []).length, 1, JSON.stringify(start));
  const passkey = await subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign']);
  const spki = new Uint8Array(await subtle.exportKey('spki', passkey.publicKey));
  const user = userFromSPKI(spki, 'example.test');
  const custody = completeTemplate(start.templates[0], user);
  assert.equal(custody.scheme, 14, JSON.stringify(custody));
  const s = await softAssert(await recordHash(await firstRun(custody, null, null)), passkey.privateKey);
  const signedAll = [{ id: 'Y3JlZA', authenticatorData: s.authenticatorData, clientDataJSON: s.clientDataJSON, signature: s.signature }];
  const done = await claimStep(token, key, '/identity/passkey/created', { id: 'Y3JlZA', publicKey: b64u(spki), signed: signedAll });
  assert.equal(done.status, 'created', JSON.stringify(done));
  assert.ok(done.chain && done.chain.custody && done.chain.custody.machine === custody.machine, JSON.stringify(done));
  assert.ok(done.custody && done.credential === 'Y3JlZA', JSON.stringify(done));

  assert.deepEqual(await claimMachine(env.COGMER_TEST_ACCOUNT, token, done), { status: 'claimed' });
  assert.ok((await claimStep(token, key, '/identity/passkey/create', {})).refused, 'a used token is refused');

  // The page's key was admitted with the identity, so the page reads the rooms with no passkey.
  const conn = await openMachine({ direct: env.COGMER_TEST_CLAIM_DIRECT, key: env.COGMER_TEST_CLAIM_KEY });
  const vc = new ViewConn(conn, null);
  assert.equal((await vc.ask(line(await keyLine(key, conn.handshakeHash)))).status, 200);
  assert.equal((await vc.get('/rooms')).status, 200);
  vc.close();
  claimed = { key, passkey: passkey.privateKey };
});

// The page key the claim test admitted, which the finishing test signs in with, and the passkey.
let claimed = null;

// A page that lost the account service's answer to the claim finishes it from a signed-in session:
// it reads the machine's chain, which carries no operator's certificates, asks the account service
// for a challenge, has the passkey sign it on the page's own origin, as navigator.credentials.get
// does there, and sends the chains with the assertion. The account service takes both only from the
// machine's own page, which this test's fetch names as a browser on that page would.
test('a page whose claim\'s answer was lost finishes it from a signed-in session', claimEnv, async () => {
  assert.ok(claimed, 'the claim test ran first');
  const conn = await openMachine({ direct: env.COGMER_TEST_CLAIM_DIRECT, key: env.COGMER_TEST_CLAIM_KEY });
  const vc = new ViewConn(conn, null);
  assert.equal((await vc.ask(line(await keyLine(claimed.key, conn.handshakeHash)))).status, 200);
  const r = await vc.get('/hosted/chain');
  assert.equal(r.status, 200);
  const read = JSON.parse(dec.decode(r.body));
  vc.close();
  assert.equal(read.hosted, false);
  assert.ok(read.chain && read.custody && read.credential === 'Y3JlZA', JSON.stringify(read));

  const page = env.COGMER_TEST_CLAIM_PAGE;
  const onPage = (url, init) => fetch(url, { ...init, headers: { ...init.headers, Origin: page } });
  const onPasskey = async (challenge, rpId, credential) => {
    assert.deepEqual([rpId, credential], ['example.test', 'Y3JlZA']);
    const { mode, ...a } = await softAssert(unb64u(challenge), claimed.passkey, page);
    return a;
  };
  await assert.rejects(finishClaim(env.COGMER_TEST_ACCOUNT, read, { assert: onPasskey }), /own page/);
  assert.deepEqual(await finishClaim(env.COGMER_TEST_ACCOUNT, read, { fetchImpl: onPage, assert: onPasskey }), { status: 'claimed' });
  await assert.rejects(finishClaim(env.COGMER_TEST_ACCOUNT, read, { fetchImpl: onPage, assert: onPasskey }), (err) => err instanceof CertifiedError);
});

test('a room a colleague offers is joined from Claude with the line filled in, and the line beside it', (t) => {
  const before = Object.getOwnPropertyDescriptor(globalThis, 'document');
  t.after(() => { if (before) Object.defineProperty(globalThis, 'document', before); else delete globalThis.document; });
  globalThis.document = { createElement: (tag) => ({ tag, style: {}, children: [], append(...n) { this.children.push(...n); } }) };
  const line = '/cogmer:room-join misty canyon';
  const [buttons, copy] = joinInClaude(line);
  const [code, cowork] = buttons.children;
  assert.equal(code.href, 'https://claude.ai/code/new?q=' + encodeURIComponent(line));
  assert.equal(cowork.href, 'claude://cowork/new?q=' + encodeURIComponent(line));
  assert.equal(copy.tag, 'pre');
  assert.equal(copy.textContent, line);
});
