// The page an invitation link or its reply opens, at https://sign.<domain>/i and /r, which the domain
// serves as this file (D-404, an invitation link and its reply verify two colleagues over a channel
// they trust, with no call). The link is after #, so the domain's server never receives it. The
// page confirms the link with the opener's passkey on one of their machines this browser
// remembers, which is the only way a link is confirmed, and offers someone new to cogmer an
// identity whose first tap also accepts the invitation (D-397, a first run's records are signed by
// one passkey assertion). A command given a link opens this page among its user's domain's signing pages.

import { dial } from './relay-client.js';
import { siteOf } from './record.js';
import { known, unanswered, pendingLink, pendingAccept, pendingAccepted } from './memory.js';
import { passkeyAssertion } from './cloud-task.js';
import { readLink, question, askOrder, linkOpening, openAnswer, confirmation, signConfirmation, result, THIRTY_DAYS } from './link-confirm.js';

const { ViewConn } = window.cogmerPoll;
const SITE = siteOf(location.hostname);
const RELAY = 'wss://' + location.host + '/.cogmer/relay';
const START = 'https://' + SITE + '/start';
const ASK_WITHIN = 8000;
const MACHINES = 4;
const $ = (id) => document.getElementById(id);
// ROOM_PAGE is the form of a room's page on a computer, at its loopback address.
const ROOM_PAGE = /^http:\/\/(127\.0\.0\.1|localhost|\[::1\]):\d+\/room\/[^\/?#]+$/;
// machinePage is the address of the page of the machine that accepted an invitation, when it is a
// computer's loopback page or a hosted machine's page under this domain, the room's place on it
// included, and otherwise "".
function machinePage(s) {
  if (typeof s !== 'string') return '';
  if (/^http:\/\/(127\.0\.0\.1|localhost|\[::1\]):\d+\/$/.test(s)) return s;
  try {
    const u = new URL(s);
    if (u.protocol === 'https:' && u.hostname.endsWith('.' + SITE) && u.pathname === '/' && u.search === '' && (u.hash === '' || /^#r=[a-z0-9-]+$/.test(u.hash))) return s;
  } catch {}
  return '';
}

// A page opened at #resume is the invitation its opener left to set an identity up, which the page
// kept in this browser.
let fragment = location.hash.slice(1);
const resumed = fragment === 'resume';
if (resumed) fragment = (pendingLink.get() || {}).fragment || '';

function note(text, cls) {
  const p = document.createElement('p');
  p.className = cls || 'note';
  p.textContent = text;
  $('notes').appendChild(p);
}

// bringClaude is the sentence that says how the user who accepted an invitation brings Claude into
// the room, which no session does by itself (D-464, accepting an invitation by link is a pending join):
// on a hosted machine's page, the room opens Claude Code on the web or Cowork with the command filled
// in, and on a computer, the user sends the command in a session there.
function bringClaude(res) {
  const join = '/cogmer:room-join ' + res.roomName;
  return res.hosted
    ? 'No session joins by itself. To bring Claude in, open ' + res.roomName + ' on your machine\u2019s page, which opens Claude Code on the web or Cowork with ' + join + ' filled in.'
    : 'No session joins by itself. To bring Claude in, send ' + join + ' in a session on this computer, or $cogmer room-join ' + res.roomName + ' in Codex.';
}

// pageLink adds a link to the machine's page, when the machine named one this page can trust.
function pageLink(res) {
  const href = machinePage(res.machinePage);
  if (!href) return;
  const a = document.createElement('a');
  a.className = 'button';
  a.href = href;
  a.textContent = 'Open your machine\u2019s page';
  $('notes').appendChild(a);
}

function showReply(res) {
  // What the page said to check before the tap is done with, so it gives way to what happened.
  $('notes').replaceChildren();
  if (res.kind === 'i' && res.in) {
    $('ask').textContent = 'You are in ' + res.roomName;
    note((res.from || 'Your colleague') + ' let you in' + (res.keeps ? ', and your machine keeps ' + res.roomName + ', so its page shows it.' : '.'), '');
    note(bringClaude(res), '');
    pageLink(res);
  } else if (res.kind === 'i') {
    $('ask').textContent = 'You accepted ' + (res.from ? res.from + '\u2019s' : 'the') + ' invitation to ' + res.roomName;
    $('replyText').textContent = 'Send this reply back to ' + (res.from || 'them') + ' the way the invitation reached you, in the same chat or email. Once they open it, '
      + (res.keeps ? 'your machine keeps ' + res.roomName + ', and its page shows what they wrote. ' : res.roomName + ' is on your machine\u2019s page. ')
      + bringClaude(res);
    $('replyLink').textContent = res.reply;
    $('copyReply').onclick = () => navigator.clipboard.writeText(res.reply).then(() => { $('copyReply').textContent = 'Copied'; });
    $('reply').hidden = false;
    pageLink(res);
  } else {
    $('ask').textContent = res.added + ' is added to ' + res.roomName;
    note('The room reaches their machines now. Bringing Claude in is the one step left for them, which no session does by itself: in a session on their computer they send /cogmer:room-join ' + res.roomName + ', and on a hosted machine\u2019s page the room opens Claude for them.', '');
    // The computer that made the invitation names its room's page, at its loopback address, which is
    // on this browser's computer, since this browser signed for that machine on its own page there.
    if (typeof res.roomPage === 'string' && ROOM_PAGE.test(res.roomPage)) {
      const a = document.createElement('a');
      a.className = 'button';
      a.href = res.roomPage;
      a.textContent = 'Open ' + res.roomName;
      $('notes').appendChild(a);
    }
  }
  for (const id of ['passkey', 'new']) $(id).hidden = true;
}

// ask opens a session with each machine this browser remembers, in askOrder's order, until one tells
// the page what to ask, and resolves to the open session and the answer, or null.
async function ask(mem, link) {
  for (const m of askOrder(mem.machines, link, MACHINES)) {
    if (!m.startsWith('ed25519:')) continue;
    let vc = null;
    let timer;
    const limit = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('no answer')), ASK_WITHIN); });
    try {
      const a = await Promise.race([limit, (async () => {
        vc = new ViewConn(await dial(RELAY, m.slice('ed25519:'.length)), null);
        return openAnswer(await vc.get(linkOpening(mem.credential, fragment)));
      })()]);
      return { vc, a };
    } catch {
      if (vc) vc.close();
    } finally {
      clearTimeout(timer);
    }
  }
  return null;
}

async function main() {
  let link;
  try { link = readLink(fragment); } catch (e) { $('ask').textContent = e.message; return; }
  $('ask').textContent = question(link);
  if (link.kind === 'i' && link.made && Date.now() - link.made > THIRTY_DAYS) {
    note('This invitation has expired, since an invitation can be answered for 30 days. Ask ' + (link.name || 'whoever sent it') + ' for a new one.', 'warn');
    return;
  }
  if (link.kind === 'i') note('Confirm only an invitation that reached you from ' + (link.name || 'the colleague it names') + ' in a chat or email you share with them.');
  else note('Confirm only a reply that reached you from the colleague you invited, in the chat or email you sent the invitation to.');

  $('start').href = START;
  $('ownComputer').href = START;

  const mem = known();
  const kept = pendingAccepted.get();
  if (resumed && kept && kept.record && kept.link === fragment) {
    // The first run that made the identity accepted the invitation; the new machine acts on it.
    $('ask').textContent = 'Accepting the invitation on your new machine…';
    for (const m of (kept.machines || []).concat(mem.machines)) {
      if (!m.startsWith('ed25519:')) continue;
      try {
        const vc = new ViewConn(await dial(RELAY, m.slice('ed25519:'.length)), null);
        const res = result(await vc.get('accepted ' + JSON.stringify({ link: fragment, record: kept.record })));
        vc.close();
        pendingAccepted.clear();
        pendingLink.clear();
        showReply(res);
        return;
      } catch (e) {
        $('out').textContent = e.message;
      }
    }
    $('ask').textContent = question(link);
  }

  if (!mem.user || !mem.credential) {
    if (link.kind === 'i') {
      $('new').hidden = false;
      $('hosted').onclick = () => {
        pendingLink.set({ fragment });
        pendingAccept.set({ record: confirmation('i', fragment, ''), link: fragment, inviter: link.name, roomName: link.roomName });
        location.assign('https://account.' + SITE + '/#' + new URLSearchParams({ return: location.origin + '/i#resume' }).toString());
      };
      $('ownComputer').onclick = () => {
        pendingLink.set({ fragment });
        pendingAccept.set({ record: confirmation('i', fragment, ''), link: fragment, inviter: link.name, roomName: link.roomName });
      };
    }
    return;
  }
  const session = await ask(mem, link);
  if (!session) {
    note('None of the machines this browser has signed for answered. Open this link in a browser where you have signed for one of your machines with your passkey, such as the one /cogmer:self-machines opens, while that machine is on.');
    return;
  }
  const { vc, a } = session;
  // An invitation the user accepted already shows the reply to send, or that they are in, and is never
  // offered for confirming again.
  if (a.ask.accepted) { vc.close(); showReply(a.ask.accepted); return; }
  $('ask').textContent = a.ask.ask;
  for (const n of a.ask.notes || []) note(n);
  if (a.ask.refused) { $('out').textContent = a.ask.refused; vc.close(); return; }
  $('passkey').hidden = false;
  $('confirm').textContent = link.kind === 'r' ? 'Yes, add them, with my passkey' : 'Yes, it is from them, with my passkey';
  $('confirm').onclick = async () => {
    $('confirm').disabled = true;
    $('out').textContent = '';
    // A remembered passkey that fails to answer is named no more, so that the next try lets the
    // platform offer any passkey for the site.
    const named = mem.named;
    let signed;
    try {
      signed = await signConfirmation(confirmation(link.kind, fragment, a.challenge), SITE, named, passkeyAssertion);
    } catch (e) {
      if (named) unanswered(named);
      $('out').textContent = named
        ? 'Your passkey did not answer. Open the link again and press the button to choose your cogmer passkey.'
        : e.message + '. Open the link again to try once more.';
      vc.close();
      return;
    }
    try {
      showReply(result(await vc.get(JSON.stringify(signed))));
    } catch (e) {
      $('out').textContent = e.message + '. Open the link again to try once more.';
    } finally {
      vc.close();
    }
  };
}

// A link opened in the same tab changes only the hash, so the page reads the new link from the start.
window.addEventListener('hashchange', () => location.reload());

main();
