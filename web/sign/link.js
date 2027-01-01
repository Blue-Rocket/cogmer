// The page an invitation link or its reply opens, at https://sign.<domain>/i and /r, which the domain
// serves as this file (D-404, an invitation link and its reply verify two colleagues over a channel
// they trust, with no call). The link is after #, so the domain's server never receives it. The
// page confirms the link with the opener's passkey on one of their machines this browser
// remembers, which is the only way a link is confirmed, and offers someone new to cogmer an
// identity, whose passkey's second tap, which signs for the new identity, also accepts the
// invitation (D-397, a first run's records are signed by one passkey assertion). A command given a link opens this page among its user's domain's signing pages.

import { dial } from './relay-client.js';
import { siteOf } from './record.js';
import { known, unanswered, pendingLink, pendingAccept, pendingAccepted } from './memory.js';
import { passkeyAssertion } from './cloud-task.js';
import { runsLine } from './hosting.js';
import { readLink, question, hostLine, askOrder, openedAt, linkOpening, openAnswer, confirmation, checkAdmission, approvedInvitation, approvalIsUsers, approvedRecord, signedBy, signConfirmation, result, THIRTY_DAYS, NOBODY_ADDED, notYourInvitation, mismatchText } from './link-confirm.js';
import { readDistribution, addCogmerStep, networkStep } from './distribution.js';

const { ViewConn } = window.cogmerPoll;
const SITE = siteOf(location.hostname);
const RELAY = 'wss://' + location.host + '/.cogmer/relay';
const START = 'https://' + SITE + '/start';
// HOME is the domain's front page, which says what cogmer does, where the start page sends a user who
// was invited back to their invitation.
const HOME = 'https://' + SITE + '/';
// The page's paragraphs on who serves it name the domain it is served at, which it is written with as
// cogmer's (D-428, the passkey pages put the action first, and what they disclose below it behind
// one control).
for (const c of document.querySelectorAll('code.domain')) c.textContent = SITE;
for (const c of document.querySelectorAll('code.sign')) c.textContent = location.hostname;
const ASK_WITHIN = 8000;
const MACHINES = 4;
// LET_IN_EVERY is how often the page of an accepted invitation asks whether the user is let in.
const LET_IN_EVERY = 5000;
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
// kept in this browser. A page the join command opened names, after the link, the machine that opened
// it, which the page asks first.
let { fragment, opener } = openedAt(location.hash.slice(1));
const resumed = fragment === 'resume';
if (resumed) fragment = (pendingLink.get() || {}).fragment || '';
// The address then names the invitation itself, since what this browser kept is cleared once the
// invitation is accepted, so that the page reloaded later, as a user waiting to be let in does, reads
// the invitation again and shows where it stands rather than a link it cannot read.
if (resumed && fragment) history.replaceState(null, '', location.pathname + '#' + fragment);

// showHost puts the one line of where the link's sender's machine runs first among the page's notes,
// as its own paragraph (D-506, a colleague is shown where a newcomer's machine runs before admitting
// them).
function showHost(line) {
  const h = document.createElement('p');
  h.id = 'host';
  h.className = 'host';
  // The line is labelled as the signing page labels it, since by itself it reads as a heading.
  h.textContent = 'Host: ' + line;
  const old = document.getElementById('host');
  if (old) old.remove();
  $('notes').prepend(h);
}

function note(text, cls) {
  const p = document.createElement('p');
  p.className = cls || 'note';
  p.textContent = text;
  $('notes').appendChild(p);
}

// DISTRIBUTION is the distribution this domain publishes, which the page reads from the release
// document its own origin serves, since the page is the same files on every domain and names none
// (D-468, each domain publishes the distribution its users install from beside the newest release's
// version), or null when the document cannot be read or names none the page takes.
const DISTRIBUTION = readDistribution();
// installLine is the line that installs cogmer on a computer from dist and does nothing more: it
// starts no session and opens no page, since the session the user pastes the join command into does
// that.
const installLine = (dist) => 'curl -fsSL ' + dist.installer + ' | sh -s -- --install-only';

// copyButton has the button whose id is id copy text, and say so.
function copyButton(id, text) {
  $(id).onclick = () => navigator.clipboard.writeText(text).then(() => { $(id).textContent = 'Copied'; }, () => { $(id).textContent = 'Select the line to copy it'; });
}

// showComputer shows, in place, the two lines a user new to cogmer takes on a computer of their own:
// the line that installs cogmer, for a computer without it, and the join command with this invitation,
// for the session they want in the room. That session opens the page where one tap makes the user's
// passkey and a second, which signs for their new identity, also accepts this invitation, and joins the room by itself once the
// inviting user lets the user in (D-466, a join sent before being let in).
// The install part shows once the page has read its domain's distribution, and links the start page,
// which says how to install cogmer, when it has none.
function showComputer(link) {
  const url = location.origin + '/i#' + fragment;
  const join = '/cogmer:room-join ' + url;
  const codex = '$cogmer room-join ' + url;
  $('installStartLink').href = START;
  DISTRIBUTION.then((dist) => {
    if (dist) {
      $('installLine').textContent = installLine(dist);
      copyButton('copyInstall', installLine(dist));
    }
    $('installPart').hidden = !dist;
    $('installStart').hidden = !!dist;
  });
  $('joinLine').textContent = join;
  $('codexLine').textContent = codex;
  copyButton('copyJoin', join);
  copyButton('copyCodex', codex);
  const who = link.name || 'your colleague';
  $('computerNext').textContent = 'That session opens a page where one tap makes your passkey and the second, which signs for your new identity, also accepts this invitation. The page then gives you the reply to send back to ' + who +
    '. Once ' + who + ' lets you in, that session joins ' + (link.roomName || 'the room') + ' at your next message there, and no other session of yours does.';
  $('computer').hidden = false;
}

// sessionWords is what the page says of the session on the user's computer that sent the join command
// with this invitation, once res says where it stands (D-466, a join sent before being let in), or ""
// when no session there sent it.
function sessionWords(res, who) {
  const room = res.roomName;
  const again = 'send /cogmer:room-join ' + room + ' in the session you want, or $cogmer room-join ' + room + ' in Codex.';
  switch (res.session) {
    case 'waiting':
      return res.in
        ? 'The session where you sent the join command joins ' + room + ' at your next message there, and that message is shared with the room. No other session of yours joins. If you closed that session, nothing joins: ' + again
        : 'The session where you sent the join command joins ' + room + ' once ' + who + ' lets you in, at your next message there, and no other session of yours does.';
    case 'joined':
      return 'The session where you sent the join command is in ' + room + '.';
    case 'elsewhere':
      return 'The session where you sent the join command has been in ' + (res.sessionRoom || 'another room') + ', and a session is in one room at most, so it did not join ' + room + '. To work in ' + room + ', ' + again;
    default:
      return '';
  }
}

// resumeWords is what the page says of the sessions on the user's computer that stayed in the room while
// the user was removed from it, which share with it again, with no join, once the inviting user lets the
// user back in (D-241, an expelled user is told, through the refusal that carries the revocation), or ""
// when none did. in says the inviting user has let the user back in.
function resumeWords(res, who, isIn) {
  const n = res.resumes || 0;
  if (!n) return '';
  const room = res.roomName;
  const yours = n === 1 ? 'Your session still in ' + room + ' shares' : 'Your ' + n + ' sessions still in ' + room + ' share';
  return (isIn ? yours + ' with it again now' : yours + ' with it again once ' + who + ' lets you back in') + ', with no need to join. No other session of yours joins by itself: to bring in another, send /cogmer:room-join ' + room + ' in it, or $cogmer room-join ' + room + ' in Codex.';
}

// bringClaude is what the user who accepted an invitation does once the inviting user lets them in,
// since no session joins by itself (D-464, accepting an invitation by link is a pending join): on a
// hosted machine, open the room on the hosted machine's page, whose buttons open Claude Code on the
// web or Cowork with the command filled in, and on a computer, send the command in a session there.
function bringClaude(res) {
  const join = '/cogmer:room-join ' + res.roomName;
  return res.hosted
    ? 'No session joins by itself. Open ' + res.roomName + ' on your hosted machine\u2019s page, ' + (machinePage(res.machinePage) ? 'linked below' : 'which account.' + SITE + ' links') + ', and use its Open in Claude Code on the web or Open in Cowork button, which opens a session with ' + join + ' filled in.'
    : 'No session joins by itself. Send ' + join + ' in a session on this computer, or $cogmer room-join ' + res.roomName + ' in Codex.';
}

// pageLink adds, to the element whose id is where, a link to the machine's page, when the machine named
// one this page can trust, after what the page says, opening in a new tab so that this page stays. A
// hosted machine's page is named by its address, since the user reaches it again only by that address
// or from the account service's page.
function pageLink(res, where) {
  const href = machinePage(res.machinePage);
  if (!href) return;
  const p = document.createElement('p');
  const a = document.createElement('a');
  a.href = href;
  a.target = '_blank';
  a.rel = 'noopener';
  a.id = 'machinePage';
  if (res.hosted) {
    a.textContent = new URL(href).host;
    p.append('Your hosted machine\u2019s page is at ', a, '. You can also reach it from ');
    const acct = document.createElement('a');
    acct.href = 'https://account.' + SITE + '/';
    acct.target = '_blank';
    acct.rel = 'noopener';
    acct.textContent = 'account.' + SITE;
    p.append(acct, '.');
  } else {
    a.textContent = 'Open your machine\u2019s page';
    p.append(a, ', which lists ' + res.roomName + '.');
  }
  $(where).appendChild(p);
}

// PLUGIN_DONE is where this browser keeps, for this domain, that the user said the step that adds
// cogmer to Claude is done, under the name the hosted machine's page keeps it under at its own origin.
const PLUGIN_DONE = 'cogmer.pluginAdded';

// pluginStep is the one-time step a user on a hosted machine takes before the hosted machine's page
// can open Claude in the room, given while they wait to be let in, when nothing else can happen: cogmer
// added to the user's Claude account from the marketplace this domain publishes, named with a button
// that copies it, or, when the page has none, in the words of the start page of this domain, which
// names it; and this domain allowed in the network access of a Claude Code environment. It is a
// section that closes, open until the user says it is done in this browser, which is the only place
// the page can tell, since nothing it reads says whether the plugin is added. The hosted machine's
// page gives the same step beside its Claude buttons, for a user who did not take it here. It returns
// null once the user has said it is done, so that the page that says they are let in leaves it out.
function pluginStep(waiting) {
  let done = false;
  try { done = localStorage.getItem(PLUGIN_DONE) === '1'; } catch { /* shown open */ }
  if (done && !waiting) return null;
  const d = document.createElement('details');
  d.className = 'pluginStep';
  d.open = !done;
  const summary = document.createElement('summary');
  summary.textContent = waiting ? 'While you wait: add cogmer to Claude, once' : 'Once, before Claude can join: add cogmer to Claude';
  const add = document.createElement('p');
  addCogmerStep(add, null, START + '#claude-account');
  DISTRIBUTION.then((dist) => { if (dist) addCogmerStep(add, dist, START + '#claude-account'); });
  const net = document.createElement('p');
  networkStep(net, SITE);
  const then = document.createElement('p');
  then.textContent = 'Your hosted machine\u2019s page then opens Claude with the room\u2019s command filled in, and the new session gives you a link where your passkey approves it.';
  const ok = Object.assign(document.createElement('button'), { type: 'button', textContent: 'Done, hide this' });
  ok.addEventListener('click', () => {
    try { localStorage.setItem(PLUGIN_DONE, '1'); } catch { /* it opens again next time */ }
    d.open = false;
  });
  d.append(summary, add, net, then, ok);
  return d;
}

// showIn says that the inviting user let the user in, and what the user does next.
function showIn(res) {
  $('ask').textContent = (res.from || 'Your colleague') + ' let you in to ' + res.roomName;
  const session = sessionWords(res, res.from || 'your colleague');
  const resume = session ? '' : resumeWords(res, res.from || 'your colleague', true);
  note((res.keeps ? 'Your machine keeps ' + res.roomName + ' now. ' : '') + (session || resume || 'Next, bring Claude in. ' + bringClaude(res)), '');
  pageLink(res, 'notes');
  const step = res.hosted ? pluginStep(false) : null;
  if (step) $('notes').appendChild(step);
}

// watchLetIn asks the user's machines, as the page asked them what to ask, every few seconds while the
// page is shown, whether the inviting user has let the user in, and says so when they have, as the
// machine's page does. A machine that does not answer leaves the page as it is, with its link to the
// machine's page.
function watchLetIn(link) {
  const tick = async () => {
    if (!document.hidden) {
      const mem = known();
      if (mem.user && mem.credential) {
        const session = await ask(mem, link);
        if (session) {
          session.vc.close();
          const acc = session.a.ask && session.a.ask.accepted;
          if (acc && acc.in) {
            $('reply').hidden = true;
            $('later').hidden = true;
            $('notes').replaceChildren();
            showIn(acc);
            // A session waiting to join at its next message is asked after until it has joined.
            if (acc.session !== 'waiting') return;
          }
        }
      }
    }
    setTimeout(tick, LET_IN_EVERY);
  };
  setTimeout(tick, LET_IN_EVERY);
}

// joinsWhen is what the inviting user's pages say of how a session of the colleague's comes into the
// room once they are let in, true whichever way the colleague took: the session where they sent the
// invitation's join command joins at their next message there, and any other session joins when they
// send the room's join command in it, which a hosted machine's page fills in for them.
function joinsWhen(who, room, hosted) {
  const join = '/cogmer:room-join ' + room + ' in a Claude Code session or $cogmer room-join ' + room + ' in Codex';
  return hosted
    ? 'A session of ' + who + '\u2019s joins once they open ' + room + ' on their hosted machine\u2019s page and press its button, which opens Claude with /cogmer:room-join ' + room + ' filled in. On a computer of theirs, a session joins once they send a message in the session where they pasted the invitation\u2019s join command, or once they send ' + join + '.'
    : 'A session of ' + who + '\u2019s joins once they send a message in the session where they pasted the invitation\u2019s join command, or once they send ' + join + '.';
}

// roomPlace is the words, with a link where the page can trust one, that name the room's page on the
// machine that made an invitation, as ask gives it: the computer's room page, at its loopback address,
// which is on this browser's computer, or the room on the hosted machine's page, or, when the hosted
// machine names no page yet, where the user finds it.
function roomPlace(ask) {
  const a = (href, text) => Object.assign(document.createElement('a'), { href, textContent: text, target: '_blank', rel: 'noopener' });
  if (typeof ask.roomPage === 'string' && ROOM_PAGE.test(ask.roomPage)) return [a(ask.roomPage, 'your room page')];
  const room = ask.roomName || 'the room';
  if (ask.hosted && machinePage(ask.machinePage)) return [room + ' on ', a(ask.machinePage, 'your hosted machine\u2019s page')];
  if (ask.hosted) return [room + ' on your hosted machine\u2019s page, which ', a('https://account.' + SITE + '/', 'account.' + SITE), ' links'];
  return ['your room page'];
}

// roomButton adds a button that opens the room's page on the computer that made the invitation, at its
// loopback address, which is on this browser's computer, since this browser signed for that machine
// on its own page there.
function roomButton(res) {
  // A hosted machine names the room's place on its own page, which its operator's certificate names.
  const href = typeof res.roomPage === 'string' && ROOM_PAGE.test(res.roomPage) ? res.roomPage
    : machinePage(res.roomOnHosted) ? res.roomOnHosted : '';
  if (!href) return;
  const a = document.createElement('a');
  a.className = 'button';
  a.href = href;
  a.textContent = 'Open ' + res.roomName;
  $('notes').appendChild(a);
}

function showReply(res, link) {
  $('what').hidden = true;
  // What the page said to check before the tap is done with, so it gives way to what happened.
  $('notes').replaceChildren();
  if (res.kind === 'i' && res.in) {
    showIn(res);
  } else if (res.kind === 'i') {
    // Sending the reply is the step for now, and bringing Claude in the step for after the inviting
    // user opens it, each in a section of its own, so that the second reads as later.
    const who = res.from || 'your colleague', Who = res.from || 'Your colleague';
    $('ask').textContent = 'You accepted ' + (res.from ? res.from + '\u2019s' : 'the') + ' invitation to ' + res.roomName;
    $('replyText').textContent = 'Send this reply back to ' + who + ' the way the invitation reached you, in the same chat or email. ' + Who + ' lets you in by opening it.';
    $('replyLink').textContent = res.reply;
    $('copyReply').onclick = () => navigator.clipboard.writeText(res.reply).then(() => { $('copyReply').textContent = 'Copied'; });
    $('reply').hidden = false;
    // A user still in the room, cut off from it, has nothing to join: sessions of theirs there carry on.
    const session = res.stillIn ? 'You are still in ' + res.roomName + ', so nothing joins and nothing needs to: sessions of yours in ' + res.roomName + ' carry on there.' : sessionWords(res, who) || resumeWords(res, who, false);
    $('laterHead').textContent = 'Later, once ' + who + ' lets you in' + (session ? '' : ': bring Claude in');
    $('laterText').textContent = (res.stillIn ? '' : res.keeps ? 'Your machine then keeps ' + res.roomName + '. ' : res.roomName + ' is then on your machine\u2019s page. ') + (session || bringClaude(res))
      + (link ? ' This page says so once ' + who + ' lets you in. If ' + who + ' cancels the invitation instead, nothing more happens here, and ' + who + ' can send you a new one.' : '');
    $('later').hidden = false;
    pageLink(res, 'later');
    if (res.hosted) $('later').appendChild(pluginStep(true));
    if (link) watchLetIn(link);
  } else {
    $('ask').textContent = res.added + ' is added to ' + res.roomName;
    // The inviting user's machine cannot tell whether the colleague sent the invitation's join command
    // in a session, which joins by itself at its next message once they are let in (D-466, a session
    // whose user sent the join with an invitation before being let in joins the room once let in), or
    // will send the room's join command in a session later, so the page names both. A reply whose line
    // showed a hosted machine puts the hosted machine's page first (D-465, a reply link says when the replier's machine
    // is hosted, and the inviting user is told before admitting them).
    // A colleague let back in after a removal has sessions that stayed in the room, which share again
    // by themselves (D-241, an expelled user is told, through the refusal that carries the revocation).
    const back = res.back ? 'Any session of ' + res.added + '\u2019s that stayed in ' + res.roomName + ' while they were removed shares with it again by itself. Any other ' : '';
    note('The room reaches their machines now. ' + (back ? back + joinsWhen(res.added, res.roomName, res.hosted).replace(/^A session/, 'session') : joinsWhen(res.added, res.roomName, res.hosted)), '');
    // The computer that made the invitation names its room's page, at its loopback address, which is
    // on this browser's computer, since this browser signed for that machine on its own page there.
    roomButton(res);
  }
  for (const id of ['passkey', 'new']) $(id).hidden = true;
}

// ask opens a session with each machine this browser remembers, in askOrder's order, until one tells
// the page what to ask, and resolves to the open session and the answer, or null.
async function ask(mem, link) {
  for (const m of askOrder(mem.machines, link, MACHINES, opener)) {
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
  if (resumed && !fragment) {
    // A page opened to finish accepting an invitation in this browser, after the invitation it kept is
    // gone, as when the page is reloaded from an address that names no invitation, says so rather than
    // calling the link unreadable.
    $('ask').textContent = 'Open your invitation link again';
    note('This page finished an invitation in this browser earlier, and no longer holds which one. Open the invitation link you were sent, and its page shows where it stands: waiting for your colleague to let you in, or that you are in.', '');
    return;
  }
  try { link = readLink(fragment); } catch (e) { $('ask').textContent = 'This link can\u2019t be used'; note(e.message, 'warn'); return; }
  // A link carries the inviting user's passkey's approval of the invitation, the room by its identifier
  // and its name among it, and the page asks nothing of a link whose approval is not that user's: for an
  // invitation, the user who sent it, and for a reply, the user this browser remembers, whose invitation
  // it answers, so that no machine that answers the page can have a reply name one of the user's rooms
  // under another room's name (D-499, making an invitation link takes the user's passkey, which signs the
  // room the link invites to).
  if (link.kind === 'i' && !(await approvedInvitation(link, link.sender))) {
    $('ask').textContent = 'Nothing was accepted';
    note('Ask ' + (link.name ? '\u201c' + link.name + '\u201d' : 'whoever sent it') + ' to send you a new invitation.', 'warn');
    return;
  }
  const remembered = known();
  if (link.kind === 'r' && remembered.user && !(await approvedInvitation(link, remembered.user))) {
    $('ask').textContent = NOBODY_ADDED;
    // A reply whose approval is not the user's passkey's is for no invitation of theirs. One that is,
    // but that names the invitation otherwise, answers their own invitation, and the page names the room
    // they approved when a machine of theirs gives the record their passkey signed for it.
    if (!(await approvalIsUsers(link, remembered.user))) { note(notYourInvitation(link), 'warn'); return; }
    let room = '';
    const session = remembered.credential ? await ask(remembered, link) : null;
    if (session) {
      session.vc.close();
      const rec = session.a.ask && session.a.ask.approved;
      if (await approvedRecord(rec, link, remembered.user)) room = '\u201c' + rec.roomName + '\u201d';
    }
    note(mismatchText(room), 'warn');
    return;
  }
  $('ask').textContent = question(link);
  // An invitation may reach someone who has never heard of cogmer, so its page says in a line what
  // cogmer does, before anything asks for a passkey, and links the start page.
  if (link.kind === 'i') {
    $('whatLink').href = HOME;
    $('what').hidden = false;
  }
  if (link.kind === 'i' && link.made && Date.now() - link.made > THIRTY_DAYS) {
    note('This invitation has expired, since an invitation can be answered for 30 days. Ask ' + (link.name || 'whoever sent it') + ' for a new one.', 'warn');
    return;
  }
  // Where the inviting user's machine runs is said in one line before anything can accept the
  // invitation, from the records the invitation carries, which this page verifies itself, since a
  // colleague new to cogmer has no machine to ask (D-469, an invitation link says when the inviting
  // user's machine is hosted, and the colleague is told before accepting; D-506, a colleague is shown
  // where a newcomer's machine runs before admitting them).
  if (link.kind === 'i') showHost(await runsLine(link.sender, link.runs));
  if (link.kind === 'i') note('Confirm only an invitation that reached you from ' + (link.name || 'the colleague it names') + ' in a chat or email you share with them.');
  else note('Confirm only a reply that reached you from the colleague you invited, in the chat or email you sent the invitation to.');

  $('start').href = START;

  const mem = known();
  const kept = pendingAccepted.get();
  if (kept && kept.record && kept.link === fragment) {
    // The first run that made the identity accepted the invitation; the new machine acts on it.
    $('ask').textContent = 'Accepting the invitation on your new machine…';
    for (const m of (kept.machines || []).concat(mem.machines)) {
      if (!m.startsWith('ed25519:')) continue;
      try {
        const vc = new ViewConn(await dial(RELAY, m.slice('ed25519:'.length)), null);
        const res = result(await vc.get('accepted ' + JSON.stringify({ link: fragment, record: kept.record })));
        vc.close();
        // A new hosted machine names no page of its own until its operator certifies it, so the page
        // names the one the signing page returned to.
        if (res.hosted && !machinePage(res.machinePage) && machinePage(kept.page)) res.machinePage = kept.page;
        pendingAccepted.clear();
        pendingLink.clear();
        showReply(res, link);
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
        // The account service's page says the invitation is carried through, by who sent it and its room.
        location.assign('https://account.' + SITE + '/#' + new URLSearchParams({ return: location.origin + '/i#resume',
          'invitation-from': link.name || '', 'invitation-room': link.roomName || '' }).toString());
      };
      // A computer of the user's own is set up from the session they want in the room, so the page
      // shows in place what to run and paste there. The invitation is kept in this browser as well,
      // so that a first run started any other way on that computer also accepts it.
      $('ownComputer').onclick = (e) => {
        e.preventDefault();
        pendingLink.set({ fragment });
        pendingAccept.set({ record: confirmation('i', fragment, ''), link: fragment, inviter: link.name, roomName: link.roomName });
        showComputer(link);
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
  if (a.ask.accepted) { vc.close(); showReply(a.ask.accepted, link); return; }
  // The question names the sender and the room as the link does, whatever the machine says.
  // A refusal's heading is the page's own, so that whatever answers in a machine's name cannot have it
  // announce an outcome: nothing is accepted from an invitation, and nobody is added from a reply.
  // A reply confirmed already says there is nothing to confirm, which announces nothing a machine could
  // gain by claiming falsely beyond the user not confirming again.
  $('ask').textContent = !a.ask.refused ? question(link) : a.ask.done ? 'Nothing to confirm' : link.kind === 'r' ? NOBODY_ADDED : 'Nothing was accepted';
  if (a.ask.refused) {
    // A refusal asks nothing, so what the page said to check before confirming gives way to it, and
    // the refusal is the one thing the page says. A reply refused on the machine that made its
    // invitation leads after it to the room's page, where what the user does next, cancelling or
    // inviting again, is done.
    $('notes').replaceChildren();
    for (const n of a.ask.notes || []) note(n);
    $('out').textContent = a.ask.refused;
    if (link.kind === 'r' && a.ask.roomName) {
      const p = document.createElement('p');
      p.id = 'roomPlace';
      p.append('Open ', ...roomPlace(a.ask), '.');
      $('out').after(p);
    }
    vc.close();
    return;
  }
  // Where the colleague's machine runs is the first thing said before the passkey's tap, in one line
  // the machine gave once it verified the reply's records (D-506, a colleague is shown where a
  // newcomer's machine runs before admitting them).
  if (link.kind === 'r') showHost(hostLine(a.ask));
  for (const n of a.ask.notes || []) note(n);
  $('passkey').hidden = false;
  $('confirm').textContent = link.kind === 'r' ? 'Yes, add them, with my passkey' : 'Yes, it is from them, with my passkey';
  // An invitation and a reply are each put as a question whose No comes first and larger, and the
  // passkey's Yes small beneath it, as on every signing page, so that the safe answer is the easy one
  // (D-482, a request the user's message did not make is put to the user as a question whose safe
  // answer is the easier one). The inviting user can decline a reply, which the hosting disclosure
  // promises a hosted colleague's inviter can do once told where the colleague's machine runs (D-506, a
  // colleague is shown where a newcomer's machine runs before admitting them). Declining signs nothing and sends nothing, so the machine records nothing (D-163, only a
  // person's confirmation of a link records a verification, and a refused link records nothing). A
  // declined reply's invitation can still be answered, so the page leads to the room's page, where its
  // user cancels it, and a declined invitation can still be opened again.
  $('confirm').className = 'small';
  $('decline').hidden = false;
  $('decline').focus();
  $('decline').onclick = () => {
    vc.close();
    $('passkey').hidden = true;
    $('out').textContent = '';
    $('notes').replaceChildren();
    $('ask').textContent = link.kind === 'r' ? 'Not added' : 'Not accepted';
    const p = document.createElement('p');
    p.id = 'declined';
    if (link.kind === 'r') p.append('To stop the link working, cancel the invitation on ', ...roomPlace(a.ask), '.');
    else p.append('Nothing changed. If the invitation did reach you from ' + (link.name || 'your colleague') + ', open it again to accept it.');
    $('notes').appendChild(p);
  };
  $('confirm').onclick = async () => {
    $('confirm').disabled = true;
    $('decline').hidden = true;
    $('out').textContent = '';
    // A remembered passkey that fails to answer is named no more, so that the next try lets the
    // platform offer any passkey for the site.
    const named = mem.named;
    let signed;
    try {
      await checkAdmission(a, link, mem.user);
    } catch (e) {
      $('out').textContent = e.message + '.';
      vc.close();
      return;
    }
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
    // The confirmation goes only to a machine of the user whose passkey just signed it.
    if (!(await signedBy(signed, mem.user))) {
      $('out').textContent = 'Nothing was sent: the passkey that answered isn\u2019t the one this browser knows for you. Open the link again and choose your cogmer passkey.';
      vc.close();
      return;
    }
    try {
      showReply(result(await vc.get(JSON.stringify(signed))), link);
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
