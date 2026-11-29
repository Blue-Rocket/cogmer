// The protocol of a hosted user's page with its machine (D-345, a hosted page gets its authority
// from its session with the machine and a passkey sign-in that admits a key the page keeps), apart
// from the page around it, so that node runs it against the daemon. The machine's side is
// cmd/cogmer/hostedpage.go.
//
// The page opens a Noise session to the machine key, directly at its own address, which the proxy
// in front of hosted machines relays to the machine, or through the relay, and proves on the first
// line that it is the user's: with the key it keeps, or with a sign-in the user's passkey signed on
// the signing page, which admits that key.

import { connect, dialURL, RefusedError } from './relay-client.js';

export { RefusedError };

export const SIGN_IN_SCHEME = 5;
const SESSION_LABEL = 'peer-room/page-session/v1';
const enc = new TextEncoder();
const subtle = globalThis.crypto.subtle;

export function b64u(bytes) {
  let s = '';
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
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

// signURL sends the user to the signing page to sign the record, and back to ret.
export function signURL(signPage, record, credential, ret) {
  const p = new URLSearchParams({ mode: 'sign', record: b64u(enc.encode(JSON.stringify(record))), return: ret });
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
// identity exists the page sends the token and the machine's chain to the account service, which
// has the operator certify the machine as hosted.

// claimLine is the first line of a session from the page that holds the claim, with the page's key,
// which the machine admits once the identity exists.
export async function claimLine(claim, page, pageKey, handshakeHash) {
  return 'claim ' + JSON.stringify({ claim, page, pageKey: pageKey.publicKey, proof: await proof(pageKey, handshakeHash) });
}

// createURL sends the user to the signing page to make the passkey, named name, and back to ret.
export function createURL(signPage, name, ret) {
  return signPage + '#' + new URLSearchParams({ mode: 'create', name, return: ret }).toString();
}

// claimMachine sends the account service the claim and the chain the machine gave once the identity
// was made, and resolves to its answer, or rejects with the reason it gives.
export async function claimMachine(account, claim, chain, fetchImpl = globalThis.fetch) {
  const r = await fetchImpl(account.replace(/\/+$/, '') + '/api/claim', {
    method: 'POST', mode: 'cors', credentials: 'omit', cache: 'no-store',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ claim, chain }),
  });
  let body = {};
  try { body = await r.json(); } catch { /* the status says enough */ }
  if (!r.ok) throw new Error(body.error || 'the account service answered ' + r.status);
  return body;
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
