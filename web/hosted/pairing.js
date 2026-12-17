// Pairing on a hosted user's page, for a user with no computer to run `/cogmer:peer-pair` on
// (D-345). The user sends a colleague their own pairing string, enters the colleague's, and
// compares two words with them on a call, as the daemon's pairing page does (cmd/cogmer/pair.html),
// over the routes the session serves: /pair/mine, /pair/string, /verify/start and /verify/confirm.
// The steps are functions of their own, so that node runs them against a hosted daemon, and the
// screens build every name and word as text.

// mine is the user's own pairing string.
export async function mine(api) {
  const r = await api.get('/pair/mine');
  if (r.error) throw new Error(r.error);
  return r.string;
}

// begin reads a colleague's string and the name the user gives them. It resolves to the pairing
// held open, { pairId, peer, fingerprint }, or to { needName, claim } when the user has to give a
// name, or to { paired, name } for a colleague verified already.
export async function begin(api, string, name) {
  const r = await api.post('/pair/string', { string, name });
  if (r.error) throw new Error(r.error);
  return r;
}

// compare runs the exchange with the colleague, who has to start theirs at about the same time,
// and resolves to the two words to say aloud. It waits up to 90 seconds for the colleague.
export async function compare(api, pairId) {
  const r = await api.postLong('/verify/start', { pairId });
  if (r.error) throw new Error(r.error);
  return r.words;
}

// confirm records what the user heard: the same two words verify the colleague, and different ones
// record nothing and give the key's fingerprint to read out.
export async function confirm(api, pairId, matched) {
  const r = await api.post('/verify/confirm', { pairId, matched });
  if (r.error) throw new Error(r.error);
  return r;
}

// offers resolves to the rooms the colleague of an open pairing has offered the user and the user has
// not joined, each { roomName, enclave }, where enclave is what the user is told of an enclave before
// joining it. The colleague's machine sends them once the two are paired (D-106).
export async function offers(api, pairId) {
  const r = await api.post('/pair/offers', { pairId });
  if (r.error) throw new Error(r.error);
  return r.offers || [];
}

// ---- the screens -----------------------------------------------------------------------------

function el(tag, text, css) {
  const e = document.createElement(tag);
  if (text !== undefined) e.textContent = text;
  if (css) e.style.cssText = css;
  return e;
}
const BUTTON = 'font:inherit;padding:6px 14px;margin:6px 8px 0 0;cursor:pointer';
const FIELD = 'display:block;width:100%;font:13px ui-monospace,Menlo,monospace;padding:6px;margin:4px 0 10px;box-sizing:border-box';

// joinInClaude is a next step a Claude session can take, as buttons that open a new Claude Code
// session and a new Cowork task with line filled in and unsent, and the line itself to copy (D-406,
// a next step a cogmer page asks of the user opens Claude with the command filled in).
export function joinInClaude(line) {
  const q = encodeURIComponent(line);
  const code = el('a', 'Open in Claude Code', BUTTON + ';display:inline-block;text-decoration:none;border:1px solid currentColor;border-radius:4px');
  code.href = 'https://claude.ai/code/new?q=' + q;
  code.target = '_blank';
  code.rel = 'noopener';
  const cowork = el('a', 'Open in Cowork', BUTTON + ';display:inline-block;text-decoration:none;border:1px solid currentColor;border-radius:4px');
  cowork.href = 'claude://cowork/new?q=' + q;
  const buttons = el('div', undefined, 'margin:6px 0 0');
  buttons.append(code, cowork);
  return [buttons, el('pre', line, 'margin:6px 0 0;white-space:pre-wrap;font:13px ui-monospace,Menlo,monospace')];
}

// openPairing shows the pairing screens over the page.
export function openPairing(api) {
  const shade = el('div', undefined, 'position:fixed;inset:0;z-index:20;background:#0006;display:flex;align-items:flex-start;justify-content:center;overflow:auto;padding:5vh 16px');
  const card = el('div', undefined, 'background:var(--card,#fff);color:var(--fg,#111);max-width:34rem;width:100%;border-radius:14px;padding:24px;font:15px/1.6 var(--body,system-ui)');
  shade.appendChild(card);
  document.body.appendChild(shade);
  const close = () => shade.remove();
  const show = (...nodes) => {
    const x = el('button', 'Close', BUTTON + ';float:right');
    x.type = 'button';
    x.onclick = close;
    card.replaceChildren(x, el('h2', 'Pair with a colleague', 'margin:0 0 12px;font:600 19px/26px var(--display,system-ui)'), ...nodes);
  };
  const button = (text, onclick) => { const b = el('button', text, BUTTON); b.type = 'button'; b.onclick = onclick; return b; };
  const failed = (msg, retry) => show(el('p', msg), ...(retry ? [button('Try again', retry)] : []));

  async function entry(claim) {
    const ownLabel = el('p', 'Your pairing string. Send it to your colleague:', 'margin:0');
    const own = el('textarea', '', FIELD + ';height:4.5em');
    own.readOnly = true;
    const copy = button('Copy', () => { own.select(); if (navigator.clipboard) navigator.clipboard.writeText(own.value).catch(() => {}); });
    const theirs = el('textarea', '', FIELD + ';height:4.5em');
    theirs.placeholder = 'Their pairing string';
    const name = el('input', undefined, FIELD);
    name.type = 'text';
    name.maxLength = 32;
    name.placeholder = 'What you call them';
    if (claim) name.value = claim.name;
    if (claim) theirs.value = claim.string;
    const note = el('p', claim && claim.name ? `They call themselves ${claim.name}. Give the name you call them.` : '', 'color:var(--dim,#666);font-size:13px');
    const go = button('Continue', async () => {
      go.disabled = true;
      try {
        const r = await begin(api, theirs.value, name.value);
        if (r.needName) { entry({ string: theirs.value, name: r.claim || '' }); return; }
        if (r.paired) { show(el('p', `You and ${r.name} are paired already. This holds for every room you share.`)); return; }
        ready(r);
      } catch (err) {
        note.textContent = err.message;
        go.disabled = false;
      }
    });
    show(ownLabel, own, copy, el('p', 'Their pairing string, which they send you:', 'margin:12px 0 0'), theirs,
      el('p', 'What you call them:', 'margin:0'), name, note, go);
    mine(api).then((s) => { own.value = s; }, (err) => { own.value = 'Could not read it: ' + err.message; });
  }

  function ready(p) {
    show(el('p', `Get on a call with ${p.peer} first.`),
      el('p', `You are pairing with ${p.peer}, whose key is ${p.fingerprint}. You both press Start at roughly the same time. The check runs for 90 seconds and then gives up, so pressing it before they are there just means doing it twice.`),
      button('Start', () => start(p)));
  }

  async function start(p) {
    show(el('p', `Waiting for ${p.peer} to start their side. Both of you have to run this at the same time, on a call with each other.`),
      el('p', 'If they have not started within 90 seconds this gives up, and you can try again.', 'color:var(--dim,#666);font-size:13px'));
    try {
      const words = await compare(api, p.pairId);
      show(el('p', 'Say these two words out loud.'),
        el('p', words, 'font-size:24px;font-weight:600;letter-spacing:.04em;margin:8px 0'),
        el('p', `Ask ${p.peer} to read theirs back to you. It has to be a call: the point of the check is that you recognize their voice.`),
        button('They said the same two words', () => answer(p, true)),
        button('They said something different', () => answer(p, false)));
    } catch (err) {
      failed(err.message, () => ready(p));
    }
  }

  // Each room the colleague invited the user to, as it arrives while the screen is open, an enclave
  // with the operators it allows (D-371).
  const invited = el('div');
  function watchOffers(p, box) {
    let shown = '';
    const tick = async () => {
      if (!box.isConnected) return;
      let list;
      try { list = await offers(api, p.pairId); } catch { return; }
      const key = JSON.stringify(list);
      if (key !== shown) {
        shown = key;
        box.replaceChildren(...list.map((o) => {
          const div = el('div', undefined, 'margin:12px 0 0');
          div.append(el('p', `${p.peer} invited you to the room ${o.roomName}. Join it from a Claude session with the line below, or with $cogmer room-join ${o.roomName} in Codex. Each button opens Claude with the line filled in and unsent; Claude may show a caution about running a prompt from a link, and a Claude Code session needs an environment that reaches the network.`, 'margin:0'));
          div.append(...joinInClaude(`/cogmer:room-join ${o.roomName}`));
          if (o.enclave) div.append(el('p', o.enclave, 'margin:6px 0 0'));
          return div;
        }));
      }
      setTimeout(tick, 3000);
    };
    tick();
  }

  async function answer(p, matched) {
    show(el('p', 'Recording…'));
    try {
      const r = await confirm(api, p.pairId, matched);
      if (matched) {
        show(el('p', 'Paired', 'font-weight:600;letter-spacing:.08em;text-transform:uppercase'),
          el('p', `You and ${p.peer} are verified. This holds for every room you ever share, and you will not be asked again.`),
          el('p', 'If their key ever changes, that is an alarm, not a new first meeting.', 'color:var(--dim,#666);font-size:13px'),
          invited);
        watchOffers(p, invited);
      } else {
        show(el('p', 'Stop', 'font-weight:600;letter-spacing:.08em;text-transform:uppercase'),
          el('p', 'Different words mean you are not connected to each other. Something is relaying this exchange and showing each of you a different key.'),
          el('p', `The key you were given for ${p.peer}:`),
          el('code', r.fingerprint || 'unavailable'),
          el('p', 'This is not a transient error, and running it again will not clear it. Tell the person on the call what you saw.'));
      }
    } catch (err) {
      failed(err.message);
    }
  }

  entry(null);
}
