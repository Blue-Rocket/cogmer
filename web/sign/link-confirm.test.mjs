// Tests of how a link's page reads a link and what it fills in, run with `node --test` by
// TestTheLinksPageReadsALink in cmd/cogmer/linkinvite_test.go, which passes the
// links a daemon made in the environment.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { runsLine } from './hosting.js';
import { readLink, question, hostLine, askOrder, openedAt, confirmation, checkAcceptance, checkAdmission, approvedInvitation, approvalIsUsers, approvedRecord, signedBy } from './link-confirm.js';

const env = process.env;
const frag = (u) => u.slice(u.indexOf('#') + 1);

test('the page reads the invitation and the reply a daemon made', () => {
  const inv = readLink(frag(env.COGMER_TEST_INVITATION));
  assert.equal(inv.kind, 'i');
  assert.equal(inv.roomName, env.COGMER_TEST_ROOM);
  assert.equal(question(inv), 'Join ' + env.COGMER_TEST_ROOM + ' from ' + (env.COGMER_TEST_NAME ? '\u201c' + env.COGMER_TEST_NAME + '\u201d' : 'a colleague') + '?');
  assert.ok(Date.now() - inv.made < 60000);
  const reply = readLink(frag(env.COGMER_TEST_REPLY));
  assert.equal(reply.kind, 'r');
  assert.equal(reply.invitation, inv.invitation);
  for (const bad of ['', 'not-base64!', btoa('{"k":"x"}'), 'e'.repeat(3000)]) {
    assert.throws(() => readLink(bad), Error, bad);
  }
});

test('the signing page signs with a first run only the acceptance of an invitation', () => {
  const f = frag(env.COGMER_TEST_INVITATION);
  assert.deepEqual(checkAcceptance(confirmation('i', f, '')), confirmation('i', f, ''));
  assert.equal(confirmation('i', f, '').scheme, 25);
  assert.equal(confirmation('i', f, '').at, undefined);
  for (const [why, r] of [
    ['a reply', confirmation('r', f, '')],
    ['one with a challenge', confirmation('i', f, 'c')],
    ['one with a time', Object.assign(confirmation('i', f, ''), { at: 1767000000 })],
    ['one signed already', Object.assign(confirmation('i', f, ''), { assertion: {} })],
    ['another scheme', Object.assign(confirmation('i', f, ''), { scheme: 8 })],
    ['another link\u2019s hash', Object.assign(confirmation('i', f, ''), { linkHash: 'aGFzaA' })],
    ['another sender', Object.assign(confirmation('i', f, ''), { subject: 'p256:other@example.test' })],
    ['no link', Object.assign(confirmation('i', f, ''), { link: 'garbage' })],
  ]) {
    assert.throws(() => checkAcceptance(r), Error, why);
  }
});

test('the page asks the machine a reply names first, when the browser remembers it', () => {
  const reply = readLink(frag(env.COGMER_TEST_REPLY));
  const inv = readLink(frag(env.COGMER_TEST_INVITATION));
  const others = ['ed25519:a', 'ed25519:b', 'ed25519:c', 'ed25519:d', 'ed25519:e'];
  assert.deepEqual(askOrder(others, reply), ['ed25519:e', 'ed25519:d', 'ed25519:c', 'ed25519:b']);
  assert.deepEqual(askOrder([reply.machine, ...others], reply), [reply.machine, 'ed25519:e', 'ed25519:d', 'ed25519:c', 'ed25519:b']);
  assert.deepEqual(askOrder([...others, inv.machine], inv), [inv.machine, 'ed25519:e', 'ed25519:d', 'ed25519:c']);
});

test('the page asks the machine that opened an invitation first, only when the browser remembers it', () => {
  const inv = readLink(frag(env.COGMER_TEST_INVITATION));
  const reply = readLink(frag(env.COGMER_TEST_REPLY));
  const others = ['ed25519:a', 'ed25519:b', 'ed25519:c', 'ed25519:d', 'ed25519:e'];
  assert.deepEqual(askOrder(others, inv, 4, 'ed25519:a'), ['ed25519:a', 'ed25519:e', 'ed25519:d', 'ed25519:c', 'ed25519:b']);
  assert.deepEqual(askOrder(others, inv, 4, 'ed25519:z'), ['ed25519:e', 'ed25519:d', 'ed25519:c', 'ed25519:b']);
  assert.deepEqual(askOrder([reply.machine, ...others], reply, 4, 'ed25519:a'), [reply.machine, 'ed25519:e', 'ed25519:d', 'ed25519:c', 'ed25519:b']);
  const f = frag(env.COGMER_TEST_INVITATION);
  assert.deepEqual(openedAt(f), { fragment: f, opener: '' });
  assert.deepEqual(openedAt(f + '&machine=' + encodeURIComponent('ed25519:a')), { fragment: f, opener: 'ed25519:a' });
  assert.deepEqual(openedAt(f + '&machine=other:a'), { fragment: f, opener: '' });
  assert.equal(readLink(openedAt(f + '&machine=ed25519%3Aa').fragment).invitation, inv.invitation);
});

// An invitation's page shows one line of where the inviting user's machine runs, from the records the
// invitation carries, which the page verifies itself, and reads no link that names a host of its own
// (D-469, an invitation link says when the inviting user's machine is hosted, and the colleague is told
// before accepting; D-506, a colleague is shown where a newcomer's machine runs before admitting them).
test('an invitation\u2019s page shows the line its own records verify, and only that', async () => {
  const plain = readLink(frag(env.COGMER_TEST_INVITATION));
  assert.equal(await runsLine(plain.sender, plain.runs), 'Self-hosted');
  const hosted = readLink(frag(env.COGMER_TEST_HOSTED_INVITATION));
  // A record the passkey signed saying the machine is hosted, with no operator's certificate, names no
  // host, since every colleague's daemon refuses that machine (D-412).
  assert.equal(await runsLine(hosted.sender, hosted.runs), 'Host unknown');
  // A record altered after the passkey signed it, one of another user's, and none at all are each shown
  // as unknown.
  const altered = JSON.parse(JSON.stringify(hosted.runs));
  altered.c.where = 'controlled';
  assert.equal(await runsLine(hosted.sender, altered), 'Host unknown');
  assert.equal(await runsLine(env.COGMER_TEST_OTHER, hosted.runs), 'Host unknown');
  assert.equal(await runsLine(plain.sender, null), 'Host unknown');
  const unsigned = JSON.parse(JSON.stringify(plain.runs));
  unsigned.c.signature = unsigned.c.signature.slice(0, -4) + 'AAAA';
  assert.equal(await runsLine(plain.sender, unsigned), 'Host unknown');
  // A certificate that does not verify makes the line unknown whatever the custody record says.
  assert.equal(await runsLine(plain.sender, { ...plain.runs, o: { operator: { scheme: 1, domain: 'evil.example' }, machine: { scheme: 1, machine: plain.runs.c.machine, publicName: 'x.evil.example' } } }), 'Host unknown');
  // A link naming a host of its own is no link the page reads.
  const p = JSON.parse(Buffer.from(frag(env.COGMER_TEST_HOSTED_INVITATION), 'base64url').toString());
  const enc = (o) => Buffer.from(JSON.stringify(o)).toString('base64url');
  for (const h of [env.COGMER_TEST_HOST, 'evil.example', 7, null]) {
    assert.throws(() => readLink(enc(Object.assign({}, p, { h }))), Error, String(h));
  }
});

test('a confirmation names the link by its sender and its hash, as the machine computes them', () => {
  const f = frag(env.COGMER_TEST_REPLY);
  const r = confirmation('r', f, 'Yw', 1767000000000);
  assert.equal(r.at, 1767000000);
  assert.equal(r.subject, env.COGMER_TEST_REPLY_SENDER);
  assert.equal(r.linkHash, env.COGMER_TEST_REPLY_HASH);
  assert.equal(r.roomHash, env.COGMER_TEST_REPLY_ROOMHASH);
  assert.equal(r.challenge, 'Yw');
  assert.equal(question(readLink(f)).endsWith(' to ' + env.COGMER_TEST_ROOM + '?'), true);
});

test('the page signs a reply only for a challenge that commits to adding its sender to the room it names', async () => {
  const link = readLink(frag(env.COGMER_TEST_REPLY));
  const a = JSON.parse(env.COGMER_TEST_ADMISSION);
  const answer = { user: a.user, challenge: a.challenge, admission: { lifts: a.lifts, nonce: a.nonce } };
  await checkAdmission(answer, link, a.user);
  for (const [why, bad] of [
    ['another room', Object.assign({}, answer, { challenge: a.elsewhere })],
    ['half the hash', Object.assign({}, answer, { challenge: a.partial })],
    ['other lifts', Object.assign({}, answer, { admission: { lifts: [], nonce: a.nonce } })],
    ['another user', Object.assign({}, answer, { user: 'p256:other@example.test' })],
    ['no random value', Object.assign({}, answer, { admission: { lifts: a.lifts, nonce: '' } })],
  ]) {
    await assert.rejects(() => checkAdmission(bad, link, a.user), Error, why);
  }
  // A machine that gives no change to check yet a challenge shaped like one that commits to a change is
  // refused, since that challenge could commit to admitting the colleague to any room; an ordinary
  // challenge with no change, for a room whose guest list is not kept as events, is signed.
  await assert.rejects(() => checkAdmission({ user: a.user, challenge: a.elsewhere }, link, a.user), Error, 'a commit with no change');
  await checkAdmission({ user: a.user, challenge: 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA' }, link, a.user);
  // A machine that answers for a user other than the one this browser remembers is refused, whatever
  // it commits to.
  await assert.rejects(() => checkAdmission(answer, link, env.COGMER_TEST_OTHER), Error, 'a user the browser does not remember');
});

test('the page asks nothing of a link whose invitation the inviting user\u2019s passkey did not approve for the room it names', async () => {
  const enc = (o) => btoa(JSON.stringify(o)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const dec = (f) => JSON.parse(new TextDecoder().decode(Uint8Array.from(atob(f.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0))));
  const inviter = env.COGMER_TEST_INVITER;
  const inv = frag(env.COGMER_TEST_INVITATION), reply = frag(env.COGMER_TEST_REPLY);
  assert.equal(await approvedInvitation(readLink(inv), readLink(inv).sender), true);
  assert.equal(await approvedInvitation(readLink(reply), inviter), true);
  // A reply that names one of the user's rooms under another room's name, or the same name for another
  // room, or answers an invitation made at another time, is not the invitation the passkey approved.
  for (const [why, change] of [
    ['a swapped name', { n: 'another-room' }],
    ['another room under the same name', { r: 'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8' }],
    ['another time', { t: dec(reply).t + 1 }],
    ['another invitation', { i: 'b3RoZXItaW52aXRhdGlvbg' }],
    ['another digest of what was shown', { s: 'c2hvd24' }],
  ]) {
    assert.equal(await approvedInvitation(readLink(enc(Object.assign(dec(reply), change))), inviter), false, why);
    assert.equal(await approvedInvitation(readLink(enc(Object.assign(dec(inv), change))), readLink(inv).sender), false, why);
  }
  // A reply checked against a user other than the one whose passkey approved the invitation is refused.
  assert.equal(await approvedInvitation(readLink(reply), env.COGMER_TEST_OTHER), false);
  assert.equal(await approvedInvitation(readLink(reply), ''), false);
  // A link with no approval is no link the page reads.
  for (const key of ['a', 's', 't']) {
    const p = dec(reply);
    delete p[key];
    assert.throws(() => readLink(enc(p)), Error, key);
  }
});

test('the page hands a confirmation only to a machine of the user whose passkey signed it', async () => {
  const signed = JSON.parse(env.COGMER_TEST_SIGNED);
  assert.equal(await signedBy(signed, env.COGMER_TEST_INVITER), true);
  assert.equal(await signedBy(signed, env.COGMER_TEST_OTHER), false);
  assert.equal(await signedBy(Object.assign({}, signed, { challenge: 'b3RoZXI' }), env.COGMER_TEST_INVITER), false);
});

test('the page tells a reply to the user\u2019s own invitation that names it otherwise from a reply to none of theirs', async () => {
  const enc = (o) => btoa(JSON.stringify(o)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const dec = (f) => JSON.parse(new TextDecoder().decode(Uint8Array.from(atob(f.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0))));
  const inviter = env.COGMER_TEST_INVITER, other = env.COGMER_TEST_OTHER;
  const swapped = readLink(enc(Object.assign(dec(frag(env.COGMER_TEST_REPLY)), { n: 'another-room' })));
  assert.equal(await approvalIsUsers(swapped, inviter), true);
  assert.equal(await approvalIsUsers(swapped, other), false);
  // The record a machine gives names the room the user approved only when it is the one the passkey
  // signed, what the signing page showed beside it included.
  const rec = JSON.parse(env.COGMER_TEST_APPROVED);
  assert.equal(await approvedRecord(rec, swapped, inviter), true);
  for (const [why, change] of [['another name', { roomName: 'another-room' }], ['another room', { room: 'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8' }],
    ['a name a colleague chose', { theirs: !rec.theirs }], ['another label', { label: 'Mallory' }], ['no salt', { salt: '' }], ['another user', { user: other }]]) {
    assert.equal(await approvedRecord(Object.assign({}, rec, change), swapped, inviter), false, why);
  }
});

// The reply's page shows the line its machine gave of where the colleague's machine runs, and
// "Host unknown" for an answer with no line of that form, and reads no reply that names a host itself,
// since a reply says where its sender's machine runs only by records the inviting user's machine
// verifies (D-506, a colleague is shown where a newcomer's machine runs before admitting them).
test('the reply\u2019s page shows one line of where the colleague\u2019s machine runs', () => {
  for (const line of ['Self-hosted', 'Host unknown', 'Hosted by example.test']) assert.equal(hostLine({ host: line }), line);
  for (const bad of [undefined, {}, { host: '' }, { host: 'Hosted by <b>x</b>' }, { host: 'Self-hosted, trust me' }, { host: 7 }]) {
    assert.equal(hostLine(bad), 'Host unknown', JSON.stringify(bad));
  }
  const reply = JSON.parse(Buffer.from(frag(env.COGMER_TEST_REPLY), 'base64url').toString());
  const domain = reply.p.split('#')[0].split('@')[1];
  assert.throws(() => readLink(Buffer.from(JSON.stringify({ ...reply, h: domain })).toString('base64url')), Error);
});
