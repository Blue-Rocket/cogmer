// Tests of the page's relay client, run with `node --test web/view/relay-client.test.mjs`. The test
// that reads a room needs a relay and a machine serving the page's lines, which
// TestThePagesRelayClientReadsTheRoomInNode in cmd/cogmer/noise_test.go starts and names in the
// environment, and it skips without them.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { x25519FromEd25519, fromBase64url, dialURL, dial, supported } from './relay-client.js';

const hex = s => Uint8Array.from(s.match(/../g), b => parseInt(b, 16));

// RFC 8032's first Ed25519 key, and the X25519 public key of SHA-512 of its seed, computed with
// another library's X25519 from the private scalar rather than with this formula.
test('the X25519 form of a machine key is the one its seed gives', () => {
  const ed = hex('d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a');
  assert.deepEqual(x25519FromEd25519(ed), hex('d85e07ec22b0ad881537c2f44d662d1a143cf830c57aca4305d85c7a90f6b62e'));
  assert.throws(() => x25519FromEd25519(new Uint8Array(31)));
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
  await conn.write(enc.encode('/snapshot?room=' + encodeURIComponent(env.COGMER_TEST_ROOM) + '\n'));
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
