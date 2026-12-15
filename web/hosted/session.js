// The protocol of a hosted user's page with its machine (D-345, a hosted page gets its authority
// from its session with the machine and a passkey sign-in that admits a key the page keeps), apart
// from the page around it, so that node runs it against the daemon. The machine's side is
// cmd/cogmer/hostedpage.go.
//
// The page opens a Noise session to the machine key, directly at its own address, which the proxy
// in front of hosted machines relays to the machine, or through the relay, and proves on the first
// line that it is the user's: with the key it keeps, or with a sign-in the user's passkey signed on
// the signing page, which admits that key.

import { connect, dialURL, RefusedError, fromBase64url, x25519FromEd25519 } from './relay-client.js';

export { RefusedError };

// MACHINE_PATH is where the page's own server answers which machine the page's name belongs to.
// The proxy that serves https://<id>.<domain> answers it from the host agent's record of the
// machine at <id>, as JSON {"machine": <key in base64url>, "name": <the page's host name>}.
export const MACHINE_PATH = '/.well-known/cogmer-machine';

// pageMachine asks the page's own server for its machine's key, and resolves to the key only when
// the answer names host, the page's own host name, and the key is one a machine can have. It is the
// only place the page learns which machine it talks to: a key in a link is never read, so a link
// cannot point the user's own page at another machine.
export async function pageMachine(origin, host, fetchImpl = globalThis.fetch) {
  const r = await fetchImpl(origin.replace(/\/+$/, '') + MACHINE_PATH, {
    method: 'GET', cache: 'no-store', credentials: 'omit', redirect: 'error',
  });
  if (r.status === 404) throw new Error('cogmer hosts no machine at ' + host);
  if (!r.ok) throw new Error('this page\'s server answered ' + r.status + ' when asked for its machine');
  let a;
  try { a = await r.json(); } catch { throw new Error('this page\'s server did not answer with its machine'); }
  if (!a || a.name !== host) throw new Error('this page\'s server named another page\'s machine');
  if (typeof a.machine !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(a.machine)) throw new Error('this page\'s server gave no machine key');
  x25519FromEd25519(fromBase64url(a.machine));
  return a.machine;
}

export const SIGN_IN_SCHEME = 5;
const SESSION_LABEL = 'peer-room/page-session/v1';
const enc = new TextEncoder();
const subtle = globalThis.crypto.subtle;

export function b64u(bytes) {
  let s = '';
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export function unb64u(s) {
  const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/'));
  return Uint8Array.from(bin, (c) => c.charCodeAt(0));
}

function cat(a, b) {
  const out = new Uint8Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}

// makePageKey makes the page's P-256 key. The private half cannot be exported, so a script that runs
// in the page can use it while it runs and never carry it away.
export async function makePageKey() {
  const k = await subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign']);
  const pub = new Uint8Array(await subtle.exportKey('raw', k.publicKey));
  return { privateKey: k.privateKey, publicKey: b64u(pub) };
}

// proof is the page key's signature over a session's handshake hash, which no other session has.
export async function proof(pageKey, handshakeHash) {
  const sig = await subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, pageKey.privateKey, cat(enc.encode(SESSION_LABEL), handshakeHash));
  return b64u(new Uint8Array(sig));
}

// keyLine is the first line of a session from a page whose key the machine admitted.
export async function keyLine(pageKey, handshakeHash) {
  return 'key ' + pageKey.publicKey + ' ' + await proof(pageKey, handshakeHash);
}

// signInRecord is the record the user's passkey signs to admit the page's key, from the machine's
// answer to "challenge" and the page's own address.
export function signInRecord(challenge, page, pageKey) {
  return {
    scheme: SIGN_IN_SCHEME, user: challenge.user, machine: challenge.machine,
    page, pageKey: pageKey.publicKey, challenge: challenge.challenge,
  };
}

// signURL sends the user to the signing page to sign the record, and back to ret. A restored
// machine's custody record goes with retires, the retirement of its old key, which the passkey signs
// with it in one assertion (D-397).
export function signURL(signPage, record, credential, ret, retires) {
  const p = new URLSearchParams({ mode: 'sign', record: b64u(enc.encode(JSON.stringify(record))), return: ret });
  if (retires) p.set('retires', b64u(enc.encode(JSON.stringify(retires))));
  if (credential) p.set('id', credential);
  return signPage + '#' + p.toString();
}

// signInLine is the first line of the session after the signing page handed back signed, what the
// passkey gave for the record.
export async function signInLine(record, signed, pageKey, handshakeHash) {
  return 'signin ' + JSON.stringify({
    record,
    assertion: { authenticatorData: signed.authenticatorData, clientDataJSON: signed.clientDataJSON, signature: signed.signature },
    proof: await proof(pageKey, handshakeHash),
  });
}

// ---- claiming a new machine (D-360) ----------------------------------------------------------
//
// A machine with no user yet answers only a session that opens with the claim token the sign-up
// put in the page's address, and in it only the making of an identity with a passkey. Once the
// identity exists the page sends the token and what the machine gave to the account service, which
// has the operator certify the machine as hosted. A page that lost that answer before the account
// service had it finishes from a signed-in session instead: it reads the same from the machine and
// sends it to the account service with an assertion of the user's passkey in place of the token.

// claimLine is the first line of a session from the page that holds the claim, with the page's key,
// which the machine admits once the identity exists.
export async function claimLine(claim, page, pageKey, handshakeHash) {
  return 'claim ' + JSON.stringify({ claim, page, pageKey: pageKey.publicKey, proof: await proof(pageKey, handshakeHash) });
}

// createURL sends the user to the signing page to make the passkey, named name, and back to ret.
export function createURL(signPage, name, ret, templates) {
  const f = { mode: 'create', name, return: ret };
  if (templates) f.templates = b64u(new TextEncoder().encode(JSON.stringify(templates)));
  return signPage + '#' + new URLSearchParams(f).toString();
}

// createdSignatures is the passkey's assertions over the records the signing page was sent with a
// new passkey, in the order sent, as the signing page hands them back after making it (D-309).
export function createdSignatures(f) {
  const out = [];
  for (let i = 0; f['s' + i + 'signature']; i++) {
    out.push({ id: f.id, authenticatorData: f['s' + i + 'authenticatorData'], clientDataJSON: f['s' + i + 'clientDataJSON'], signature: f['s' + i + 'signature'] });
  }
  return out;
}

// The account service's routes: the claim, which the token admits, and finishing a claim, which an
// assertion of the user's passkey admits: begin gives the challenge, and passkey takes the chain
// with the assertion over it. The account service takes both only from the machine's own page.
export const ACCOUNT_CLAIM = '/api/claim';
export const ACCOUNT_CLAIM_BEGIN = '/api/claim/begin';
export const ACCOUNT_CLAIM_PASSKEY = '/api/claim/passkey';

// CertifiedError is the account service's answer that the machine has its operator's
// certificates, so that there is nothing to finish.
export class CertifiedError extends Error {}

// certifying is what the account service needs from the machine's answer: the machine's chain, its
// custody record, by which the service checks that the machine is the user's, and the passkey's
// credential in base64url.
function certifying(m) {
  return { chain: m.chain, custody: m.custody, credential: m.credential };
}

async function accountPost(account, path, body, fetchImpl) {
  const init = { method: 'POST', mode: 'cors', credentials: 'omit', cache: 'no-store' };
  if (body !== undefined) {
    init.headers = { 'Content-Type': 'application/json' };
    init.body = JSON.stringify(body);
  }
  const r = await fetchImpl(account.replace(/\/+$/, '') + path, init);
  let answer = {};
  try { answer = await r.json(); } catch { /* the status says enough */ }
  if (r.status === 409) throw new CertifiedError(answer.error || 'this machine is certified');
  if (!r.ok) throw new Error(answer.error || 'the account service answered ' + r.status);
  return answer;
}

// claimMachine sends the account service the claim and what the machine gave once the identity was
// made, and resolves to its answer, or rejects with the reason it gives.
export function claimMachine(account, claim, machine, fetchImpl = globalThis.fetch) {
  return accountPost(account, ACCOUNT_CLAIM, { claim, ...certifying(machine) }, fetchImpl);
}

// passkeyAssertion has the user's passkey sign challenge on this page, for the site rpId, the
// user's domain. The assertion is made at the page's own origin, so it never counts as a record of
// the user's, which only one made at https://sign.<domain> does (D-411, a passkey's assertion counts only when made at sign.<domain>); it shows the account service only that the
// user holds the passkey, for the one challenge it issued (D-423, a proof that the user holds their passkey may be made
// at the page that asks, for one challenge).
export async function passkeyAssertion(challenge, rpId, credential) {
  const got = await navigator.credentials.get({
    publicKey: {
      challenge: unb64u(challenge), rpId, userVerification: 'required',
      allowCredentials: credential ? [{ type: 'public-key', id: unb64u(credential) }] : [],
    },
  });
  const a = got.response;
  return {
    authenticatorData: b64u(new Uint8Array(a.authenticatorData)),
    clientDataJSON: b64u(new Uint8Array(a.clientDataJSON)),
    signature: b64u(new Uint8Array(a.signature)),
  };
}

// finishClaim has the account service certify a machine whose claim's answer was lost: it asks for a
// challenge, has the passkey sign it, and sends what the machine answers at /hosted/chain with the
// assertion. It rejects with a CertifiedError when the machine has its certificates.
export async function finishClaim(account, machine, { fetchImpl = globalThis.fetch, assert = passkeyAssertion } = {}) {
  const begun = await accountPost(account, ACCOUNT_CLAIM_BEGIN, undefined, fetchImpl);
  const assertion = await assert(begun.challenge, begun.rpId, machine.credential);
  return accountPost(account, ACCOUNT_CLAIM_PASSKEY, { ...certifying(machine), assertion }, fetchImpl);
}

// openMachine opens a session with the machine at key: at direct, the machine's own address, and
// through the relay as well when direct has not connected within directFirst milliseconds or is
// refused, keeping whichever connects first, as a machine dials another (D-338). It rejects with a
// RefusedError when both are refused, which is what a machine that sleeps gives, and with the other
// error when one says more, such as a machine that does not hold the key.
export function openMachine({ direct, relay, key, directFirst = 1000, WebSocketImpl }) {
  const paths = [];
  if (direct) paths.push(direct);
  if (relay) paths.push(dialURL(relay, key));
  return new Promise((resolve, reject) => {
    let started = 0;
    let pending = 0;
    let won = false;
    const errors = [];
    let timer = null;
    const start = () => {
      if (started >= paths.length) return;
      const url = paths[started++];
      pending++;
      connect(url, key, { WebSocketImpl }).then((conn) => {
        pending--;
        if (won) { conn.close(); return; }
        won = true;
        clearTimeout(timer);
        resolve(conn);
      }, (err) => {
        pending--;
        errors.push(err);
        if (won) return;
        if (started < paths.length) { clearTimeout(timer); start(); return; }
        if (pending === 0) reject(errors.find((e) => !(e instanceof RefusedError)) || errors[0]);
      });
    };
    start();
    if (paths.length > 1) timer = setTimeout(start, directFirst);
  });
}

// wake asks whatever stands in front of a stopped machine to start it, before a request the user
// makes: a plain POST to <base>/<machine>, which reads nothing back. A page that only watches never
// sends it, so that an open page does not keep its machine running.
export async function wake(base, machine, fetchImpl = globalThis.fetch) {
  try {
    await fetchImpl(base.replace(/\/+$/, '') + '/' + encodeURIComponent(machine), {
      method: 'POST', mode: 'no-cors', credentials: 'omit', cache: 'no-store', keepalive: true,
    });
  } catch {
    // A ping that fails leaves the next attempt to find the machine asleep, which the page says.
  }
}

// retryDelay is how long a page whose machine is asleep waits before it tries again: 30 to 60
// seconds, spread so that pages that found the machine asleep together do not return together.
export function retryDelay(random = Math.random) {
  return 30000 + Math.floor(random() * 30000);
}
