// How the page of a cloud session signs in before it reads anything of the session's rooms (D-422, a
// cloud session's page reads nothing until the user's passkey signs in that browser, which admits a key
// the page keeps). The link's token reaches the session, and the session shows a room only to a
// connection that the user's passkey signed in, or that a key the passkey admitted signs in. The page
// keeps that key in this browser, where a script can use it and never export it, so the passkey signs
// once in each browser. It is apart from the page around it, so that node runs it against the daemon.
// The daemon's side is in cmd/cogmer/viewer.go.

import { recordHash, pageAddress, unb64u } from './record.js';
import { proof, signInRecord } from './session.js';

export const SIGN_IN_CHALLENGE = '/signin/challenge';
export const SIGN_IN = '/signin';
export const SIGN_IN_KEY = '/signin/key';

const dec = new TextDecoder();

// keyIn signs the connection in with the page key the session admitted, by the key's signature over the
// connection's handshake hash, through post(path, body), which resolves to an answer of ViewConn. It
// resolves to the session's status: 200 when it took the key, 401 when it did not, and 404 from a
// session of an earlier release, which asks for no sign-in.
export async function keyIn(post, pageKey, handshakeHash) {
  const r = await post(SIGN_IN_KEY, JSON.stringify({ key: pageKey.publicKey, proof: await proof(pageKey, handshakeHash) }));
  return r.status;
}

// askChallenge asks the session for a challenge to sign in with, through request(path). It resolves to
// null while the session has no user to sign in as, as a task its user has not approved, whose
// approval carries the sign-in of the browser that approves it instead (cloud-task.js).
export async function askChallenge(request) {
  const r = await request(SIGN_IN_CHALLENGE);
  if (r.status === 409) return null;
  if (r.status !== 200) throw new Error('the session answered ' + r.status + ': ' + dec.decode(r.body).trim());
  return JSON.parse(dec.decode(r.body));
}

// signIn has the passkey of site sign the record that admits pageKey for this page on the session that
// issued challenge, and sends the record, the assertion and the key's signature over the connection's
// handshake hash. It throws for a challenge that names a user of another site, whose passkey this page
// does not hold, and with the session's reason, marked refused, when the session does not take it.
export async function signIn(post, challenge, pageKey, handshakeHash, site, assert) {
  await sendSignIn(post, await signSignIn(challenge, pageKey, site, assert), pageKey, handshakeHash);
}

// signSignIn has the passkey of site sign the record that admits pageKey for this page on the session
// that issued challenge, and resolves to the record and the assertion, which any later connection to
// that session can send while the challenge runs.
export async function signSignIn(challenge, pageKey, site, assert) {
  if (!challenge || typeof challenge.user !== 'string' || !challenge.user.endsWith('@' + site)) {
    throw new Error('the session asked for the passkey of a user of another domain');
  }
  const record = signInRecord(challenge, pageAddress(site), pageKey);
  return { record, assertion: await assert(await recordHash(record), site) };
}

// sendSignIn sends a signed sign-in with the page key's signature over the handshake hash of the
// connection it goes on, through post(path, body), and throws with the session's reason, marked
// refused, when the session does not take it.
export async function sendSignIn(post, signed, pageKey, handshakeHash) {
  const r = await post(SIGN_IN, JSON.stringify({ record: signed.record, assertion: signed.assertion, proof: await proof(pageKey, handshakeHash) }));
  if (r.status !== 200) throw Object.assign(new Error(dec.decode(r.body).trim() || 'the session answered ' + r.status), { refused: true });
}

// challengeExpiry is when a challenge the session gave runs out, in milliseconds since the epoch, which
// the challenge carries in its first eight bytes as seconds, or 0 for one that does not read.
export function challengeExpiry(challenge) {
  try {
    const raw = unb64u(String(challenge && challenge.challenge));
    if (raw.length < 8) return 0;
    let secs = 0;
    for (let i = 0; i < 8; i++) secs = secs * 256 + raw[i];
    return secs * 1000;
  } catch {
    return 0;
  }
}
