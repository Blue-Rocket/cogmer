// How the page of a cloud task with no cloud value has the user's passkey certify the task's key,
// and approve it for the room its command creates or joins, with one assertion (D-386, a cloud task
// with no cloud value is certified by one passkey assertion that also approves it for its first
// room). The page asks the task, over the connection it reads the room through, for the record,
// shows it, computes its hash itself and has the passkey sign that hash, and sends the record with
// the assertion, the credential that answered, and what this browser remembers of the user and
// their machines, so that the task finds which user's passkey signed it. It is apart from the page
// around it, so that node runs it against the daemon. The daemon's side is cmd/cogmer/cloudtask.go.

import { b64u, unb64u, recordHash, describe } from './record.js';
import { known, remember } from './memory.js';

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
  if (!r || r.scheme !== TASK_SCHEME || r.assertion) throw new Error('the task asked to sign something other than its own certificate');
  if (typeof r.session !== 'string' || !r.session) throw new Error('the task named no key');
  const until = Date.parse(r.expires);
  if (!(until > now) || until - now > LONGEST) throw new Error('the task asked for a certificate that does not end within three days');
  if (r.room && r.founds) throw new Error('the task named a room and a room it creates');
  const out = { scheme: r.scheme, session: r.session, expires: r.expires };
  if (r.room) out.room = r.room;
  if (r.founds) out.founds = r.founds;
  return out;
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

// shown is what the page shows of the record before the passkey signs it.
export async function shown(ask, record) {
  const lines = await describe(record, null);
  if (ask.roomName) lines.push(['Room’s name', ask.roomName]);
  return lines;
}

// passkeyAssertion has the passkey of site sign challenge on this page, naming the passkey this
// browser remembers when it remembers one, so that the user is not asked to choose among passkeys
// for the site. It resolves to the assertion and the credential that answered.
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
// and resolves to what the page sends the task.
export async function signTask(record, site, ask, assert = passkeyAssertion) {
  const mem = known();
  const credential = ask.credential || mem.credential;
  const got = await assert(await recordHash(record), site, credential);
  const user = ask.user || mem.user;
  return {
    record: Object.assign({}, record, { assertion: got.assertion }),
    credential: got.credential,
    user: user || undefined,
    machines: user && user === mem.user ? mem.machines : (ask.user ? [] : mem.machines),
  };
}

// sendTask sends the signed record to the task through post(path, body), remembers the user the task
// found, and throws with the task's reason when it does not take it.
export async function sendTask(post, signed) {
  const r = await post(TASK_SIGNED, JSON.stringify(signed));
  if (r.status !== 200) throw new Error(dec.decode(r.body).trim() || 'the task answered ' + r.status);
  const { user } = JSON.parse(dec.decode(r.body));
  remember(user, signed.credential, '');
  return user;
}
