// How the page an invitation link or its reply opens has the opener's passkey confirm it on one of
// their machines (D-404, an invitation link and its reply verify two colleagues over a channel they
// trust, with no call). The page reads the link after #, which the domain's server never receives,
// dials a machine the browser remembers through the relay, opens a session with "link" and the
// passkey's credential, and is told what to ask and a challenge; the passkey signs a record naming
// the link and that challenge, and the machine acts on it. It is apart from the page around it, so
// that node runs it. The machine's side is cmd/cogmer/linkinvite.go.

import { b64u, unb64u, recordHash } from './record.js';

export const LINK_SCHEME = 11;
const dec = new TextDecoder();

// readLink is what the link's fragment carries, or throws for one that is no cogmer link.
export function readLink(fragment) {
  if (!fragment || fragment.length > 2048) throw new Error('this is not a cogmer invitation or reply link');
  let p;
  try { p = JSON.parse(dec.decode(unb64u(fragment))); } catch { throw new Error('this is not a cogmer invitation or reply link'); }
  if (!p || (p.k !== 'i' && p.k !== 'r') || typeof p.p !== 'string' || typeof p.i !== 'string') {
    throw new Error('this is not a cogmer invitation or reply link');
  }
  const at = p.p.indexOf('#');
  const name = at >= 0 ? p.p.slice(at + 1) : '';
  const made = typeof p.t === 'number' ? p.t * 1000 : 0;
  return { kind: p.k, name, room: p.r || '', roomName: p.n || '', made, invitation: p.i, machine: p.m || '' };
}

// THIRTY_DAYS is how long an invitation can be answered.
export const THIRTY_DAYS = 30 * 24 * 3600 * 1000;

// question is what the page asks before it reaches any machine.
export function question(link) {
  if (link.kind === 'i') return 'Join ' + link.roomName + ' from ' + (link.name || 'a colleague') + '?';
  return 'Add ' + (link.name || 'a colleague') + ' to your room?';
}

// askOrder is the order in which the page asks the machines a browser remembers, the latest first
// and at most four of them, with the machine a reply names first when the browser remembers it,
// since a reply is confirmed only on the machine that made its invitation, whether that is a
// computer or a hosted machine.
export function askOrder(machines, link, most = 4) {
  const order = machines.slice(-most).reverse();
  if (link.kind !== 'r' || !machines.includes(link.machine)) return order;
  return [link.machine, ...order.filter((m) => m !== link.machine)];
}

// linkOpening is the first line of the session with one of the user's machines.
export function linkOpening(credential, fragment) {
  return 'link ' + JSON.stringify({ credential, link: fragment });
}

// openAnswer is the machine's answer: what to ask and the challenge, or throws.
export function openAnswer(answer) {
  if (!answer || answer.status !== 200) throw new Error(answer ? dec.decode(answer.body).trim() || 'the machine answered ' + answer.status : 'no answer');
  const a = JSON.parse(dec.decode(answer.body));
  if (!a || !a.ask) throw new Error('the machine answered nothing the page can show');
  return a;
}

// confirmation is the record the passkey signs for a link and a machine's challenge.
export function confirmation(kind, fragment, challenge) {
  const r = { scheme: LINK_SCHEME, kind, link: fragment };
  if (challenge) r.challenge = challenge;
  return r;
}

// checkAcceptance is the acceptance of an invitation the signing page signs with a first run, or
// throws for any other record: it names an invitation and no challenge, and is not signed yet.
export function checkAcceptance(r) {
  if (!r || r.scheme !== LINK_SCHEME || r.kind !== 'i' || typeof r.link !== 'string' || !r.link || r.challenge || r.assertion) {
    throw new Error('the page asked to sign something other than accepting an invitation');
  }
  readLink(r.link);
  return { scheme: r.scheme, kind: r.kind, link: r.link };
}

// signConfirmation has the passkey sign the record's hash, which the page computes itself, and
// resolves to the record with its assertion.
export async function signConfirmation(record, site, credential, assert) {
  const got = await assert(await recordHash(record), site, credential);
  return Object.assign({}, record, { assertion: got.assertion });
}

// result is what confirming did, or throws with the machine's reason.
export function result(answer) {
  if (!answer || answer.status !== 200) throw new Error(answer ? dec.decode(answer.body).trim() : 'no answer');
  const r = JSON.parse(dec.decode(answer.body));
  if (r.error) throw new Error(r.error);
  return r;
}

export { b64u };
