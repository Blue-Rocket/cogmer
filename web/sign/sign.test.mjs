// Tests of the signing page's way in for a machine with no user (D-426, the signing page asks
// whether the user is new to cogmer before it asks for a passkey), run with `node --test` by
// TestTheSigningPageAsksWhetherTheUserIsNewInNode in cmd/cogmer/signpage_test.go. Each test loads
// sign.js itself in a stand-in for the browser: a page whose elements keep their text, whether they
// are hidden and what a press runs, a passkey API that records each request, and storage that holds
// what the test says the browser remembers.
import { test } from 'node:test';
import assert from 'node:assert/strict';

const b64u = (s) => Buffer.from(s).toString('base64url');
const templates = b64u(JSON.stringify([
  { scheme: 2, version: 1, sharedKey: 'shared' },
  { scheme: 6, machine: 'machine', where: 'controlled' },
]));

function element() {
  return {
    textContent: '', hidden: false, onclick: null, innerHTML: '', className: '', type: '', value: '', id: '', next: [],
    after(...els) { this.next.push(...els); },
    append() {}, replaceChildren() {}, focus() {},
  };
}

// browser stands in for the signing page in a browser that remembers remembered, and whose passkey
// requests end as get and create say. It gives the page's buttons in order, each passkey request, and
// each passkey the page asks the browser to forget.
function browser({ remembered = null, get, create, ret = 'http://127.0.0.1:4782/identity' }) {
  const ids = {};
  const made = [];
  const calls = [];
  const forgotten = [];
  const store = new Map();
  if (remembered) store.set('cogmer.known', JSON.stringify(remembered));
  globalThis.document = {
    querySelectorAll: () => [],
    getElementById: (id) => (ids[id] ??= element()),
    createElement: () => { const e = element(); made.push(e); return e; },
  };
  globalThis.location = {
    hostname: 'sign.example.test', pathname: '/sign/',
    hash: '#' + new URLSearchParams({ mode: 'create', templates,
      return: ret }).toString(),
    assign: (u) => calls.push(['back', u]),
  };
  globalThis.history = { replaceState() {} };
  globalThis.localStorage = {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: (k) => store.delete(k),
  };
  Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { credentials: {
    get: async (o) => { calls.push(['get', o]); return get(o); },
    create: async (o) => { calls.push(['create', o]); return create(o); },
  } } });
  globalThis.PublicKeyCredential = { signalUnknownCredential: async (o) => { forgotten.push(o); } };
  const buttons = () => [ids.go, ...ids.go.next].filter((b) => !b.hidden);
  const press = async (label) => {
    const b = buttons().find((x) => x.textContent === label);
    assert.ok(b, `no button "${label}" among ${JSON.stringify(buttons().map((x) => x.textContent))}`);
    await b.onclick();
  };
  // tap presses a button without waiting for what it starts, for a press whose request waits on a
  // later press, as making a passkey waits on the press that signs with it.
  const tap = (label) => {
    const b = buttons().find((x) => x.textContent === label);
    assert.ok(b, `no button "${label}" among ${JSON.stringify(buttons().map((x) => x.textContent))}`);
    b.onclick();
  };
  // field is the input the page made with the id given, such as the name a new user is asked.
  const field = (id) => made.find((e) => e.id === id);
  return { ids, calls, forgotten, buttons, press, tap, field };
}

let loads = 0;
async function load(page) {
  await import(`./sign.js?load=${++loads}`);
  // The page's script finishes setting up its first choices before a person could press anything.
  await new Promise((r) => setTimeout(r, 0));
  return page;
}

// until waits for the page to finish what a press started, which can take a turn of the event loop
// for each hash it computes, and fails if what the test waits for never happens.
async function until(what, ok) {
  for (let i = 0; i < 200; i++) {
    if (ok()) return;
    await new Promise((r) => setTimeout(r, 5));
  }
  assert.fail(`the page never showed ${what}`);
}

// bound is a passkey the browser makes that cannot leave this computer: its authenticator data
// clears the backup-eligible flag and it names no transport but the computer's own.
const bound = () => {
  const spki = new Uint8Array(91);
  spki[26] = 4;
  spki.fill(7, 27);
  return {
    rawId: new Uint8Array([1, 2, 3]).buffer,
    response: {
      getPublicKey: () => spki.buffer,
      getPublicKeyAlgorithm: () => -7,
      getAuthenticatorData: () => new Uint8Array(37).buffer,
      getTransports: () => ['internal'],
    },
  };
};

const cancelled = () => { throw Object.assign(new Error('The operation either timed out or was not allowed.'), { name: 'NotAllowedError' }); };
const labels = (page) => page.buttons().map((b) => b.textContent);

test('with nothing remembered, the page asks whether the user is new, and a new user is asked their name and makes a passkey with no request for one first', async () => {
  const page = await load(browser({ get: cancelled, create: cancelled }));
  assert.deepEqual(labels(page), ['I am new to cogmer', 'I already have a cogmer passkey']);
  await page.press('I am new to cogmer');
  // The name colleagues will see is asked only now, in a field that starts empty, and is required.
  assert.deepEqual(labels(page), ['Make my passkey']);
  assert.equal(page.field('name').value, '');
  await page.press('Make my passkey');
  assert.deepEqual(page.calls, []);
  assert.match(page.ids.out.textContent, /Give the name/);
  page.field('name').value = 'Ann';
  await page.press('Make my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['create']);
  assert.equal(page.calls[0][1].publicKey.rp.id, 'example.test');
  assert.equal(page.calls[0][1].publicKey.user.name, 'Ann');
  // Cancelling the new passkey brings the choices back.
  assert.deepEqual(labels(page), ['I am new to cogmer', 'I already have a cogmer passkey']);
  assert.match(page.ids.out.textContent, /No passkey was made/);
  // A passkey that was never made is not forgotten.
  assert.deepEqual(page.forgotten, []);
});

test('a user who says they have a passkey and cancels its request is brought back to the choices, and nothing is made', async () => {
  const page = await load(browser({ get: cancelled, create: cancelled }));
  await page.press('I already have a cogmer passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['get']);
  assert.deepEqual(labels(page), ['I am new to cogmer', 'I already have a cogmer passkey']);
  assert.match(page.ids.out.textContent, /No passkey was chosen/);
  // A user with a passkey is never asked a name.
  assert.equal(page.field('name'), undefined);
});

test('a remembered user is offered one tap first, and a new identity, and a cancelled signature brings the choices back', async () => {
  const remembered = { user: 'p256:Ag@example.test', credential: 'Y3JlZA', machines: ['other'] };
  const page = await load(browser({ remembered, get: cancelled, create: cancelled }));
  assert.deepEqual(labels(page), ['Continue with my passkey', 'Use a different cogmer passkey', 'Start a new cogmer identity']);
  await page.press('Continue with my passkey');
  assert.deepEqual(labels(page), ['Sign with my passkey']);
  await page.press('Sign with my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['get']);
  assert.equal(Buffer.from(page.calls[0][1].publicKey.allowCredentials[0].id).toString(), 'cred');
  assert.deepEqual(labels(page), ['Continue with my passkey', 'Use a different cogmer passkey', 'Start a new cogmer identity']);
  assert.match(page.ids.out.textContent, /did not sign/);
  // From there, a new identity asks the name and makes a passkey with no request for the remembered one.
  await page.press('Start a new cogmer identity');
  page.field('name').value = 'Ann';
  await page.press('Make my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['get', 'create']);
});

// madeAgain makes a passkey that cannot leave the computer, stops at the warning and asks for the
// passkey again, from wherever the page asks for its first passkey.
async function madeAgain(page, first) {
  page.tap(first);
  await until('the warning', () => page.ids.title.textContent === 'Check where your passkey is kept');
  await page.ids.stop.onclick();
  page.tap('Make my passkey again');
}

test('a new user who stops at the warning and whose passkey made again is cancelled is brought back to the choices', async () => {
  let n = 0;
  const page = await load(browser({ get: cancelled, create: () => (++n === 1 ? bound() : cancelled()) }));
  await page.press('I am new to cogmer');
  page.field('name').value = 'Ann';
  await madeAgain(page, 'Make my passkey');
  await until('the choices', () => labels(page)[0] === 'I am new to cogmer');
  assert.deepEqual(labels(page), ['I am new to cogmer', 'I already have a cogmer passkey']);
  assert.match(page.ids.out.textContent, /No passkey was made/);
  assert.deepEqual(page.calls.map((c) => c[0]), ['create', 'create']);
  // The passkey the user stopped is forgotten, and the one cancelled was never made.
  assert.deepEqual(page.forgotten, [{ rpId: 'example.test', credentialId: 'AQID' }]);
});

test('a new user whose passkey made again does not sign is brought back to the choices', async () => {
  const page = await load(browser({ get: cancelled, create: bound }));
  await page.press('I am new to cogmer');
  page.field('name').value = 'Ann';
  await madeAgain(page, 'Make my passkey');
  await until('the warning again', () => page.ids.title.textContent === 'Check where your passkey is kept');
  await page.press('Go on with this passkey');
  await until('the records to sign', () => labels(page)[0] === 'Sign with my passkey');
  await page.press('Sign with my passkey');
  await until('the choices', () => labels(page)[0] === 'I am new to cogmer');
  assert.deepEqual(labels(page), ['I am new to cogmer', 'I already have a cogmer passkey']);
  assert.match(page.ids.out.textContent, /did not sign/);
  assert.deepEqual(page.calls.map((c) => c[0]), ['create', 'create', 'get']);
});

test('a hosted claim whose signature fails puts the page back at its start, whose button makes a passkey again', async () => {
  const page = await load(browser({ get: cancelled, create: bound, ret: 'https://ann.example.test/' }));
  assert.deepEqual(labels(page), ['Make my passkey']);
  page.tap('Make my passkey');
  await until('the warning', () => page.ids.title.textContent === 'Check where your passkey is kept');
  await page.press('Go on with this passkey');
  await until('the records to sign', () => labels(page)[0] === 'Sign with my passkey');
  await page.press('Sign with my passkey');
  await until('the start', () => labels(page)[0] === 'Make my passkey');
  assert.equal(page.ids.title.textContent, 'Make your cogmer passkey');
  assert.match(page.ids.out.textContent, /did not sign/);
  page.tap('Make my passkey');
  await until('the warning again', () => page.ids.title.textContent === 'Check where your passkey is kept');
  assert.deepEqual(page.calls.map((c) => c[0]), ['create', 'get', 'create']);
});

test('a hosted claim that stops at the warning and whose passkey made again is cancelled puts the page back at its start', async () => {
  let n = 0;
  const page = await load(browser({ get: cancelled, create: () => (++n === 1 ? bound() : cancelled()), ret: 'https://ann.example.test/' }));
  await madeAgain(page, 'Make my passkey');
  await until('the start', () => labels(page)[0] === 'Make my passkey' && page.ids.title.textContent === 'Make your cogmer passkey');
  assert.match(page.ids.out.textContent, /No passkey was made/);
  page.tap('Make my passkey');
  await until('a third request', () => page.calls.length === 3);
  assert.deepEqual(page.calls.map((c) => c[0]), ['create', 'create', 'create']);
});

// synced is a passkey the browser makes that syncs to the user's other devices: its authenticator
// data sets the backup-eligible flag, so the page signs with it at once.
const synced = () => {
  const c = bound();
  const authData = new Uint8Array(37);
  authData[32] = 0x08;
  c.response.getAuthenticatorData = () => authData.buffer;
  return c;
};

test('a new user whose passkey is made and whose signature is cancelled has the browser forget that passkey', async () => {
  const page = await load(browser({ get: cancelled, create: synced }));
  await page.press('I am new to cogmer');
  page.field('name').value = 'Ann';
  page.tap('Make my passkey');
  await until('the records to sign', () => labels(page)[0] === 'Sign with my passkey');
  await page.press('Sign with my passkey');
  await until('the choices', () => labels(page)[0] === 'I am new to cogmer');
  assert.deepEqual(page.calls.map((c) => c[0]), ['create', 'get']);
  assert.deepEqual(page.forgotten, [{ rpId: 'example.test', credentialId: 'AQID' }]);
  assert.match(page.ids.out.textContent, /did not sign.*asked to remove this unused passkey/);
});

test('a hosted claim whose passkey is made and whose signature is cancelled has the browser forget that passkey', async () => {
  const page = await load(browser({ get: cancelled, create: synced, ret: 'https://ann.example.test/' }));
  page.tap('Make my passkey');
  await until('the records to sign', () => labels(page)[0] === 'Sign with my passkey');
  await page.press('Sign with my passkey');
  await until('the start', () => labels(page)[0] === 'Make my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['create', 'get']);
  assert.deepEqual(page.forgotten, [{ rpId: 'example.test', credentialId: 'AQID' }]);
  assert.match(page.ids.out.textContent, /did not sign.*asked to remove this unused passkey/);
});

test('before a passkey is made, the page asks the user to save it in a store that syncs to all their devices', async () => {
  const advice = /When your browser asks where to save your passkey, choose a store that syncs to all your devices: Google Password Manager and iCloud Keychain both do\. On a Mac in Chrome, iCloud Keychain may be under “Save another way”\./;
  const page = await load(browser({ get: cancelled, create: cancelled }));
  assert.doesNotMatch(page.ids.ask.textContent, advice);
  await page.press('I am new to cogmer');
  assert.deepEqual(labels(page), ['Make my passkey']);
  assert.match(page.ids.ask.textContent, advice);
  const hosted = await load(browser({ get: cancelled, create: cancelled, ret: 'https://ann.example.test/' }));
  assert.deepEqual(labels(hosted), ['Make my passkey']);
  assert.match(hosted.ids.ask.textContent, advice);
});

test('the page names the wake host and the relay of the domain it is served from, not cogmer\'s', async () => {
  const page = browser({ get: cancelled, create: cancelled });
  const shown = { 'code.domain': [element()], 'code.wake': [element()], 'code.relay': [element()] };
  globalThis.document.querySelectorAll = (sel) => shown[sel] || [];
  await load(page);
  assert.equal(shown['code.domain'][0].textContent, 'example.test');
  assert.equal(shown['code.wake'][0].textContent, 'wake.example.test');
  assert.equal(shown['code.relay'][0].textContent, 'relay.example.test');
});
