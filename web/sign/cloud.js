// The page of a passkey user's cloud session (D-382, a passkey user's cloud session's link opens a page
// on their domain that reads the room and signs the session's joining). It is served on the user's
// domain beside the signing page, at https://<domain>/sign/cloud.html, which makes the passkey's
// assertions it gets count, and the link a command in the session prints carries in its fragment the
// key the session registered with the relay, the token and the room. It dials the session through the
// domain's relay at its own origin with the Noise handshake of D-341 (a page uses the same relay and
// dial, with a Noise handshake to the machine key's X25519 form), reads the room as the static page of
// D-302 does with the ViewConn and polling of poll.js, which runs before it, and while the session asks
// to take part in the room, shows what it asks and has the passkey sign it (cloud-join.js). It defines
// the cogmerView object the view's own script, which runs after it, looks for.

import { dial, supported } from './relay-client.js';
import { askJoin, checkAsk, shown, signJoin, sendJoin } from './cloud-join.js';

const { ViewConn, showImages: showImagesBy } = window.cogmerPoll;

const SITE = location.hostname;
const RELAY = 'wss://' + location.host + '/.cogmer/relay';
const DIAL_WITHIN = 15000;
const REQUEST_WITHIN = 10000;
const POLL_EVERY = 3000;

const params = new URLSearchParams(location.hash.slice(1));
const key = params.get('m');
const token = params.get('k');
const room = params.get('r') || '';

// ---- what the page says --------------------------------------------------------------------------

function element(tag, css, text) {
  const e = document.createElement(tag);
  if (css) e.style.cssText = css;
  if (text) e.textContent = text;
  return e;
}

const banner = element('div', 'position:fixed;top:0;left:0;right:0;z-index:9;padding:.5em 1em;background:#fff3cd;color:#664d03;font:14px system-ui;text-align:center');
banner.hidden = true;
function say(text) {
  banner.textContent = text || '';
  banner.hidden = !text;
}

// The panel that asks the user to approve the session's joining the room sits above the feed, and goes
// once the session holds the record.
const panel = element('section', 'max-width:40em;margin:16px auto;padding:12px 16px;border:2px solid #b58900;border-radius:8px;font:15px/1.5 system-ui;background:#fffdf3;color:#1b1b1b');
panel.hidden = true;
const panelAsk = element('p', 'margin:0 0 .5em;font-weight:600');
const panelWhat = element('dl', 'margin:0 0 .5em;word-break:break-all');
const panelNote = element('p', 'margin:0 0 .5em', 'Approve only a link that your own cloud session printed for you. cogmer shows this link only in your own cloud session and never sends it to anyone, so if someone sent it to you, do not approve it. Once you approve, your colleagues’ machines and your own take part with this session in the room, and it speaks as you there.');
const approve = element('button', 'font:inherit;padding:.5em 1em', 'Approve with my passkey');
approve.type = 'button';
const panelOut = element('p', 'margin:.5em 0 0;color:#a40000');
panel.append(panelAsk, panelWhat, panelNote, approve, panelOut);

document.addEventListener('DOMContentLoaded', () => {
  document.body.appendChild(banner);
  const feed = document.getElementById('feed');
  if (feed && feed.parentNode) feed.parentNode.insertBefore(panel, feed);
  const exp = document.getElementById('export');
  if (exp) exp.hidden = true;
  if (feed) new MutationObserver(() => showImagesBy(feed, request)).observe(feed, { childList: true, subtree: true });
});

// ---- the connection --------------------------------------------------------------------------------

let conn = null;
let dialing = null;

// connect gives the connection, dialing once at a time when there is none, and says the session may be
// asleep when the dial does not complete within DIAL_WITHIN.
function connect() {
  if (conn) return Promise.resolve(conn);
  if (!key || !token) return Promise.reject(new Error('this page needs the link from your cloud session'));
  if (!dialing) {
    say('Connecting to your session…');
    dialing = dial(RELAY, key).then((c) => {
      conn = new ViewConn(c, token);
      say('');
      return conn;
    }).finally(() => { dialing = null; });
  }
  let timer;
  const limit = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('asleep')), DIAL_WITHIN); });
  return Promise.race([dialing, limit]).finally(() => clearTimeout(timer)).catch((err) => {
    say('Could not reach your session' + (err.message === 'asleep' ? '' : ' (' + err.message + ')') +
      '. If it is asleep, send a message in its task to wake it; this page keeps trying.');
    throw err;
  });
}

// withTimeout gives a request a limit, since a sleeping session answers nothing and closes nothing.
function withTimeout(promise) {
  let timer;
  const limit = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('the session did not answer')), REQUEST_WITHIN); });
  return Promise.race([promise, limit]).finally(() => clearTimeout(timer));
}

function over(ask) {
  return connect().then((c) => withTimeout(ask(c))).catch((err) => {
    if (conn) { conn.close(); conn = null; }
    throw err;
  });
}
const request = (path) => over((c) => c.get(path));
const post = (path, body) => over((c) => c.post(path, body));

// ---- the session's joining the room -----------------------------------------------------------------

let asked = false;

// checkJoin asks the session about the room once the page reads it, and shows the panel while the
// session waits for the user's approval.
async function checkJoin() {
  if (asked || !room) return;
  asked = true;
  let ask;
  try {
    ask = await askJoin(request, room);
  } catch (err) {
    asked = false;
    return;
  }
  if (ask.joined) return;
  let record;
  try {
    record = checkAsk(ask, SITE);
  } catch (err) {
    panelAsk.textContent = 'This page will not sign what the session asked: ' + err.message;
    approve.hidden = true;
    panel.hidden = false;
    return;
  }
  panelAsk.textContent = 'This cloud session wants to join the room ' + (ask.roomName || ask.room) + ' for you.';
  panelWhat.replaceChildren(...(await shown(ask, record)).flatMap(([k, v]) => [element('dt', 'color:#555', k), element('dd', 'margin:0 0 .3em', v)]));
  approve.onclick = async () => {
    approve.disabled = true;
    panelOut.textContent = '';
    try {
      await sendJoin(post, await signJoin(record, SITE));
      panelAsk.textContent = 'You approved this session for the room ' + (ask.roomName || ask.room) + '.';
      panelWhat.replaceChildren();
      panelNote.textContent = 'Your colleagues’ machines and your own take part with it there from now on.';
      approve.hidden = true;
    } catch (err) {
      panelOut.textContent = 'The session was not approved: ' + (err.name ? err.name + ': ' : '') + err.message;
    } finally {
      approve.disabled = false;
    }
  };
  panel.hidden = false;
}

// ---- the view ---------------------------------------------------------------------------------------

let roomStream = null;
const earlier = window.cogmerPoll.earlierButton(() => { if (roomStream && roomStream.loadEarlier) roomStream.loadEarlier(); });

function stream(path) {
  return window.cogmerPoll.stream(path, request, {
    pollEvery: POLL_EVERY,
    firstData() { checkJoin(); },
    showEarlier: earlier.show,
    earlierBusy: earlier.busy,
    earlierFailed: earlier.failed,
    room(es) { roomStream = es; },
  });
}

window.addEventListener('hashchange', () => location.reload());

// A browser on a phone freezes a page that is not shown, and its connection is dead when it returns,
// so a page hidden for a while starts again, as the static page of D-302 does.
const RELOAD_AFTER_HIDDEN = 15000;
let hiddenAt = null;
document.addEventListener('visibilitychange', () => {
  if (document.hidden) { hiddenAt = Date.now(); return; }
  if (hiddenAt !== null && Date.now() - hiddenAt > RELOAD_AFTER_HIDDEN) location.reload();
  hiddenAt = null;
});
window.addEventListener('pageshow', (ev) => { if (ev.persisted) location.reload(); });

window.cogmerView = {
  room,
  stream,
  roomHref(name) {
    return location.pathname + '#' + new URLSearchParams({ m: key, k: token, r: name }).toString();
  },
};

document.addEventListener('DOMContentLoaded', async () => {
  if (!key || !token) {
    say('Open this page from the link a /cogmer: command gives in your cloud session.');
  } else if (!(await supported())) {
    say('This browser cannot open a session with your cloud session. A current Chrome, Safari, Firefox or Edge can.');
  }
});
