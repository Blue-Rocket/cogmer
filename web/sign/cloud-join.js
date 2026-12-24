// How the page of a passkey user's cloud session has the user's passkey sign that the session takes
// part in a room (D-381, a passkey user's cloud session takes part in a room only with a record their
// passkey signs for that session and room; D-382, a passkey user's cloud session's link opens a page
// on their domain that reads the room and signs the session's joining). The page asks the session,
// over the connection it reads the room through, for the record of the room its link names, shows the
// record, computes its hash itself and has the passkey sign that hash, so that what is shown is what
// is signed, and sends the record with the assertion back over the same connection. It is apart from
// the page around it, so that node runs it against the daemon. The daemon's side is
// cmd/cogmer/cloudjoin.go.

import { b64u, recordHash, describe } from './record.js';

export const JOIN_SCHEME = 7;
export const JOIN_ASK = '/join?room=';
export const JOIN_SIGNED = '/join/signed';

const dec = new TextDecoder();

// askJoin asks the session what it asks of room, through request(path), which resolves to an answer
// of ViewConn: the room's identifier and name, whether the session takes part in it, and, while it
// does not, the record for the passkey to sign.
export async function askJoin(request, room) {
  const r = await request(JOIN_ASK + encodeURIComponent(room));
  if (r.status !== 200) throw new Error('the session answered ' + r.status + ': ' + dec.decode(r.body).trim());
  return JSON.parse(dec.decode(r.body));
}

// checkAsk is the record the session asks the passkey of site to sign, or throws for one the page
// refuses: a record under any other scheme, one for a user of a domain other than site, whose passkey
// this page does not hold, and one for another room than the one the session names in the same answer.
export function checkAsk(ask, site) {
  const r = ask && ask.record;
  if (!r || r.scheme !== JOIN_SCHEME) throw new Error('the session asked to sign something other than its joining a room');
  if (typeof r.user !== 'string' || !r.user.endsWith('@' + site)) throw new Error('the session asked for the passkey of a user of another domain');
  if (r.room !== ask.room || typeof r.session !== 'string' || r.assertion) throw new Error('the session asked to sign a record that does not match the room it named');
  return { scheme: r.scheme, user: r.user, session: r.session, room: r.room };
}

// shown is what the page shows of the record before the passkey signs it, with the room's name the
// session gives, since the record names the room by its identifier.
export async function shown(ask, record) {
  return describe(Object.assign({}, record, { roomName: ask.roomName || '' }));
}

// passkeyAssertion has the passkey of site sign challenge on this page, which is served at
// https://sign.<site>, the one origin whose assertions count for the user's records (D-411, a
// passkey's assertion counts only when made at sign.<domain>).
export async function passkeyAssertion(challenge, site) {
  const got = await navigator.credentials.get({ publicKey: { challenge, rpId: site, userVerification: 'required' } });
  const a = got.response;
  return {
    authenticatorData: b64u(new Uint8Array(a.authenticatorData)),
    clientDataJSON: b64u(new Uint8Array(a.clientDataJSON)),
    signature: b64u(new Uint8Array(a.signature)),
  };
}

// signJoin has the passkey sign the record's hash, which the page computes from the record it shows,
// and resolves to the record with the assertion.
export async function signJoin(record, site, assert = passkeyAssertion) {
  const assertion = await assert(await recordHash(record), site);
  return Object.assign({}, record, { assertion });
}

// sendJoin sends the signed record to the session through post(path, body), which resolves to an
// answer of ViewConn, and throws with the session's reason, marked refused, when it does not take it.
export async function sendJoin(post, signed) {
  const r = await post(JOIN_SIGNED, JSON.stringify(signed));
  if (r.status !== 200) throw Object.assign(new Error(dec.decode(r.body).trim() || 'the session answered ' + r.status), { refused: true });
}
