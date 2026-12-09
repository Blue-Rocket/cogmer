// The signing page (D-309, a user's master key is a passkey for their domain's site).
// A page of the user's own daemon, or a hosted user's own page, sends the user here
// with what to do in the address after #, and gets back by navigation what the passkey
// gave. In mode=create the page makes the passkey and hands back its public key; in
// mode=sign it shows the record, computes the record's hash itself and has the passkey
// sign that hash, so that what is shown is what is signed (D-330).

import { b64u, unb64u, recordHash, describe, returnAllowed, hostedID, hostedName, signInAllowed, signedElsewhere, siteOf, userFromSPKI, completeTemplate, firstRun, boundToThisComputer } from "./record.js";
import { hostedPageOfUser, userOfCredential } from "./hosting.js";
import { remember, known, pendingTaskRecord, pendingApproval, pendingAccept, pendingAccepted } from "./memory.js";
import { checkTaskAsk } from "./cloud-task.js";
import { checkAcceptance } from "./link-confirm.js";

// The site is the domain this page is served at, whose users' passkeys it makes and uses (D-368,
// a user's identifier names the domain their passkey belongs to).
const SITE = siteOf(location.hostname);
// The page's text names the domain it is served at, which it is written with as cogmer's.
for (const c of document.querySelectorAll("code.domain")) c.textContent = SITE;
const ask = document.getElementById("ask");
const what = document.getElementById("what");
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

function show(lines) {
  what.replaceChildren(...lines.flatMap(([k, v]) => {
    const dt = document.createElement("dt"); dt.textContent = k;
    const dd = document.createElement("dd"); dd.textContent = v;
    return [dt, dd];
  }));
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

// keepBound warns the user, between the prompt that made the passkey and anything it signs, that a
// passkey that cannot leave this computer leaves them unable to add another machine, which only the
// passkey adds (D-424, the signing page warns before a first run signs with a passkey that cannot
// leave the computer; D-398, a machine is added with the user's passkey alone). It resolves true
// when the user goes on. When the user stops, it signs nothing, asks the browser to forget the
// passkey where the browser can, and offers retry, to make the passkey again.
function keepBound(id, retry) {
  show([]);
  ask.innerHTML = "";
  const warn = document.createElement("span");
  warn.className = "warn";
  warn.textContent = "This passkey stays on this computer. It does not sync to your phone or your other devices, and only your passkey can add a machine to your cogmer identity, so you could never add another machine, and if you lose this computer you lose your identity. Nothing is signed yet. You can stop here and make your passkey on your phone, or in a password manager that syncs, instead.";
  ask.append(warn);
  go.textContent = "Go on with this passkey";
  stop.textContent = "Stop and sign nothing";
  go.hidden = false;
  stop.hidden = false;
  return new Promise((resolve) => {
    go.onclick = () => { stop.hidden = true; resolve(true); };
    stop.onclick = async () => {
      stop.hidden = true;
      let forgotten = false;
      if (typeof PublicKeyCredential !== "undefined" && PublicKeyCredential.signalUnknownCredential) {
        try { await PublicKeyCredential.signalUnknownCredential({ rpId: SITE, credentialId: id }); forgotten = true; } catch { forgotten = false; }
      }
      ask.textContent = (forgotten
        ? "Nothing was signed. Your browser was asked to remove this passkey. If your password settings still list it, delete it there."
        : `Nothing was signed. Delete this passkey for ${SITE} in your password settings, so that your browser does not offer it again.`)
        + " Then make your passkey again, and when your browser asks where to save it, choose your phone or a password manager that syncs.";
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
// the task's signed certificate for the task's page.
async function createAndSign(name, templates) {
  const { made, bound } = await create(name);
  if (bound && !await keepBound(made.id, () => createAndSign(name, templates).catch((e) => { out.textContent = `No passkey was made, or it did not sign: ${e.name}: ${e.message}`; }))) return;
  const user = userFromSPKI(unb64u(made.publicKey), SITE);
  const [cert, custody] = templates.map((t) => completeTemplate(t, user));
  if (!cert || cert.scheme !== 2 || !custody || custody.scheme !== 6) throw new Error("the page that sent you here sent no first key and no record of where the machine runs");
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
  const lines = [...await describe(cert, null), ...await describe(custody, null)];
  if (task) lines.push(...await describe(task, null), ...(kept.roomName ? [["Room’s name", kept.roomName]] : []));
  if (accept) lines.push(...await describe(Object.assign({}, accept, { inviter: keptAccept.inviter, roomName: keptAccept.roomName }), null));
  show(lines);
  const also = [task ? "the cloud task you left" : "", accept ? "the invitation you opened" : ""].filter(Boolean);
  ask.textContent = also.length
    ? "Your passkey is made. Sign your first shared key, where this machine runs and " + also.join(" and ") + ", all with one tap."
    : "Your passkey is made. Sign your first shared key and where this machine runs with one tap.";
  go.textContent = "Sign with my passkey";
  const challenge = await recordHash(fr);
  const signed = await new Promise((resolve, reject) => {
    go.onclick = () => sign(challenge, made.id).then(resolve, reject);
  });
  remember(user, made.id, custody.machine);
  const back_ = { mode: "created", id: made.id, publicKey: made.publicKey,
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
  back(back_);
}

// continueWith is the one way in for a machine with no user (D-398, a machine is added with the
// user's passkey alone). The page asks first whether the user is new to cogmer or has a cogmer
// passkey (D-426, the signing page asks whether the user is new to cogmer before it asks for a
// passkey). A new user's passkey is made at once, with no request for one first, and signs the
// first run's records (D-397); a user's passkey signs where the new machine runs, and the page hands
// that back for one of the user's machines to add it. A browser that remembers the user offers that
// passkey first, for one tap, beside a different passkey and a new identity. A passkey that does
// not answer or does not sign brings the user back to the choices, and nothing is made in its place.
function continueWith(name, templates) {
  const host = new URL(ret).host;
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
    show(await describe(custody, null));
    ask.textContent = "Sign where this machine runs, so that one of your machines adds it to your identity.";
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
      choose(`${SITE} knows no cogmer identity of that passkey. If you made it for cogmer on another device, choose it there, or start a new cogmer identity here.`);
      return;
    }
    await signCustody(user, id, user === mem.user ? mem.machines : []);
  };
  const makeNew = async () => {
    busy();
    out.textContent = "";
    try {
      await createAndSign(name, templates);
    } catch (e) {
      choose(e.name === "NotAllowedError"
        ? "No passkey was made, or it did not sign, so nothing was sent."
        : `No passkey was made, or it did not sign: ${e.name}: ${e.message}`);
    }
  };
  // choose offers the choices, with why the user is back at them, when they are.
  const choose = (why) => {
    show([]);
    busy();
    out.textContent = why || "";
    const choices = remembered
      ? [["Continue with my passkey", () => signCustody(mem.user, mem.credential, mem.machines)],
        ["Use a different cogmer passkey", findPasskey],
        ["Start a new cogmer identity", makeNew]]
      : [["I am new to cogmer", makeNew],
        ["I already have a cogmer passkey", findPasskey]];
    ask.textContent = remembered
      ? `${host} asks for your cogmer passkey, to add this machine to your identity. This browser remembers your passkey, so one tap adds it. If that passkey is gone, use a different cogmer passkey, or start a new cogmer identity, named ${name}.`
      : `${host} asks for your cogmer passkey. If you are new to cogmer, this page makes your passkey, named ${name}, and it signs your first shared key and where this machine runs. If you already have a cogmer passkey, on this device or your phone, it signs where this machine runs, so that one of your machines adds it to your identity.`;
    [go, ...more].forEach((b, i) => {
      const c = choices[i];
      b.hidden = !c;
      if (c) { b.textContent = c[0]; b.onclick = c[1]; }
    });
  };
  choose("");
}

async function main() {
  if (!returnAllowed(ret, null, SITE)) {
    ask.innerHTML = '<span class="warn">Nothing to do: this page is opened by your own cogmer page, which says where to send you back.</span>';
    return;
  }
  const host = new URL(ret).host;
  if (mode === "create") {
    const name = (params.get("name") || "cogmer").slice(0, 64);
    const templates = params.get("templates") ? decodeRecord(params.get("templates")) : null;
    // A hosted machine's claim makes its user's first identity (D-360), and a daemon on the user's
    // own computer takes the passkey's answer either way (D-398).
    if (templates && hostedName(ret) === null) {
      continueWith(name, templates);
      return;
    }
    if (templates) {
      ask.textContent = `${host} asks this page to make your cogmer passkey, named ${name}. Then your passkey signs your first shared key and where this machine runs with one tap, shown to you first.`;
      go.textContent = "Make my passkey";
      go.onclick = async () => {
        try { await createAndSign(name, templates); } catch (e) { out.textContent = `No passkey was made, or it did not sign: ${e.name}: ${e.message}`; }
      };
      go.hidden = false;
      return;
    }
    ask.textContent = `${host} asks this page to make your cogmer passkey, named ${name}. Then it will ask you to sign your first shared key.`;
    go.textContent = "Make my passkey";
  } else if (mode === "identify") {
    ask.textContent = `${host} asks which of your passkeys is your cogmer passkey, to recover your identity on a new machine. Nothing is signed.`;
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
      ask.textContent = elsewhere;
      return;
    }
    if (!signInAllowed(record, ret)) {
      ask.textContent = "Nothing to do: this asks to sign you in to a page other than the one that sent you here.";
      return;
    }
    const disowned = params.get("disowned") ? decodeRecord(params.get("disowned")) : null;
    const challenge = await recordHash(record);
    show(await describe(record, disowned));
    ask.textContent = `${host} asks your passkey to sign this. Sign only if you asked for it.`;
    go.textContent = "Sign with my passkey";
    go.onclick = async () => {
      try {
        const s = await sign(challenge, params.get("id"));
        // A machine whose place the passkey signs is the user's, which a cloud task's page names to
        // the task it approves (D-386).
        if (record.scheme === 6 && record.where !== "cloud") remember(record.user, s.id, record.machine);
        back(s);
      } catch (e) { out.textContent = `The passkey did not sign: ${e.name}: ${e.message}`; }
    };
    go.hidden = false;
    return;
  } else {
    ask.textContent = "Nothing to do: the page that sent you here asked for nothing this page does.";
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
