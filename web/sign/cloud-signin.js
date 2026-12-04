// How the page of a cloud session signs in before it reads anything of the session's rooms (D-422, a
// cloud session's page reads nothing until the user's passkey signs in that browser, which admits a key
// the page keeps). The link's token reaches the session, and the session shows a room only to a
// connection that the user's passkey signed in, or that a key the passkey admitted signs in. The page
// keeps that key in this browser, where a script can use it and never export it, so the passkey signs
// once in each browser. It is apart from the page around it, so that node runs it against the daemon.
// The daemon's side is in cmd/cogmer/viewer.go.

import { recordHash } from './record.js';
import { proof, signInRecord } from './session.js';

export const SIGN_IN_CHALLENGE = '/signin/challenge';
export const SIGN_IN = '/signin';
export const SIGN_IN_KEY = '/signin/key';

const dec = new TextDecoder();

// pageAddress is the address a sign-in record names for this page, on the site's signing origin.
export function pageAddress(site) {
  return 'https://sign.' + site + '/sign/cloud.html';
}

// keyIn signs the connection in with the page key the session admitted, by the key's signature over the
// connection's handshake hash, through post(path, body), which resolves to an answer of ViewConn. It
// resolves to the session's status: 200 when it took the key, 401 when it did not, and 404 from a
// session of an earlier release, which asks for no sign-in.
export async function keyIn(post, pageKey, handshakeHash) {
  const r = await post(SIGN_IN_KEY, JSON.stringify({ key: pageKey.publicKey, proof: await proof(pageKey, handshakeHash) }));
  return r.status;
}

// askChallenge asks the session for a challenge to sign in with, through request(path). It resolves to
// null while the session has no user to sign in as, as a task its user has not approved.
export async function askChallenge(request) {
  const r = await request(SIGN_IN_CHALLENGE);
  if (r.status === 409) return null;
  if (r.status !== 200) throw new Error('the session answered ' + r.status + ': ' + dec.decode(r.body).trim());
  return JSON.parse(dec.decode(r.body));
}

// signIn has the passkey of site sign the record that admits pageKey for this page on the session that
// issued challenge, and sends the record, the assertion and the key's signature over the connection's
// handshake hash. It throws for a challenge that names a user of another site, whose passkey this page
// does not hold, and with the session's reason when the session does not take it.
export async function signIn(post, challenge, pageKey, handshakeHash, site, assert) {
  if (!challenge || typeof challenge.user !== 'string' || !challenge.user.endsWith('@' + site)) {
    throw new Error('the session asked for the passkey of a user of another domain');
  }
  const record = signInRecord(challenge, pageAddress(site), pageKey);
  const assertion = await assert(await recordHash(record), site);
  const r = await post(SIGN_IN, JSON.stringify({ record, assertion, proof: await proof(pageKey, handshakeHash) }));
  if (r.status !== 200) throw new Error(dec.decode(r.body).trim() || 'the session answered ' + r.status);
}
