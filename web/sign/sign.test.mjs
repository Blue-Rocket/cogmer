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
// requests end as get and create say. It gives the page's buttons in order and each passkey request.
function browser({ remembered = null, get, create }) {
  const ids = {};
  const made = [];
  const calls = [];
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
      return: 'http://127.0.0.1:4782/identity' }).toString(),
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
  const buttons = () => [ids.go, ...ids.go.next].filter((b) => !b.hidden);
  const press = async (label) => {
    const b = buttons().find((x) => x.textContent === label);
    assert.ok(b, `no button "${label}" among ${JSON.stringify(buttons().map((x) => x.textContent))}`);
    await b.onclick();
  };
  // field is the input the page made with the id given, such as the name a new user is asked.
  const field = (id) => made.find((e) => e.id === id);
  return { ids, calls, buttons, press, field };
}

let loads = 0;
async function load(page) {
  await import(`./sign.js?load=${++loads}`);
  // The page's script finishes setting up its first choices before a person could press anything.
  await new Promise((r) => setTimeout(r, 0));
  return page;
}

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
