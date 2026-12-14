// The signing page (D-309, a user's master key is a passkey for their domain's site).
// A page of the user's own daemon, or a hosted user's own page, sends the user here
// with what to do in the address after #, and gets back by navigation what the passkey
// gave. In mode=create the page makes the passkey and hands back its public key; in
// mode=sign it shows the record, computes the record's hash itself and has the passkey
// sign that hash, so that what is shown is what is signed (D-330). In mode=join the account
// service of this page's domain has the user's passkey sign that a new hosted machine of theirs
// runs on a computer the domain hosts, and gets the signature back (D-439).

import { b64u, unb64u, recordHash, describe, returnAllowed, accountReturnAllowed, hostedJoinTemplate, hostedID, hostedName, signInAllowed, signedElsewhere, siteOf, wakeHostOf, relayHostOf, userFromSPKI, completeTemplate, firstRun, restore, boundToThisComputer } from "./record.js";
import { hostedPageOfUser, userOfCredential } from "./hosting.js";
import { remember, known, pendingTaskRecord, pendingApproval, pendingAccept, pendingAccepted } from "./memory.js";
import { checkTaskAsk } from "./cloud-task.js";
import { checkAcceptance } from "./link-confirm.js";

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
const full = document.getElementById("full");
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

// A key is shown shortened, its kind and its first and last characters, and in full once the user
// asks, so that a record's title and what it says read first and every value signed is still shown
// (D-428, the passkey pages put the action first, and what they disclose below it behind one control).
function shorten(v) {
  return v.replace(/[A-Za-z0-9_-]{32,}/g, (k) => k.slice(0, 5) + "\u2026" + k.slice(-6));
}
// oneKey is whether v is a key and nothing else, which the page sets in a typeface for keys.
const oneKey = (v) => /^[A-Za-z0-9_:.@-]+$/.test(v) && /[A-Za-z0-9_-]{32,}/.test(v);

// card is one record as the page shows it: what it is as its title, and the rest of what describe
// says of it as rows. A record of where a machine runs is titled by the answer, which is what the
// passkey says of the machine.
function card(lines) {
  let rows = lines.filter(([k]) => k !== "What");
  const what = (lines.find(([k]) => k === "What") || ["", ""])[1];
  let heading = what.charAt(0).toUpperCase() + what.slice(1), meta = "", note = "";
  const runsOn = rows.find(([k]) => k === "It runs on");
  if (runsOn) {
    heading = "This machine runs on " + runsOn[1];
    note = "Your colleagues' machines check this before they take part with it.";
    rows = rows.filter((r) => r !== runsOn);
  }
  const version = rows.find(([k]) => k === "Version");
  if (version) {
    meta = "Version " + version[1];
    rows = rows.filter((r) => r !== version);
  }
  const c = document.createElement("div"); c.className = "card";
  const h = document.createElement("div"); h.className = "card-head";
  const t = document.createElement("span"); t.className = "card-title"; t.textContent = heading;
  const top = document.createElement("div"); top.append(t);
  if (note) { const n = document.createElement("p"); n.className = "card-note"; n.textContent = note; top.append(n); }
  h.append(top);
  if (meta) { const m = document.createElement("span"); m.className = "card-meta"; m.textContent = meta; h.append(m); }
  const dl = document.createElement("dl"); dl.className = "rows";
  let shortened = false;
  for (const [k, v] of rows) {
    const dt = document.createElement("dt"); dt.textContent = k;
    const dd = document.createElement("dd");
    const text = String(v);
    if (oneKey(text)) dd.className = "key";
    const short = shorten(text);
    if (short === text) {
      dd.textContent = text;
    } else {
      shortened = true;
      const a = document.createElement("span"); a.className = "short"; a.textContent = short;
      const b = document.createElement("span"); b.className = "long"; b.textContent = text;
      dd.append(a, b);
    }
    dl.append(dt, dd);
  }
  c.append(h);
  if (rows.length) c.append(dl);
  return { el: c, shortened };
}

// show puts each record the passkey is asked to sign on a card of its own, given what describe says
// of each, with the control that shows every key in full when any is shortened.
function show(records) {
  const cards = records.map(card);
  what.className = "cards";
  what.replaceChildren(...cards.map((c) => c.el));
  full.hidden = !cards.some((c) => c.shortened);
  full.textContent = "Show the full keys";
  full.onclick = () => {
    const shown = what.className === "cards full";
    what.className = shown ? "cards" : "cards full";
    full.textContent = shown ? "Show the full keys" : "Show the keys shortened";
  };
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
  const cred = await navigator.credentials.create({ publicKey: {
    challenge: crypto.getRandomValues(new Uint8Array(32)),
    rp: { id: SITE, name: "cogmer" },
    user: { id: userHandle(), name, displayName: name },
    pubKeyCredParams: [{ type: "public-key", alg: -7 }],
    authenticatorSelection: { residentKey: "required", userVerification: "required" },
    attestation: "none",
  } });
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
  const a = await navigator.credentials.get({ publicKey: {
    challenge, rpId: SITE, userVerification: "required",
    allowCredentials: id ? [{ type: "public-key", id: unb64u(id) }] : undefined,
  } });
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

// identify has the passkey answer a random challenge, so that a machine that holds none of
// the user's records learns which passkey is the user's, by its credential.
async function identify() {
  const a = await navigator.credentials.get({ publicKey: {
    challenge: crypto.getRandomValues(new Uint8Array(32)), rpId: SITE, userVerification: "required",
  } });
  const handle = a.response.userHandle ? new TextDecoder().decode(a.response.userHandle) : "";
  if (!returnAllowed(ret, handle, SITE)) {
    throw new Error("this passkey was not made for the page that sent you here");
  }
  const r = a.response;
  return {
    mode: "identified", id: b64u(new Uint8Array(a.rawId)),
    authenticatorData: b64u(new Uint8Array(r.authenticatorData)),
    clientDataJSON: b64u(new Uint8Array(r.clientDataJSON)),
    signature: b64u(new Uint8Array(r.signature)),
  };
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
  const [cert, custody] = templates.map((t) => completeTemplate(t, user));
  if (!cert || cert.scheme !== 2 || !custody || custody.scheme !== 14) throw new Error("the page that sent you here sent no first key and no record of where the machine runs");
  let task = null;
  const kept = pendingTaskRecord.get();
  if (kept && kept.record) {
    try { task = checkTaskAsk({ record: kept.record }); } catch { task = null; }
  }
  // An invitation the user opened before they had an identity is accepted with the same tap
  // (D-404; D-397).
  let accept = null;
  const keptAccept = pendingAccept.get();
  if (keptAccept && keptAccept.record) {
    try { accept = checkAcceptance(keptAccept.record); } catch { accept = null; }
  }
  const fr = await firstRun(cert, custody, task, accept);
  const records = [await describe(cert, null), await describe(custody, null)];
  if (task) records.push([...await describe(task, null), ...(kept.roomName ? [["Room’s name", kept.roomName]] : [])]);
  if (accept) records.push(await describe(Object.assign({}, accept, { inviter: keptAccept.inviter, roomName: keptAccept.roomName }), null));
  // The hash is computed before the button is named, so that a press of the button it names signs,
  // and never runs what the button did before.
  const challenge = await recordHash(fr);
  show(records);
  const count = ["", "one thing", "two things", "three things", "four things"][records.length];
  head("Sign to finish", `One tap of your passkey signs the ${count} below. Then this page sends you back to ${new URL(ret).host}.`, "Passkey made");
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
    pendingApproval.set({ record: Object.assign({}, task, { assertion }), credential: made.id, user, machines: [custody.machine] });
    pendingTaskRecord.clear();
  }
  if (accept) {
    back_.accepts = fr.accepts;
    const assertion = { authenticatorData: signed.authenticatorData, clientDataJSON: signed.clientDataJSON, signature: signed.signature, firstRun: fr };
    pendingAccepted.set({ record: Object.assign({}, accept, { assertion }), link: keptAccept.link, user, machines: [custody.machine] });
    pendingAccept.clear();
  }
  return back_;
}

// SAVE_ADVICE asks a user about to make a passkey to save it where it syncs, since the browser asks
// where to save it as it makes it, and a passkey kept on one computer alone can never add another
// machine (D-424, the signing page warns before a first run signs with a passkey that cannot leave
// the computer).
const SAVE_ADVICE = "When your browser asks where to save your passkey, choose a store that syncs to all your devices: Google Password Manager and iCloud Keychain both do. On a Mac in Chrome, iCloud Keychain may be under “Save another way”.";

// askName asks a user who said they are new to cogmer for the name their colleagues will see, which
// also names their passkey, and runs then with it. The field starts with the name the page that sent
// the user here gave, or empty, since a guessed name is never presented as one the user chose (D-095,
// whether a name was chosen is recorded, and never inferred). Back returns to the choices.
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
  full.hidden = true;
  head("What should colleagues call you?", `Then your browser makes your passkey. ${SAVE_ADVICE}`);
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
  stop.hidden = false;
  stop.onclick = back;
  input.focus();
}

// continueWith is the one way in for a machine with no user (D-398, a machine is added with the
// user's passkey alone). The page asks first whether the user is new to cogmer or has a cogmer
// passkey (D-426, the signing page asks whether the user is new to cogmer before it asks for a
// passkey). A new user is asked the name colleagues will see, and their passkey is then made, with
// no request for one first, and signs the first run's records (D-397); a user's passkey signs where the new machine runs, and the page hands
// that back for one of the user's machines to add it. A browser that remembers the user offers that
// passkey first, for one tap, beside a different passkey and a new identity. A passkey that does
// not answer or does not sign brings the user back to the choices, and nothing is made in its place.
//
// For a hosted machine the account service adds to an identity that exists (D-439), hosted is true:
// the page offers the user's passkey alone, since the user has an identity, and says the machine is
// hosted (D-426).
function continueWith(name, templates, hosted = false) {
  const mem = known();
  const remembered = Boolean(mem.user && mem.credential);
  const custodyFor = (user) => completeTemplate(templates[1], user);
  // The choices after the first are buttons of their own, after go.
  const more = [document.createElement("button"), document.createElement("button")];
  for (const b of more) { b.type = "button"; b.hidden = true; }
  go.after(...more);
  const busy = () => { for (const b of more) b.hidden = true; stop.hidden = true; };
  const signCustody = async (user, credential, machines) => {
    busy();
    out.textContent = "";
    const custody = custodyFor(user);
    show([await describe(custody, null)]);
    if (hosted) {
      head("Add your hosted machine", `One tap of your passkey signs that your new machine runs on a computer ${SITE} hosts. Then one of your machines adds it to your identity.`);
    } else {
      head("Add this computer to your identity", "One tap of your passkey signs where this machine runs. Then one of your machines adds it to your identity.");
    }
    go.className = "primary";
    go.textContent = "Sign with my passkey";
    go.hidden = false;
    const challenge = await recordHash(custody);
    go.onclick = async () => {
      let s;
      try {
        s = await sign(challenge, credential);
      } catch (e) {
        choose(e.name === "NotAllowedError"
          ? "Your passkey did not sign, so nothing was sent. If that passkey is gone, use a different one or start a new cogmer identity."
          : `Your passkey did not sign: ${e.name}: ${e.message}`);
        return;
      }
      remember(user, s.id, custody.machine);
      back({ mode: "joined", id: s.id, authenticatorData: s.authenticatorData, clientDataJSON: s.clientDataJSON,
        signature: s.signature, user, machines: machines.join(",") });
    };
  };
  // findPasskey asks the browser for the user's cogmer passkey and learns from the domain whose
  // passkey it is.
  const findPasskey = async () => {
    busy();
    out.textContent = "";
    const challenge = crypto.getRandomValues(new Uint8Array(32));
    let a;
    try {
      a = await navigator.credentials.get({ publicKey: { challenge, rpId: SITE, userVerification: "required" } });
    } catch (e) {
      choose(e.name === "NotAllowedError"
        ? "No passkey was chosen, so nothing was signed. If you have no cogmer passkey, choose that you are new to cogmer."
        : `Your passkey did not answer: ${e.name}: ${e.message}`);
      return;
    }
    const r = a.response;
    const id = b64u(new Uint8Array(a.rawId));
    const user = await userOfCredential(id, { authenticatorData: b64u(new Uint8Array(r.authenticatorData)),
      clientDataJSON: b64u(new Uint8Array(r.clientDataJSON)), signature: b64u(new Uint8Array(r.signature)) }, challenge);
    if (!user) {
      choose(hosted
        ? `${SITE} knows no cogmer identity of that passkey. Choose the passkey you use cogmer with; if you made it on another device, choose it there.`
        : `${SITE} knows no cogmer identity of that passkey. If you made it for cogmer on another device, choose it there, or start a new cogmer identity here.`);
      return;
    }
    await signCustody(user, id, user === mem.user ? mem.machines : []);
  };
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
  // choose offers the choices, with why the user is back at them, when they are.
  const choose = (why) => {
    show([]);
    busy();
    out.textContent = why || "";
    // Each choice is its name, what it does and what a press runs; the user's identifier under the
    // remembered passkey is a key, shown shortened.
    const choices = hosted
      ? (remembered
        ? [["Continue with my passkey", shorten(mem.user), () => signCustody(mem.user, mem.credential, mem.machines), true],
          ["Use a different cogmer passkey", "Your browser asks which passkey to use.", findPasskey]]
        : [["Continue with my passkey", "On this device or your phone. Your browser asks which passkey to use.", findPasskey]])
      : remembered
      ? [["Continue with my passkey", shorten(mem.user), () => signCustody(mem.user, mem.credential, mem.machines), true],
        ["Use a different cogmer passkey", "Your browser asks which passkey to use.", findPasskey],
        ["Start a new cogmer identity", "Makes a new passkey and a second identity, which colleagues meet as someone new and which is in no room yet.", makeNew]]
      : [["I am new to cogmer", "Asks the name your colleagues will see, then makes your passkey.", makeNew],
        ["I already have a cogmer passkey", "On this device or your phone. It signs where this machine runs, and one of your machines adds it to your identity.", findPasskey]];
    if (hosted) {
      head("Add a hosted machine", `Your new machine runs on a computer ${SITE} hosts. One tap of your cogmer passkey signs that, and then one of your machines adds it to your identity.`);
    } else if (remembered) {
      head("Welcome back", "This browser remembers your cogmer passkey, so one tap adds this machine to your identity.");
    } else {
      head("Set up cogmer on this computer", `Your identity in cogmer is a passkey for ${SITE}. Your device keeps its key, and no page, machine or operator can copy it.`);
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
    continueWith("", [null, template], true);
    return;
  }
  if (!returnAllowed(ret, null, SITE)) {
    head("Nothing to do here", "Nothing to do: this page is opened by your own cogmer page, which says where to send you back.");
    return;
  }
  const host = new URL(ret).host;
  if (mode === "create") {
    const given = (params.get("name") || "").slice(0, 64);
    const name = given || "cogmer";
    const templates = params.get("templates") ? decodeRecord(params.get("templates")) : null;
    // A hosted machine's claim makes its user's first identity (D-360), and a daemon on the user's
    // own computer takes the passkey's answer either way (D-398).
    if (templates && hostedName(ret) === null) {
      continueWith(given, templates);
      return;
    }
    if (templates) {
      // start is where the page begins, and where a passkey that is not made or does not sign brings
      // the user back, with what happened.
      const start = (why) => {
        show([]);
        head("Make your cogmer passkey", `${host} asks this page to make your cogmer passkey, named ${name}. Then your passkey signs your first shared key and where this machine runs with one tap, shown to you first. ${SAVE_ADVICE}`);
        out.textContent = why || "";
        go.className = "primary";
        go.textContent = "Make my passkey";
        go.onclick = () => createAndSign(name, templates, fail).catch(fail);
        go.hidden = false;
        stop.hidden = true;
      };
      const fail = (e) => start(e.unused ? didNotSign(e) : `No passkey was made, or it did not sign: ${e.name}: ${e.message}`);
      start("");
      return;
    }
    head("Make your cogmer passkey", `${host} asks this page to make your cogmer passkey, named ${name}. Then it will ask you to sign your first shared key. ${SAVE_ADVICE}`);
    go.textContent = "Make my passkey";
  } else if (mode === "identify") {
    head("Recover your identity", `${host} asks which of your passkeys is your cogmer passkey, to recover your identity on a new machine. Nothing is signed.`);
    go.textContent = "Use my passkey";
    go.onclick = async () => {
      try { back(await identify()); } catch (e) { out.textContent = `The passkey did not answer: ${e.name}: ${e.message}`; }
    };
    go.hidden = false;
    return;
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
    const disowned = params.get("disowned") ? decodeRecord(params.get("disowned")) : null;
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
      show([await describe(record, null), await describe(retirement, null)]);
    } else {
      challenge = await recordHash(record);
      show([await describe(record, disowned)]);
    }
    head("Sign with your passkey", `${host} asks your passkey to sign what is shown below. Sign only if you asked for it.`);
    go.textContent = "Sign with my passkey";
    go.onclick = async () => {
      try {
        const s = await sign(challenge, params.get("id"));
        // A machine whose place the passkey signs is the user's, which a cloud task's page names to
        // the task it approves (D-386).
        if (record.scheme === 14) remember(record.user, s.id, record.machine);
        back(s);
      } catch (e) { out.textContent = `The passkey did not sign: ${e.name}: ${e.message}`; }
    };
    go.hidden = false;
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
