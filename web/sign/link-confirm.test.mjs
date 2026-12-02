// Tests of how a link's page reads a link and what it fills in, run with `node --test` by
// TestTheLinksPageReadsALinkAndFillsInItsCommand in cmd/cogmer/linkinvite_test.go, which passes the
// links a daemon made in the environment.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readLink, question, command, claudeLinks, confirmation, checkAcceptance } from './link-confirm.js';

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

test('the buttons open Claude with the command filled in, escaped whole', () => {
  const line = command('i', env.COGMER_TEST_INVITATION);
  assert.equal(line, '/cogmer:room-join ' + env.COGMER_TEST_INVITATION);
  const { code, cowork } = claudeLinks(line);
  assert.equal(code, 'https://claude.ai/code/new?q=' + encodeURIComponent(line));
  assert.equal(cowork, 'claude://cowork/new?q=' + encodeURIComponent(line));
  assert.equal(new URL(code).searchParams.get('q'), line);
  assert.equal(command('r', 'x'), '/cogmer:peer-pair x');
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
