// The records the signing page has the user's passkey sign, encoded as the daemon
// encodes them (D-330, a record the passkey signs is a WebAuthn assertion over the hash
// of its fields, its scheme among them), so that the page computes the challenge from
// the record it shows and never takes a challenge it cannot show. Each string is its
// 4-byte big-endian length and its bytes, and each number 8 bytes big-endian.

const NS = "peer-room";

export function b64u(bytes) {
  let s = "";
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function unb64u(s) {
  if (!/^[A-Za-z0-9_-]*$/.test(s)) throw new Error("not base64url");
  const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((s.length + 3) % 4));
  return Uint8Array.from(bin, (c) => c.charCodeAt(0));
}

export class Bytes {
  constructor() { this.parts = []; }
  str(v) {
    const b = typeof v === "string" ? new TextEncoder().encode(v) : v;
    const len = new Uint8Array(4);
    new DataView(len.buffer).setUint32(0, b.length);
    this.parts.push(len, b);
  }
  num(n) {
    const b = new Uint8Array(8);
    new DataView(b.buffer).setBigUint64(0, BigInt(n));
    this.parts.push(b);
  }
  done() {
    const out = new Uint8Array(this.parts.reduce((a, p) => a + p.length, 0));
    let i = 0;
    for (const p of this.parts) { out.set(p, i); i += p.length; }
    return out;
  }
}

function hashField(s) {
  if (!s) return new Uint8Array(0);
  const b = unb64u(s);
  if (b.length !== 32) throw new Error("a hash the record names is not 32 bytes");
  return b;
}

// signingBytes is the bytes of a record under one of the passkey's schemes, or throws
// for any other record, which the page refuses to sign.
// ACTS are the acts an approval names, each as the card says what it does.
const ACTS = {
  invite: "Letting a colleague in to a room",
  revoke: "Removing a colleague from a room",
  forget: "Forgetting a colleague on every machine of yours",
  create: "Putting this session in a new room",
  join: "Putting this session in a room",
  resume: "Sharing this session's turns again",
  leave: "Taking this session out of its room",
  rename: "Renaming a colleague",
  name: "Changing the name colleagues see for you",
};

export function signingBytes(r) {
  const b = new Bytes();
  switch (r.scheme) {
    case 13:
      // A removal notice: the machine it removes, whether someone other than the user could still
      // use it, whether the user chose cutoffs and the machine that served the page, the machine
      // that becomes the default in place of a removed default and the counter it settles at
      // (D-443), and whether it retires a restored machine's old key, each yes or no as the number
      // 1 or 0 (D-220).
      if (typeof r.machine !== "string" || !r.machine || !!r.choseCutoffs !== !!r.servedBy) break;
      if (r.nextDefault !== undefined && typeof r.nextDefault !== "string") break;
      if (r.nextDefaultCounter !== undefined && !Number.isSafeInteger(r.nextDefaultCounter)) break;
      b.str(NS + "/removal-notice/v13");
      b.num(13);
      b.str(r.user); b.str(r.machine); b.num(r.othersCanUse ? 1 : 0); b.num(r.choseCutoffs ? 1 : 0);
      b.str(r.servedBy || ""); b.str(r.nextDefault || ""); b.num(r.nextDefaultCounter || 0);
      b.num(r.retirement ? 1 : 0);
      return b.done();
    case 5:
      // A hosted page's sign-in to its machine, which admits the key the page keeps (D-345).
      b.str(NS + "/page-sign-in/v5");
      b.num(5);
      b.str(r.user); b.str(r.machine); b.str(r.page); b.str(r.pageKey); b.str(r.challenge);
      return b.done();
    case 14:
      // One of the user's machines, its name, its serial and where it runs, in the user's own word,
      // which the machine signs as well (D-373; D-445, a machine's certificate is the custody record
      // its user's passkey signs). The machine's signature is not among the bytes.
      if (r.where !== "controlled" && r.where !== "hosted") break;
      if (typeof r.name !== "string" || !r.name || !Number.isSafeInteger(r.serial) || r.serial < 1) break;
      b.str(NS + "/machine-custody/v14");
      b.num(14);
      b.str(r.user || ""); b.str(r.machine); b.str(r.name); b.num(r.serial); b.str(r.where);
      return b.done();
    case 7:
      // A cloud task's key taking part in one more room for the user (D-381).
      b.str(NS + "/cloud-join/v7");
      b.num(7);
      b.str(r.user); b.str(r.session); b.str(r.room);
      return b.done();
    case 8:
      // A cloud task's key speaking for the user until it expires, in the room it starts in (D-386).
      b.str(NS + "/cloud-task/v8");
      b.num(8);
      b.str(r.session); b.str(r.expires); b.str(r.room || ""); b.str(r.founds || "");
      return b.done();
    case 11:
      // The user's confirmation of an invitation link or its reply (D-404).
      if (r.kind !== "i" && r.kind !== "r") break;
      b.str(NS + "/link-confirm/v11");
      b.num(11);
      b.str(r.kind); b.str(r.link); b.str(r.challenge || "");
      return b.done();
    case 19:
      // The user's approval of one act an assistant asked for, which completes it: what the act is,
      // the user, the room it changes, what it names and a challenge from the user's machine (D-478, an
      // act that changes who may read a room or whom the user knows completes only on the user's
      // passkey or a colleague's own act).
      if (!ACTS[r.act] || typeof r.user !== "string" || !r.user || typeof r.challenge !== "string" || !r.challenge) break;
      b.str(NS + "/act-approval/v19");
      b.num(19);
      b.str(r.act); b.str(r.user); b.str(r.room || ""); b.str(r.subject || ""); b.str(r.challenge);
      return b.done();
    case 15:
      // A user's first run: the hashes of the records one assertion signs together, the first
      // machine's custody record and, when there is one, a cloud task's certificate and the
      // acceptance of an invitation link (D-397, a first run's records are signed by one passkey assertion over a record that names each of their hashes).
      if (!r.custody) break;
      b.str(NS + "/first-run/v15");
      b.num(15);
      b.str(hashField(r.custody)); b.str(hashField(r.task)); b.str(hashField(r.accepts));
      return b.done();
    case 17:
      // A cloud task's approval: the hashes of the task's certificate and of the sign-in of the
      // browser that approves it, which one assertion signs together (D-460, one passkey tap
      // approves a cloud task and signs in the browser that approves it).
      if (!r.task || !r.signIn) break;
      b.str(NS + "/task-approval/v17");
      b.num(17);
      b.str(hashField(r.task)); b.str(hashField(r.signIn));
      return b.done();
    case 18:
      // The sign-in of the browser that approves a cloud task, which names no user and counts only
      // through an approval record (D-460).
      if (typeof r.session !== "string" || !r.session || typeof r.pageKey !== "string" || !r.pageKey ||
        typeof r.challenge !== "string" || !r.challenge) break;
      b.str(NS + "/cloud-sign-in/v18");
      b.num(18);
      b.str(r.session); b.str(r.page); b.str(r.pageKey); b.str(r.challenge);
      return b.done();
    case 16:
      // A restore: the hashes of a restored machine's custody record and the retirement of its old
      // key, which one assertion signs together (D-397; D-367).
      if (!r.custody || !r.retires) break;
      b.str(NS + "/restore/v16");
      b.num(16);
      b.str(hashField(r.custody)); b.str(hashField(r.retires));
      return b.done();
  }
  throw new Error(`a record under scheme ${r.scheme} is not one a passkey signs`);
}

export async function recordHash(r) {
  return new Uint8Array(await crypto.subtle.digest("SHA-256", signingBytes(r)));
}

// describe is what the page shows of a record before the passkey signs it: what it is, in words a
// user recognizes, as the row named "What", then rows of names a user knows, then every key, the exact
// expiry and the room's identifier as rows marked technical, which the page keeps behind one closed
// control, so that the card reads first while every value the passkey signs is on the page (D-459, a
// signing card names only what the user recognizes, with every key behind one closed control). A
// row is [name, value], with true after a technical row's value, and a page shows each row that is
// not technical as one line, its name and value with a colon between. site is the domain the page serves,
// which names who hosts a hosted machine when the record names no user yet. A record may carry, beside
// its fields, the names the page that asked for it gave: roomName for the room's name, and inviter.
export async function describe(r, site) {
  const lines = [];
  const tech = (k, v) => lines.push([k, v, true]);
  if (r.scheme === 13) {
    lines.push(["What", r.retirement
      ? "Retiring the old key of your restored machine, whose turns all still count"
      : "Removing one of your machines"]);
    if (!r.retirement) lines.push(["Someone else could still use it", r.othersCanUse ? "yes, or you do not know" : "no"]);
    tech("You", r.user);
    tech(r.retirement ? "Old key" : "Machine it removes", r.machine);
    if (!r.retirement) tech("You chose where its turns stop counting", r.choseCutoffs ? "yes, on the page of " + r.servedBy : "no");
    if (r.nextDefault) tech("Your default machine from now on", r.nextDefault + " (counter " + (r.nextDefaultCounter || 0) + ")");
  } else if (r.scheme === 14) {
    // A hosted machine runs on a computer the operator of the user's own domain hosts (D-357).
    const host = r.user ? String(r.user).split("@").pop() : site || "your domain";
    const which = r.serial === 1 ? "Your new machine" : "Your machine";
    lines.push(["What", r.where === "hosted" ? which + ", hosted by " + host : which + ", on a computer you control"]);
    lines.push(["Name", r.name]);
    // A record that names no user is the user's whose passkey signs it (D-373).
    tech("You", r.user || "whoever's passkey signs it");
    tech("Machine's key", r.machine);
    tech("Serial", String(r.serial));
    tech("It runs on", r.where === "hosted" ? "a computer hosted by " + host : "a computer you control");
  } else if (r.scheme === 7) {
    lines.push(["What", "Your cloud session takes part in this room as you"]);
    if (r.roomName) lines.push(["Room", r.roomName]);
    tech("You", r.user);
    tech("Room's identifier", r.room);
    tech("Session's key", r.session);
  } else if (r.scheme === 8) {
    lines.push(["What", "Your cloud session takes part in rooms as you while it runs"]);
    // A task that creates a room has no room row: the page that asks for it says the room is new,
    // and the room has no name the user knows yet.
    if (!r.founds) lines.push(["Room", r.roomName || (r.room ? "the room you chose" : "none yet")]);
    tech("Session's key", r.session);
    tech("Approved until", r.expires + ", and your machines renew it while the session runs");
    if (r.room) tech("Room's identifier", r.room);
    if (r.founds) tech("New room's random value", r.founds);
  } else if (r.scheme === 11) {
    lines.push(["What", r.kind === "i"
      ? "Accepting an invitation link, which records whoever sent it as a colleague you verified by link"
      : "Accepting a reply to your invitation link, which adds whoever sent it to the room"]);
    if (r.inviter) lines.push(["From", r.inviter]);
    if (r.roomName) lines.push(["Room", r.roomName]);
    tech("Link", r.link);
    if (r.challenge) tech("Challenge", r.challenge);
  } else if (r.scheme === 19) {
    // An act an assistant asked for and the user's own message did not is said so first, since the
    // tap is the last moment the user can refuse it (D-482, a request the user's message did not make
    // is put to the user as a question whose safe answer is the easier one).
    if (r.unasked) lines.push(["Warning", "You never typed this. Your assistant asked for it"]);
    lines.push(["What", r.act === "invite" && !r.subject ? "Making a link that invites a colleague" : ACTS[r.act]]);
    if (r.subjectName) lines.push([r.act === "join" ? "Room" : r.act === "name" ? "Name" : "Who", r.subjectName]);
    if (r.roomName) lines.push(["Room", r.roomName]);
    tech("You", r.user);
    if (r.room) tech("Room's identifier", r.room);
    if (r.subject && r.subject !== r.subjectName) tech("What it names", r.subject);
    tech("Challenge", r.challenge);
  } else if (r.scheme === 18) {
    lines.push(["What", "This browser shows your cloud session\u2019s rooms, with no tap of its own"]);
    tech("Page", r.page);
    tech("This browser's key", r.pageKey);
    tech("Session's key", r.session);
    tech("Challenge", r.challenge);
  } else if (r.scheme === 15 || r.scheme === 16 || r.scheme === 17) {
    lines.push(["What", "The records above, signed together with one tap"]);
  } else if (r.scheme === 5) {
    lines.push(["What", "Signing in to your page on this browser"]);
    lines.push(["Page", r.page]);
    tech("You", r.user);
    tech("Machine", r.machine);
    tech("This browser's key", r.pageKey);
    tech("Challenge", r.challenge);
  } else {
    throw new Error(`a record under scheme ${r.scheme} is not one a passkey signs`);
  }
  return lines;
}

// signedElsewhere is why the page signs record for no page that sends it here, or "" when it may.
// A cloud session's joining a room is signed only on that session's own page, which shows the room
// it reads (D-382), a first-run record only in the visit that makes the passkey, which builds it
// from the records it shows, and a restore record only from the two records it names, since either
// names only hashes and shows nothing of what it signs, and a retirement only with the custody
// record of the restored machine's new key, since it counts only through a restore record (D-397).
export function signedElsewhere(record) {
  if (record.scheme === 7 || record.scheme === 8 || record.scheme === 17 || record.scheme === 18) {
    return "Nothing to do: a cloud session asks to join a room on the page its own link opens.";
  }
  if (record.scheme === 15) {
    return "Nothing to do: the records of a first run are signed only while your passkey is made, on this page, which shows each of them.";
  }
  if (record.scheme === 16) {
    return "Nothing to do: a restore is signed only from the records it names, which this page shows.";
  }
  if (record.scheme === 13 && record.retirement) {
    return "Nothing to do: the retirement of a restored machine's old key is signed only with the record of where its new key runs.";
  }
  return "";
}

// signInAllowed reports whether the page may sign a hosted page's sign-in for the page at
// address: only one that names that page, which is a hosted page, so that a sign-in is
// signed for the page it returns to and no other.
export function signInAllowed(record, address) {
  if (record.scheme !== 5) return true;
  if (hostedName(address) === null) return false;
  return record.page === new URL(address).origin;
}

// hostedName is the <id> and the domain of a hosted user's page at https://<id>.<domain>, where
// the domain is an operator's (D-346, a hosted user's page is at `<id>` under its operator's
// domain), or null for any other address.
export function hostedName(address) {
  let u;
  try { u = new URL(address); } catch { return null; }
  if (u.username || u.password || u.protocol !== "https:" || u.port !== "") return null;
  const m = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)\.([a-z0-9-]+(\.[a-z0-9-]+)+)$/.exec(u.hostname);
  return m ? { id: m[1], domain: m[3] } : null;
}

// hostedID is the <id> of a hosted user's page at https://<id>.<site>, the site this signing
// page serves, which is where a passkey made for a hosted page belongs, or null for any other
// address.
export function hostedID(address, site) {
  const h = hostedName(address);
  return h !== null && h.domain === site ? h.id : null;
}

function loopback(address) {
  let u;
  try { u = new URL(address); } catch { return false; }
  if (u.username || u.password) return false;
  return (u.protocol === "http:" || u.protocol === "https:") && (u.hostname === "127.0.0.1" || u.hostname === "localhost");
}

// returnAllowed reports whether the page may hand what the passkey gave to address: a
// daemon on the user's own computer, at a loopback address on any port, or the hosted
// page at <id>.<site> whose <id> the passkey's user handle names, which a passkey made
// for a hosted page carries, site being the one this signing page serves. handle is the user handle as text, or null before the
// passkey has answered, when a hosted address is allowed only so far as its form. Any
// other address is refused, so that no page elsewhere, another user's hosted page among
// them, can send the user here and receive a signature.
export function returnAllowed(address, handle, site) {
  if (loopback(address)) return true;
  const id = hostedID(address, site);
  if (id === null || SERVICE_HOSTS.includes(id)) return false;
  return handle === null || handle === id;
}

// SERVICE_HOSTS are the names under a domain that its operator's services answer at, which are never
// a hosted user's page, so that no mode but join returns a signature to one of them.
const SERVICE_HOSTS = ["account", "sign", "id", "relay", "wake", "start"];

// accountReturnAllowed reports whether address is the account service of site, at
// https://account.<site>/, the one page besides the user's own machines that join mode returns to
// (D-439, a user with an identity gets a hosted machine through the account service, which hands the
// machine's page the custody record). The account service and this page are the same operator's, and
// the account service takes the signature only from the browser that began the add.
export function accountReturnAllowed(address, site) {
  let u;
  try { u = new URL(address); } catch { return false; }
  return u.protocol === "https:" && !u.username && !u.password && u.port === "" &&
    u.hostname === "account." + site && u.pathname === "/" && u.search === "";
}

// hostedJoinTemplate is the custody record join mode is sent to have the passkey sign, once it reads
// as one that says a machine is hosted, with its name and the first serial of its counter, and names
// no user yet, for the page to fill in the user the passkey is; any other record throws, so that join
// mode signs nothing else (D-439, a user with an identity gets a hosted machine through the account
// service). The machine's signature, when the record carries one, is kept as it is.
export function hostedJoinTemplate(t) {
  if (!t || typeof t !== "object" || t.scheme !== 14 || t.where !== "hosted" || typeof t.machine !== "string" || !t.machine ||
    typeof t.name !== "string" || !t.name || t.serial !== 1 || t.user || t.assertion) {
    throw new Error("the page that sent you here asked to sign something other than where a new hosted machine of yours runs");
  }
  const r = { scheme: 14, machine: t.machine, name: t.name, serial: 1, where: "hosted" };
  if (typeof t.signature === "string") r.signature = t.signature;
  return r;
}

// userFromSPKI is the identifier of the user whose passkey has the public key spki, a P-256 key in
// SubjectPublicKeyInfo form, on site: the key's compressed point in base64url, after "p256:", and
// the site after "@", as the daemon writes it (D-368, a user's identifier names the domain their
// passkey belongs to).
export function userFromSPKI(spki, site) {
  if (spki.length !== 91 || spki[26] !== 4) throw new Error("the passkey's key is not an uncompressed P-256 point");
  // The point follows its 0x04 at byte 26: X in the 32 bytes after it, then Y.
  const x = spki.slice(27, 59), y = spki.slice(59, 91);
  const comp = new Uint8Array(33);
  comp[0] = 2 | (y[31] & 1);
  comp.set(x, 1);
  return "p256:" + b64u(comp) + "@" + site;
}

// completeTemplate is a record the daemon sent before the passkey was made, with the user the new
// passkey is filled in and every other field, the machine's signature among them, as it came.
// Only a custody record comes this way, with no user yet, so that the page signs nothing else in
// the visit that makes the passkey.
export function completeTemplate(t, user) {
  if (t.scheme !== 14 || t.user || t.assertion) {
    throw new Error("the page that sent you here asked to sign, with a new passkey, a record other than where this machine runs");
  }
  return Object.assign({}, t, { user });
}

// restore is the record one assertion signs for a restored machine, naming the hash of its new key's
// custody record and of the retirement of its old key, once the two read as such: a custody record of
// one key, and a removal notice marked as a retirement of another key of the same user (D-397; D-367,
// a machine restored from a copy taken while it ran is given a new key, and its old key is retired
// with every event it signed still counting). It throws for any other pair.
export async function restore(custody, retirement) {
  if (!custody || custody.scheme !== 14 || !custody.user || !retirement || retirement.scheme !== 13 || retirement.retirement !== true ||
    retirement.othersCanUse || retirement.choseCutoffs || retirement.user !== custody.user || retirement.machine === custody.machine) {
    throw new Error("the page that sent you here asked to sign a restore that is not a custody record and the retirement of another key");
  }
  return { scheme: 16, custody: b64u(await recordHash(custody)), retires: b64u(await recordHash(retirement)) };
}

// approval is the record one assertion signs to approve a cloud task and sign in the browser that
// approves it, naming the hash of the task's certificate and of the sign-in (D-460, one passkey tap
// approves a cloud task and signs in the browser that approves it). It throws for a sign-in that is
// not for the certificate's task.
export async function approval(task, signIn) {
  if (!task || task.scheme !== 8 || !signIn || signIn.scheme !== 18 || signIn.session !== task.session) {
    throw new Error("the sign-in is not for the session the page approves");
  }
  return { scheme: 17, task: b64u(await recordHash(task)), signIn: b64u(await recordHash(signIn)) };
}

// firstRun is the record one assertion signs in a user's first run, naming the hash of each record
// the page shows: the custody record and, when there is one, the cloud task's certificate, or its
// approval record when the first run signs in the browser that approves it (D-460), and the
// acceptance of an invitation link (D-397, a first run's records are signed by one passkey
// assertion over a record that names each of their hashes).
export async function firstRun(custody, task, accepts) {
  const r = { scheme: 15, custody: b64u(await recordHash(custody)) };
  if (task) r.task = b64u(await recordHash(task));
  if (accepts) r.accepts = b64u(await recordHash(accepts));
  return r;
}

// parseClientData reads a passkey's client data as the daemon reads it: a JSON object in which no
// member's name appears twice, names compared exactly, so that no client data reads as one record
// here and as another to the daemon. It throws for anything else.
export function parseClientData(text) {
  const value = JSON.parse(text);
  if (value === null || typeof value !== "object" || Array.isArray(value)) throw new Error("the client data is not a JSON object");
  const names = new Set();
  let depth = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === '"') {
      let j = i + 1;
      while (text[j] !== '"') j += text[j] === "\\" ? 2 : 1;
      if (depth === 1) {
        let k = j + 1;
        while (/\s/.test(text[k])) k++;
        if (text[k] === ":") {
          const name = JSON.parse(text.slice(i, j + 1));
          if (names.has(name)) throw new Error(`the client data names ${name} twice`);
          names.add(name);
        }
      }
      i = j;
    } else if (c === "{" || c === "[") depth++;
    else if (c === "}" || c === "]") depth--;
  }
  return value;
}

// pageAddress is the address a sign-in names for a cloud session's page, on the site's signing origin.
export function pageAddress(site) {
  return "https://sign." + site + "/sign/cloud.html";
}

// siteOf is the domain whose signing pages are served at host, sign.<domain>, whose users'
// passkeys the pages make and use: the passkeys belong to the domain, and their assertions count
// only when made at sign.<domain> (D-411, a passkey's assertion counts only when made at
// sign.<domain>).
export function siteOf(host) {
  return host.startsWith("sign.") ? host.slice("sign.".length) : host;
}

// wakeHostOf and relayHostOf are the wake host and the relay of the domain site, as a machine of
// that domain forms them to start a hosted machine (D-408, a daemon reaches a machine on another
// domain through its own domain's relay, which forwards to that domain's relay), which the signing
// page names among those that see the user's network address.
export function wakeHostOf(site) { return "wake." + site; }
export function relayHostOf(site) { return "relay." + site; }

// boundToThisComputer is whether a passkey the browser just made can be used on this computer
// alone, read from the authenticator data and the transports the browser gave when it made it
// (D-424, the signing page warns before a first run signs with a passkey that cannot leave the
// computer). A passkey whose authenticator data clears the backup-eligible flag, bit 3 of the
// flags byte after the site's 32-byte hash, never syncs. One the browser reaches over USB, NFC,
// Bluetooth, a smart card or the hybrid transport is a security key or a phone, which the user
// can also use at another computer. A browser that names no transport counts as naming none of
// those, and authenticator data too short to hold the flags counts as a passkey that syncs.
export function boundToThisComputer(authData, transports) {
  if (!authData || authData.length < 33) return false;
  if (authData[32] & 0x08) return false;
  const portable = ["usb", "nfc", "ble", "smart-card", "hybrid"];
  return !(transports || []).some((t) => portable.includes(t));
}
