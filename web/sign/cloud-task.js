// How the page of a cloud task has the user's passkey certify the task's key,
// and approve it for the room its command creates or joins, with one assertion (D-386, a cloud task is certified by one passkey assertion that also approves it for its first
// room). The page asks the task, over the connection it reads the room through, for the record,
// shows it, computes its hash itself and has the passkey sign that hash, and sends the record with
// the assertion, the credential that answered, and what this browser remembers of the user and
// their machines, so that the task finds which user's passkey signed it. It is apart from the page
// around it, so that node runs it against the daemon. The daemon's side is cmd/cogmer/cloudtask.go.

import { b64u, unb64u, recordHash, describe, approval, pageAddress } from './record.js';
import { known, remember, unanswered } from './memory.js';

export const TASK_SCHEME = 8;
export const TASK_ASK = '/task';
export const TASK_SIGNED = '/task/signed';
// A task asks for a certificate of three days, and the page refuses one that runs longer.
const LONGEST = (72 + 1) * 3600 * 1000;

const dec = new TextDecoder();

// askTask asks the session what it asks of the user's passkey, through request(path), which resolves
// to an answer of ViewConn, and resolves to null for a session that is no task.
export async function askTask(request) {
  const r = await request(TASK_ASK);
  if (r.status === 404) return null;
  if (r.status !== 200) throw new Error('the session answered ' + r.status + ': ' + dec.decode(r.body).trim());
  return JSON.parse(dec.decode(r.body));
}

// checkTaskAsk is the record the task asks the passkey to sign, or throws for one the page refuses:
// a record under any other scheme, one signed already, and one whose expiry is past or more than
// three days away.
export function checkTaskAsk(ask, now = Date.now()) {
  const r = ask && ask.record;
  if (!r || r.scheme !== TASK_SCHEME || r.assertion) throw new Error('the session asked to sign something other than its own certificate');
  if (typeof r.session !== 'string' || !r.session) throw new Error('the session named no key');
  const until = Date.parse(r.expires);
  if (!(until > now) || until - now > LONGEST) throw new Error('the session asked for a certificate that does not end within three days');
  if (r.room && r.founds) throw new Error('the session named a room and a room it creates');
  const out = { scheme: r.scheme, session: r.session, expires: r.expires };
  if (r.room) out.room = r.room;
  if (r.founds) out.founds = r.founds;
  return out;
}

// keptApproval is the approval the signing page's first run signed for this task, as kept, when it
// still applies to the record the task asks for now: the same task's key, the same room or random value
// of the room it founds, and an expiry still ahead and no further away than the page signs. The task
// names a new expiry each time the page asks, so a first run's expiry, signed before the user returns,
// never equals the one the task names now, and is checked against the time instead. It is null for one
// that does not apply.
export function keptApproval(kept, record, now = Date.now()) {
  const r = kept && kept.record;
  if (!r || r.scheme !== TASK_SCHEME || !r.assertion || r.session !== record.session) return null;
  if ((r.room || '') !== (record.room || '') || (r.founds || '') !== (record.founds || '')) return null;
  const until = Date.parse(r.expires);
  if (!(until > now) || until - now > LONGEST) return null;
  return kept;
}

// roomLookup is the first line of a session with one of the user's machines that asks for the
// identifier of the user's room called name, naming the passkey this browser remembers (D-403, a
// task's page that joins a room by its name reads the room's identifier from one of the user's
// machines before the tap). The machine's side is cmd/cogmer/roomnamed.go.
export function roomLookup(credential, name) {
  return 'room ' + JSON.stringify({ credential, name });
}

// foundRoom is the room a machine's answer names, or null for an answer that names none or names
// another room than the one asked for.
export function foundRoom(answer, name) {
  if (!answer || answer.status !== 200) return null;
  let a;
  try { a = JSON.parse(dec.decode(answer.body)); } catch { return null; }
  if (!a || typeof a.room !== 'string' || !a.room || a.room.length > 256 || a.name !== name) return null;
  return { room: a.room, name: a.name };
}

// signInFor is the sign-in of this browser that the tap approving the task carries, naming the
// task's key, this page's address, the key this browser keeps for the page and the challenge the task
// gave, so that the one tap also lets this browser show the task's rooms (D-460, one passkey tap
// approves a cloud task and signs in the browser that approves it). It is null when the task gave no
// challenge.
export function signInFor(ask, record, pageKey, site) {
  if (!ask || typeof ask.signInChallenge !== 'string' || !ask.signInChallenge) return null;
  return { scheme: 18, session: record.session, page: pageAddress(site), pageKey: pageKey.publicKey, challenge: ask.signInChallenge };
}

// shown is what the page shows of the record before the passkey signs it, with the card of the
// browser's sign-in and the line that the two are signed together when the tap carries one.
export async function shown(ask, record, signIn) {
  const lines = await describe(Object.assign({}, record, { roomName: ask.roomName || '' }));
  if (!signIn) return [lines];
  return [lines, await describe(signIn), await describe(await approval(record, signIn))];
}

// passkeyAssertion has the passkey of site sign challenge on this page, naming credential when it is
// given, so that the user is not asked to choose among passkeys for the site. It resolves to the
// assertion and the credential that answered.
export async function passkeyAssertion(challenge, site, credential) {
  const got = await navigator.credentials.get({ publicKey: {
    challenge, rpId: site, userVerification: 'required',
    allowCredentials: credential ? [{ type: 'public-key', id: unb64u(credential) }] : undefined,
  } });
  const a = got.response;
  return {
    credential: b64u(new Uint8Array(got.rawId)),
    assertion: {
      authenticatorData: b64u(new Uint8Array(a.authenticatorData)),
      clientDataJSON: b64u(new Uint8Array(a.clientDataJSON)),
      signature: b64u(new Uint8Array(a.signature)),
    },
  };
}

// signTask has the passkey sign the record's hash, which the page computes from the record it shows,
// and resolves to what the page sends the task. With a sign-in, the passkey signs the approval record
// that names the hash of each, which the assertion carries (D-460).
//
// The passkey named is the one the task names, or else the one this browser remembers. When a named
// passkey fails to answer, as one the authenticator no longer holds does, the error thrown carries
// unanswered, the task's ask records that its next press names no passkey, and this browser stops
// naming a remembered credential that failed, so that the next press lets the platform offer any
// passkey for the site.
export async function signTask(record, site, ask, assert = passkeyAssertion, signIn = null) {
  const mem = known();
  const credential = ask.anyPasskey ? '' : (ask.credential || mem.named);
  const together = signIn ? await approval(record, signIn) : null;
  const hash = await recordHash(together || record);
  let got;
  try {
    got = await assert(hash, site, credential);
  } catch (e) {
    if (!credential) throw e;
    ask.anyPasskey = true;
    if (credential === mem.named) unanswered(credential);
    throw Object.assign(e && typeof e === 'object' ? e : new Error(String(e)), { unanswered: true });
  }
  const user = ask.user || mem.user;
  const assertion = together ? Object.assign({}, got.assertion, { approval: together }) : got.assertion;
  const out = {
    record: Object.assign({}, record, { assertion }),
    credential: got.credential,
    user: user || undefined,
    machines: user && user === mem.user ? mem.machines : (ask.user ? [] : mem.machines),
  };
  if (signIn) out.signIn = signIn;
  return out;
}

// sendTask sends the signed record to the task through post(path, body), with proof, the browser
// key's signature over the connection's handshake hash, when the record carries a sign-in. It
// remembers the user the task found, resolves to that user and whether the tap signed the connection
// in, and throws with the task's reason, marked refused, when the task does not take it.
export async function sendTask(post, signed, proof) {
  const body = signed.signIn ? Object.assign({}, signed, { proof }) : signed;
  const r = await post(TASK_SIGNED, JSON.stringify(body));
  if (r.status !== 200) throw Object.assign(new Error(dec.decode(r.body).trim() || 'the session answered ' + r.status), { refused: true });
  const { user, signedIn } = JSON.parse(dec.decode(r.body));
  remember(user, signed.credential, '');
  return { user, signedIn: Boolean(signedIn) };
}
