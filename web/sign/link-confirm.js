// How the page an invitation link or its reply opens has the opener's passkey confirm it on one of
// their machines (D-404, an invitation link and its reply verify two colleagues over a channel they
// trust, with no call). The page reads the link after #, which the domain's server never receives,
// dials a machine the browser remembers through the relay, opens a session with "link" and the
// passkey's credential, and is told what to ask and a challenge; the passkey signs a record naming
// the link and that challenge, and the machine acts on it. It is apart from the page around it, so
// that node runs it. The machine's side is cmd/cogmer/linkinvite.go.

import { b64u, unb64u, recordHash, invitationHash, roomCommit, parseClientData, sha256, Bytes } from './record.js';
import { signedByUser } from './hosting.js';

export const LINK_SCHEME = 25;
// HOST_NAME is a lowercase host name of two labels or more, the form a passkey user's domain takes.
const HOST_NAME = /^(?=.{1,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const dec = new TextDecoder();

// NOT_A_LINK is what the page says, under its heading that the link cannot be used, of a fragment that
// is no cogmer link.
const NOT_A_LINK = 'Check that you copied the whole link.';
// NOT_CHECKED is what the page says when the machine that answered gave it nothing it can check the
// tap against.
const NOT_CHECKED = 'Nothing was signed: your machine\u2019s answer couldn\u2019t be checked. Open the link again to try once more';

// The headings and words of the page's refusals of a reply, outcome first, each with what to do.
export const NOBODY_ADDED = 'Nobody was added';
// notYourInvitation is what a reply's page says of a reply whose invitation the user's passkey did not
// make: what the reply shows of whose invitation it answers, the room and the replier each quoted as
// their senders wrote them, and what the user can do, with nothing about which browser to use, since
// the user is in the one that knows their passkey.
export function notYourInvitation(link) {
  const q = (s) => '\u201c' + s + '\u201d';
  return 'This reply answers an invitation to ' + (link.roomName ? q(link.roomName) : 'a room') + ' that your passkey did not make, so it adds nobody. ' +
    (link.name ? 'It is from ' + q(link.name) + '. ' : '') +
    'Only whoever made that invitation can add them with it. If you meant to invite them yourself, make a new invitation from your room\u2019s page and send it to them.';
}
// mismatchText is what the page says of a reply to the user's own invitation that names it otherwise,
// with roomShown the room the user approved, quoted when a colleague chose its name, or '' when the page
// could not learn it.
export function mismatchText(roomShown) {
  return 'This reply doesn\u2019t match the invitation you made' + (roomShown ? ' for ' + roomShown : '') +
    '. Make a new invitation from ' + (roomShown ? 'that' : 'the') + ' room\u2019s page and send it again. If this happens again, one of your machines may be in someone else\u2019s hands: check your machines on your cogmer page.';
}

// MAX_LINK bounds a link's fragment, as the machine that reads it does.
const MAX_LINK = 8192;

// readLink is what the link's fragment carries, or throws for one that is no cogmer link.
export function readLink(fragment) {
  if (!fragment || fragment.length > MAX_LINK) throw new Error(NOT_A_LINK);
  let p;
  try { p = JSON.parse(dec.decode(unb64u(fragment))); } catch { throw new Error(NOT_A_LINK); }
  if (!p || (p.k !== 'i' && p.k !== 'r') || typeof p.p !== 'string' || typeof p.i !== 'string') {
    throw new Error(NOT_A_LINK);
  }
  const at = p.p.indexOf('#');
  const name = at >= 0 ? p.p.slice(at + 1) : '';
  const made = typeof p.t === 'number' ? p.t * 1000 : 0;
  // An invitation names as its sender's host only the sending user's own domain, the part of their
  // identifier after its first @, as the machine that reads it requires (D-469, an invitation link says
  // when the inviting user's machine is hosted, and the colleague is told before accepting).
  // Only a passkey user's identifier names a domain, which is a lowercase host name. A reply names no
  // host: it carries records of where its sender's machine runs, which the inviting user's machine
  // verifies and shows as one line (D-506, a colleague is shown where a newcomer's machine runs before
  // admitting them).
  let hostedBy = '';
  if (p.h !== undefined && p.h !== null && p.h !== '') {
    const id = at >= 0 ? p.p.slice(0, at) : p.p;
    const domain = id.startsWith('p256:') ? id.split('@')[1] || '' : '';
    if (p.k !== 'i') throw new Error('Make a new invitation from the room\u2019s page and send it again.');
    if (typeof p.h !== 'string' || p.h !== domain || !HOST_NAME.test(domain)) throw new Error('Ask whoever sent it to send you a new one.');
    hostedBy = p.h;
  }
  if (p.k === 'i' && p.w !== undefined) throw new Error('Ask whoever sent it to send you a new one.');
  if (p.k === 'r' && (typeof p.r !== 'string' || !p.r || typeof p.n !== 'string' || !p.n)) {
    throw new Error('Make a new invitation from the room\u2019s page and send it again.');
  }
  // Every link carries the inviting user's passkey's approval of the invitation, which a reply copies
  // (D-499, making an invitation link takes the user's passkey, which signs the room the link invites to).
  if (typeof p.s !== 'string' || !p.s || !Array.isArray(p.a) || p.a.length !== 3 || !p.a.every((x) => typeof x === 'string' && x) ||
      !Number.isSafeInteger(p.t) || p.t <= 0) {
    throw new Error(p.k === 'r' ? 'Make a new invitation from the room\u2019s page and send it again.' : 'Ask whoever sent it to send you a new one.');
  }
  return { kind: p.k, sender: senderOf(p.p), name, room: p.r || '', roomName: p.n || '', made, t: p.t, invitation: p.i, machine: p.m || '', hostedBy,
    shown: p.s, approval: { authenticatorData: p.a[0], clientDataJSON: p.a[1], signature: p.a[2] } };
}

// senderOf is the user a link's pairing string names, without its address and name, as the machine
// reads it.
export function senderOf(pairing) {
  let s = pairing;
  const name = s.indexOf('#');
  if (name >= 0) s = s.slice(0, name);
  const scheme = s.indexOf('://');
  const at = scheme > 0 ? s.slice(0, scheme).lastIndexOf('@') : s.lastIndexOf('@');
  return at > 0 ? s.slice(0, at) : s;
}

// hostedNotes is what an invitation's page says, before anything is accepted, when the invitation says
// the inviting user's machine is hosted: who hosts it, and what that means for the colleague, in the
// words the inviting user is given for a hosted colleague's reply, and that declining records nothing
// (D-469, an invitation link says when the inviting user's machine is hosted, and the colleague is told
// before accepting). It is empty for any other link.
export function hostedNotes(link) {
  if (link.kind !== 'i' || !link.hostedBy) return [];
  const who = link.name || 'The colleague who invited you';
  const room = link.roomName || 'the room';
  return [
    who + '\u2019s machine is hosted by ' + link.hostedBy + '.',
    'That means the newest turns of ' + room + ', yours included, are kept on a server the operator of ' + link.hostedBy + ' runs, and that operator can read them.',
    'If you would rather not join, close this page: nothing is recorded unless you accept.',
  ];
}

// HOST_LINE is the form of the one line a reply's page shows of where the colleague's machine runs,
// as the machine that verified the reply's records gives it (D-506, a colleague is shown where a
// newcomer's machine runs before admitting them).
const HOST_LINE = /^(Self-hosted|Host unknown|Hosted by [a-z0-9.-]{1,253})$/;

// hostLine is the line a reply's page shows of where the colleague's machine runs, from the machine's
// answer, or 'Host unknown' when the answer gives no line of that form, so that the page shows a line
// before every tap that admits a colleague.
export function hostLine(ask) {
  return ask && typeof ask.host === 'string' && HOST_LINE.test(ask.host) ? ask.host : 'Host unknown';
}

// THIRTY_DAYS is how long an invitation can be answered.
export const THIRTY_DAYS = 30 * 24 * 3600 * 1000;

// question is what the page asks before it reaches any machine.
export function question(link) {
  if (link.kind === 'i') return 'Join ' + link.roomName + ' from ' + (link.name ? '\u201c' + link.name + '\u201d' : 'a colleague') + '?';
  // A link names its sender by the name they chose, so it is quoted.
  return 'Add ' + (link.name ? '\u201c' + link.name + '\u201d' : 'the colleague who sent this reply') + ' to ' + (link.roomName || 'your room') + '?';
}

// openedAt splits what follows # in the page's address into the link's fragment and the machine that
// opened the page, which the join command on a computer names after the link, so that the invitation
// is accepted on the machine where the session that asked to join waits (D-466, a session whose user
// sent the join with an invitation before being let in joins the room once let in). A link's fragment
// is base64url, which holds no &, so whatever follows the first & is the opener's.
export function openedAt(hash) {
  const at = hash.indexOf('&');
  if (at < 0) return { fragment: hash, opener: '' };
  const opener = new URLSearchParams(hash.slice(at + 1)).get('machine') || '';
  return { fragment: hash.slice(0, at), opener: opener.startsWith('ed25519:') ? opener : '' };
}

// askOrder is the order in which the page asks the machines a browser remembers, the latest first
// and at most four of them, with one machine first when the browser remembers it: for a reply, the
// machine the reply names, since a reply is confirmed only on the machine that made its invitation,
// whether that is a computer or a hosted machine, and for an invitation, the machine that opened the
// page, opener, so that the invitation is accepted where the session that asked to join waits. A
// machine the browser does not remember is never asked, whatever an address names.
export function askOrder(machines, link, most = 4, opener = '') {
  const order = machines.slice(-most).reverse();
  const first = link.kind === 'r' ? link.machine : opener;
  if (!first || !machines.includes(first)) return order;
  return [first, ...order.filter((m) => m !== first)];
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

// confirmation is the record the passkey signs for a link and a machine's challenge: who sent the
// link, the hash of its fragment and, with a challenge, the time on this page's clock, with the
// fragment beside them for the machine that acts on it. The time is the page's, never the machine's,
// so that a forgetting of the colleague undoes every confirmation of them made before it, whatever
// machine answered the page (D-498, a colleague is verified on the user's lists while a verification
// the passkey confirmed stands that no forgetting names). A first run's acceptance has no challenge
// and no time, since it comes before anything the identity it makes could forget.
export function confirmation(kind, fragment, challenge, now = Date.now()) {
  const link = readLink(fragment);
  const linkHash = b64u(sha256(new TextEncoder().encode(fragment)));
  // The record commits to the room the link names, so that it approves an invitation to that room
  // alone whatever challenge it signs (D-499, making an invitation link takes the user's passkey, which
  // signs the room the link invites to).
  const r = { scheme: LINK_SCHEME, kind, subject: link.sender, linkHash, roomHash: roomCommit(link.room, linkHash), link: fragment };
  if (challenge) { r.challenge = challenge; r.at = Math.floor(now / 1000); }
  return r;
}

// MEMBER_CHANGE_TAG is how the machine hashes a change to a room's guest list, whose whole hash its
// challenge for a reply carries after the challenge's expiry, followed by the machine's MAC.
const MEMBER_CHANGE_TAG = 'peer-room/member-change/v1';
const COMMIT_CHALLENGE_LEN = 8 + 32 + 32;

// admissionHash is the hash of the invitation the confirmation of the reply link adds: the user's, to
// the room the reply names, of the colleague who sent it, with the revocations it lifts and its random
// value, which only these two come from the machine (D-497, the user's tap that makes a change to who
// reads a room is the approval the change carries).
export async function admissionHash(user, link, admission) {
  const b = new Bytes();
  b.str(MEMBER_CHANGE_TAG); b.str('GUEST_INVITE'); b.str(user); b.str(link.room); b.str(link.sender);
  const lifts = [...admission.lifts].sort();
  b.num(lifts.length);
  for (const l of lifts) b.str(l);
  b.num(0);
  b.num(0);
  b.str(admission.nonce);
  return new Uint8Array(await crypto.subtle.digest('SHA-256', b.done()));
}

// approvedInvitation reports whether the passkey of user signed the invitation the link names, for an
// invitation, or answers, for a reply: its room by identifier and by name, its random value and when it
// was made, which the link carries with the approval (D-499, making an invitation link takes the user's
// passkey, which signs the room the link invites to). For a reply, user is the user this browser
// remembers, whose invitation it has to be, so that a reply naming one of the user's rooms under another
// room's name is refused whatever machine answers the page.
export async function approvedInvitation(link, user) {
  if (!user) return false;
  let hash;
  try {
    hash = await invitationHash({ user, room: link.room, roomName: link.roomName, invitation: link.invitation, at: link.t, shown: link.shown });
  } catch {
    return false;
  }
  return signedByUser(user, link.approval, hash);
}

// approvalIsUsers reports whether the approval a link carries is an assertion of user's own passkey,
// over whatever it signed, which tells a reply to the user's own invitation that names it otherwise
// from a reply to no invitation of theirs.
export async function approvalIsUsers(link, user) {
  if (!user || !link.approval) return false;
  let challenge;
  try { challenge = unb64u(parseClientData(dec.decode(unb64u(link.approval.clientDataJSON))).challenge); } catch { return false; }
  return signedByUser(user, link.approval, challenge);
}

// approvedRecord reports whether rec, a record a machine gave the page, is the one the passkey of user
// signed for the invitation the link answers, what the signing page showed beside it included, so that
// the page can name the room the user approved.
export async function approvedRecord(rec, link, user) {
  if (!rec || rec.scheme !== 24 || rec.user !== user || rec.invitation !== link.invitation || typeof rec.salt !== 'string' || !rec.salt) return false;
  let challenge, hash;
  try {
    challenge = parseClientData(dec.decode(unb64u(link.approval.clientDataJSON))).challenge;
    hash = await recordHash(rec);
  } catch { return false; }
  return b64u(hash) === challenge && signedByUser(user, link.approval, hash);
}

// signedBy reports whether the passkey of user made the assertion on a record the page had signed, so
// that the page hands a confirmation only to a machine of the user whose invitation it is.
export async function signedBy(signed, user) {
  return !!signed && signedByUser(user, signed.assertion, await recordHash(signed));
}

// checkAdmission throws unless the machine's challenge for the reply link commits to the invitation
// of the colleague the link names to the room the link names, by user, the user this browser
// remembers, so that whatever answers the page, the tap admits that colleague to that room and nowhere
// else.
export async function checkAdmission(answer, link, user) {
  const a = answer && answer.admission;
  if (link.kind === 'r' && answer && answer.user !== user) {
    throw new Error(NOT_CHECKED);
  }
  // A reply to a room whose guest list is not kept as events adds no change the confirmation commits
  // to, and a confirmation whose challenge commits to nothing admits nobody anywhere else. A challenge
  // shaped like one that commits to a change, with no change given to check it against, could commit
  // to admitting the colleague to any room, so the page signs none.
  if (link.kind !== 'r') return;
  if (!a) {
    let raw;
    try { raw = unb64u(answer && answer.challenge || ''); } catch { raw = new Uint8Array(0); }
    if (raw.length === COMMIT_CHALLENGE_LEN) throw new Error(NOT_CHECKED);
    return;
  }
  if (!Array.isArray(a.lifts) || !a.lifts.every((l) => typeof l === 'string') || typeof a.nonce !== 'string' || a.nonce.length < 16 ||
      typeof answer.user !== 'string' || !answer.user || typeof answer.challenge !== 'string') {
    throw new Error(NOT_CHECKED);
  }
  const h = await admissionHash(answer.user, link, a);
  let raw;
  try { raw = unb64u(answer.challenge); } catch { raw = new Uint8Array(0); }
  const commit = raw.slice(8, 8 + 32);
  if (raw.length !== COMMIT_CHALLENGE_LEN || commit.some((v, i) => v !== h[i])) {
    throw new Error('Nothing was signed: your machine asked to add them somewhere other than ' + (link.roomName || 'the room the reply names') + '. Open the link again to try once more');
  }
}

// checkAcceptance is the acceptance of an invitation the signing page signs with a first run, or
// throws for any other record: it names an invitation, no challenge and no time, and is not signed yet.
export function checkAcceptance(r) {
  if (!r || r.scheme !== LINK_SCHEME || r.kind !== 'i' || typeof r.link !== 'string' || !r.link || r.challenge || r.at || r.assertion) {
    throw new Error('the page asked to sign something other than accepting an invitation');
  }
  const want = confirmation('i', r.link, '');
  if (r.subject !== want.subject || r.linkHash !== want.linkHash || r.roomHash !== want.roomHash) {
    throw new Error('the page asked to sign something other than accepting an invitation');
  }
  return want;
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
