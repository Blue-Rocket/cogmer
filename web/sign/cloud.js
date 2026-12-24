// The page of a passkey user's cloud session (D-382, a passkey user's cloud session's link opens a page
// on their domain that reads the room and signs the session's joining). It is served on the user's
// domain beside the signing page, at https://sign.<domain>/sign/cloud.html, which makes the passkey's
// assertions it gets count (D-411, a passkey's assertion counts only when made at sign.<domain>), and the link a command in the session prints carries in its fragment the
// key the session registered with the relay, the token and the room. It dials the session through the
// domain's relay at its own origin with the Noise handshake of D-341 (a page uses the same relay and
// dial, with a Noise handshake to the machine key's X25519 form), reads the room as the page of D-302 does with the ViewConn and polling of poll.js, which runs before it, and while the session asks
// to take part in the room, shows what it asks and has the passkey sign it (cloud-join.js). The link
// alone reads nothing: the page reads a room only once the user's passkey has signed it in on this
// browser, which admits a key the page keeps, so later visits sign in with that key and no tap
// (cloud-signin.js; D-422, a cloud session's page reads nothing until the user's passkey signs in that
// browser). It defines the cogmerView object the view's own script, which runs after it, looks for.

import { dial, supported, RefusedError } from './relay-client.js';
import { siteOf } from './record.js';
import { askJoin, checkAsk, shown, signJoin, sendJoin, passkeyAssertion } from './cloud-join.js';
import { keyIn, askChallenge, signIn } from './cloud-signin.js';
import { makePageKey, proof } from './session.js';
import { askTask, checkTaskAsk, shown as shownTask, signTask, sendTask, signInFor, roomLookup, foundRoom } from './cloud-task.js';
import { pending, known, pendingTaskRecord, pendingApproval } from './memory.js';

const { ViewConn, showImages: showImagesBy } = window.cogmerPoll;

const SITE = siteOf(location.hostname);
const RELAY = 'wss://' + location.host + '/.cogmer/relay';
const DIAL_WITHIN = 15000;
const REQUEST_WITHIN = 10000;
const POLL_EVERY = 3000;

// A page opened at #resume is the cloud task's page the user left to set an identity up, which the
// page kept in this browser (D-386).
if (location.hash === '#resume' && pending.get()) {
  location.replace(location.pathname + '#' + pending.get());
  pending.clear();
}
const params = new URLSearchParams(location.hash.slice(1));
const key = params.get('m');
const token = params.get('k');
const room = params.get('r') || '';

// ---- what the page says --------------------------------------------------------------------------

function element(tag, css, text) {
  const e = document.createElement(tag);
  if (css) e.style.cssText = css;
  if (text) e.textContent = text;
  return e;
}

// oneLine is a row a user recognizes as one line of the panel, such as "Room: haze-creek".
const oneLine = ([k, v]) => element('p', 'margin:0 0 .3em;word-break:break-word', k + ': ' + v);

// rowsOf is a record's rows as the page shows them: the names a user recognizes on the panel, each as
// one line, and every key, the expiry and the room's identifier in full behind one closed control
// (D-459, a signing card names only what the user recognizes, with every key behind one closed
// control). The row named What is the panel's own heading, and is left out.
function rowsOf(lines) {
  const plain = element('div', 'margin:0 0 .5em');
  const pair = ([k, v]) => [element('dt', 'color:#555', k), element('dd', 'margin:0 0 .3em', v)];
  plain.replaceChildren(...lines.filter(([k, , t]) => k !== 'What' && !t).map(oneLine));
  const technical = lines.filter(([, , t]) => t);
  const details = element('details', 'margin:0 0 .5em');
  if (technical.length) {
    const inner = element('dl', 'margin:.5em 0 0;word-break:break-all;font-size:13px');
    inner.replaceChildren(...technical.flatMap(pair));
    details.append(element('summary', 'cursor:pointer', 'Technical details'), inner);
  } else {
    details.hidden = true;
  }
  return [plain, details];
}

// cardsOf is the cards of several records one tap signs, each titled by what it does for the user
// with the names a user recognizes beneath, each as one line, and one closed control beneath the
// cards that holds every key, the expiry and the room's identifier of each, under each card's title
// (D-459). A card with nothing but its title, such as the line that the records above are signed
// together, is a line.
function cardsOf(cards) {
  const out = [];
  const inner = element('div', 'margin:.5em 0 0;word-break:break-all;font-size:13px');
  const pair = ([k, v]) => [element('dt', 'color:#555', k), element('dd', 'margin:0 0 .3em', v)];
  for (const lines of cards) {
    const what = (lines.find(([k]) => k === 'What') || [])[1] || '';
    const plain = lines.filter(([k, , t]) => k !== 'What' && !t);
    const technical = lines.filter(([, , t]) => t);
    const card = element('div', 'margin:0 0 .5em');
    card.append(element('p', 'margin:0;font-style:' + (plain.length || technical.length ? 'normal' : 'italic'), what));
    card.append(...plain.map(oneLine));
    out.push(card);
    if (technical.length) {
      const dl = element('dl', 'margin:0 0 .5em');
      dl.replaceChildren(...technical.flatMap(pair));
      inner.append(element('p', 'margin:.5em 0 0;font-weight:600', what), dl);
    }
  }
  const details = element('details', 'margin:0 0 .5em');
  if (inner.childNodes.length) {
    details.append(element('summary', 'cursor:pointer', 'Technical details'), inner);
  } else {
    details.hidden = true;
  }
  return [...out, details];
}

// CONFIRM is what a panel says while the browser's passkey prompt is up.
const CONFIRM = 'Confirm with your passkey in the window your browser opened.';

// The banner says only what the user has to act on. It is the first thing on the page and takes its
// own space above the header, so that showing it moves the page down and covers nothing.
const banner = element('div', 'padding:.5em 1em;background:#fff3cd;color:#664d03;font:14px system-ui;text-align:center');
banner.id = 'cogmerCloudBanner';
banner.hidden = true;
function say(text) {
  banner.textContent = text || '';
  banner.hidden = !text;
}

// The panel that asks the user to approve the session's joining the room sits above the feed, and goes
// once the session holds the record.
const panel = element('section', 'max-width:40em;margin:16px auto;padding:12px 16px;border:2px solid #b58900;border-radius:8px;font:15px/1.5 system-ui;background:#fffdf3;color:#1b1b1b');
panel.hidden = true;
const panelAsk = element('p', 'margin:0 0 .5em;font-weight:600');
const panelWhat = element('div');
const panelNote = element('p', 'margin:0 0 .5em', 'Approve only a link that your own cloud session printed for you. cogmer never sends this link to you, so if someone sent it to you, do not approve it. Once you approve, your colleagues’ machines and your own take part with this session in the room, and it speaks as you there.');
const approve = element('button', 'font:inherit;padding:.5em 1em', 'Approve with my passkey');
approve.type = 'button';
const panelOut = element('p', 'margin:.5em 0 0;color:#a40000');
const panelBusy = element('p', 'margin:.5em 0 0');
panel.append(panelAsk, panelWhat, panelNote, approve, panelBusy, panelOut);

// The panel that asks the user to approve a cloud task, which certifies the task's
// key and approves it for the room its command named with one tap (D-386), which also signs this
// browser in (D-460, one passkey tap approves a cloud task and signs in the browser that approves it),
// and offers a user with no passkey yet the two places their identity can live.
const taskPanel = element('section', panel.style.cssText);
taskPanel.hidden = true;
const taskAsk = element('p', 'margin:0 0 .5em;font-weight:600');
const taskWhat = element('div');
const taskNote = element('p', 'margin:0 0 .5em', 'Approve only a link that your own cloud task printed for you. cogmer never sends this link to you, so if someone sent it to you, do not approve it. Once you approve, the task speaks as you, and your machines renew its approval while it runs.');
const taskApprove = element('button', 'font:inherit;padding:.5em 1em', 'Approve this task with my passkey');
taskApprove.type = 'button';
const noPasskey = element('button', 'font:inherit;padding:.5em 1em;margin-left:.5em', 'I have no cogmer passkey yet');
noPasskey.type = 'button';
const taskOut = element('p', 'margin:.5em 0 0;color:#a40000');
const taskBusy = element('p', 'margin:.5em 0 0', CONFIRM);
taskBusy.hidden = true;
// taskResult says what the command the user approved did, and where the user goes next.
const taskResult = element('div', 'margin:.5em 0 0');
taskResult.hidden = true;
// On a cloud task's page a hosted machine is the main way in, and a computer of the user's own is a
// smaller link beneath it that says what changes (D-390, the cloud task's page offers a user with no
// passkey a hosted machine first and a computer of their own beneath it).
const firstTime = element('div', 'margin:.75em 0 0');
firstTime.hidden = true;
const hosted = element('button', 'font:inherit;font-weight:600;padding:.6em 1.2em', 'Get a hosted machine');
hosted.type = 'button';
const ownComputer = element('a', 'font-size:14px', 'Use a computer of my own');
ownComputer.href = '#';
const computerSteps = element('div', 'margin:.5em 0 0');
computerSteps.hidden = true;
const startLink = element('a', '', 'the start page');
startLink.href = 'https://' + SITE + '/start';
const startLine = element('p', 'margin:0');
startLine.append('Or follow ', startLink, '.');
computerSteps.append(
  element('p', 'margin:0 0 .25em', 'On your computer, in a Claude Code session, run these two commands one at a time, then run /cogmer:start in a new session there, which makes your passkey:'),
  element('pre', 'margin:0 0 .5em;white-space:pre-wrap', '/plugin marketplace add Blue-Rocket/cogmer-plugin\n/plugin install cogmer@blue-rocket'),
  element('p', 'margin:0 0 .25em', 'The passkey you make there approves this task too, and the task starts sharing when you open this page again.'),
  startLine,
);
const ownLine = element('p', 'margin:.75em 0 0;font-size:14px');
ownLine.append(ownComputer, ': no operator holds your rooms, and your tasks share only while that computer is on.');
firstTime.append(
  element('p', 'margin:0 0 .5em', 'Your identity is a passkey, and it needs a machine that keeps your rooms and renews your tasks while they run. cogmer hosts one for you:'),
  hosted,
  ownLine,
  computerSteps,
);
ownComputer.onclick = (e) => { e.preventDefault(); computerSteps.hidden = false; };
taskPanel.append(taskAsk, taskWhat, taskNote, taskApprove, noPasskey, taskBusy, taskOut, taskResult, firstTime);

// The line that says the session's plugin is older than the newest release, which the session reads
// from its domain, with where the user updates it (D-455, a cloud session or a user's own computer
// says when its plugin is older than the newest release). It is on this page, which only the user who holds the link sees.
const outdated = element('p', 'max-width:40em;margin:16px auto;padding:8px 16px;border:1px solid #b58900;border-radius:8px;font:14px/1.5 system-ui;background:#fffdf3;color:#1b1b1b');
outdated.hidden = true;

// The message for whoever sets the sandbox's allowed domains, when its proxy refused a name under the
// domain that the session needs (D-401, a daemon reaches its user's domain only at names under it).
const egress = element('div', outdated.style.cssText);
egress.hidden = true;

// The panel that asks the user to sign in with their passkey before the page reads anything of the
// session's rooms, shown while this browser holds no key the session admitted.
const signInPanel = element('section', panel.style.cssText);
signInPanel.hidden = true;
const signInAsk = element('p', 'margin:0 0 .5em', 'Sign in with your passkey to see this session\u2019s rooms in this browser. This browser stays signed in for this session.');
const signInButton = element('button', 'font:inherit;padding:.5em 1em', 'Sign in with my passkey');
signInButton.type = 'button';
const signInOut = element('p', 'margin:.5em 0 0;color:#a40000');
const signInBusy = element('p', 'margin:.5em 0 0', CONFIRM);
signInBusy.hidden = true;
signInPanel.append(signInAsk, signInButton, signInBusy, signInOut);

document.addEventListener('DOMContentLoaded', () => {
  document.body.prepend(banner);
  const feed = document.getElementById('feed');
  if (feed && feed.parentNode) feed.parentNode.insertBefore(outdated, feed);
  if (feed && feed.parentNode) feed.parentNode.insertBefore(egress, feed);
  if (feed && feed.parentNode) feed.parentNode.insertBefore(taskPanel, feed);
  if (feed && feed.parentNode) feed.parentNode.insertBefore(signInPanel, feed);
  if (feed && feed.parentNode) feed.parentNode.insertBefore(panel, feed);
  const exp = document.getElementById('export');
  if (exp) exp.hidden = true;
  if (feed) new MutationObserver(() => showImagesBy(feed, request)).observe(feed, { childList: true, subtree: true });
});

// ---- the connection --------------------------------------------------------------------------------

let conn = null;
let dialing = null;

// The page's key, kept in this browser's IndexedDB for this origin as a key the page cannot export,
// which the session admits once the passkey signs the page in.
function keyDB() {
  return new Promise((resolve, reject) => {
    const r = indexedDB.open('cogmer-cloud', 1);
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

// Each connection signs in with the page's key when the session admitted it. A session of an earlier
// release knows no sign-in, answers 404, and reads without one.
async function keySignIn(vc, hash) {
  try {
    const status = await withTimeout(keyIn((p, b) => vc.post(p, b), await pageKey(), hash));
    return status === 200 || status === 404;
  } catch {
    return false;
  }
}

// Requests for anything of a room wait until the connection is signed in.
let signedInWaiters = [];
function whenSignedIn() {
  return connect().then((c) => c.signedIn ? c : new Promise((resolve) => signedInWaiters.push(resolve)).then(() => connect()));
}
function signedInNow(c) {
  c.signedIn = true;
  signInPanel.hidden = true;
  const w = signedInWaiters;
  signedInWaiters = [];
  for (const f of w) f();
  openFinishedRoom();
}

// offerSignIn shows the sign-in panel once the session has a user whose passkey signs in, which a task
// has only once its user approves it. The browser that approves a task is signed in by the same tap,
// so the panel is for every later browser (D-460).
async function offerSignIn() {
  let ch;
  try { ch = await askChallenge(request); } catch { return; }
  if (!ch) return;
  signInButton.onclick = async () => {
    signInButton.disabled = true;
    signInOut.textContent = '';
    signInBusy.hidden = false;
    try {
      const c = await connect();
      const fresh = await askChallenge((p) => withTimeout(c.get(p)));
      await signIn((p, b) => withTimeout(c.post(p, b)), fresh, await pageKey(), c.hash, SITE, passkeyAssertion);
      signedInNow(c);
    } catch (err) {
      signInOut.textContent = 'You are not signed in: ' + (err.name ? err.name + ': ' : '') + err.message;
    } finally {
      signInButton.disabled = false;
      signInBusy.hidden = true;
    }
  };
  signInPanel.hidden = false;
}

// asleep is true from a dial the relay refused, or that did not complete within DIAL_WITHIN, until one
// completes. A session whose container paused is gone from the relay, which refuses the dial at once
// (D-337, the relay refuses a dial to a key no machine has registered), and that is a normal state that
// needs nothing of the user. unreachable is why a dial failed otherwise, such as a machine that does
// not hold the key the link names, until one completes. The header's status line says each, and the
// banner neither, since the page tries again by itself.
let asleep = false;
let unreachable = null;
const ASLEEP = 'your session is asleep; it wakes when you send it a message';
class DialTimeout extends Error {}
const asleepNote = element('div', '', 'Your session is asleep, so this page has no rooms to show until it wakes. It wakes when you send it a message.');
asleepNote.className = 'none';

// connect gives the connection, dialing once at a time when there is none, and takes the session to be
// asleep when the relay refuses the dial or it does not complete within DIAL_WITHIN.
function connect() {
  if (conn) return Promise.resolve(conn);
  if (!key || !token) return Promise.reject(new Error('this page needs the link from your cloud session'));
  if (!dialing) {
    dialing = dial(RELAY, key).then(async (c) => {
      const vc = new ViewConn(c, token);
      vc.hash = c.handshakeHash;
      vc.signedIn = await keySignIn(vc, c.handshakeHash);
      conn = vc;
      asleep = false;
      unreachable = null;
      if (vc.signedIn) signedInNow(vc); else offerSignIn();
      return conn;
    }).finally(() => { dialing = null; });
  }
  let timer;
  const limit = new Promise((_, reject) => { timer = setTimeout(() => reject(new DialTimeout('asleep')), DIAL_WITHIN); });
  return Promise.race([dialing, limit]).finally(() => clearTimeout(timer)).catch((err) => {
    asleep = err instanceof RefusedError || err instanceof DialTimeout;
    unreachable = asleep ? null : err.message;
    throw err;
  });
}

// withTimeout gives a request a limit, since a sleeping session answers nothing and closes nothing.
function withTimeout(promise) {
  let timer;
  const limit = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('the session did not answer')), REQUEST_WITHIN); });
  return Promise.race([promise, limit]).finally(() => clearTimeout(timer));
}

// What the link alone reaches: the sign-in, a task's approval, the plugin's age and the sandbox's
// refused hosts. Everything else waits for the sign-in.
const OPEN = ['/signin', '/task', '/release', '/egress', '/healthz'];
const open = (path) => OPEN.some((p) => path === p || path.startsWith(p + '/') || path.startsWith(p + '?'));
function over(ask, path) {
  return (open(path) ? connect() : whenSignedIn()).then((c) => withTimeout(ask(c))).catch((err) => {
    if (conn) { conn.close(); conn = null; }
    throw err;
  });
}
const request = (path) => over((c) => c.get(path), path);
const post = (path, body) => over((c) => c.post(path, body), path);

// ---- the session's joining the room -----------------------------------------------------------------

let asked = false;

// checkJoin asks the session about the room once the page reads it, and shows the panel while the
// session waits for the user's approval.
async function checkJoin() {
  if (asked || !room) return;
  asked = true;
  let ask;
  try {
    ask = await askJoin(request, room);
  } catch (err) {
    asked = false;
    return;
  }
  if (ask.joined) return;
  let record;
  try {
    record = checkAsk(ask, SITE);
  } catch (err) {
    panelAsk.textContent = 'This page will not sign what the session asked: ' + err.message;
    approve.hidden = true;
    panel.hidden = false;
    return;
  }
  // A room is named by its name; its identifier is among the technical details (D-459).
  const roomWords = ask.roomName ? 'the room ' + ask.roomName : 'one of your rooms';
  panelAsk.textContent = 'This cloud session wants to join ' + roomWords + ' for you.';
  panelWhat.replaceChildren(...rowsOf(await shown(ask, record)));
  approve.onclick = async () => {
    approve.disabled = true;
    panelOut.textContent = '';
    panelBusy.textContent = CONFIRM;
    try {
      await sendJoin(post, await signJoin(record, SITE));
      panelAsk.textContent = 'You approved this session for ' + roomWords + '.';
      panelWhat.replaceChildren();
      panelNote.textContent = 'Your colleagues’ machines and your own take part with it there from now on.';
      approve.hidden = true;
    } catch (err) {
      panelOut.textContent = 'The session was not approved: ' + (err.name ? err.name + ': ' : '') + err.message;
    } finally {
      panelBusy.textContent = '';
      approve.disabled = false;
    }
  };
  panel.hidden = false;
}

// ---- a cloud task's approval ------------------------------------------------------------------------

// How long the page waits on each of the user's machines it asks for a room, and how many it asks.
const LOOKUP_WITHIN = 6000;
const LOOKUP_MACHINES = 4;

// findNamedRoom asks the user's machines this browser remembers, one at a time, for the identifier of
// the user's room called name, so that the one tap that approves the task names that room (D-403, a
// task's page that joins a room by its name reads the room's identifier from one of the user's
// machines before the tap). It resolves to the room, or to null when the browser remembers no machine
// or none answers with one room of that name.
async function findNamedRoom(name) {
  const mem = known();
  if (!mem.user || !mem.credential) return null;
  for (const m of mem.machines.slice(-LOOKUP_MACHINES).reverse()) {
    if (!m.startsWith('ed25519:')) continue;
    let vc = null;
    let timer;
    const limit = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('no answer')), LOOKUP_WITHIN); });
    try {
      const found = await Promise.race([limit, (async () => {
        vc = new ViewConn(await dial(RELAY, m.slice('ed25519:'.length)), null);
        return foundRoom(await vc.get(roomLookup(mem.credential, name)), name);
      })()]);
      if (found) return found;
    } catch {
      // That machine is off, or answered nothing; the next is asked.
    } finally {
      clearTimeout(timer);
      if (vc) vc.close();
    }
  }
  return null;
}

let taskAsked = false;
// finished is what the task said once the command the user approved completed.
let finished = null;

// The address of the Claude task the command was typed in, which the session sends in this form
// alone and the page links to in no other (B41).
const CLAUDE_TASK = /^https:\/\/claude\.ai\/code\/session_[A-Za-z0-9]{1,128}$/;
// The room the page opens once the task's command completes, kept across the load of the room's
// address, with what the page says there.
const FINISHED = 'cogmer.taskFinished';

// doneLine is the page's own line for a command that completed, from what the task says of it.
function doneLine(ask) {
  if (ask.op === 'create') return ask.roomName ? 'Done. Your room ' + ask.roomName + ' is ready, and this task is in it.' : 'Done. Your new room is ready, and this task is in it.';
  return 'Done. This task is in ' + (ask.roomName || 'the room') + '.';
}

// completion is what follows the done line: where the user invites a colleague, since this page acts
// for no machine (D-453, a cloud session's room-invite sends the user to their hosted machine's page
// to make an invitation link), and the way back to the task, as a link when the session sent the
// task's address.
function completion(ask) {
  const invite = element('p', 'margin:.5em 0 0', 'To invite a colleague, open the room on your machine\u2019s page and choose Invite a colleague by link.');
  let back;
  if (typeof ask.back === 'string' && CLAUDE_TASK.test(ask.back)) {
    back = element('p', 'margin:.5em 0 0');
    const a = element('a', '', 'Go back to your task in Claude');
    a.href = ask.back;
    a.rel = 'noreferrer';
    back.append(a, ' to carry on.');
  } else {
    back = element('p', 'margin:.5em 0 0', 'Go back to your task in Claude to carry on.');
  }
  return [invite, back];
}

// openFinishedRoom opens the room the approved command created or joined, once the browser is signed
// in to read it, at the room's own address on this page (D-077, every room has its own address in the
// view), and keeps what the page says there for that load.
function openFinishedRoom() {
  if (!finished || !conn || !conn.signedIn || !finished.roomName || finished.roomName === room) return;
  try {
    sessionStorage.setItem(FINISHED, JSON.stringify({ key, roomName: finished.roomName, op: finished.op, back: finished.back || '' }));
  } catch { /* the room opens with no line about the task */ }
  location.replace(window.cogmerView.roomHref(finished.roomName));
}

// keptFinish is what the page kept to say on the room's own address, once, for this session's key.
function keptFinish() {
  let kept = null;
  try {
    kept = JSON.parse(sessionStorage.getItem(FINISHED) || 'null');
    sessionStorage.removeItem(FINISHED);
  } catch { return null; }
  return kept && kept.key === key && kept.roomName === room ? kept : null;
}

// taskDone shows what the command the user approved did, asking the task again while it runs.
async function taskDone(deadline) {
  let ask;
  try { ask = await askTask(request); } catch { ask = null; }
  if (ask && ask.done) {
    finished = ask;
    taskResult.replaceChildren(element('p', 'margin:0;font-weight:600', doneLine(ask)), ...completion(ask));
    taskResult.hidden = false;
    openFinishedRoom();
    return;
  }
  if (ask && ask.failed) {
    const details = element('details', 'margin:.5em 0 0');
    details.append(element('summary', 'cursor:pointer', 'Details'), element('pre', 'margin:.5em 0 0;white-space:pre-wrap;font-size:13px', ask.failed));
    const line = ask.op === 'create' ? 'The room could not be created.' : 'This task could not join ' + (ask.roomName || 'the room') + '.';
    taskResult.replaceChildren(element('p', 'margin:0;color:#a40000', line), details);
    taskResult.hidden = false;
    return;
  }
  if (Date.now() < deadline) setTimeout(() => taskDone(deadline), 2000);
}

// checkTask asks the session whether it is a task waiting for its user's passkey, or one whose
// approval ran out, and shows the panel while it is.
async function checkTask() {
  if (taskAsked) return;
  taskAsked = true;
  let ask;
  try {
    ask = await askTask(request);
  } catch (err) {
    taskAsked = false;
    return;
  }
  if (!ask) return;
  // The room the approved command created or joined, opened here after the approval, says so once.
  const kept = !ask.record && keptFinish();
  if (kept) {
    taskAsk.textContent = doneLine(kept);
    taskResult.replaceChildren(...completion(kept));
    taskResult.hidden = false;
    taskApprove.hidden = noPasskey.hidden = taskNote.hidden = true;
    taskPanel.hidden = false;
    return;
  }
  if (!ask.record) {
    // A task someone else approved with their own passkey speaks for them, which the page says to a
    // user whose browser remembers another identity (D-386).
    const mine = known().user;
    if (ask.user && mine && ask.user !== mine) {
      taskAsk.textContent = 'This cloud task speaks for another cogmer user than the one this browser signed as. If you did not approve it, it is not yours: do not use it to share.';
      taskApprove.hidden = noPasskey.hidden = true;
      taskNote.hidden = true;
      taskPanel.hidden = false;
    }
    return;
  }
  let record;
  try {
    record = checkTaskAsk(ask);
  } catch (err) {
    taskAsk.textContent = 'This page will not sign what the task asked: ' + err.message;
    taskApprove.hidden = noPasskey.hidden = true;
    taskPanel.hidden = false;
    return;
  }
  // A join by name is approved for the room in the same tap when one of the user's machines this
  // browser remembers names it; otherwise the page asks for the room once the task has the lists.
  if (!ask.paused && ask.op === 'join' && !record.room && !record.founds && ask.roomName) {
    taskAsk.textContent = 'Finding your room ' + ask.roomName + ' on your machines\u2026';
    taskPanel.hidden = false;
    const found = await findNamedRoom(ask.roomName);
    if (found) record.room = found.room;
  }
  if (ask.paused) {
    taskAsk.textContent = 'This cloud task\u2019s approval ran out at ' + ask.expires + ', and none of your machines has renewed it, so its sharing is paused. Approve it again to share the turns it kept.';
    noPasskey.hidden = true;
  } else if (record.founds) {
    taskAsk.textContent = 'This cloud task asks to speak for you, and to create a new room.';
  } else if (record.room || ask.op === 'join') {
    taskAsk.textContent = 'This cloud task asks to speak for you, and to join ' + (ask.roomName ? 'the room ' + ask.roomName : 'one of your rooms') + '.';
  } else {
    taskAsk.textContent = 'This cloud task asks to speak for you.';
  }
  // A browser that is not signed in is signed in by the tap that approves the task, whose sign-in the
  // page shows on a card of its own (D-460).
  let signIn = null;
  if (!conn || !conn.signedIn) {
    try { signIn = signInFor(ask, record, await pageKey(), SITE); } catch { signIn = null; }
  }
  taskWhat.replaceChildren(...cardsOf(await shownTask(ask, record, signIn)));
  // A user with no passkey yet makes their identity elsewhere, and the signing page signs this task's
  // certificate with the first run's records, so that the task is approved with no tap of its own
  // when the user returns (D-397, a first run's records are signed by one passkey assertion over a
  // record that names each of their hashes).
  noPasskey.onclick = () => {
    firstTime.hidden = false;
    pendingTaskRecord.set({ record, roomName: ask.roomName || '', signIn });
    pending.set(location.hash.slice(1));
  };
  // A browser that has signed for no user is most likely a new user's, so the page leads with the
  // hosted machine, and approving with a passkey the user has elsewhere is the second button.
  if (!ask.paused && !known().user && !pendingApproval.get()) {
    noPasskey.onclick();
    noPasskey.hidden = true;
    taskApprove.textContent = 'I have a cogmer passkey: approve with it';
    taskPanel.insertBefore(firstTime, taskApprove);
  }
  hosted.onclick = () => {
    // The sign-up sends the user to their new machine's page, which sends them back to this page's
    // address with no token, since the page keeps the link's fragment in this browser.
    pendingTaskRecord.set({ record, roomName: ask.roomName || '', signIn });
    pending.set(location.hash.slice(1));
    location.assign('https://account.' + SITE + '/#' + new URLSearchParams({ return: location.origin + location.pathname + '#resume' }).toString());
  };
  const approved = (() => {
    const a = pendingApproval.get();
    const r = a && a.record;
    return r && r.session === record.session && r.expires === record.expires && (r.room || '') === (record.room || '') &&
      (r.founds || '') === (record.founds || '') ? a : null;
  })();
  // A task the first run approved already, with this browser's sign-in, is sent with no tap.
  taskApprove.onclick = async () => {
    taskApprove.disabled = true;
    taskOut.textContent = '';
    taskBusy.hidden = Boolean(approved);
    try {
      const c = await connect();
      const signed = approved || await signTask(record, SITE, ask, undefined, signIn);
      const by = signed.signIn ? await proof(await pageKey(), c.hash) : undefined;
      const sent = await sendTask((p, b) => withTimeout(c.post(p, b)), signed, by);
      if (approved) pendingApproval.clear();
      taskAsk.textContent = 'Approved.';
      taskWhat.replaceChildren();
      taskNote.hidden = true;
      taskResult.replaceChildren(element('p', 'margin:0', ask.op === 'create' ? 'Creating the room\u2026' : ask.op === 'join' ? 'Joining the room\u2026' : ''));
      taskResult.hidden = !(ask.op === 'create' || ask.op === 'join');
      taskApprove.hidden = noPasskey.hidden = true;
      firstTime.hidden = true;
      if (sent.signedIn) signedInNow(c); else if (!c.signedIn) offerSignIn();
      if (ask.op === 'create' || ask.op === 'join') taskDone(Date.now() + 240000);
    } catch (err) {
      taskOut.textContent = err.unanswered
        ? 'The task was not approved, because your passkey did not answer. Press the button again to choose your cogmer passkey.'
        : 'The task was not approved: ' + (err.name ? err.name + ': ' : '') + err.message +
          (err.name === 'NotAllowedError' ? ' If you have no cogmer passkey yet, choose “I have no cogmer passkey yet”.' : '');
    } finally {
      taskApprove.disabled = false;
      taskBusy.hidden = true;
    }
  };
  taskPanel.hidden = false;
  // The first run signed this task already, so it is sent at once.
  if (approved) taskApprove.onclick();
}

// ---- the plugin's age ------------------------------------------------------------------------------

// checkRelease asks the session for its plugin's version and the newest release's, and shows the line
// when the plugin is older. A session that cannot say, such as one of an earlier release, shows nothing.
async function checkRelease() {
  let st;
  try {
    const r = await request('/release');
    if (r.status !== 200) return;
    st = JSON.parse(new TextDecoder().decode(r.body));
  } catch {
    return;
  }
  if (!st || !st.outdated) return;
  outdated.textContent = 'This cloud session runs cogmer ' + st.version + ', and the newest release is ' + st.newest +
    '. Your Claude account\u2019s copy of the plugin has not updated: on claude.ai, under Settings, Customize, Plugins, open ' +
    'Manage marketplaces and choose Check for updates on cogmer\u2019s marketplace. A task started after that runs ' + st.newest + '.';
  outdated.hidden = false;
}

// ---- the sandbox's allowed domains ------------------------------------------------------------------

// checkEgress asks the session which names its sandbox's proxy refused, and shows the message the
// session gives for whoever sets the allowed domains, with a button that copies it.
async function checkEgress() {
  let st;
  try {
    const r = await request('/egress');
    if (r.status !== 200) return;
    st = JSON.parse(new TextDecoder().decode(r.body));
  } catch {
    return;
  }
  if (!st || !st.message) return;
  const text = element('pre', 'margin:0 0 .5em;white-space:pre-wrap;font:inherit', st.message);
  const copy = element('button', 'font:inherit;padding:.25em .75em', 'Copy the message');
  copy.type = 'button';
  copy.onclick = () => { navigator.clipboard.writeText(st.message).then(() => { copy.textContent = 'Copied'; }, () => {}); };
  egress.replaceChildren(text, copy);
  egress.hidden = false;
}

// ---- the view ---------------------------------------------------------------------------------------

let roomStream = null;
const earlier = window.cogmerPoll.earlierButton(() => { if (roomStream && roomStream.loadEarlier) roomStream.loadEarlier(); });

function stream(path) {
  return window.cogmerPoll.stream(path, request, {
    pollEvery: POLL_EVERY,
    firstData() { checkJoin(); },
    showEarlier: earlier.show,
    earlierBusy: earlier.busy,
    earlierFailed: earlier.failed,
    room(es) { roomStream = es; },
  });
}

window.addEventListener('hashchange', () => location.reload());

// A browser on a phone freezes a page that is not shown, and its connection is dead when it returns,
// so a page hidden for a while starts again, as the page of D-302 does.
const RELOAD_AFTER_HIDDEN = 15000;
let hiddenAt = null;
document.addEventListener('visibilitychange', () => {
  if (document.hidden) { hiddenAt = Date.now(); return; }
  if (hiddenAt !== null && Date.now() - hiddenAt > RELOAD_AFTER_HIDDEN) location.reload();
  hiddenAt = null;
});
window.addEventListener('pageshow', (ev) => { if (ev.persisted) location.reload(); });

window.cogmerView = {
  room,
  stream,
  connDown: () => asleep ? ASLEEP : unreachable ? 'could not reach your session (' + unreachable + ')' : null,
  roomsPending: () => asleep ? asleepNote : null,
  roomHref(name) {
    return location.pathname + '#' + new URLSearchParams({ m: key, k: token, r: name }).toString();
  },
};

document.addEventListener('DOMContentLoaded', async () => {
  if (!key || !token) {
    say('Open this page from the link a /cogmer: command gives in your cloud session.');
  } else if (!(await supported())) {
    say('This browser cannot open a session with your cloud session. A current Chrome, Safari, Firefox or Edge can.');
  } else {
    checkTask();
    checkRelease();
    checkEgress();
  }
});
