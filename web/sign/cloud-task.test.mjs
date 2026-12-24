// Tests of which passkey a cloud task's page names when the user's passkey approves the task, run
// with `node --test` by TestTheCloudTasksPageNamesNoPasskeyThatDidNotAnswerInNode in
// cmd/cogmer/cloudtask_test.go. Each test gives signTask a stand-in for the browser's storage, holding
// what the test says the browser remembers, and a stand-in for the passkey that records the
// credential each request names.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { signTask, sendTask, keptApproval } from './cloud-task.js';

const record = { scheme: 8, session: 'task-key', expires: new Date(Date.now() + 3600e3).toISOString() };
const user = 'p256:Ag@example.test';

// browser stands in for this browser's storage at the domain, remembering remembered.
function browser(remembered) {
  const store = new Map();
  if (remembered) store.set('cogmer.known', JSON.stringify(remembered));
  globalThis.localStorage = {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: (k) => store.delete(k),
  };
  return { kept: () => JSON.parse(store.get('cogmer.known') || 'null') };
}

// passkey stands in for the browser's passkey request: each call records the credential it names and
// ends as answers says, in turn.
function passkey(...answers) {
  const named = [];
  const assert = async (challenge, site, credential) => {
    named.push(credential || '');
    const a = answers[named.length - 1];
    if (a === 'cancel') throw Object.assign(new Error('The operation either timed out or was not allowed.'), { name: 'NotAllowedError' });
    return { credential: a, assertion: { authenticatorData: 'AA', clientDataJSON: 'AA', signature: 'AA' } };
  };
  return { assert, named };
}

test('a remembered passkey that does not answer is named no more, and the next press names none and is answered', async () => {
  const b = browser({ user, credential: 'old', machines: ['laptop'] });
  const p = passkey('cancel', 'phone');
  const ask = {};
  const failed = await signTask(record, 'example.test', ask, p.assert).then(() => null, (e) => e);
  assert.ok(failed && failed.unanswered, 'the failure says the passkey named did not answer');
  assert.equal(failed.name, 'NotAllowedError');
  // The browser keeps the user, the credential and the machines, and stops naming the credential.
  assert.deepEqual(b.kept(), { user, credential: 'old', machines: ['laptop'], unanswered: 'old' });
  const signed = await signTask(record, 'example.test', ask, p.assert);
  assert.deepEqual(p.named, ['old', '']);
  assert.equal(signed.credential, 'phone');
  assert.deepEqual(signed.machines, ['laptop']);
});

test('a page opened again after a remembered passkey did not answer names none', async () => {
  browser({ user, credential: 'old', machines: [], unanswered: 'old' });
  const p = passkey('phone');
  await signTask(record, 'example.test', {}, p.assert);
  assert.deepEqual(p.named, ['']);
});

test('a passkey the task names that does not answer is not forgotten by the browser, and the next press names none', async () => {
  const b = browser({ user, credential: 'mine', machines: [] });
  const p = passkey('cancel', 'phone');
  const ask = { user, credential: 'tasks' };
  const failed = await signTask(record, 'example.test', ask, p.assert).then(() => null, (e) => e);
  assert.ok(failed && failed.unanswered);
  assert.deepEqual(b.kept(), { user, credential: 'mine', machines: [] });
  await signTask(record, 'example.test', ask, p.assert);
  assert.deepEqual(p.named, ['tasks', '']);
});

test('a request that named no passkey and fails says nothing of a passkey that did not answer', async () => {
  browser(null);
  const p = passkey('cancel');
  const failed = await signTask(record, 'example.test', {}, p.assert).then(() => null, (e) => e);
  assert.equal(failed.name, 'NotAllowedError');
  assert.equal(failed.unanswered, undefined);
  assert.deepEqual(p.named, ['']);
});

test('a remembered passkey that answers is named as before', async () => {
  browser({ user, credential: 'mine', machines: [] });
  const p = passkey('mine');
  await signTask(record, 'example.test', {}, p.assert);
  assert.deepEqual(p.named, ['mine']);
});

test('the passkey that answered is remembered and named again once the task takes the approval', async () => {
  const b = browser({ user, credential: 'old', machines: ['laptop'], unanswered: 'old' });
  const p = passkey('phone', 'phone');
  const signed = await signTask(record, 'example.test', {}, p.assert);
  const post = async () => ({ status: 200, body: new TextEncoder().encode(JSON.stringify({ user, signedIn: false })) });
  await sendTask(post, signed);
  assert.deepEqual(b.kept(), { user, credential: 'phone', machines: ['laptop'] });
  await signTask(record, 'example.test', {}, p.assert);
  assert.deepEqual(p.named, ['', 'phone']);
});

test('an approval the first run kept applies to the task whatever expiry the task names now, while its own runs', () => {
  const now = Date.now();
  const asked = { scheme: 8, session: 'task-key', expires: new Date(now + 72 * 3600e3 + 5000).toISOString(), founds: 'nonce' };
  const kept = (fields) => ({ record: Object.assign({ scheme: 8, session: 'task-key', expires: new Date(now + 72 * 3600e3).toISOString(), founds: 'nonce', assertion: {} }, fields) });
  assert.ok(keptApproval(kept({}), asked, now), 'an approval whose expiry differs from the one asked for now applies');
  assert.equal(keptApproval(kept({ session: 'another-task' }), asked, now), null);
  assert.equal(keptApproval(kept({ founds: 'another-nonce' }), asked, now), null);
  assert.equal(keptApproval(kept({ founds: undefined, room: 'a-room' }), asked, now), null);
  assert.equal(keptApproval(kept({ expires: new Date(now - 1000).toISOString() }), asked, now), null, 'an approval that has run out does not apply');
  assert.equal(keptApproval(kept({ expires: new Date(now + 74 * 3600e3).toISOString() }), asked, now), null, 'an approval further away than a certificate runs does not apply');
  assert.equal(keptApproval(kept({ assertion: undefined }), asked, now), null, 'a record nobody signed is no approval');
  assert.equal(keptApproval(null, asked, now), null);
});
