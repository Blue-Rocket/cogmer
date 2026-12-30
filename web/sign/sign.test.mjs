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
  { scheme: 14, machine: 'machine', name: 'laptop', serial: 1, where: 'controlled' },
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
function browser({ remembered = null, kept = {}, get, create, ret = 'http://127.0.0.1:4782/identity', hash = null }) {
  const ids = {};
  const made = [];
  const calls = [];
  const forgotten = [];
  const store = new Map();
  if (remembered) store.set('cogmer.known', JSON.stringify(remembered));
  for (const [k, v] of Object.entries(kept)) store.set(k, JSON.stringify(v));
  globalThis.document = {
    querySelectorAll: () => [],
    getElementById: (id) => (ids[id] ??= element()),
    createElement: () => { const e = element(); made.push(e); return e; },
  };
  globalThis.location = {
    hostname: 'sign.example.test', pathname: '/sign/',
    hash: '#' + new URLSearchParams(hash || { mode: 'create', templates,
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
  // field is the input the page made last with the id given, such as the name a new user is asked.
  const field = (id) => [...made].reverse().find((e) => e.id === id);
  return { ids, calls, forgotten, buttons, press, tap, field, store };
}

let loads = 0;
async function load(page) {
  await import(`./sign.js?load=${++loads}`);
  // The page's script finishes setting up its first screen, which it heads, before a person could
  // press anything; the hashes it computes first can take a few turns of the event loop.
  for (let i = 0; i < 200 && !(page.ids.title && page.ids.title.textContent); i++) await new Promise((r) => setTimeout(r, 1));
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
  // The page shows the record, which names no user, with the choices, and the press of the choice is
  // the one tap that signs it, with no second press first (D-373).
  assert.equal(page.ids.what.className, 'cards');
  await page.press('I already have a cogmer passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['get']);
  assert.equal(page.calls[0][1].publicKey.allowCredentials, undefined);
  assert.deepEqual(labels(page), ['I am new to cogmer', 'I already have a cogmer passkey']);
  assert.match(page.ids.out.textContent, /did not sign/);
  // A user with a passkey is never asked a name.
  assert.equal(page.field('name'), undefined);
});

test('a remembered user is offered one tap first, and a new identity, and a cancelled signature brings the choices back', async () => {
  const remembered = { user: 'p256:Ag@example.test', credential: 'Y3JlZA', machines: ['other'] };
  const page = await load(browser({ remembered, get: cancelled, create: cancelled }));
  assert.deepEqual(labels(page), ['Continue with my passkey', 'Use a different cogmer passkey', 'Start a new cogmer identity']);
  // One press of the choice asks the remembered passkey to sign, with no second press first.
  await page.press('Continue with my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['get']);
  assert.equal(Buffer.from(page.calls[0][1].publicKey.allowCredentials[0].id).toString(), 'cred');
  assert.deepEqual(labels(page), ['Continue with my passkey', 'Use a different cogmer passkey', 'Start a new cogmer identity']);
  assert.match(page.ids.out.textContent, /did not answer.*Press “Continue with my passkey” again/);
  // From there, a new identity asks the name and makes a passkey with no request for the remembered one.
  await page.press('Start a new cogmer identity');
  page.field('name').value = 'Ann';
  await page.press('Make my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['get', 'create']);
});

test('a remembered passkey that does not answer is named no more, so the next press lets the browser offer any passkey, and the page asks nothing by itself', async () => {
  const remembered = { user: 'p256:Ag@example.test', credential: 'Y3JlZA', machines: ['other'] };
  const page = await load(browser({ remembered, get: cancelled, create: cancelled }));
  await page.press('Continue with my passkey');
  assert.equal(Buffer.from(page.calls[0][1].publicKey.allowCredentials[0].id).toString(), 'cred');
  // Each request waits on a press of its own, which iOS requires of every request for a passkey.
  await new Promise((r) => setTimeout(r, 20));
  assert.deepEqual(page.calls.map((c) => c[0]), ['get']);
  // The browser still remembers the user, the credential and the machines, which pages name to the
  // user's machines, and pages stop naming the credential to the browser.
  const kept = JSON.parse(page.store.get('cogmer.known'));
  assert.equal(kept.user, remembered.user);
  assert.equal(kept.credential, remembered.credential);
  assert.deepEqual(kept.machines, remembered.machines);
  await page.press('Continue with my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['get', 'get']);
  assert.equal(page.calls[1][1].publicKey.allowCredentials, undefined);
  // A load of the page later names it no more either.
  const again = await load(browser({ remembered: kept, get: cancelled, create: cancelled }));
  await again.press('Continue with my passkey');
  assert.equal(again.calls[0][1].publicKey.allowCredentials, undefined);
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

test('a hosted claim asks the name colleagues will see on the page whose one press makes the passkey', async () => {
  const page = await load(browser({ get: cancelled, create: cancelled, ret: 'https://ann.example.test/' }));
  // The hosted machine's page asked nothing, so the name is asked here, empty and required, with the
  // one button that makes the passkey and no way back to choices the claim does not offer (D-426).
  assert.equal(page.ids.title.textContent, 'What should colleagues call you?');
  assert.deepEqual(labels(page), ['Make my passkey']);
  assert.equal(page.ids.stop.hidden, true);
  assert.equal(page.field('name').value, '');
  await page.press('Make my passkey');
  assert.deepEqual(page.calls, []);
  assert.match(page.ids.out.textContent, /Give the name/);
  page.field('name').value = 'Ann';
  await page.press('Make my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['create']);
  assert.equal(page.calls[0][1].publicKey.user.name, 'Ann');
  // The passkey is made for the hosted page it returns to.
  assert.equal(Buffer.from(page.calls[0][1].publicKey.user.id).toString(), 'ann');
});

test('a hosted claim whose signature fails puts the page back at its start, whose button makes a passkey again', async () => {
  const page = await load(browser({ get: cancelled, create: bound, ret: 'https://ann.example.test/' }));
  assert.deepEqual(labels(page), ['Make my passkey']);
  page.field('name').value = 'Ann';
  page.tap('Make my passkey');
  await until('the warning', () => page.ids.title.textContent === 'Check where your passkey is kept');
  await page.press('Go on with this passkey');
  await until('the records to sign', () => labels(page)[0] === 'Sign with my passkey');
  await page.press('Sign with my passkey');
  await until('the start', () => labels(page)[0] === 'Make my passkey');
  assert.equal(page.ids.title.textContent, 'What should colleagues call you?');
  assert.match(page.ids.out.textContent, /did not sign/);
  page.field('name').value = 'Ann';
  page.tap('Make my passkey');
  await until('the warning again', () => page.ids.title.textContent === 'Check where your passkey is kept');
  assert.deepEqual(page.calls.map((c) => c[0]), ['create', 'get', 'create']);
});

test('a hosted claim that stops at the warning and whose passkey made again is cancelled puts the page back at its start', async () => {
  let n = 0;
  const page = await load(browser({ get: cancelled, create: () => (++n === 1 ? bound() : cancelled()), ret: 'https://ann.example.test/' }));
  page.field('name').value = 'Ann';
  await madeAgain(page, 'Make my passkey');
  await until('the start', () => labels(page)[0] === 'Make my passkey' && page.ids.title.textContent === 'What should colleagues call you?');
  assert.match(page.ids.out.textContent, /No passkey was made/);
  page.field('name').value = 'Ann';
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
  page.field('name').value = 'Ann';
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

test('a user whose passkey the page makes and then signs with is told to expect two prompts, and a user whose passkey only signs is not', async () => {
  const twice = /Your browser asks for your passkey twice: once to make it, and once to sign\./;
  // A new user, before the passkey is made.
  const page = await load(browser({ get: cancelled, create: cancelled }));
  assert.doesNotMatch(page.ids.ask.textContent, twice);
  await page.press('I am new to cogmer');
  assert.deepEqual(labels(page), ['Make my passkey']);
  assert.match(page.ids.ask.textContent, twice);
  // A hosted machine's claim, which makes the user's first passkey and signs with it on one page.
  const hosted = await load(browser({ get: cancelled, create: cancelled, ret: 'https://ann.example.test/' }));
  assert.deepEqual(labels(hosted), ['Make my passkey']);
  assert.match(hosted.ids.ask.textContent, twice);
  // A remembered user who signs with the passkey they have.
  const remembered = { user: 'p256:Ag@example.test', credential: 'Y3JlZA', machines: ['other'] };
  const back = await load(browser({ remembered, get: cancelled, create: cancelled }));
  assert.doesNotMatch(back.ids.ask.textContent, twice);
  // A user who says they have a passkey, on the screen whose choice signs.
  const has = await load(browser({ get: cancelled, create: cancelled }));
  assert.doesNotMatch(has.ids.ask.textContent, twice);
  // The account service's join of a hosted machine, which only signs.
  const join = await load(browser({ get: cancelled, create: cancelled, hash: joinHash() }));
  assert.doesNotMatch(join.ids.ask.textContent, twice);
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

// joinHash is what the account service sends the signing page to have the user's passkey sign that a
// new hosted machine runs on a computer the domain hosts (D-439, a user with an identity gets a hosted
// machine through the account service, which hands the machine's page the custody record).
const hostedTemplate = { scheme: 14, machine: 'machine', name: 'hosted', serial: 1, where: 'hosted' };
const joinHash = (template = hostedTemplate, ret = 'https://account.example.test/#added') =>
  ({ mode: 'join', template: b64u(JSON.stringify(template)), return: ret });
const signedBy = () => ({
  rawId: new Uint8Array([9, 9]).buffer,
  response: {
    authenticatorData: new Uint8Array([1]).buffer, clientDataJSON: new Uint8Array([2]).buffer,
    signature: new Uint8Array([3]).buffer, userHandle: null,
  },
});

test('join mode signs a hosted machine\'s custody record with the passkey alone and returns it to the account service', async () => {
  const remembered = { user: 'p256:Ag@example.test', credential: 'Y3JlZA', machines: ['laptop'] };
  const page = await load(browser({ remembered, get: signedBy, create: cancelled, hash: joinHash() }));
  // A user who already has an identity is offered their passkey and no new identity.
  assert.deepEqual(labels(page), ['Continue with my passkey', 'Use a different cogmer passkey']);
  // The record is on the page with the choices, and the choice's one press signs it.
  assert.equal(page.ids.what.className, 'cards');
  await page.press('Continue with my passkey');
  await until('the return', () => page.calls.some((c) => c[0] === 'back'));
  assert.deepEqual(page.calls.map((c) => c[0]), ['get', 'back']);
  const back = new URL(page.calls[1][1]);
  assert.equal(back.origin, 'https://account.example.test');
  const got = Object.fromEntries(new URLSearchParams(back.hash.slice(1)));
  assert.equal(got.mode, 'joined');
  assert.equal(got.user, 'p256:Ag@example.test');
  assert.equal(got.machines, 'laptop');
  assert.equal(got.id, 'CQk');
});

test('join mode with nothing remembered asks only for the user\'s passkey', async () => {
  const page = await load(browser({ get: cancelled, create: cancelled, hash: joinHash() }));
  assert.deepEqual(labels(page), ['Continue with my passkey']);
  await page.press('Continue with my passkey');
  assert.deepEqual(page.calls.map((c) => c[0]), ['get']);
  assert.deepEqual(labels(page), ['Continue with my passkey']);
  assert.match(page.ids.out.textContent, /did not sign/);
});

test('join mode returns only to the account service of the domain it is served at', async () => {
  for (const ret of ['https://account.other.test/#added', 'https://ann.example.test/', 'http://account.example.test/#added',
    'https://account.example.test:444/#added', 'https://sign.example.test/#added', 'http://127.0.0.1:4782/identity']) {
    const page = await load(browser({ get: signedBy, create: cancelled, hash: joinHash(hostedTemplate, ret) }));
    assert.equal(page.ids.title.textContent, 'Nothing to do here', ret);
    assert.deepEqual(labels(page).filter((l) => l), [], ret);
  }
});

test('join mode signs only a custody record that says hosted, with the first serial, and names no user yet', async () => {
  // A record whose serial is not the first of the new machine's counter is not one it takes (D-445).
  for (const template of [{ ...hostedTemplate, where: 'controlled' }, { ...hostedTemplate, user: 'p256:Ag@example.test' },
    { scheme: 15, custody: 'Ag' }, { scheme: 14, where: 'hosted' }, { ...hostedTemplate, serial: 2 },
    { ...hostedTemplate, name: '' }, { ...hostedTemplate, scheme: 6 }]) {
    const page = await load(browser({ get: signedBy, create: cancelled, hash: joinHash(template) }));
    assert.equal(page.ids.title.textContent, 'Nothing to do here', JSON.stringify(template));
  }
});

test('a computer\'s way in signs only a record of where a new machine runs, which its first press would sign at once', async () => {
  // A cloud task's certificate, a first run, an approval, a removal and a record already signed are
  // each refused before any choice is shown.
  for (const t of [{ scheme: 8, session: 'ed25519:attacker', expires: '2099-01-01T00:00:00Z' }, { scheme: 15, custody: 'Ag' },
    { scheme: 17, task: 'Ag', signIn: 'Ag' }, { scheme: 21, user: 'p256:Ag@example.test', machine: 'm' },
    { scheme: 14, machine: 'm', name: 'laptop', serial: 1, where: 'controlled', assertion: {} }]) {
    const page = await load(browser({ get: signedBy, create: cancelled,
      hash: { mode: 'create', templates: b64u(JSON.stringify([t])), return: 'http://127.0.0.1:4782/identity' } }));
    assert.equal(page.ids.title.textContent, 'Nothing to do here', JSON.stringify(t));
    assert.deepEqual(labels(page).filter((l) => l), [], JSON.stringify(t));
    assert.deepEqual(page.calls, [], JSON.stringify(t));
  }
});

test('no other mode returns to the account service', async () => {
  const page = await load(browser({ get: signedBy, create: cancelled, ret: 'https://account.example.test/#added' }));
  assert.equal(page.ids.title.textContent, 'Nothing to do here');
});

test('while the passkey prompt is up, the page disables its button and says where to answer', async () => {
  let answer;
  const page = await load(browser({ get: () => new Promise((_, reject) => { answer = reject; }), create: cancelled }));
  page.tap('I already have a cogmer passkey');
  await until('the request', () => page.calls.length === 1);
  assert.equal(page.ids.go.disabled, true);
  assert.equal(page.ids.busy.hidden, false);
  assert.equal(page.ids.busy.textContent, 'Confirm with your passkey in the window your browser opened.');
  answer(Object.assign(new Error('not allowed'), { name: 'NotAllowedError' }));
  await until('the choices again, with what happened', () => labels(page)[0] === 'I am new to cogmer' && /did not sign/.test(page.ids.out.textContent));
  assert.equal(page.ids.go.disabled, false);
  assert.equal(page.ids.busy.hidden, true);
});

test('a new user\'s first run says in plain words what the one tap approves and where they go after', async () => {
  const synced = () => {
    const made = bound();
    const data = new Uint8Array(37);
    data[32] = 0x08;
    made.response.getAuthenticatorData = () => data.buffer;
    return made;
  };
  const page = await load(browser({ get: cancelled, create: synced }));
  await page.press('I am new to cogmer');
  page.field('name').value = 'Ann';
  page.tap('Make my passkey');
  await until('the records to sign', () => labels(page)[0] === 'Sign with my passkey');
  assert.equal(page.ids.title.textContent, 'Sign to finish');
  assert.equal(page.ids.ask.textContent, 'One tap approves your machine. Then you go back to your machine\'s page.');
  // The records' keys are in the closed control beneath the cards, not on them.
  assert.equal(page.ids.tech.hidden, false);
  assert.equal(page.ids.tech.open, false);
});

// A cloud task's certificate a user left to make their identity, kept with the sign-in of the browser
// the task's page was open in (D-460, one passkey tap approves a cloud task and signs in the browser
// that approves it).
function keptTask(session = 'ed25519:task') {
  const record = { scheme: 8, session: 'ed25519:task', expires: new Date(Date.now() + 3600e3).toISOString().replace(/\.\d+Z$/, 'Z'), founds: b64u('0123456789abcdef') };
  const signIn = { scheme: 18, session, page: 'https://sign.example.test/sign/cloud.html', pageKey: 'BPageKey', challenge: 'Y2hhbGxlbmdl' };
  return { record, signIn };
}

test('a first run started from a cloud task signs the task\'s approval with the browser\'s sign-in in the same tap', async () => {
  const { recordHash } = await import('./record.js');
  const hash = async (r) => Buffer.from(await recordHash(r)).toString('base64url');
  const { record, signIn } = keptTask();
  const page = await load(browser({ get: signedBy, create: synced, kept: { 'cogmer.pendingTaskRecord': { record, roomName: 'blue-fox', signIn } } }));
  await page.press('I am new to cogmer');
  page.field('name').value = 'Ann';
  page.tap('Make my passkey');
  await until('the records to sign', () => labels(page)[0] === 'Sign with my passkey');
  assert.equal(page.ids.ask.textContent, 'One tap approves your machine, your cloud session with its new room and this browser showing the session\u2019s rooms. Then you go back to your machine\'s page.');
  await page.press('Sign with my passkey');
  await until('the return', () => page.calls.some((c) => c[0] === 'back'));
  const approved = JSON.parse(page.store.get('cogmer.pendingApproval'));
  const a = approved.record.assertion;
  assert.deepEqual(approved.signIn, signIn);
  assert.deepEqual(a.approval, { scheme: 17, task: await hash(record), signIn: await hash(signIn) });
  // The first-run record names the approval record in the task's field, and the approval names the
  // certificate.
  assert.equal(a.firstRun.task, await hash(a.approval));
});

test('a first run signs no sign-in kept for another task than the certificate, and approves the certificate alone', async () => {
  const { recordHash } = await import('./record.js');
  const { record, signIn } = keptTask('ed25519:another-task');
  const page = await load(browser({ get: signedBy, create: synced, kept: { 'cogmer.pendingTaskRecord': { record, roomName: 'blue-fox', signIn } } }));
  await page.press('I am new to cogmer');
  page.field('name').value = 'Ann';
  page.tap('Make my passkey');
  await until('the records to sign', () => labels(page)[0] === 'Sign with my passkey');
  await page.press('Sign with my passkey');
  await until('the return', () => page.calls.some((c) => c[0] === 'back'));
  const approved = JSON.parse(page.store.get('cogmer.pendingApproval'));
  assert.equal(approved.signIn, undefined);
  assert.equal(approved.record.assertion.approval, undefined);
  assert.equal(approved.record.assertion.firstRun.task, Buffer.from(await recordHash(record)).toString('base64url'));
});
