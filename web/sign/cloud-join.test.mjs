// Tests of the page of a passkey user's cloud session, run with `node --test` in a directory
// scripts/build-sign.sh built, so that they run the page's own files. The test that reaches a session
// needs a passkey user's cloud session serving its page through a relay, which
// TestTheCloudSessionsPageSignsItsJoiningInNode in cmd/cogmer/cloudjoin_test.go starts and names in
// the environment, and it skips without one.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { dial } from './relay-client.js';
import { askJoin, checkAsk, shown, signJoin, sendJoin } from './cloud-join.js';
import { b64u, unb64u } from './record.js';
import { keyIn, askChallenge, signIn } from './cloud-signin.js';
import { makePageKey } from './session.js';

globalThis.window = globalThis;
await import('./poll.js');
const { ViewConn } = window.cogmerPoll;
const enc = new TextEncoder();
const subtle = globalThis.crypto.subtle;

test('the page signs only a join record for a user of its own site and the room the session names', () => {
  const record = { scheme: 7, user: 'p256:u@example.test', session: 's', room: 'r1' };
  assert.deepEqual(checkAsk({ room: 'r1', record }, 'example.test'), record);
  for (const [why, ask] of [
    ['another scheme', { room: 'r1', record: { ...record, scheme: 6 } }],
    ['a user of another domain', { room: 'r1', record: { ...record, user: 'p256:u@other.test' } }],
    ['a user whose domain only ends with the site', { room: 'r1', record: { ...record, user: 'p256:u@evilexample.test' } }],
    ['another room than the one named', { room: 'r2', record }],
    ['a record signed already', { room: 'r1', record: { ...record, assertion: {} } }],
    ['no record', { room: 'r1' }],
  ]) {
    assert.throws(() => checkAsk(ask, 'example.test'), Error, why);
  }
});

const env = process.env;
const live = { skip: !env.COGMER_TEST_RELAY && 'no cloud session named' };

// softAssert signs as navigator.credentials.get does on a page at origin, with the P-256 key the test
// was given: over the authenticator data and the SHA-256 of the client data.
async function softAssert(challenge, site, origin = 'https://sign.' + site) {
  const key = await subtle.importKey('pkcs8', unb64u(env.COGMER_TEST_PASSKEY), { name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign']);
  const authData = new Uint8Array(37);
  authData.set(new Uint8Array(await subtle.digest('SHA-256', enc.encode(site))));
  authData[32] = 0x05;
  const cdj = enc.encode(JSON.stringify({ type: 'webauthn.get', challenge: b64u(challenge), origin, crossOrigin: false }));
  const msg = new Uint8Array(69);
  msg.set(authData);
  msg.set(new Uint8Array(await subtle.digest('SHA-256', cdj)), 37);
  const raw = new Uint8Array(await subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, key, msg));
  return { authenticatorData: b64u(authData), clientDataJSON: b64u(cdj), signature: b64u(der(raw)) };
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
  const r = int(raw.slice(0, 32));
  const s = int(raw.slice(32));
  return Uint8Array.of(0x30, r.length + s.length, ...r, ...s);
}

test('the page reads the room, has the passkey sign the session joining it, and the session takes the record', live, async () => {
  const site = env.COGMER_TEST_SITE;
  const dialed = await dial(env.COGMER_TEST_RELAY, env.COGMER_TEST_KEY);
  const conn = new ViewConn(dialed, env.COGMER_TEST_TOKEN);
  const request = (path) => conn.get(path);
  const post = (path, body) => conn.post(path, body);
  // The token alone reads nothing, until the passkey signs the page in, which admits the page's key.
  assert.equal((await request('/rooms')).status, 401);
  const key = await makePageKey();
  assert.equal(await keyIn(post, key, dialed.handshakeHash), 401);
  await signIn(post, await askChallenge(request), key, dialed.handshakeHash, site, (c) => softAssert(c, site));
  assert.equal((await request('/rooms')).status, 200);

  const ask = await askJoin(request, env.COGMER_TEST_ROOM);
  assert.equal(ask.joined, false);
  const record = checkAsk(ask, site);
  const lines = await shown(ask, record);
  // The room is named on the card, and its identifier is among the technical rows (D-459, a signing
  // card names only what the user recognizes, with every key behind one closed control).
  assert.ok(lines.some(([k, v, technical]) => k === 'Room' && v === env.COGMER_TEST_ROOM && !technical), JSON.stringify(lines));
  assert.ok(lines.some(([k, v, technical]) => k === "Room's identifier" && v === ask.room && technical), JSON.stringify(lines));

  // An assertion made on a page of another origin under the site does not count for the user.
  const elsewhere = await signJoin(record, site, (c) => softAssert(c, site, 'https://page.' + site));
  await assert.rejects(sendJoin(post, elsewhere), /did not take the record/);

  await sendJoin(post, await signJoin(record, site, (c) => softAssert(c, site)));
  assert.equal((await askJoin(request, env.COGMER_TEST_ROOM)).joined, true);
  conn.close();
});
