// Tests of how a link's page reads a link and what it fills in, run with `node --test` by
// TestTheLinksPageReadsALink in cmd/cogmer/linkinvite_test.go, which passes the
// links a daemon made in the environment.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readLink, question, askOrder, openedAt, confirmation, checkAcceptance } from './link-confirm.js';

const env = process.env;
const frag = (u) => u.slice(u.indexOf('#') + 1);

test('the page reads the invitation and the reply a daemon made', () => {
  const inv = readLink(frag(env.COGMER_TEST_INVITATION));
  assert.equal(inv.kind, 'i');
  assert.equal(inv.roomName, env.COGMER_TEST_ROOM);
  assert.equal(question(inv), 'Join ' + env.COGMER_TEST_ROOM + ' from ' + env.COGMER_TEST_FROM + '?');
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
  assert.deepEqual(checkAcceptance(confirmation('i', f, '')), { scheme: 11, kind: 'i', link: f });
  for (const [why, r] of [
    ['a reply', confirmation('r', f, '')],
    ['one with a challenge', confirmation('i', f, 'c')],
    ['one signed already', Object.assign(confirmation('i', f, ''), { assertion: {} })],
    ['another scheme', Object.assign(confirmation('i', f, ''), { scheme: 8 })],
    ['no link', confirmation('i', 'garbage', '')],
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
