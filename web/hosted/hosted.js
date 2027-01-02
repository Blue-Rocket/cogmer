// A hosted user's page at https://<id>.<domain>, under its operator's domain (D-345, D-347). It runs before the view's own script,
// defines the cogmerView object that script looks for, and fills it with a session to the user's
// hosted machine, whose key it asks its own server for (D-362, a hosted page asks its own server for
// its machine's key): it opens the session, signs in, polls the room as the static page of a cloud
// session does (poll.js), and carries the user's actions. A page that only watches never wakes the
// machine, and is told the machine is asleep and tries again while it sleeps; a request the user makes
// sends the wake ping first (D-347). A new machine, which has no user yet, is claimed here: the page
// that holds the claim token from the sign-up makes the user's identity with a passkey and has the
// account service certify the machine, and a signed-in page whose machine the account service never
// certified offers to finish that (D-360). A machine the account service made for a user who has an
// identity joins it here instead, with the record of where it runs that the user's passkey signed on
// the signing page, which the account service hands this page with the claim (D-439).

import { supported } from './relay-client.js';
import {
  RefusedError, makePageKey, keyLine, signInRecord, signURL, signInLine, openMachine, wake, retryDelay,
  claimLine, createURL, createdSignatures, claimMachine, finishClaim, CertifiedError, pageMachine,
} from './session.js';
import { openMachines } from './machines.js';
import { elsewhereReader, where } from './elsewhere.js';
import { checkDistribution, addCogmerStep, networkStep } from './distribution.js';

// The page reaches the relay, the wake host and the account service through its own origin, which
// the operator's edge proxy forwards, so that its files name no domain and its policy allows only
// 'self' (D-369, a hosted page reaches every service through its own origin).
const RELAY = (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/.cogmer/relay';
const WAKE = location.origin + '/.cogmer/wake';
const ACCOUNT = location.origin + '/.cogmer/account';
// DOMAIN is the operator's domain, which the page's name is under.
const DOMAIN = location.hostname.slice(location.hostname.indexOf('.') + 1);

// hostedName is what a new hosted machine is called until its user renames it on this page: the
// operator's domain that hosts it, so that the user and their colleagues can tell whose computer it
// is, and "hosted" where that would pass the length a machine's name may have. The account service
// names a hosted machine it adds to an identity the same way.
function hostedName(domain) {
  const name = 'hosted at ' + domain;
  return name.length <= 32 ? name : 'hosted';
}
// signPage is the signing page of the domain user's identifier names, or of the operator's domain
// for a user not made yet, whose passkey is made there (D-368, a user's identifier names the domain
// their passkey belongs to).
function signPage(user) {
  const at = user ? user.indexOf('@') : -1;
  return 'https://sign.' + (at >= 0 ? user.slice(at + 1) : DOMAIN) + '/sign/';
}
const REQUEST_WITHIN = 10000;
const POLL_EVERY = 3000;
// After a wake ping the page tries every few seconds for this long, since the machine is starting.
const WAKING_FOR = 60000;
const WAKING_EVERY = 3000;

const { ViewConn } = window.cogmerPoll;
const dec = new TextDecoder();

// The page keeps no machine key in this browser: it asks its own server each time it loads (D-362, a
// hosted page asks its own server for its machine's key). A key an earlier page kept is removed, so
// that nothing reads it.
try { localStorage.removeItem('cogmer.machine'); } catch { /* nothing kept */ }
// The claim of a new machine, kept in this browser until the account service has certified the
// machine: the token from the sign-up's address, and what the machine answered once the identity was
// made, which the account service needs.
const claimKept = {
  get() { try { return JSON.parse(localStorage.getItem('cogmer.claim') || 'null'); } catch { return null; } },
  set(v) { try { localStorage.setItem('cogmer.claim', JSON.stringify(v)); } catch { /* the claim then ends with this page */ } },
  clear() { try { localStorage.removeItem('cogmer.claim'); } catch { /* nothing kept */ } },
};
// When the account service last took this machine's chain. The operator's certificates reach the
// machine a little after that, and until then the page does not offer to finish again.
const CERTIFYING_FOR = 600000;
const certifiedAt = {
  recent() { try { return Date.now() - Number(localStorage.getItem('cogmer.certified') || 0) < CERTIFYING_FOR; } catch { return false; } },
  set() { try { localStorage.setItem('cogmer.certified', String(Date.now())); } catch { /* the page may offer again */ } },
};
const pending = {
  get() { try { return JSON.parse(sessionStorage.getItem('cogmer.signin') || 'null'); } catch { return null; } },
  set(v) { try { sessionStorage.setItem('cogmer.signin', JSON.stringify(v)); } catch { /* signing in then fails */ } },
  clear() { try { sessionStorage.removeItem('cogmer.signin'); } catch { /* nothing kept */ } },
};

// The page's key is kept in this browser's IndexedDB as a key the page cannot export.
function keyDB() {
  return new Promise((resolve, reject) => {
    const r = indexedDB.open('cogmer', 1);
    r.onupgradeneeded = () => r.result.createObjectStore('keys');
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
  });
}
async function pageKey() {
  const db = await keyDB();
  const get = (k) => new Promise((resolve, reject) => {
    const r = db.transaction('keys').objectStore('keys').get(k);
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
  });
  let k = await get('page');
  if (!k) {
    k = await makePageKey();
    await new Promise((resolve, reject) => {
      const t = db.transaction('keys', 'readwrite');
      t.objectStore('keys').put(k, 'page');
      t.oncomplete = resolve;
      t.onerror = () => reject(t.error);
    });
  }
  return k;
}

// The address the page was opened at: a room's link carries the room, and the address the sign-up
// sends the user to carries the claim token. The signing page sends the user back with what the
// passkey gave. A machine key in the address is never read.
const params = new URLSearchParams(location.hash.slice(1));
let signed = null;
let created = null;
// The address the hosting service's email sends the user to after their machine was restored with a
// new key is this page with #custody, which offers the passkey's signature over where the machine
// runs (D-373, the user's passkey attests where each of their machines runs). The user's signature
// for it comes back with mode=signed while custodyKept says it was asked for.
const custodyKept = {
  get() { try { return sessionStorage.getItem('cogmer.custody') === '1'; } catch { return false; } },
  set() { try { sessionStorage.setItem('cogmer.custody', '1'); } catch { /* the signature is then taken for a sign-in's */ } },
  clear() { try { sessionStorage.removeItem('cogmer.custody'); } catch { /* nothing kept */ } },
};
let custodyAsked = params.has('custody');
let custodySigned = null;
// A record the machines card sent to the signing page, to rename or remove a machine, comes back with
// mode=signed while machinesKept says the card asked for it, and the card opens with it (machines.js).
const machinesKept = {
  get() { try { return sessionStorage.getItem('cogmer.machines') === '1'; } catch { return false; } },
  set() { try { sessionStorage.setItem('cogmer.machines', '1'); } catch { /* the signature is then taken for a sign-in's */ } },
  clear() { try { sessionStorage.removeItem('cogmer.machines'); } catch { /* nothing kept */ } },
};
let machinesSigned = null;
// A room's act asked for on this page, such as an invitation by link, inviting a colleague the user
// knows or removing one, sends the user to the signing page with the act's record, and the passkey's
// answer comes back to this page's own address with mode=signed while actKept holds the room and the
// name an invitation is for. The room's page hands it to the machine, which carries the act out, and
// shows what it did, the link an invitation made among it (D-499, making an invitation link takes the
// user's passkey, which signs the room the link invites to; D-478, an act that changes who may read a
// room or whom the user knows completes only on the user's passkey or a colleague's own act). The
// machine serves no other page to come back to.
const actKept = {
  get() { try { return JSON.parse(sessionStorage.getItem('cogmer.act') || 'null'); } catch { return null; } },
  set(v) { try { sessionStorage.setItem('cogmer.act', JSON.stringify(v)); } catch { /* the answer is then taken for a sign-in's */ } },
  clear() { try { sessionStorage.removeItem('cogmer.act'); } catch { /* nothing kept */ } },
};
let actSigned = null;
if (params.get('mode') === 'signed' && custodyKept.get()) {
  custodySigned = Object.fromEntries(params);
  custodyKept.clear();
  history.replaceState(null, '', location.pathname);
} else if (params.get('mode') === 'signed' && machinesKept.get()) {
  machinesSigned = Object.fromEntries(params);
  machinesKept.clear();
  history.replaceState(null, '', location.pathname);
} else if (params.get('mode') === 'signed' && actKept.get()) {
  const kept = actKept.get();
  actSigned = { room: String(kept.room || ''), roomName: String(kept.roomName || ''), name: String(kept.name || ''), fields: {
    id: params.get('id'), authenticatorData: params.get('authenticatorData'), clientDataJSON: params.get('clientDataJSON'), signature: params.get('signature') } };
  actKept.clear();
  history.replaceState(null, '', location.pathname);
} else if (params.get('mode') === 'signed') {
  signed = Object.fromEntries(params);
  history.replaceState(null, '', location.pathname);
} else if (params.get('mode') === 'created') {
  created = Object.fromEntries(params);
  history.replaceState(null, '', location.pathname);
}
// The signing page's No comes back with no answer, and a room's act it was asked for is then not
// waiting, so that the passkey's answer to a later sign-in is not taken for that act's.
if (params.get('mode') !== 'signed') actKept.clear();
const waiting = pending.get();
// The claim token is kept in this browser and taken out of the address, so that it is not left in
// the history or copied with a room's link.
// A sign-up begun on a page of the domain, such as a cloud task's page, carries that page's address
// as return, which the account service passes on beside the claim, and this page sends the user back
// there once the identity is made, where the task is approved with the new passkey (D-386, a cloud task is certified by one passkey assertion that also approves it for its first
// room). The address carries no token: the task's page keeps its own in the browser's storage at the
// domain, so only a page at the domain itself is returned to.
function returnPage(v) {
  try {
    const u = new URL(v || '');
    return u.origin === 'https://sign.' + DOMAIN ? u.href : undefined;
  } catch {
    return undefined;
  }
}
// A machine the account service made for a user who has an identity comes with the record the
// user's passkey signed of where it runs, with its user left empty, the user whose passkey signed it,
// the passkey's credential and the user's machines the signing page remembered, which the page keeps
// with the claim until the machine has joined, so that trying again needs no second tap (D-439, a user
// with an identity gets a hosted machine through the account service; D-373, the user's passkey
// attests where each of their machines runs). When the user's default machine is not hosted, the add
// page shows a box that makes the new machine the default, and default=1 or default=0 says whether it
// was ticked, which the machine records in the user's lists once it has joined; with no box, nothing
// is sent and nothing recorded (D-443, the user's first machine is their default machine until the
// user designates another).
function joinFrom(p) {
  if (!p.get('custody')) return undefined;
  try {
    const custody = JSON.parse(new TextDecoder().decode(Uint8Array.from(atob(p.get('custody').replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0))));
    const machines = (p.get('machines') || '').split(',').filter(Boolean);
    const join = { custody, user: p.get('user') || '', credential: p.get('credential') || '', machines };
    if (p.get('default') === '1' || p.get('default') === '0') join.default = p.get('default') === '1';
    return join;
  } catch {
    return undefined;
  }
}
// A sign-up begun from an invitation link names who sent it and its room, which the account service
// passes on beside the claim, so that the dialog that makes the identity says, as every screen before
// the tap does, that the invitation is carried through.
function invitationFrom(p) {
  const room = (p.get('invitation-room') || '').slice(0, 64);
  return room ? { from: (p.get('invitation-from') || '').slice(0, 64), room } : undefined;
}
if (params.get('claim')) {
  claimKept.set({ token: params.get('claim'), then: returnPage(params.get('return')), join: joinFrom(params), invitation: invitationFrom(params) });
  for (const k of ['claim', 'return', 'custody', 'user', 'credential', 'machines', 'default', 'invitation-from', 'invitation-room']) params.delete(k);
  history.replaceState(null, '', location.pathname + (params.toString() ? '#' + params.toString() : ''));
}
let claiming = claimKept.get();
// The machine is the one the page's own server names for the page's host name, and every session the
// page opens, the claim's among them, is to that key and no other.
let machineError = null;
const machineKnown = pageMachine(location.origin, location.host).catch((err) => { machineError = err; throw err; });
machineKnown.catch(() => { /* open() and the page's message say why */ });
// A room's act sent to the signing page, such as removing a colleague, keeps the room in this browser,
// so that the page the signing page brings the user back to opens that room again whether they chose
// Yes or No, rather than the machine's front page.
const actRoomKept = {
  take() { try { const r = sessionStorage.getItem('cogmer.actRoom') || ''; sessionStorage.removeItem('cogmer.actRoom'); return r; } catch { return ''; } },
  set(r) { try { sessionStorage.setItem('cogmer.actRoom', r); } catch { /* the front page opens instead */ } },
};
const keptActRoom = actRoomKept.take();
const room = params.get('r') || (signed && waiting ? waiting.room || '' : '') || (actSigned ? actSigned.roomName : '') || keptActRoom;
// The address names the room the page opened, so that a reload after the signing page brought the user
// back opens that room again rather than the machine's front page.
if (room && !params.get('r')) history.replaceState(null, '', location.pathname + '#' + new URLSearchParams({ r: room }).toString());
window.cogmerGoSign = (u) => { if (room) actRoomKept.set(room); location.assign(u); };

// ---- what the page says ----------------------------------------------------------------------

// The banner says only what the user has to act on, or a step the user took. It is the first thing on
// the page and takes its own space above the header, so that it covers none of the page's controls at
// any width.
const banner = document.createElement('div');
banner.id = 'cogmerHostedBanner';
banner.style.cssText = 'padding:.6em 1em;background:var(--note-bg,#fff3cd);color:var(--note-fg,#664d03);font:14px/1.5 var(--body,system-ui);text-align:center';
banner.hidden = true;
const bannerText = document.createElement('span');
const signInButton = document.createElement('button');
signInButton.type = 'button';
signInButton.textContent = 'Sign in with your passkey';
signInButton.style.cssText = 'margin-left:.75em;font:inherit;padding:2px 12px';
signInButton.hidden = true;
const finishButton = document.createElement('button');
finishButton.type = 'button';
finishButton.textContent = 'Finish setting up this machine';
finishButton.style.cssText = signInButton.style.cssText;
finishButton.hidden = true;
const custodyButton = document.createElement('button');
custodyButton.type = 'button';
custodyButton.textContent = 'Sign with my passkey';
custodyButton.style.cssText = signInButton.style.cssText;
custodyButton.hidden = true;
// finishAbout is what the step that finishes setting the machine up discloses, beneath its button,
// under the headings the other passkey pages use and inside one control that is closed when the step
// is offered, since the passkey answers the account service's challenge here, on this page (D-428,
// the passkey pages put the action first, and what they disclose below it behind one control).
const finishAbout = document.createElement('details');
finishAbout.className = 'about';
finishAbout.id = 'finishAbout';
finishAbout.style.cssText = 'text-align:left;max-width:38rem;margin:.5em auto 0';
finishAbout.hidden = true;
{
  const part = (tag, text) => {
    const e = Object.assign(document.createElement(tag), { textContent: text });
    if (tag === 'h2') e.style.cssText = 'font-size:14px;margin:.6em 0 .2em';
    return e;
  };
  finishAbout.append(
    part('summary', 'About this step: who serves this page and what they can see'),
    part('h2', 'Your passkey'),
    part('p', 'Your identity is a passkey for ' + DOMAIN + ', which your device makes and keeps, and which syncs to your other devices when it is saved in a store that syncs. Nobody, cogmer included, can copy it. On this page your passkey answers one challenge from the account service of ' + DOMAIN + ', which shows only that you hold it, and signs nothing your machines keep.'),
    part('h2', 'Who sees your network address'),
    part('p', 'Whoever runs ' + DOMAIN + ' serves this page and its account service, and sees your network address.'),
    part('h2', 'What this page sends'),
    part('p', 'This page sends the account service of ' + DOMAIN + ' your machine\u2019s signed records, the record your passkey signed of where it runs, your passkey\u2019s identifier and its answer to the challenge, so that its operator certifies this machine as one it hosts for you.'));
}
banner.append(bannerText, signInButton, finishButton, custodyButton, finishAbout);
// custodyOffer is what the banner says while the machine waits for the passkey to sign where it
// runs, which stays in place of an empty banner or an offer to sign in, since signing it needs no
// sign-in.
let custodyOffer = null;
// say shows text in the banner, with the button offer names, 'signin', 'finish' or 'custody', after it.
function say(text, offer) {
  if (custodyOffer && (!text || offer === 'signin')) { text = custodyOffer; offer = 'custody'; }
  bannerText.textContent = text || '';
  signInButton.hidden = offer !== 'signin';
  finishButton.hidden = offer !== 'finish';
  if (finishAbout.hidden !== (offer !== 'finish')) { finishAbout.hidden = offer !== 'finish'; finishAbout.open = false; }
  custodyButton.hidden = offer !== 'custody';
  banner.hidden = !text;
}
document.addEventListener('DOMContentLoaded', () => {
  document.body.prepend(banner);
  const exp = document.getElementById('export');
  if (exp) exp.hidden = true;
});

// ---- the session -----------------------------------------------------------------------------

let http = null;
let opening = null;
let asleepUntil = 0;
// A wake ping outlives the page that sent it, since opening a room loads the page again.
let wakingUntil = Number((() => { try { return sessionStorage.getItem('cogmer.waking'); } catch { return 0; } })()) || 0;
let needsSignIn = false;
// asleep is true from the moment the machine refuses the page until a session opens, and the rooms
// pane, which has nothing to show before that, says so in place of loading. unreachable is why the
// last dial failed otherwise, until a session opens. A machine asleep is normal and needs nothing of
// the user, and the page tries again by itself after a dial that failed, so the header's status line
// says each, and the banner neither.
let asleep = false;
let unreachable = null;
// asleepLine is what the status line says while the machine sleeps, with the button that wakes it,
// one node that the line shows again each time it is drawn, so that a click on its button is not lost.
const asleepLine = document.createElement('span');
const asleepLineWake = Object.assign(document.createElement('button'), { type: 'button', textContent: 'Wake it' });
asleepLineWake.style.cssText = 'margin-left:.5em;font:inherit;padding:0 8px';
asleepLine.append('your machine is asleep; this page checks on it every minute or so', asleepLineWake);
function connDown() {
  if (asleep) return Date.now() < wakingUntil ? 'waking your machine' : asleepLine;
  if (unreachable) return 'could not reach your machine (' + unreachable + '); this page tries again';
  return null;
}

class AsleepError extends Error {}
class SignInError extends Error {}

async function dialMachine() {
  return openMachine({ direct: 'wss://' + location.host + '/session', relay: RELAY, key: await machineKnown });
}

// open gives a signed-in session, opening one when there is none. While the machine is asleep it
// refuses at once until the next try is due and the page is shown, so that the view keeps what it
// holds and says it is reconnecting, and nothing is sent.
function open() {
  if (http) return Promise.resolve(http);
  if (machineError) return Promise.reject(machineError);
  if (claiming) return Promise.reject(new SignInError('the machine is being claimed'));
  if (needsSignIn) return Promise.reject(new SignInError('sign in'));
  if (opening) return opening;
  if (Date.now() < asleepUntil || document.hidden) return Promise.reject(new AsleepError('asleep'));
  opening = (async () => {
    let conn;
    try {
      conn = await dialMachine();
    } catch (err) {
      if (err instanceof RefusedError) {
        asleep = true;
        asleepUntil = Date.now() + (Date.now() < wakingUntil ? WAKING_EVERY : retryDelay());
        throw new AsleepError('asleep');
      }
      unreachable = err.message;
      asleepUntil = Date.now() + retryDelay();
      throw err;
    }
    const key = await pageKey();
    const vc = new ViewConn(conn, null);
    let line;
    const w = pending.get();
    if (signed && w) {
      line = await signInLine(w.record, signed, key, conn.handshakeHash);
      signed = null;
      pending.clear();
    } else {
      line = await keyLine(key, conn.handshakeHash);
    }
    const r = await vc.ask(new TextEncoder().encode(line + '\n'));
    if (r.status !== 200) {
      vc.close();
      needsSignIn = true;
      say('Sign in on this browser to read your rooms. ' + dec.decode(r.body).trim(), 'signin');
      throw new SignInError('sign in');
    }
    say('');
    asleep = false;
    unreachable = null;
    http = vc;
    setTimeout(checkSetUp, 0);
    return vc;
  })().finally(() => { opening = null; });
  return opening;
}

function withTimeout(promise, within = REQUEST_WITHIN) {
  let timer;
  const limit = new Promise((_, reject) => {
    timer = setTimeout(() => reject(new Error('the machine did not answer')), within);
  });
  return Promise.race([promise, limit]).finally(() => clearTimeout(timer));
}

function request(path) {
  return open().then((h) => withTimeout(h.get(path))).catch((err) => {
    if (http) { http.close(); http = null; }
    throw err;
  });
}

// wakeUp sends the wake ping before a request the user makes, and has the page try every few seconds
// while the machine starts. The ping names the page's own host, which is its machine's public name.
async function wakeUp() {
  if (!(await machineKnown.catch(() => ''))) return;
  wakingUntil = Date.now() + WAKING_FOR;
  try { sessionStorage.setItem('cogmer.waking', String(wakingUntil)); } catch { /* the next page waits longer */ }
  asleepUntil = 0;
  await wake(WAKE, location.host);
}

// wakeNow is the user asking for the machine from the page while it sleeps, from the rooms pane or the
// status line, which each say then that it is waking the machine.
function wakeNow() {
  wakeUp();
}
asleepLineWake.addEventListener('click', wakeNow);

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// whileWaking runs attempt again every few seconds while it finds the machine asleep and the machine
// is still starting after a wake ping.
async function whileWaking(attempt) {
  for (;;) {
    try {
      return await attempt();
    } catch (err) {
      const asleep = err instanceof AsleepError || err instanceof RefusedError;
      if (!asleep || Date.now() + WAKING_EVERY > wakingUntil) throw err;
      await pause(WAKING_EVERY);
      asleepUntil = 0;
    }
  }
}

// post carries an action the user takes, as the view's own post() does on the user's own computer.
async function post(path, body) {
  await wakeUp();
  try {
    const h = await whileWaking(open);
    return parse(await withTimeout(h.post(path, JSON.stringify(body))));
  } catch (err) {
    if (http) { http.close(); http = null; }
    return { error: err instanceof AsleepError ? 'your machine is asleep; try again in a moment' : err.message };
  }
}

const parse = (r) => { try { return JSON.parse(dec.decode(r.body)); } catch { return { error: dec.decode(r.body).trim() || 'status ' + r.status }; } };

// The calls the machines card makes, in the signed-in session, and its trip to the signing page with
// a record the machine made, which comes back to this page (D-231, a user's machines are managed from
// one command that opens the view).
const machinesAPI = {
  operator: DOMAIN,
  get: (path) => request(path).then(parse),
  post,
  toSigningPage(res) {
    machinesKept.set();
    actKept.clear();
    location.assign(signURL(signPage(res.record.user), res.record, res.credential, location.origin + '/', res.retires));
  },
};

// signIn asks the machine for a challenge and sends the user to the signing page with the record
// that admits this browser's key, to come back here with what the passkey gave.
async function signIn() {
  signInButton.disabled = true;
  try {
    await wakeUp();
    needsSignIn = false;
    const conn = await whileWaking(dialMachine);
    const vc = new ViewConn(conn, null);
    const r = await vc.ask(new TextEncoder().encode('challenge\n'));
    vc.close();
    if (r.status !== 200) throw new Error(dec.decode(r.body).trim());
    const ch = JSON.parse(dec.decode(r.body));
    const record = signInRecord(ch, location.origin, await pageKey());
    pending.set({ record, room });
    machinesKept.clear();
    actKept.clear();
    location.assign(signURL(signPage(record.user), record, ch.credential, location.origin + '/'));
  } catch (err) {
    needsSignIn = true;
    say('Could not start signing in: ' + (err instanceof RefusedError ? 'your machine is still asleep; try again in a moment' : err.message), 'signin');
  } finally {
    signInButton.disabled = false;
  }
}
signInButton.addEventListener('click', signIn);

// ---- finishing a claim whose answer was lost -----------------------------------------------------

// checkSetUp reads the machine's chain in a signed-in session and offers to finish setting the
// machine up when the operator's certificates are not in it, which is a claim whose answer never
// reached the account service.
let finishingNow = false;
async function checkSetUp() {
  if (finishingNow) return;
  let m;
  try { m = await request('/hosted/chain').then(parse); } catch { return; }
  if (m.error) return;
  if (m.needsCustody) { sayCustody(m.restored); return; }
  if (!m.hosted && !certifiedAt.recent()) {
    say('Setting up this machine did not finish: the operator of ' + DOMAIN + ' has not certified it as a machine it hosts for you.', 'finish');
    return;
  }
  if (m.address && !m.address.confirmed) sayAddress(m.address);
}

// finishSetUp sends the account service the machine's chain with an assertion of the user's passkey
// over the account service's challenge, which the passkey makes on this page.
async function finishSetUp() {
  if (finishingNow) return;
  finishingNow = true;
  finishButton.disabled = true;
  say('Finishing setting up this machine…');
  try {
    await wakeUp();
    await whileWaking(open);
    const m = await request('/hosted/chain').then(parse);
    if (m.error) throw new Error(m.error);
    let done = m.hosted;
    if (!done) {
      try { await finishClaim(ACCOUNT, m); } catch (err) { if (!(err instanceof CertifiedError)) throw err; done = true; }
    }
    certifiedAt.set();
    say(done ? '' : 'The operator of ' + DOMAIN + ' is certifying this machine as one it hosts for you.');
  } catch (err) {
    say('Setting up this machine did not finish: ' + (err instanceof AsleepError ? 'your machine is asleep; try again in a moment' : err.message), 'finish');
  } finally {
    finishingNow = false;
    finishButton.disabled = false;
  }
}
finishButton.addEventListener('click', finishSetUp);

// ---- where the machine runs --------------------------------------------------------------------

// A machine whose chain carries no record, signed by the user's passkey, of where it runs is refused
// by every colleague's machine, as after it was restored with a new key (D-367, a machine restored
// from a copy taken while it ran is given a new key). The page has the passkey sign it on a session
// that needs no sign-in, so that one tap on the signing page is all it takes in any browser.

// sayAddress tells the user that their email address is unconfirmed, and what that holds back: the
// machine holds no images until it is confirmed, and pauses on the date its operator set (D-440).
function sayAddress(a) {
  const when = a.pausesAt ? new Date(a.pausesAt).toLocaleDateString() : '';
  say(a.paused
    ? 'Your email address ' + a.address + ' is unconfirmed, so this machine is paused: it shares nothing with your colleagues or your cloud sessions until you tap the link ' + DOMAIN + ' sent you. You can have the link sent again from your account at account.' + DOMAIN + '.'
    : 'Your email address ' + a.address + ' is unconfirmed. Until you tap the link ' + DOMAIN + ' sent you, this machine keeps no pictures pasted into turns' + (when ? ', and on ' + when + ' it pauses until you do.' : '.'));
}

function sayCustody(restored) {
  custodyOffer = (restored ? 'Your machine was restored with a new key after the server it ran on was lost. ' : 'Your passkey has not signed where your machine runs. ')
    + 'Your colleagues\' machines refuse it until your passkey signs that it is your machine hosted by ' + DOMAIN
    + '. It keeps everything it holds meanwhile, and shares it once you sign.';
  say(custodyOffer, 'custody');
}

// custodyStep opens a session for the custody line alone, sends it, and gives the machine's answer.
async function custodyStep(line) {
  await wakeUp();
  let vc = null;
  try {
    const conn = await whileWaking(dialMachine);
    vc = new ViewConn(conn, null);
    return parse(await withTimeout(vc.ask(new TextEncoder().encode(line + '\n'))));
  } catch (err) {
    return { error: err instanceof RefusedError ? 'your machine is still starting; try again in a moment' : err.message };
  } finally {
    if (vc) vc.close();
  }
}

// signCustody asks the machine for the record of where it runs and sends the user to the signing page
// with it, to come back here with what the passkey gave.
async function signCustody() {
  custodyButton.disabled = true;
  try {
    const a = await custodyStep('custody');
    if (a.error) { say('Could not ask your machine what to sign: ' + a.error, 'custody'); return; }
    if (!a.needed) { custodyOffer = null; say('Your passkey has already signed where your machine runs.'); setTimeout(() => say(''), 5000); return; }
    custodyKept.set();
    actKept.clear();
    location.assign(signURL(signPage(a.record.user), a.record, a.credential, location.origin + '/', a.retires));
  } finally {
    custodyButton.disabled = false;
  }
}
custodyButton.addEventListener('click', signCustody);

// finishCustody hands the machine what the passkey gave for the record.
async function finishCustody() {
  custodyOffer = null;
  say('Giving your machine your passkey\'s signature…');
  const s = custodySigned;
  custodySigned = null;
  const r = await custodyStep('custody ' + JSON.stringify({
    assertion: { authenticatorData: s.authenticatorData, clientDataJSON: s.clientDataJSON, signature: s.signature },
  }));
  if (r.error || r.status !== 'attested') {
    custodyOffer = 'Your machine did not take the signature: ' + (r.error || 'it gave an answer this page does not know') + '. Try again.';
    say(custodyOffer, 'custody');
    return;
  }
  say('Your passkey signed where your machine runs. Your colleagues\' machines take part with it again, and it shares what it holds.');
  setTimeout(() => say(''), 8000);
}

// ---- claiming a new machine ----------------------------------------------------------------------

// claimStep opens a session with the claim, sends one step of making the identity, and gives the
// machine's answer.
async function claimStep(path, body) {
  await wakeUp();
  let vc = null;
  try {
    const conn = await whileWaking(dialMachine);
    vc = new ViewConn(conn, null);
    const r = await vc.ask(new TextEncoder().encode(await claimLine(claiming.token, location.origin, await pageKey(), conn.handshakeHash) + '\n'));
    if (r.status !== 200) return { refused: dec.decode(r.body).trim() };
    return parse(await withTimeout(vc.post(path, JSON.stringify(body))));
  } catch (err) {
    return { error: err instanceof RefusedError ? 'your machine is still starting; try again in a moment' : err.message };
  } finally {
    if (vc) vc.close();
  }
}

// claimCard is the dialog that says where the claim stands while the page makes the user's identity:
// that it is asking the machine before it sends the user to the signing page, that the identity is
// being made once the user is back, and what failed, with a way to try again.
function claimCard() {
  const el = (tag, text, className) => {
    const e = document.createElement(tag);
    if (text !== undefined) e.textContent = text;
    if (className) e.className = className;
    return e;
  };
  const shade = el('div', undefined, 'dialogShade');
  const card = el('div', undefined, 'dialog');
  card.role = 'dialog';
  shade.appendChild(card);
  document.body.appendChild(shade);
  const title = el('h1', 'Make your cogmer identity');
  const show = (...nodes) => card.replaceChildren(title, ...nodes);
  const button = (text, onclick, className) => {
    const b = el('button', text, className);
    b.type = 'button';
    b.onclick = onclick;
    return b;
  };
  return { el, show, button };
}

// claimMachineNow runs the claim from where the page stands: the form before the passkey is made,
// each return from the signing page, and the account service's certificate once the identity is made.
async function claimMachineNow() {
  const { el, show, button } = claimCard();
  const failed = (msg, retry) => show(el('p', msg), button('Try again', retry));
  // A machine that refuses the claim has its user already, or was never this claim's, so the page
  // drops the claim and opens the machine as its user's page, which a browser whose key the machine
  // admitted when it made the identity reads at once, and which offers to finish setting up.
  const dropClaim = () => { claimKept.clear(); location.reload(); };
  const next = (res) => {
    if (res.refused) { show(el('p', 'Your machine did not take this page\'s claim: ' + res.refused), button('Continue', dropClaim)); return; }
    if (res.error) { failed(res.error, form); return; }
    if (res.status === 'create') { location.assign(createURL(signPage(null), res.create || '', location.origin + '/', res.templates)); return; }
    if (res.status === 'sign') { location.assign(signURL(signPage(res.record.user), res.record, res.credential, location.origin + '/')); return; }
    failed('Your machine gave an answer this page does not know.', form);
  };
  async function certify() {
    show(el('p', 'Your identity is made. Asking the operator of ' + DOMAIN + ' to certify this machine as one it hosts for you…'));
    try {
      await claimMachine(ACCOUNT, claiming.token, claiming.machine);
    } catch (err) {
      failed('The operator of ' + DOMAIN + ' did not certify this machine yet: ' + err.message, certify);
      return;
    }
    const then = claiming.then;
    claimKept.clear();
    certifiedAt.set();
    claiming = null;
    if (returnPage(then)) { location.assign(returnPage(then)); return; }
    location.reload();
  }
  // form asks the machine for the records the passkey is to sign and sends the user to the signing
  // page with them at once. The signing page asks the name colleagues will see, as it does for a
  // computer, and says what this page sends, so that the press there that gives the name is the press
  // that makes the passkey, and the user presses nothing here first (D-426, the signing page asks
  // whether the user is new to cogmer before it asks for a passkey; D-428, the passkey pages put the
  // action first, and what they disclose below it behind one control).
  async function form() {
    const inv = claiming.invitation;
    const carried = inv && inv.room
      ? [el('p', (inv.from ? inv.from + '\u2019s invitation' : 'The invitation') + ' to ' + inv.room + ' comes with you: the second tap, which signs for your new identity, also accepts it.', 'sub carried')]
      : [];
    show(el('p', 'Asking your machine for what your passkey signs…', 'sub'), ...carried);
    next(await claimStep('/identity/passkey/create', { displayName: '', machineName: hostedName(DOMAIN) }));
  }
  // join has the machine join the identity the user has, with the record the account service handed
  // this page, and is tried again with the same record when none of the user's machines answers.
  async function join() {
    show(el('p', 'Adding this machine to your cogmer identity. One of your machines that is on adds it…'));
    const res = await claimStep('/identity/passkey/join', claiming.join);
    if (res.status === 'created' && res.chain) {
      claiming = { token: claiming.token, then: claiming.then, machine: { chain: res.chain, custody: res.custody, credential: res.credential } };
      claimKept.set(claiming);
      certify();
      return;
    }
    if (res.refused) { next(res); return; }
    failed((res.error || 'Your machine gave an answer this page does not know.') + ' Your passkey has signed already, so trying again needs no tap.', join);
  }
  if (claiming.machine) { certify(); return; }
  if (claiming.join) { join(); return; }
  if (created || signed) {
    show(el('p', 'Making your identity…'));
    const res = created
      ? await claimStep('/identity/passkey/created', { id: created.id, publicKey: created.publicKey, signed: createdSignatures(created), task: created.task || undefined, accepts: created.accepts || undefined, name: created.name || undefined })
      : await claimStep('/identity/passkey/signed', {
        id: signed.id, authenticatorData: signed.authenticatorData, clientDataJSON: signed.clientDataJSON, signature: signed.signature,
      });
    created = null;
    signed = null;
    if (res.status === 'created' && res.chain) {
      claiming = { token: claiming.token, then: claiming.then, machine: { chain: res.chain, custody: res.custody, credential: res.credential } };
      claimKept.set(claiming);
      certify();
      return;
    }
    next(res);
    return;
  }
  form();
}

// ---- the view ----------------------------------------------------------------------------------

let roomStream = null;
const earlier = window.cogmerPoll.earlierButton(async () => {
  await wakeUp();
  if (roomStream && roomStream.loadEarlier) roomStream.loadEarlier();
});

// A room this page's machine does not hold is read from a machine of the user's that does (D-375, a
// user's page reads each ordinary room of theirs from a machine of theirs that holds it), through the
// relay at the page's own origin, with a request this page's machine signs for each session. The
// page learns that from the list of rooms, and roomRequest reads the room from wherever it is held.
let elsewhere = null;
const elsewhereNote = document.createElement('div');
elsewhereNote.id = 'elsewhere';
elsewhereNote.style.cssText = 'max-width:820px;margin:16px auto 0;padding:8px 12px;font-size:13px;color:var(--dim);border-left:3px solid var(--line);background:var(--card)';
elsewhereNote.hidden = true;
async function roomRequest(path) {
  if (elsewhere === null) {
    const list = await request('/rooms').then(parse);
    const r = Array.isArray(list) ? list.find((x) => x.name === room) : null;
    elsewhere = r && r.elsewhere ? elsewhereReader(r, {
      relay: RELAY,
      sign: (body) => open().then((h) => withTimeout(h.post('/room/read', JSON.stringify(body)))).then(parse),
      opened(machine) { elsewhereNote.textContent = where(machine); elsewhereNote.hidden = false; },
    }) : false;
  }
  if (!elsewhere) return request(path);
  try {
    return await elsewhere(path);
  } catch (err) {
    elsewhereNote.textContent = 'This room is held on another machine of yours, and this page could not read it there: ' + err.message;
    elsewhereNote.hidden = false;
    throw err;
  }
}

function stream(path) {
  return window.cogmerPoll.stream(path, path.startsWith('/stream?') ? roomRequest : request, {
    pollEvery: POLL_EVERY,
    showEarlier: earlier.show,
    earlierBusy: earlier.busy,
    earlierFailed: earlier.failed,
    room(es) { roomStream = es; },
  });
}

document.addEventListener('DOMContentLoaded', () => {
  const feed = document.getElementById('feed');
  if (feed) new MutationObserver(() => window.cogmerPoll.showImages(feed, roomRequest)).observe(feed, { childList: true, subtree: true });
  if (feed && feed.parentNode) feed.parentNode.insertBefore(elsewhereNote, feed);
  // The user's machines are managed on the page, since a hosted user may have no computer to run a
  // command on.
  const status = document.querySelector('header .status');
  if (status) machineKnown.then(() => {
    const mine = document.createElement('button');
    mine.type = 'button';
    mine.id = 'cogmerMachinesButton';
    mine.textContent = 'Your machines';
    mine.style.cssText = 'font:inherit;font-size:12px;background:none;color:inherit;border:1px solid var(--edge,var(--line));border-radius:8px;padding:2px 10px;cursor:pointer';
    mine.addEventListener('click', () => { wakeUp(); openMachines(machinesAPI); });
    status.prepend(mine);
  }, () => { /* no machine, so nothing to manage */ });
  // Opening a room is a request the user makes, so it wakes the machine on its way.
  const list = document.getElementById('roomList');
  if (list) list.addEventListener('click', (ev) => { if (ev.target.closest('a')) wakeUp(); });
});

window.addEventListener('hashchange', () => location.reload());

// A page shown again after a while hidden starts again, since its connection is dead by then, and a
// page that is not shown does not try to reach a sleeping machine.
const RELOAD_AFTER_HIDDEN = 15000;
let hiddenAt = null;
document.addEventListener('visibilitychange', () => {
  if (document.hidden) { hiddenAt = Date.now(); return; }
  if (hiddenAt !== null && Date.now() - hiddenAt > RELOAD_AFTER_HIDDEN) location.reload();
  hiddenAt = null;
});
window.addEventListener('pageshow', (ev) => { if (ev.persisted) location.reload(); });

// roomsPending is what the rooms pane shows before its first list in place of loading: that the
// machine is asleep, with the way to wake it, or that the browser has to sign in. Each is one node,
// which the pane shows again each time it draws, so that a click on its button is not lost.
const pendingNote = (text) => Object.assign(document.createElement('div'), { className: 'none', textContent: text });
const signInNote = pendingNote('Sign in with your passkey, at the top of the page, to see your rooms.');
const wakingNote = pendingNote('Waking your machine…');
const asleepNote = pendingNote('Your machine is asleep, so this page has no rooms to show until it wakes.');
const asleepWake = Object.assign(document.createElement('button'), { type: 'button', textContent: 'Wake your machine' });
asleepWake.style.cssText = 'display:block;margin-top:8px;font:inherit;padding:4px 12px';
asleepWake.addEventListener('click', wakeNow);
asleepNote.append(asleepWake);
function roomsPending() {
  if (needsSignIn) return signInNote;
  if (!asleep) return null;
  return Date.now() < wakingUntil ? wakingNote : asleepNote;
}

// machineDistribution is the distribution the user's domain publishes, as the machine last read its
// domain's release document, or null when the machine has read none or cannot be asked (D-468, each
// domain publishes the distribution its users install from beside the newest release's version). The
// page asks its machine rather than the domain, so that its policy contacts only its own origin
// (D-369, a hosted page reaches every service through its own origin), and checks what the machine
// gives as a page that reads the document itself does. It is asked once for the page.
let distributionAsked = null;
function machineDistribution() {
  if (!distributionAsked) {
    distributionAsked = request('/identity/state').then(parse)
      .then((st) => checkDistribution({ marketplace: st.marketplace, installer: st.installer }), () => null);
  }
  return distributionAsked;
}

// pluginStep is the one-time step before either button can work: cogmer's plugin added to the user's
// Claude account from the marketplace the user's domain publishes, named with a button that copies
// it, or, while the page has no marketplace from its machine, in the words of the start page of the
// operator's domain, which names it; and the operator's domain allowed in the network access of a
// Claude Code environment. It says that the session a button opens asks for the user's passkey before
// it joins, and what the user sees once it has. It is a closed section under the buttons, which the
// user opens the first time, and it is gone once the user says it is done in this browser, which is
// the only place the page can tell, since nothing it reads says whether the plugin is added; it is
// null then. The room's page draws its standing again at each update, so the section is made once
// and drawn again as it is, and keeps whether the user opened or closed it.
const PLUGIN_DONE = 'cogmer.pluginAdded';
let pluginSection = null;
function pluginDone() {
  try { return localStorage.getItem(PLUGIN_DONE) === '1'; } catch { return false; }
}
function pluginStep() {
  if (pluginDone()) return null;
  if (pluginSection) return pluginSection;
  const d = pluginSection = document.createElement('details');
  d.className = 'pluginStep';
  const summary = document.createElement('summary');
  summary.textContent = 'First time? Add cogmer to Claude first';
  const add = document.createElement('p');
  const start = 'https://' + DOMAIN + '/start#claude-account';
  addCogmerStep(add, null, start);
  machineDistribution().then((dist) => { if (dist) addCogmerStep(add, dist, start); });
  const net = document.createElement('p');
  networkStep(net, DOMAIN);
  const then = document.createElement('p');
  then.textContent = 'The new session then gives you a link where your passkey approves it, and joins the room once you do. It has worked when this card is gone and that session\u2019s turns appear here.';
  const ok = Object.assign(document.createElement('button'), { type: 'button', textContent: 'Done, hide this' });
  ok.addEventListener('click', () => {
    try { localStorage.setItem(PLUGIN_DONE, '1'); } catch { /* it shows again next time */ }
    d.remove();
  });
  d.append(summary, add, net, then, ok);
  return d;
}

// bringClaude is what a room's card on this page, which a hosted machine serves and which runs no
// sessions, asks the user to do to bring Claude in, under the card's heading and the line that says
// where the user stands, in the order the user reads it: the line that says Claude may show a caution
// and that a Claude Code session needs an environment that reaches the user's domain, directly before
// the buttons that open a new Claude Code session on the web and a new Cowork session with the join
// command filled in and unsent (D-406, a next step a cogmer page asks of the user opens Claude with the
// command filled in); the one-time step of adding cogmer to Claude, closed; and last the command to
// send by hand. The room's page shows the card when no session of the user's is in the room (D-464,
// accepting an invitation by link is a pending join).
function bringClaude(line) {
  const q = encodeURIComponent(line);
  const small = (cls) => Object.assign(document.createElement('p'), { className: 'small ' + cls });
  const caution = small('caution');
  caution.append('Claude may show a caution about running a prompt from a link. In Claude Code, use an environment that can reach ',
    Object.assign(document.createElement('code'), { textContent: '*.' + DOMAIN }), '.');
  const buttons = document.createElement('p');
  buttons.className = 'buttons';
  const web = Object.assign(document.createElement('a'), { className: 'primary', textContent: 'Open in Claude Code on the web', href: 'https://claude.ai/code/new?q=' + q, target: '_blank', rel: 'noopener' });
  const cowork = Object.assign(document.createElement('a'), { textContent: 'Open in Cowork', href: 'claude://cowork/new?q=' + q });
  buttons.append(web, cowork);
  const manual = small('manual');
  manual.append('Or send ', Object.assign(document.createElement('code'), { textContent: line }), ' in a new session yourself.');
  return [caution, buttons, pluginStep(), manual].filter(Boolean);
}

window.cogmerView = {
  room,
  bringClaude,
  stream,
  post,
  // read is a read the view asks for once, such as the invitations by link that await a reply, in
  // the signed-in session.
  read: (path) => request(path).then(parse),
  roomsPending,
  connDown,
  roomHref(name) {
    return location.pathname + '#' + new URLSearchParams({ r: name }).toString();
  },
  actSigned,
  // actReturn keeps the room of an act, and the name an invitation is for, while the user is on the
  // signing page, and is where that page brings them back.
  actReturn(kept) {
    actKept.set(kept);
    machinesKept.clear();
    custodyKept.clear();
    return location.origin + '/';
  },
};

document.addEventListener('DOMContentLoaded', async () => {
  try {
    await machineKnown;
  } catch (err) {
    say('This page could not learn which machine is yours: ' + err.message + '. Reload it to try again.');
    return;
  }
  if (!(await supported())) {
    say('This browser cannot open a session with your machine. A current Chrome, Safari, Firefox or Edge can.');
  } else if (claiming) {
    claimMachineNow();
  } else if (custodySigned) {
    finishCustody();
  } else if (machinesSigned) {
    openMachines(machinesAPI, machinesSigned);
    machinesSigned = null;
  } else if (custodyAsked) {
    custodyAsked = false;
    history.replaceState(null, '', location.pathname + location.search);
    sayCustody(true);
  }
});
