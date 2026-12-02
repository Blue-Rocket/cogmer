// Tests of how a page reads a room another machine of the user's holds, run with
// `node --test web/view/elsewhere.test.mjs`. They need a relay, a machine that holds the room and a
// daemon of the page's machine, which TestThePageReadsARoomHeldElsewhereInNode in
// cmd/cogmer/readelsewhere_test.go starts and names in the environment, and they skip without them.
import { test } from 'node:test';
import assert from 'node:assert/strict';

globalThis.window = globalThis;
await import('./poll.js');
const { openElsewhere, elsewhereReader } = await import('./elsewhere.js');

const env = process.env;
const live = env.COGMER_TEST_RELAY && env.COGMER_TEST_PAGE ? {} : { skip: 'needs the relay and daemons the Go test starts' };

async function roomEntry() {
  const list = await (await fetch(env.COGMER_TEST_PAGE + '/rooms')).json();
  return list.find((r) => r.name === env.COGMER_TEST_ROOM);
}

function sign(body) {
  return fetch(env.COGMER_TEST_PAGE + '/room/read', {
    method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Cogmer': '1' }, body: JSON.stringify(body),
  }).then((r) => r.json());
}

test('the page reads the room from the machine that holds it, with a request its own machine signs', live, async () => {
  const room = await roomEntry();
  assert.ok(room && room.elsewhere, 'the page\'s machine lists the room as held elsewhere');
  let from = null;
  const request = elsewhereReader(room, { relay: env.COGMER_TEST_RELAY, sign, opened(m) { from = m; } });
  const r = await request('/snapshot?room=' + encodeURIComponent(room.name));
  assert.equal(r.status, 200);
  assert.ok(new TextDecoder().decode(r.body).includes(env.COGMER_TEST_TEXT));
  assert.equal(from.key, room.machines.find((m) => !m.here).key);
  const other = await request('/rooms');
  assert.notEqual(other.status, 200, 'a session that reads one room answers nothing else');
  request.close();
});

test('a page whose machine signs nothing says why for each machine it tried', live, async () => {
  const room = await roomEntry();
  await assert.rejects(
    openElsewhere(room, { relay: env.COGMER_TEST_RELAY, sign: async () => ({ error: 'refused here' }) }),
    (err) => err.message.includes('refused here') && err.message.startsWith('your '),
  );
});
