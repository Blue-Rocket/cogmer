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
} from './session.js';
import { recordHash, unb64u } from './record.js';
import { mine, begin, compare, confirm } from './pairing.js';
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
  const record = signInRecord({ user: 'p256:u', machine: 'm', challenge: 'c' }, 'https://abc.cogmer.ai', { publicKey: 'K' });
  assert.deepEqual(record, { scheme: 5, user: 'p256:u', machine: 'm', page: 'https://abc.cogmer.ai', pageKey: 'K', challenge: 'c' });
  const u = new URL(signURL('https://cogmer.ai/sign/', record, 'cred', 'https://abc.cogmer.ai/'));
  const p = new URLSearchParams(u.hash.slice(1));
  assert.equal(u.origin + u.pathname, 'https://cogmer.ai/sign/');
  assert.equal(p.get('mode'), 'sign');
  assert.equal(p.get('id'), 'cred');
  assert.equal(p.get('return'), 'https://abc.cogmer.ai/');
  assert.deepEqual(JSON.parse(dec.decode(unb64u(p.get('record')))), record);
});

test('a page claims a new machine with the token and its key, and sends the account service the token, the chains and the credential', async () => {
  const k = await makePageKey();
  const hash = crypto.getRandomValues(new Uint8Array(32));
  const l = await claimLine('tok', 'https://abc.cogmer.ai', k, hash);
  assert.ok(l.startsWith('claim '));
  const c = JSON.parse(l.slice(6));
  assert.deepEqual(Object.keys(c).sort(), ['claim', 'page', 'pageKey', 'proof']);
  assert.deepEqual([c.claim, c.page, c.pageKey], ['tok', 'https://abc.cogmer.ai', k.publicKey]);
  assert.equal(c.proof.length, 86);

  const u = new URL(createURL('https://cogmer.ai/sign/', 'Ann', 'https://abc.cogmer.ai/'));
  const p = new URLSearchParams(u.hash.slice(1));
  assert.deepEqual([p.get('mode'), p.get('name'), p.get('return')], ['create', 'Ann', 'https://abc.cogmer.ai/']);

  const sent = [];
  const ok = (url, init) => { sent.push([url, init.method, init.credentials, JSON.parse(init.body)]); return Promise.resolve({ ok: true, status: 200, json: async () => ({ status: 'claimed' }) }); };
  // What the machine answers once the identity is made, of which the account service is sent all
  // but the status and the user.
  const made = { status: 'created', user: 'p256:u', chain: { shared: {} }, sharedChain: [{ version: 1 }], credential: 'Y3JlZA' };
  assert.deepEqual(await claimMachine('https://account.cogmer.ai/', 'tok', made, ok), { status: 'claimed' });
  assert.deepEqual(sent, [['https://account.cogmer.ai/api/claim', 'POST', 'omit',
    { claim: 'tok', chain: { shared: {} }, sharedChain: [{ version: 1 }], credential: 'Y3JlZA' }]]);
  const no = () => Promise.resolve({ ok: false, status: 403, json: async () => ({ error: 'that claim was used' }) });
  await assert.rejects(claimMachine('https://account.cogmer.ai', 'tok', made, no), /that claim was used/);
});

test('a page finishes a claim with the machine\'s chains and an assertion over the account service\'s challenge', async () => {
  assert.deepEqual([ACCOUNT_CLAIM_BEGIN, ACCOUNT_CLAIM_PASSKEY], ['/api/claim/begin', '/api/claim/passkey']);
  const read = { hosted: false, user: 'p256:u', chain: { shared: {} }, sharedChain: [{ version: 1 }], credential: 'Y3JlZA' };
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
      { chain: { shared: {} }, sharedChain: [{ version: 1 }], credential: 'Y3JlZA', assertion: { authenticatorData: 'A', clientDataJSON: 'C', signature: 'S' } }],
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

// The page's own script runs in a browser, so here it runs with as much of one as it touches while it
// loads: it reads the machine and the room from the address, keeps the machine, and defines the view
// object the view's script reads.
test('the hosted page reads its address and defines the view the view script reads', async () => {
  const listeners = {};
  const element = () => ({
    style: {}, hidden: false, append() {}, appendChild() {}, addEventListener() {}, set textContent(v) {},
  });
  const kept = {};
  const storage = { getItem: (k) => kept[k] ?? null, setItem: (k, v) => { kept[k] = String(v); }, removeItem: (k) => { delete kept[k]; } };
  Object.assign(globalThis, {
    location: { hash: '#m=machine-key&r=misty-canyon', pathname: '/', origin: 'https://abc.cogmer.ai', host: 'abc.cogmer.ai' },
    history: { replaceState() {} },
    localStorage: storage,
    sessionStorage: storage,
    document: { hidden: false, createElement: element, addEventListener: (ev, f) => { (listeners[ev] ||= []).push(f); } },
    addEventListener() {},
  });
  await import('./hosted.js');
  assert.equal(window.cogmerView.room, 'misty-canyon');
  assert.equal(typeof window.cogmerView.stream, 'function');
  assert.equal(typeof window.cogmerView.post, 'function');
  assert.equal(window.cogmerView.roomHref('a b'), '/#m=machine-key&r=a+b');
  assert.equal(kept['cogmer.machine'], 'machine-key');
});

// ---- against a hosted daemon ----------------------------------------------------------------

const env = process.env;
const live = { skip: !env.COGMER_TEST_RELAY && 'no hosted machine named' };

// softPasskey signs as navigator.credentials.get does on the signing page at https://cogmer.ai, with a
// P-256 key the test was given: over the authenticator data and the SHA-256 of the client data.
async function softAssert(challenge, passkey, origin = 'https://cogmer.ai') {
  const key = passkey || await subtle.importKey('pkcs8', unb64u(env.COGMER_TEST_PASSKEY), { name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign']);
  const site = new Uint8Array(await subtle.digest('SHA-256', enc.encode('cogmer.ai')));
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

test('a page signs in with the passkey, reads the room, acts, and signs in again with its key', live, async () => {
  await wake(env.COGMER_TEST_WAKE, env.COGMER_TEST_KEY);
  const key = await makePageKey();
  const asked = new ViewConn(await openMachine({ direct: env.COGMER_TEST_DIRECT, relay: env.COGMER_TEST_RELAY, key: env.COGMER_TEST_KEY }), null);
  const ch = await asked.ask(line('challenge'));
  assert.equal(ch.status, 200);
  asked.close();
  const challenge = JSON.parse(dec.decode(ch.body));
  const record = signInRecord(challenge, 'https://abc.cogmer.ai', key);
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
    const r = await vc.ask(line(await claimLine(token, 'https://abc.cogmer.ai', key, conn.handshakeHash)));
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
  // What the signing page does in mode=create: the authenticator makes a P-256 key and the page
  // hands back its credential and public key.
  const passkey = await subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign']);
  const spki = new Uint8Array(await subtle.exportKey('spki', passkey.publicKey));
  const sign = await claimStep(token, key, '/identity/passkey/created', { id: 'Y3JlZA', publicKey: b64u(spki) });
  assert.equal(sign.status, 'sign', JSON.stringify(sign));
  const signed = await softAssert(await recordHash(sign.record), passkey.privateKey);
  const done = await claimStep(token, key, '/identity/passkey/signed', { id: 'Y3JlZA', ...signed });
  assert.equal(done.status, 'created', JSON.stringify(done));
  assert.ok(done.chain && done.chain.shared && done.chain.machine);
  assert.ok(done.sharedChain.length > 0 && done.credential === 'Y3JlZA', JSON.stringify(done));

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
  assert.ok(read.chain && read.sharedChain.length > 0 && read.credential === 'Y3JlZA', JSON.stringify(read));

  const page = env.COGMER_TEST_CLAIM_PAGE;
  const onPage = (url, init) => fetch(url, { ...init, headers: { ...init.headers, Origin: page } });
  const onPasskey = async (challenge, rpId, credential) => {
    assert.deepEqual([rpId, credential], ['cogmer.ai', 'Y3JlZA']);
    const { mode, ...a } = await softAssert(unb64u(challenge), claimed.passkey, page);
    return a;
  };
  await assert.rejects(finishClaim(env.COGMER_TEST_ACCOUNT, read, { assert: onPasskey }), /own page/);
  assert.deepEqual(await finishClaim(env.COGMER_TEST_ACCOUNT, read, { fetchImpl: onPage, assert: onPasskey }), { status: 'claimed' });
  await assert.rejects(finishClaim(env.COGMER_TEST_ACCOUNT, read, { fetchImpl: onPage, assert: onPasskey }), (err) => err instanceof CertifiedError);
});
