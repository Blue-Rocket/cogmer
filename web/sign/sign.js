// The signing page (D-309, a user's master key is a passkey for their domain's site).
// A page of the user's own daemon, or a hosted user's own page, sends the user here
// with what to do in the address after #, and gets back by navigation what the passkey
// gave. In mode=create the page makes the passkey and hands back its public key; in
// mode=sign it shows the record, computes the record's hash itself and has the passkey
// sign that hash, so that what is shown is what is signed (D-330). In mode=join the account
// service of this page's domain has the user's passkey sign that a new hosted machine of theirs
// runs on a computer the domain hosts, and gets the signature back (D-439).

import { b64u, unb64u, recordHash, inviteShownDigest, describe, question, askerWords, timeAllowed, returnAllowed, accountReturnAllowed, hostedJoinTemplate, hostedID, hostedName, signInAllowed, signedElsewhere, siteOf, wakeHostOf, relayHostOf, userFromSPKI, completeTemplate, firstRun, restore, approval, pageAddress, boundToThisComputer } from "./record.js";
import { hostedPageOfUser, userOfCredential, signedByUser, runsLine, HOST_UNKNOWN } from "./hosting.js";
import { remember, known, unanswered, pendingTaskRecord, pendingApproval, pendingAccept, pendingAccepted, pendingLink } from "./memory.js";
import { checkTaskAsk } from "./cloud-task.js";
import { checkAcceptance, readLink, confirmation, senderOf, THIRTY_DAYS } from "./link-confirm.js";

// The site is the domain this page is served at, whose users' passkeys it makes and uses (D-368,
// a user's identifier names the domain their passkey belongs to).
const SITE = siteOf(location.hostname);
// The page's text names the domain it is served at, which it is written with as cogmer's.
for (const c of document.querySelectorAll("code.domain")) c.textContent = SITE;
for (const c of document.querySelectorAll("code.wake")) c.textContent = wakeHostOf(SITE);
for (const c of document.querySelectorAll("code.relay")) c.textContent = relayHostOf(SITE);
const title = document.getElementById("title");
const badge = document.getElementById("badge");
const ask = document.getElementById("ask");
const what = document.getElementById("what");
const tech = document.getElementById("tech");
const techRows = document.getElementById("tech-rows");
const busy = document.getElementById("busy");
const go = document.getElementById("go");
const stop = document.getElementById("stop");
const out = document.getElementById("out");

const params = new URLSearchParams(location.hash.slice(1));
// The fragment holds what the page was asked to do; it is cleared at once, so that it is
// not kept in the history entry for this page.
history.replaceState(null, "", location.pathname);
const mode = params.get("mode");
const ret = params.get("return") || "";

function back(fields) {
  const u = new URL(ret);
  u.hash = new URLSearchParams(fields).toString();
  location.assign(u.href);
}

// head puts the page's heading, its one sentence and, when there is one, the mark of what is done
// above the choices or the button.
function head(heading, lead, mark) {
  title.textContent = heading;
  ask.textContent = lead;
  badge.textContent = mark || "";
  badge.hidden = !mark;
}

// label names a button, with a line beneath its name that says what it does.
function label(b, name, sub, key) {
  b.textContent = name;
  if (!sub) return;
  const s = document.createElement("span");
  s.className = key ? "sub key" : "sub";
  s.textContent = sub;
  b.append(s);
}

// oneKey is whether v is a key and nothing else, which the page sets in a typeface for keys.
const oneKey = (v) => /^[A-Za-z0-9_:.@-]+$/.test(v) && /[A-Za-z0-9_-]{32,}/.test(v);

// rowsOf is a list of rows as the page shows them, each value in full, a key in the typeface for keys.
function rowsOf(rows) {
  const dl = document.createElement("dl"); dl.className = "rows";
  for (const [k, v] of rows) {
    const dt = document.createElement("dt"); dt.textContent = k;
    const dd = document.createElement("dd");
    const text = String(v);
    if (oneKey(text)) dd.className = "key";
    dd.textContent = text;
    dl.append(dt, dd);
  }
  return dl;
}

// card is one record as the page shows it: what it is as its title, and the names describe gives of
// it beneath, each as one line, such as "Name: laptop". Every key, the expiry and the room's identifier are describe's technical rows, which go
// to the one closed control beneath the cards in full, so that the card reads first and every value
// the passkey signs is still on the page (D-459, a signing card names only what the user recognizes,
// with every key behind one closed control).
function card(lines) {
  const heading = (lines.find(([k]) => k === "What") || ["", ""])[1];
  const rows = lines.filter(([k, , t]) => k !== "What" && !t);
  const technical = lines.filter(([, , t]) => t);
  const c = document.createElement("div"); c.className = "card";
  const h = document.createElement("div"); h.className = "card-head";
  const t = document.createElement("span"); t.className = "card-title"; t.textContent = heading;
  const top = document.createElement("div"); top.append(t);
  // A record of where a machine runs is checked by the user's colleagues' machines (D-373).
  if (technical.some(([k]) => k === "It runs on")) {
    const n = document.createElement("p"); n.className = "card-note";
    n.textContent = "Before your colleagues' machines share a room with it, they check whether it is a computer of yours or a machine an operator hosts.";
    top.append(n);
  }
  h.append(top);
  c.append(h);
  if (rows.length) {
    const lines = document.createElement("div"); lines.className = "lines";
    for (const [k, v] of rows) {
      // A row with no name is a line of its own, such as the one that says which click asked.
      const p = document.createElement("p"); p.textContent = k ? k + ": " + v : v;
      lines.append(p);
    }
    c.append(lines);
  }
  return { el: c, heading, technical };
}

// show puts each record the passkey is asked to sign on a card of its own, given what describe says
// of each, and each record's keys, expiry and identifiers under its title in the control beneath the
// cards, which is closed whenever the page shows new records.
function show(records) {
  const cards = records.map(card);
  what.className = "cards";
  what.replaceChildren(...cards.map((c) => c.el));
  const parts = [];
  for (const c of cards) {
    if (!c.technical.length) continue;
    const h = document.createElement("h2"); h.textContent = c.heading;
    parts.push(h, rowsOf(c.technical));
  }
  techRows.replaceChildren(...parts);
  tech.open = false;
  tech.hidden = !parts.length;
}

// withPasskey runs request, which waits on the browser's passkey prompt, with the page's buttons disabled
// and a line that says where to answer, so that a second press does not start a second request.
async function withPasskey(request) {
  const buttons = [go, stop, ...document.querySelectorAll(".actions button")];
  for (const b of buttons) b.disabled = true;
  busy.textContent = "Confirm with your passkey in the window your browser opened.";
  busy.hidden = false;
  try {
    return await request();
  } finally {
    for (const b of buttons) b.disabled = false;
    busy.hidden = true;
    busy.textContent = "";
  }
}

function decodeRecord(s) {
  return JSON.parse(new TextDecoder().decode(unb64u(s)));
}

// userHandle is the user handle a new passkey is made with: the <id> of the hosted page
// it is made for, so that the page returns its signatures to that page alone, or random
// bytes for a passkey made for a daemon on the user's own computer (D-309).
function userHandle() {
  const id = hostedID(ret, SITE);
  return id ? new TextEncoder().encode(id) : crypto.getRandomValues(new Uint8Array(16));
}

async function create(name) {
  const cred = await withPasskey(() => navigator.credentials.create({ publicKey: {
    challenge: crypto.getRandomValues(new Uint8Array(32)),
    rp: { id: SITE, name: "cogmer" },
    user: { id: userHandle(), name, displayName: name },
    pubKeyCredParams: [{ type: "public-key", alg: -7 }],
    authenticatorSelection: { residentKey: "required", userVerification: "required" },
    attestation: "none",
  } }));
  const r = cred.response;
  const spki = r.getPublicKey ? r.getPublicKey() : null;
  if (!spki || r.getPublicKeyAlgorithm() !== -7) throw new Error("this browser did not return a P-256 public key");
  const authData = r.getAuthenticatorData ? new Uint8Array(r.getAuthenticatorData()) : null;
  const transports = r.getTransports ? r.getTransports() : [];
  return { made: { mode: "created", id: b64u(new Uint8Array(cred.rawId)), publicKey: b64u(new Uint8Array(spki)) },
    bound: boundToThisComputer(authData, transports) };
}

// forget asks the browser to forget a passkey this page made that signs nothing, where the browser
// can, so that the user's password manager does not keep offering a passkey no domain knows. It
// resolves whether the browser was asked.
async function forget(id) {
  if (typeof PublicKeyCredential === "undefined" || !PublicKeyCredential.signalUnknownCredential) return false;
  try { await PublicKeyCredential.signalUnknownCredential({ rpId: SITE, credentialId: id }); return true; } catch { return false; }
}

// unused tells the user what to do about a passkey this page made that signs nothing, given whether
// the browser was asked to forget it.
function unused(forgotten) {
  return forgotten
    ? "Your browser was asked to remove this unused passkey. If your password settings still list it, delete it there."
    : `Delete this unused passkey for ${SITE} in your password settings, so that your browser does not offer it again.`;
}

// keepBound warns the user, between the prompt that made the passkey and anything it signs, that a
// passkey that cannot leave this computer leaves them unable to add another machine, which only the
// passkey adds (D-424, the signing page warns before a first run signs with a passkey that cannot
// leave the computer; D-398, a machine is added with the user's passkey alone). It resolves true
// when the user goes on. When the user stops, it signs nothing, asks the browser to forget the
// passkey where the browser can, and offers retry, to make the passkey again.
function keepBound(id, retry) {
  show([]);
  head("Check where your passkey is kept", "", "Passkey made");
  const warn = document.createElement("span");
  warn.className = "warn";
  warn.textContent = "This passkey stays on this computer. It does not sync to your phone or your other devices, and only your passkey can add a machine to your cogmer identity, so you could never add another machine, and if you lose this computer you lose your identity. Nothing is signed yet. You can stop here and make your passkey on your phone, or in a password manager that syncs, instead.";
  ask.append(warn);
  go.className = "primary";
  stop.className = "secondary";
  go.textContent = "Go on with this passkey";
  stop.textContent = "Stop and sign nothing";
  go.hidden = false;
  stop.hidden = false;
  return new Promise((resolve) => {
    go.onclick = () => { stop.hidden = true; resolve(true); };
    stop.onclick = async () => {
      stop.hidden = true;
      head("Make your passkey again", `Nothing was signed. ${unused(await forget(id))}`
        + " Then make your passkey again, and when your browser asks where to save it, choose your phone or a password manager that syncs.");
      go.className = "primary";
      go.textContent = "Make my passkey again";
      go.onclick = retry;
      resolve(false);
    };
  });
}

async function sign(challenge, id) {
  const a = await withPasskey(() => navigator.credentials.get({ publicKey: {
    challenge, rpId: SITE, userVerification: "required",
    allowCredentials: id ? [{ type: "public-key", id: unb64u(id) }] : undefined,
  } }));
  const r = a.response;
  const handle = r.userHandle ? new TextDecoder().decode(r.userHandle) : "";
  const signed = {
    mode: "signed", id: b64u(new Uint8Array(a.rawId)),
    authenticatorData: b64u(new Uint8Array(r.authenticatorData)),
    clientDataJSON: b64u(new Uint8Array(r.clientDataJSON)),
    signature: b64u(new Uint8Array(r.signature)),
  };
  // A passkey made on the user's own computer names no hosted page, and the page returns to one
  // only when the user's chain at this domain certifies it as a machine of this user (D-309).
  // In join mode the account service of this domain, which began the add in this browser, takes the
  // signature over the record of where the new hosted machine runs (D-439).
  if (mode === "join" && accountReturnAllowed(ret, SITE)) return signed;
  if (!returnAllowed(ret, handle, SITE) && !(hostedName(ret) !== null && await hostedPageOfUser(ret, signed.id, signed, challenge))) {
    throw new Error("this passkey was not made for the page that sent you here, and no hosted machine of yours is certified there, so its signature is not sent there");
  }
  return signed;
}

// createAndSign makes the passkey and, in the same visit, has it sign the records the daemon sent,
// with the new user filled in, and the certificate of a cloud task the user left to make this
// identity, with one assertion over the first-run record that names each of their hashes (D-397, a
// first run's records are signed by one passkey assertion over a record that names each of their
// hashes). The page shows every record and computes each hash itself, so that what is shown is what
// is signed (D-309), and the one signature waits for the user's own press, which a browser asks of
// each use of a passkey. The page hands back the passkey, the signature and the task's hash, and keeps
// the task's signed certificate for the task's page. A request that is cancelled or fails throws to the
// caller. A passkey made again after keepBound is made from a press that no caller awaits, so a failure
// there goes to fail, the caller's handler, which puts the page back where the user can start again and
// sets its button anew, so that no press is left waiting on a request that has ended. A passkey made
// here that then signs nothing is forgotten, and what the error carries in unused tells the user so,
// since choosing to make a passkey again would otherwise leave the first in the user's password
// manager, known to no domain (D-426, the signing page asks whether the user is new to cogmer).
async function createAndSign(name, templates, fail) {
  const { made, bound } = await create(name);
  if (bound && !await keepBound(made.id, () => createAndSign(name, templates, fail).catch(fail))) return;
  let signed;
  try {
    signed = await signFirstRun(made, name, templates);
  } catch (e) {
    const forgotten = await forget(made.id);
    if (e && typeof e === "object") e.unused = unused(forgotten);
    throw e;
  }
  back(signed);
}

// didNotSign says what happened when a passkey made for a first run signs nothing, from the error
// createAndSign throws.
function didNotSign(e) {
  return (e.name === "NotAllowedError"
    ? "Your passkey did not sign, so nothing was sent."
    : `Your passkey did not sign, so nothing was sent: ${e.name}: ${e.message}.`) + " " + e.unused;
}

// signFirstRun has the passkey just made sign the first run's records, and resolves with what the
// page hands back, once it has kept what the task's and the invitation's pages need.
async function signFirstRun(made, name, templates) {
  const user = userFromSPKI(unb64u(made.publicKey), SITE);
  const [custody] = templates.map((t) => completeTemplate(t, user));
  if (!custody || custody.scheme !== 14) throw new Error("the page that sent you here sent no record of where the machine runs");
  let task = null;
  const kept = pendingTaskRecord.get();
  if (kept && kept.record) {
    try { task = checkTaskAsk({ record: kept.record }); } catch { task = null; }
  }
  // The sign-in of the browser that approves the task, which the task's page kept beside its
  // certificate, is signed with it, so that the task's page opened again shows the task's rooms with
  // no tap of its own: the first-run record then names the task's approval record, which names the
  // certificate and the sign-in (D-460, one passkey tap approves a cloud task and signs in the browser
  // that approves it).
  let signIn = null;
  let together = null;
  if (task && kept.signIn) {
    const k = kept.signIn;
    if (k.scheme === 18 && k.session === task.session && k.page === pageAddress(SITE) && typeof k.pageKey === "string" && typeof k.challenge === "string") {
      signIn = { scheme: 18, session: k.session, page: k.page, pageKey: k.pageKey, challenge: k.challenge };
      together = await approval(task, signIn);
    }
  }
  // An invitation the user opened before they had an identity is accepted with the same tap
  // (D-404; D-397).
  let accept = null;
  const keptAccept = carriedAccept || pendingAccept.get();
  if (keptAccept && keptAccept.record) {
    try { accept = checkAcceptance(keptAccept.record); } catch { accept = null; }
  }
  const fr = await firstRun(custody, together || task, accept);
  const records = [await describe(custody, SITE)];
  if (task) records.push(await describe(Object.assign({}, task, { roomName: kept.roomName || "" }), SITE));
  if (signIn) records.push(await describe(signIn, SITE));
  // The invitation's card says where the inviting user's machine runs, from the records the invitation
  // carries, which this page verifies itself, as the invitation's page did (D-506, a colleague is shown
  // where a newcomer's machine runs before admitting them).
  if (accept) records.push(await describe(Object.assign({}, accept, { inviter: keptAccept.inviter, roomName: keptAccept.roomName, host: await invitationHost(keptAccept) }), SITE));
  // The hash is computed before the button is named, so that a press of the button it names signs,
  // and never runs what the button did before.
  const challenge = await recordHash(fr);
  show(records);
  // A task that creates a room has no room row on its card, so the line above the cards says the room
  // is new.
  head("Sign to finish", approves(["your machine", task && (task.founds ? "your cloud session with its new room" : "your cloud session"), signIn && "this browser showing the session\u2019s rooms", accept && invitationWords(keptAccept)], !!accept), "Passkey made");
  go.className = "primary";
  go.textContent = "Sign with my passkey";
  const signed = await new Promise((resolve, reject) => {
    go.onclick = () => sign(challenge, made.id).then(resolve, reject);
  });
  remember(user, made.id, custody.machine);
  const back_ = { mode: "created", id: made.id, publicKey: made.publicKey, name,
    s0authenticatorData: signed.authenticatorData, s0clientDataJSON: signed.clientDataJSON, s0signature: signed.signature };
  if (task) {
    back_.task = fr.task;
    const assertion = { authenticatorData: signed.authenticatorData, clientDataJSON: signed.clientDataJSON, signature: signed.signature, firstRun: fr };
    if (together) assertion.approval = together;
    const approved = { record: Object.assign({}, task, { assertion }), credential: made.id, user, machines: [custody.machine] };
    if (signIn) approved.signIn = signIn;
    // The key of the task's link, so that its page opened again while the task is asleep knows the
    // approval is this task's before the task can say what it asks.
    if (typeof kept.key === "string") approved.key = kept.key;
    pendingApproval.set(approved);
    pendingTaskRecord.clear();
  }
  if (accept) {
    back_.accepts = fr.accepts;
    const assertion = { authenticatorData: signed.authenticatorData, clientDataJSON: signed.clientDataJSON, signature: signed.signature, firstRun: fr };
    // A hosted machine's page is where the user brings Claude in once they are let in, and the
    // invitation's page names it while the user waits, before the machine's operator has certified
    // the machine and so before the machine can name its own page.
    const page = custody.where === "hosted" ? ret : undefined;
    pendingAccepted.set({ record: Object.assign({}, accept, { assertion }), link: keptAccept.link, user, machines: [custody.machine], page });
    // An invitation the page that sent the user here carried is kept for the invitation's page opened
    // at #resume only once the passkey has signed its acceptance (carryInvitation).
    if (keptAccept === carriedAccept) pendingLink.set({ fragment: keptAccept.link });
    else pendingAccept.clear();
  }
  return back_;
}

// invitationHost is the line of where the machine of the user who sent the kept invitation runs, worked
// out from the invitation's own link, or HOST_UNKNOWN when the link does not read.
async function invitationHost(kept) {
  try {
    const link = readLink(kept.link);
    return await runsLine(link.sender, link.runs);
  } catch {
    return HOST_UNKNOWN;
  }
}

// carriedAccept is the acceptance of the invitation the page that sent the user here carried, for
// this page's first run alone (carryInvitation).
let carriedAccept = null;

// carryInvitation has this page's first run accept the invitation whose link's fragment the page that
// sent the user here carried, which a join sent with that link before the identity existed gave it
// (D-466, a session whose user sent the join with an invitation before being let in joins the room
// once let in), as the invitation's own page keeps one its opener leaves to set an identity up. It is
// held for this page load only and written to nothing in this browser until the passkey signs it, so
// that a page that sends a browser here with an invitation of its choosing leaves nothing behind for
// a later first run to accept, and never replaces an invitation the user kept from its own page. The
// signing card names it before the tap. A fragment that is no invitation, or one that has expired, is
// ignored.
function carryInvitation(fragment) {
  if (!fragment) return;
  let link;
  try { link = readLink(fragment); } catch { return; }
  if (link.kind !== "i" || (link.made && Date.now() - link.made > THIRTY_DAYS)) return;
  carriedAccept = { record: confirmation("i", fragment, ""), link: fragment, inviter: link.name, roomName: link.roomName };
}

// invitationWords names an invitation kept for the first run to accept, by who sent it and its room,
// as the link's page showed them.
// A sentence that opens with them capitalizes only "the", never a name, whose case is its writer's.
function invitationWords(kept, opens = false) {
  const from = kept && typeof kept.inviter === "string" && kept.inviter ? kept.inviter + "\u2019s" : opens ? "The" : "the";
  const room = kept && typeof kept.roomName === "string" && kept.roomName ? " to " + kept.roomName : "";
  return from + " invitation" + room;
}

// carried is the sentence each screen before a first run's tap adds while the user has an invitation
// kept to accept with that tap, so that no screen between the invitation and the tap leaves it out,
// and "" otherwise.
function carried() {
  const kept = carriedAccept || pendingAccept.get();
  if (!kept || !kept.record) return "";
  return ` ${invitationWords(kept, true)} comes with you: the second tap, which signs for your new identity, also accepts it.`;
}

// approves is the page's one sentence before the tap that signs a first run, naming what the tap
// approves in the user's words, and where the user goes after: the invitation's page, which gives the
// reply to send, when the tap accepts an invitation, and otherwise the machine's page.
function approves(items, accepts) {
  const xs = items.filter(Boolean);
  const list = xs.length < 3 ? xs.join(" and ") : xs.slice(0, -1).join(", ") + " and " + xs[xs.length - 1];
  return accepts
    ? `One tap approves ${list}. Then you come back to the invitation, which gives you the reply to send.`
    : `One tap approves ${list}. Then you go back to your machine's page.`;
}

// SAVE_ADVICE asks a user about to make a passkey to save it where it syncs, since the browser asks
// where to save it as it makes it, and a passkey kept on one computer alone can never add another
// machine (D-424, the signing page warns before a first run signs with a passkey that cannot leave
// the computer).
const SAVE_ADVICE = "When your browser asks where to save your passkey, choose a store that syncs to all your devices: Google Password Manager and iCloud Keychain both do. On a Mac in Chrome, iCloud Keychain may be under “Save another way”.";

// TWICE tells a user whose passkey this page makes and then signs with that their browser asks for the
// passkey twice, so that the second prompt, which follows the first on the same page, is expected. A
// user whose passkey only signs is asked once and is not told this.
const TWICE = "Your browser asks for your passkey twice: once to make it, and once to sign.";

// askName asks a user who said they are new to cogmer for the name their colleagues will see, which
// also names their passkey, and runs then with it. The field starts with the name the page that sent
// the user here gave, or empty, since a guessed name is never presented as one the user chose (D-095,
// whether a name was chosen is recorded, and never inferred). Back returns to the choices, where
// there are any.
function askName(given, then, back) {
  out.textContent = "";
  const box = document.createElement("div");
  box.className = "card";
  const l = document.createElement("label");
  l.htmlFor = "name";
  l.className = "field";
  l.textContent = "The name your colleagues will see";
  const input = document.createElement("input");
  input.id = "name";
  input.autocomplete = "off";
  input.maxLength = 64;
  input.value = given;
  const note = document.createElement("p");
  note.className = "card-note";
  note.textContent = "It is shown beside what you ask in a shared room, and names your passkey, so you can find it later.";
  box.append(l, input, note);
  what.className = "cards";
  what.replaceChildren(box);
  techRows.replaceChildren();
  tech.hidden = true;
  head("What should colleagues call you?", `Then your browser makes your passkey.${carried()} ${TWICE} ${SAVE_ADVICE}`);
  go.className = "primary";
  go.textContent = "Make my passkey";
  go.hidden = false;
  go.onclick = () => {
    const n = input.value.trim().slice(0, 64);
    if (!n) {
      out.textContent = "Give the name your colleagues will see.";
      return;
    }
    return then(n);
  };
  stop.className = "secondary";
  stop.textContent = "Back";
  stop.hidden = !back;
  stop.onclick = back;
  input.focus();
}

// continueWith is the one way in for a machine with no user (D-398, a machine is added with the
// user's passkey alone). The page asks first whether the user is new to cogmer or has a cogmer
// passkey (D-426, the signing page asks whether the user is new to cogmer before it asks for a
// passkey). A new user is asked the name colleagues will see, and their passkey is then made, with
// no request for one first, and signs the first run's records (D-397); a user's passkey signs where
// the new machine runs, with one tap, and the page hands that back for one of the user's machines to
// add it. The record names no user, since the page may not know whose passkey will answer until it
// has: it is signed with its user left empty, and the page names the user beside it once the
// passkey has signed (D-373, the user's passkey attests where each of their machines runs; D-330, a
// record the passkey signs is a WebAuthn assertion over the hash of its fields). A browser that
// remembers the user offers that passkey first, beside a different passkey and a new identity. A
// passkey that does not answer or does not sign brings the user back to the choices, and nothing is
// made in its place.
//
// The record is on the page with the choices, so that the press of a choice that uses the user's
// passkey is the press that signs it, and the page asks for no second press before the passkey's
// prompt. Its hash and its card are made before the choices are named, so that the press signs at
// once, as a browser asks of each use of a passkey.
//
// For a hosted machine the account service adds to an identity that exists (D-439), hosted is true:
// the page offers the user's passkey alone, since the user has an identity, and says the machine is
// hosted (D-426).
async function continueWith(name, templates, hosted = false) {
  let mem = known();
  const remembered = Boolean(mem.user && mem.credential);
  const custody = Object.assign({}, templates[0]);
  delete custody.user;
  const challenge = await recordHash(custody);
  // The record as the page shows it: naming the user while the browser names the passkey it
  // remembers, and naming nobody when the browser is to ask which passkey to use.
  const unnamed = await describe(custody, SITE);
  const named = remembered ? await describe(Object.assign({}, custody, { user: mem.user }), SITE) : unnamed;
  // The choices after the first are buttons of their own, after go.
  const more = [document.createElement("button"), document.createElement("button")];
  for (const b of more) { b.type = "button"; b.hidden = true; }
  go.after(...more);
  const busy = () => { for (const b of more) b.hidden = true; stop.hidden = true; };
  // signCustody has the passkey sign the record shown, from the press of the choice. Once it has, the
  // user is the remembered one, or the one the domain's copy files under the passkey that answered
  // whose key verifies the signature.
  const signCustody = async (user, credential, machines) => {
    out.textContent = "";
    let s;
    try {
      s = await sign(challenge, credential);
    } catch (e) {
      // A remembered passkey that fails to answer, as one the authenticator no longer holds does,
      // is named no more, so that the next press lets the platform offer any passkey for the site.
      if (credential) unanswered(credential);
      choose(credential
        ? "Your passkey did not answer, so nothing was sent. Press “Continue with my passkey” again to choose your cogmer passkey."
        : e.name === "NotAllowedError"
        ? "Your passkey did not sign, so nothing was sent. If that passkey is gone, use a different one or start a new cogmer identity."
        : `Your passkey did not sign: ${e.name}: ${e.message}`);
      return;
    }
    busy();
    let who = user;
    if (!who) {
      who = await userOfCredential(s.id, { authenticatorData: s.authenticatorData, clientDataJSON: s.clientDataJSON,
        signature: s.signature }, challenge);
      if (!who) {
        choose(hosted
          ? `${SITE} knows no cogmer identity of that passkey. Choose the passkey you use cogmer with; if you made it on another device, choose it there.`
          : `${SITE} knows no cogmer identity of that passkey. If you made it for cogmer on another device, choose it there, or start a new cogmer identity here.`);
        return;
      }
    }
    const known_ = who === mem.user ? machines.concat(mem.machines || []) : machines;
    remember(who, s.id, custody.machine);
    back({ mode: "joined", id: s.id, authenticatorData: s.authenticatorData, clientDataJSON: s.clientDataJSON,
      signature: s.signature, user: who, machines: [...new Set(known_)].join(",") });
  };
  // findPasskey has the browser offer any of the user's passkeys, which signs the record, and the
  // page then learns from the domain whose passkey it is.
  const findPasskey = () => signCustody("", undefined, []);
  const makeNew = () => {
    busy();
    askName(name, (n) => {
      busy();
      out.textContent = "";
      const fail = (e) => choose(e.unused ? didNotSign(e) : e.name === "NotAllowedError"
        ? "No passkey was made, or it did not sign, so nothing was sent."
        : `No passkey was made, or it did not sign: ${e.name}: ${e.message}`);
      return createAndSign(n, templates, fail).catch(fail);
    }, () => choose(""));
  };
  // choose offers the choices, beneath the record a passkey's choice signs, with why the user is back
  // at them, when they are.
  const choose = (why) => {
    mem = known();
    // The remembered passkey is named only while it answers; once it has not, continuing lets the
    // browser ask which passkey to use, and the domain then says whose it is.
    const mine = mem.named
      ? ["Continue with my passkey", "The passkey this browser remembers signs it.", () => signCustody(mem.user, mem.named, mem.machines)]
      : ["Continue with my passkey", "Your browser asks which passkey to use.", findPasskey];
    show([mem.named ? named : unnamed]);
    busy();
    out.textContent = why || "";
    // Each choice is its name, what it does and what a press runs.
    const choices = hosted
      ? (remembered
        ? [mine, ["Use a different cogmer passkey", "Your browser asks which passkey to use.", findPasskey]]
        : [["Continue with my passkey", "On this device or your phone. Your browser asks which passkey to use.", findPasskey]])
      : remembered
      ? [mine,
        ["Use a different cogmer passkey", "Your browser asks which passkey to use.", findPasskey],
        ["Start a new cogmer identity", "Makes a new passkey and a second identity, which colleagues meet as someone new and which is in no room yet.", makeNew]]
      : [["I am new to cogmer", "Asks the name your colleagues will see, then makes your passkey.", makeNew],
        ["I already have a cogmer passkey", "On this device or your phone. It confirms that this machine, shown above, is yours, and one of your machines adds it to your identity.", findPasskey]];
    if (hosted) {
      head("Add a hosted machine", `Your new machine runs on a computer ${SITE} hosts. One tap of your cogmer passkey signs that, and then one of your machines adds it to your identity.`);
    } else if (remembered) {
      head("Welcome back", "This browser remembers your cogmer passkey, so one tap confirms that this machine is yours, and then one of your machines adds it to your identity.");
    } else {
      head("Set up cogmer on this computer", `Your identity in cogmer is a passkey for ${SITE}. Your device keeps its key, and no page, machine or operator can copy it.${carried()}`);
    }
    [go, ...more].forEach((b, i) => {
      const c = choices[i];
      b.hidden = !c;
      if (c) {
        b.className = i === 0 ? "choice primary" : "choice";
        label(b, c[0], c[1], c[3]);
        b.onclick = c[2];
      }
    });
  };
  choose("");
}

// hostedSends adds to the page's paragraphs on what it discloses what a new hosted machine's page,
// which sent the user here to make their identity, sends once the passkey has signed, since that page
// asks the user for nothing and sends them here at once (D-428, the passkey pages put the action
// first, and what they disclose below it behind one control).
function hostedSends() {
  const about = document.getElementById("about");
  if (!about) return;
  const h = document.createElement("h2");
  h.textContent = "What your hosted machine sends";
  const p = document.createElement("p");
  p.textContent = `Your new machine sends ${SITE} the record your passkey signs of where it runs, so that a new machine of yours finds it from your passkey alone. Once your identity is made, your machine's page sends the account service of ${SITE} the code from your sign-up, that record and your passkey's identifier, so that its operator certifies the machine as one it hosts for you.`;
  about.append(h, p);
}

// linkTemplate is what an invitation link carries besides the record the passkey signs, as the page that
// sent the user here gives it, or null for anything that is not that for record's user: the user's
// pairing string, the inviting machine and the records of where the machine keeping the user's rooms
// runs, which whoever opens the link verifies (D-506, a colleague is shown where a newcomer's machine
// runs before admitting them).
function linkTemplate(raw, record) {
  if (!raw) return null;
  try {
    const t = JSON.parse(new TextDecoder().decode(unb64u(raw)));
    if (!t || t.k !== "i" || typeof t.p !== "string" || senderOf(t.p) !== record.user || typeof t.m !== "string" || !t.m.startsWith("ed25519:")) return null;
    if (t.h !== undefined || (t.w !== undefined && (t.w === null || typeof t.w !== "object" || Array.isArray(t.w)))) return null;
    return t;
  } catch {
    return null;
  }
}

// showLink shows the invitation link the passkey just approved, made from the record it signed, the
// template and the assertion, with a button that copies it and one that goes back to the user's page,
// which then lists the invitation as awaiting its reply.
function showLink(record, template, s) {
  const payload = { k: "i", p: template.p, r: record.room, n: record.roomName, i: record.invitation, m: template.m, t: record.at };
  if (template.w) payload.w = template.w;
  payload.s = inviteShownDigest(record);
  payload.a = [s.authenticatorData, s.clientDataJSON, s.signature];
  const link = location.origin + "/i#" + b64u(new TextEncoder().encode(JSON.stringify(payload)));
  head("Your invitation link", `Send it to ${record.label || "your colleague"} yourself, in a chat or email you already share with them, where you know it is them. It admits nobody by itself: once they reply, you confirm their reply with your passkey.`, "Done");
  const code = document.createElement("code"); code.id = "inviteLink"; code.className = "key"; code.textContent = link;
  const copy = document.createElement("button"); copy.type = "button"; copy.id = "copyLink"; copy.className = "primary"; copy.textContent = "Copy link";
  copy.onclick = () => navigator.clipboard.writeText(link).then(() => { copy.textContent = "Copied"; }, () => { copy.textContent = "Select the link to copy it"; });
  const p = document.createElement("p"); p.append(code);
  what.className = "";
  what.replaceChildren(p);
  tech.hidden = true;
  // The invitation is made, so nothing is left to refuse: the question's No goes, and the one way on is
  // back to the user's page, which lists the invitation and can cancel it.
  stop.hidden = true;
  go.className = "small";
  go.textContent = "Back to your page";
  // Copying the link is what is left to do, so it is the page's one large button, styled as the page's
  // others are in either color scheme.
  go.before(copy);
  go.onclick = () => back(s);
}

async function main() {
  // The account service of this domain sends the user here to have their passkey sign where a new
  // hosted machine runs, and takes the signature back (D-439). Join mode returns nowhere else and
  // signs nothing else.
  if (mode === "join") {
    let template;
    try { template = hostedJoinTemplate(decodeRecord(params.get("template") || "")); } catch (e) {
      head("Nothing to do here", `Nothing to do: ${e.message}.`);
      return;
    }
    if (!accountReturnAllowed(ret, SITE)) {
      head("Nothing to do here", `Nothing to do: only the account service of ${SITE} adds a hosted machine here.`);
      return;
    }
    await continueWith("", [template], true);
    return;
  }
  if (!returnAllowed(ret, null, SITE)) {
    head("Nothing to do here", "Nothing to do: this page is opened by your own cogmer page, which says where to send you back.");
    return;
  }
  // The page that sent the user here is named in words, and its address, where the signature goes, is
  // shown among the technical details (D-309, what is shown is what is signed).
  const asker = askerWords(ret, SITE);
  const whereTo = () => {
    const h = document.createElement("h2"); h.textContent = "Where your passkey's answer goes";
    techRows.append(h, rowsOf([["Page", new URL(ret).origin]]));
    tech.hidden = false;
  };
  if (mode === "create") {
    const given = (params.get("name") || "").slice(0, 64);
    const name = given || "cogmer";
    const templates = params.get("templates") ? decodeRecord(params.get("templates")) : null;
    // A hosted machine's claim makes its user's first identity (D-360), and a daemon on the user's
    // own computer takes the passkey's answer either way (D-398).
    if (templates && hostedName(ret) === null) {
      // The first choice's press signs the first record at once, so it is signed only when it reads
      // as where a new machine runs, with no user and no signature yet, as a first run's is
      // (completeTemplate); any other record a page sends here is refused before it is shown.
      try { completeTemplate((Array.isArray(templates) && templates[0]) || {}, ""); } catch (e) {
        head("Nothing to do here", `Nothing to do: ${e.message}.`);
        return;
      }
      carryInvitation(params.get("invitation"));
      await continueWith(given, templates);
      return;
    }
    if (templates) {
      // A hosted machine's page sends the user here as soon as the machine has made the records to
      // sign, and the name colleagues will see is asked here, as for a computer, so that the press that
      // gives it is the press that makes the passkey (D-426). start is where the page begins, and where
      // a passkey that is not made or does not sign brings the user back, with what happened.
      hostedSends();
      const start = (why) => {
        askName(given, (n) => createAndSign(n, templates, fail).catch(fail), null);
        out.textContent = why || "";
      };
      const fail = (e) => start(e.unused ? didNotSign(e) : `No passkey was made, or it did not sign: ${e.name}: ${e.message}`);
      start("");
      return;
    }
    head("Make your cogmer passkey", `${asker} asks this page to make your cogmer passkey, named ${name}. Then it asks you to confirm that this machine is yours. ${SAVE_ADVICE}`);
    whereTo();
    go.textContent = "Make my passkey";
  } else if (mode === "sign" && params.get("record")) {
    const record = decodeRecord(params.get("record"));
    const elsewhere = signedElsewhere(record);
    if (elsewhere) {
      head("Nothing to do here", elsewhere);
      return;
    }
    if (!signInAllowed(record, ret)) {
      head("Nothing to do here", "Nothing to do: this asks to sign you in to a page other than the one that sent you here.");
      return;
    }
    if (!timeAllowed(record)) {
      head("Nothing to do here", "Nothing to do: the time on this request is more than an hour from this computer's clock. Check the clock, then start again from your page.");
      return;
    }
    // A restored machine's page sends the custody record of its new key with the retirement of its
    // old key, and the passkey signs both with one assertion over the restore record built here from
    // the two it shows (D-397, a first run's records are signed by one passkey assertion over a
    // record that names each of their hashes).
    let challenge;
    if (params.get("retires")) {
      const retirement = decodeRecord(params.get("retires"));
      let both;
      try { both = await restore(record, retirement); } catch (e) {
        head("Nothing to do here", `Nothing to do: ${e.message}.`);
        return;
      }
      challenge = await recordHash(both);
      show([await describe(record, SITE, ret), await describe(retirement, SITE, ret)]);
    } else {
      challenge = await recordHash(record);
      show([await describe(record, SITE, ret)]);
    }
    // An act or an invitation is put as a question, as the card on the user's own page puts it; anything
    // else names the page that asked.
    const asked = question(record);
    if (asked) head(asked, "Nothing changes unless you choose Yes.");
    else head("Sign with your passkey", `${asker} asks your passkey to sign what is shown below. Sign only if you asked for it.`);
    whereTo();
    go.textContent = "Sign with my passkey";
    // An invitation the user typed in a session comes with what its link carries besides the record, so
    // that this page, which the user is looking at, shows the link once the passkey signs (D-499, making
    // an invitation link takes the user's passkey, which signs the room the link invites to).
    const template = record.scheme === 24 ? linkTemplate(params.get("link"), record) : null;
    go.onclick = async () => {
      try {
        const s = await sign(challenge, params.get("id"));
        // A machine whose place the passkey signs is the user's, which a cloud task's page names to
        // the task it approves (D-386).
        if (record.scheme === 14) remember(record.user, s.id, record.machine);
        if (template) {
          if (!(await signedByUser(record.user, s, challenge))) throw new Error("the passkey that answered is not the one of the user this invitation is from");
          showLink(record, template, s);
          return;
        }
        back(s);
      } catch (e) { out.textContent = `The passkey did not sign: ${e.name}: ${e.message}`; }
    };
    go.hidden = false;
    // Every act or invitation, however it was asked for, puts No first and larger, which signs nothing
    // and goes back, and the passkey's answer small beneath it, so that the safe answer is the easy one
    // (D-482, a request the user's message did not make is put to the user as a question whose safe
    // answer is the easier one).
    if (asked) {
      go.className = "small";
      go.textContent = "Yes, sign with my passkey";
      stop.className = "primary";
      stop.textContent = "No";
      stop.onclick = () => { location.assign(new URL(ret).origin + new URL(ret).pathname); };
      go.before(stop);
      stop.hidden = false;
      stop.focus();
    }
    return;
  } else {
    head("Nothing to do here", "Nothing to do: the page that sent you here asked for nothing this page does.");
    return;
  }
  const makeOnly = async () => {
    try {
      const { made, bound } = await create(params.get("name") || "cogmer");
      if (bound && !await keepBound(made.id, makeOnly)) return;
      back(made);
    } catch (e) { out.textContent = `No passkey was made: ${e.name}: ${e.message}`; }
  };
  go.onclick = makeOnly;
  go.hidden = false;
}

main().catch((e) => { out.textContent = `This page could not read what it was asked to do: ${e.message}`; });
