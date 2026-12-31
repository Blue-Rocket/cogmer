import { checkDistribution } from './distribution.js';
// The user's machines on a hosted user's page, for a user with no computer whose own page lists them
// (D-231, a user's machines are managed from one command that opens the view). The card lists each
// machine, marks the default, and renames, removes and makes a machine the default over the routes
// the session serves, which are the handlers the identity page of a computer uses, so that the machine
// decides everything the two pages ask: which records the passkey signs, whether removing the default
// asks for the next one first, and which rooms offer a choice of where a removed machine's turns stop
// counting. The screens follow the identity page's (cmd/cogmer/identity.html) step for step, as a copy
// rather than a shared script, since that page's script is inline and writes its screens as markup
// with style attributes, which the hosted page's policy refuses (D-348, a hosted user's page is the
// view built as static files whose policy runs only the page's own scripts), so these build every
// name and turn as text.
//
// api.get(path) and api.post(path, body) are the session's read and action, api.operator is the domain
// of the operator that hosts the user's hosted machines, and api.toSigningPage(res)
// sends the user to the signing page with the record res names, to come back to this page, which then
// opens the card with what the passkey gave.

function el(tag, text, css) {
  const e = document.createElement(tag);
  if (text !== undefined) e.textContent = text;
  if (css) e.style.cssText = css;
  return e;
}
const BUTTON = 'font:inherit;padding:6px 14px;margin:6px 8px 0 0;cursor:pointer';
const FIELD = 'display:block;width:100%;font:inherit;padding:6px;margin:4px 0 10px;box-sizing:border-box';
const DIM = 'color:var(--dim,#666);font-size:13px';
const P = 'margin:0 0 8px';

// reachText is how the card says whether this page's machine reaches another machine of the user's.
export function reachText(m) {
  if (m.self) return 'this page\'s machine';
  if (m.reach === 'not reachable') return 'not reachable' + (m.trying ? ' (tried for ' + m.trying + ')' : '');
  return m.reach || '';
}

// kindText is how the card says where a machine runs: on a computer of the user's, or hosted by the
// operator of the user's domain, named by that domain, which is the one this page is served under.
export function kindText(m, operator) {
  return m.hosted ? 'hosted by ' + (operator || 'your domain') : 'computer';
}

// renameNote is how the card says that a rename of m was sent and m has not confirmed it, which
// the machine sends again until m answers or the user's records show the new name (D-447, a machine
// renamed from another machine's page signs its new custody record at that machine's signed
// request).
export function renameNote(m) {
  return m.renaming ? 'renaming to ' + m.renaming + ', not confirmed yet' : '';
}

// sessionText says when the passkey approved a cloud session, until when it speaks for the user, and
// when it last asked this page's machine, which is when that machine renews it.
export function sessionText(s) {
  return 'approved ' + turnTime(s.approved) + ' · speaks for you until ' + turnTime(s.until) + (s.asked ? ' · last renewed here ' + turnTime(s.asked) : '');
}

// doneText is what the card says once an act ends, by the machine's answer.
export function doneText(res) {
  return { renamed: 'Renamed.', unconfirmed: 'Rename sent, not confirmed yet.', removed: 'Removed.' }[res.status] || '';
}

// shownTurn is the index of the listed turn that a cutoff at seq names, the newest at or before it,
// or -1 when it names none of them. turnValue is the cutoff that picking listed turn k sets: the
// proposal for the turn the proposal names, so that picking that turn again changes nothing.
export function shownTurn(r, seq) { return seq > 0 ? (r.turns || []).findIndex((t) => t.sequence <= seq) : -1; }
export function turnValue(r, k) { return k === shownTurn(r, r.proposed) ? r.proposed : r.turns[k].sequence; }

function turnTime(at) {
  const d = new Date(at);
  return isNaN(d) ? at : d.toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

// cutoffSentence says, for a room, which of the removed machine's turns is the last that counts at
// seq, by when it was written and how it begins, and how many of its later turns will not count.
export function cutoffSentence(r, seq) {
  const k = shownTurn(r, seq);
  if (k < 0) return seq > 0 ? 'none of its turns are held here.' : 'none of its turns count.';
  const t = r.turns[k];
  const later = k ? ` ${k} later turn${k === 1 ? '' : 's'} won't count.` : '';
  return `counts up to ${turnTime(t.at)}: ${t.outline ? 'text not yet on this machine' : '\'' + t.text + '\''}.${later}`;
}

// openMachines shows the card over the page. signed is what the signing page handed back for a
// record one of the card's acts sent it, which the card gives the machine first.
export function openMachines(api, signed) {
  const shade = el('div', undefined, 'position:fixed;inset:0;z-index:20;background:#0006;display:flex;align-items:flex-start;justify-content:center;overflow:auto;padding:5vh 16px');
  shade.id = 'cogmerMachines';
  const card = el('div', undefined, 'background:var(--card,#fff);color:var(--fg,#111);max-width:38rem;width:100%;border-radius:14px;padding:24px;font:15px/1.6 var(--body,system-ui)');
  shade.appendChild(card);
  document.body.appendChild(shade);
  const close = () => shade.remove();
  const button = (text, onclick) => { const b = el('button', text, BUTTON); b.type = 'button'; b.onclick = onclick; return b; };
  const show = (title, ...nodes) => {
    const x = button('Close', close);
    x.style.float = 'right';
    card.replaceChildren(x, el('h2', title, 'margin:0 0 12px;font:600 19px/26px var(--display,system-ui)'), ...nodes);
  };
  const errorLine = (msg) => (msg ? [el('p', msg, 'color:var(--stop,#9b2226);margin:8px 0 0')] : []);
  let state = { machines: [] };
  const named = (machine) => (state.machines || []).find((m) => m.machine === machine) || { machine, name: machine };

  // sign sends the user to the signing page with what the machine answered, or shows its error.
  function sign(res, onError) {
    if (res.status === 'sign') { api.toSigningPage(res); return; }
    if (res.error) { onError(res.error); return; }
    list(doneText(res));
  }

  async function list(msg) {
    show('Your machines', el('p', 'Reading your machines…'));
    try {
      state = await api.get('/identity/state');
      if (state.error) throw new Error(state.error);
    } catch (err) {
      show('Your machines', el('p', 'Could not read your machines: ' + err.message), button('Try again', () => list()));
      return;
    }
    const rows = (state.machines || []).map((m) => {
      const row = el('div', undefined, 'border-bottom:1px solid var(--line,#ddd);padding:8px 0');
      row.dataset.machine = m.machine;
      const head = el('p', undefined, 'margin:0');
      head.append(el('b', m.name));
      if (m.default) head.append(el('span', ' default machine', DIM));
      head.append(el('span', ' · ' + kindText(m, api.operator) + (reachText(m) ? ' · ' + reachText(m) : ''), DIM));
      row.append(head);
      if (m.renaming) row.append(el('p', renameNote(m), DIM + ';margin:0'));
      if (!m.default) row.append(button('Make default', () => chooseDefault(m.machine)));
      row.append(button('Rename', () => rename(m.machine)), button('Remove', () => removeAsk(m.machine)));
      return row;
    });
    const ok = ['renamed', 'unconfirmed', 'removed'].some((status) => msg && doneText({ status }) === msg);
    show('Your machines',
      // The name derived from the user's key is said to be one, as on a computer's machines page.
      el('p', `Your machines, as ${state.displayName || ''}. ${state.userName || ''} is the name computed from your key, which a colleague may see beside your name. Renaming or removing a machine takes your passkey, on the signing page of your domain.`, P),
      ...rows, ...(ok ? [el('p', msg, 'margin:8px 0 0')] : errorLine(msg)),
      ...sessionsPart(), ...statementPart(), ...addPart());
  }

  // Every cloud session that speaks for the user, each with a button that ends it, as on a computer's
  // machines page (D-502, a user sees every cloud session that speaks for them and ends any of them
  // with their passkey).
  function sessionsPart() {
    const list = state.sessions || [];
    const head = el('h3', 'Cloud sessions', 'margin:18px 0 6px;font:600 16px/22px var(--display,system-ui)');
    if (!list.length) return [head, el('p', 'No cloud session speaks for you.', P)];
    const rows = list.map((s) => {
      const row = el('div', undefined, 'border-bottom:1px solid var(--line,#ddd);padding:8px 0');
      row.dataset.session = s.session;
      const top = el('p', undefined, 'margin:0');
      top.append(el('b', 'Cloud session ' + s.name));
      if ((s.rooms || []).length) top.append(el('span', ' in ' + s.rooms.join(', '), DIM));
      row.append(top, el('p', sessionText(s), DIM + ';margin:0'), button('End', () => endAsk(s)));
      return row;
    });
    return [head, el('p', 'These cloud sessions speak for you. End any you do not recognize or no longer use.', P), ...rows];
  }

  // Ending a session asks first, with the safe answer as the large button and the one that goes to
  // the passkey as a small link (D-482, a request the user's message did not make is put to the user
  // as a question whose safe answer is the easier one).
  function endAsk(s) {
    const keep = el('button', 'No, keep it', 'display:block;width:100%;margin:18px 0 12px;padding:16px;font:700 20px/24px var(--display,system-ui);border-radius:12px;border:0;background:var(--primary,#1f2a44);color:var(--on-primary,#f2f2ee);cursor:pointer');
    keep.type = 'button';
    keep.onclick = () => list();
    const go = el('button', 'Yes, end it with my passkey', 'font-size:12px;color:var(--dim,#5a6274);background:none;border:0;padding:2px 0;text-decoration:underline;cursor:pointer');
    go.type = 'button';
    go.onclick = async () => sign(await api.post('/machines/end-session', { session: s.session }), (e) => list(e));
    show('End cloud session ' + s.name + '?',
      el('p', 'From then on your machines and your colleagues refuse it, and none of your machines renews it.', P),
      el('p', 'The turns it shared up to now stay in their rooms.', P),
      el('p', 'If the session is still running, it shares nothing more until you approve it again with your passkey on its link.', P),
      keep, go);
    keep.focus();
  }

  // Where the operator of the user's domain departs from cogmer's commitments, in the operator's own
  // words, as the identity page shows it.
  function statementPart() {
    if (!state.statement) return [];
    return [
      el('h3', `Where ${state.domain} departs from cogmer's commitments`, 'margin:16px 0 6px;font:600 15px/22px var(--display,system-ui)'),
      el('p', state.statement, P + ';white-space:pre-wrap'),
      el('p', 'Your domain\'s operator wrote this, and your colleagues are shown it too.', DIM),
    ];
  }

  // How the user adds a computer of theirs, as the identity page says it, with the line that installs
  // cogmer there when the machine knows it (D-437, the machines page gives the line that installs the
  // plugin from its own distribution repository).
  function addPart() {
    const parts = [
      el('h3', 'Add a computer of yours', 'margin:16px 0 6px;font:600 15px/22px var(--display,system-ui)'),
      el('p', 'Install cogmer there, send /cogmer:start in Claude Code there, and continue with your passkey on the page it opens. A machine of yours that is on lets the new one in, and it then shows up in your machines above.', P),
    ];
    // The line is made here from the distribution the machine gives, checked as a page that reads its
    // domain's document checks it (D-468, each domain publishes the distribution its users install
    // from beside the newest release's version).
    const dist = checkDistribution({ marketplace: state.marketplace, installer: state.installer });
    if (dist) {
      const install = 'curl -fsSL ' + dist.installer + ' | sh';
      const line = el('code', install, 'display:block;margin:4px 0;overflow-wrap:anywhere;font-size:12px');
      const copy = button('Copy install line', () => navigator.clipboard.writeText(install).then(() => { copy.textContent = 'Copied'; }, () => { copy.textContent = 'Select the line to copy it'; }));
      parts.push(line, copy);
    }
    return parts;
  }

  // A new name is a new custody record of the machine, which the passkey signs on the signing page
  // (D-445, a machine's certificate is the custody record its user's passkey signs).
  function rename(machine, msg) {
    const m = named(machine);
    const name = el('input', undefined, FIELD);
    name.type = 'text';
    name.maxLength = 32;
    name.value = m.name;
    const go = button('Rename with my passkey', async () => {
      go.disabled = true;
      if (!name.value.trim()) { rename(machine, 'Give the machine a name.'); return; }
      sign(await api.post('/machines/rename', { machine, name: name.value }), (e) => rename(machine, e));
    });
    show('Rename ' + m.name, el('p', 'What should this machine be called?', 'margin:0'), name, go, button('Back', () => list()), ...errorLine(msg));
  }

  // The default machine keeps every ordinary room the user is in, so the card says so before the user
  // chooses one, and says for a computer that it serves the rooms only while it is awake (D-443, the
  // user's first machine is their default machine until the user designates another).
  function chooseDefault(machine) {
    const m = named(machine);
    const was = (state.machines || []).find((x) => x.default);
    const nodes = [el('p', 'Your default machine keeps a copy of every ordinary room you are in, your colleagues\' turns included, so that your cloud sessions have each room\'s history and your colleagues\' new turns while your other machines are off. Enclaves are not affected.', P)];
    if (!m.hosted) nodes.push(el('p', `${m.name} is a computer, so it serves your rooms only while it is awake. A cloud session that starts while it sleeps has no history of a room from your own machines.`, P));
    if (was) nodes.push(el('p', `${was.name} then keeps only the rooms a session joined on it, once ${m.name} holds the others.`, P));
    const go = button(`Make ${m.name} the default`, async () => {
      go.disabled = true;
      const res = await api.post('/machines/default', { machine });
      list(res.error);
    });
    show(`Make ${m.name} your default machine?`, ...nodes, go, button('Back', () => list()));
  }

  // Every removal is a notice the user's passkey signs on the signing page (D-220, a removal is a
  // notice, and each room's cutoff is an event the user's machines post). Removing the default first
  // asks which machine becomes the default, which the notice names, and is refused while no other
  // machine could be (D-443). The card then asks whether someone other than the
  // user could still use the machine, except of this page's own machine, which is in the user's
  // hands, and offers a choice of cutoffs in the rooms the machine proposes, which it proposes none of
  // for its own removal.
  let removeNext = '';
  async function removeAsk(machine, msg) {
    removeNext = '';
    const m = named(machine);
    if (!m.default) { removeQuestion(machine); return; }
    const p = await api.post('/machines/remove/propose', { machine });
    if (p.error) { list(p.error); return; }
    if (!p.asksNextDefault) { removeQuestion(machine); return; }
    const choices = p.nextDefaults || [];
    const radios = choices.map((c) => {
      const label = el('label', undefined, 'display:block;margin:4px 0');
      const r = el('input');
      r.type = 'radio';
      r.name = 'nextDefault';
      r.value = c.machine;
      r.checked = c.machine === p.nextDefault;
      label.append(r, ' ', el('b', c.name), el('span', ' ' + kindText(c, api.operator), DIM));
      return label;
    });
    show(`${p.name} is your default machine. Which machine becomes your default?`,
      el('p', 'Your default machine keeps a copy of every ordinary room you are in, so that your cloud sessions have each room\'s history while your other machines are off. A computer serves your rooms only while it is awake.', P),
      ...radios,
      button('Continue', () => {
        const picked = radios.map((l) => l.querySelector('input')).find((r) => r.checked);
        if (!picked) { removeAsk(machine, 'Choose which machine becomes your default.'); return; }
        removeNext = picked.value;
        removeQuestion(machine);
      }),
      button('Back', () => list()), ...errorLine(msg));
  }

  function removeQuestion(machine) {
    const m = named(machine);
    if (m.self) {
      show(`Remove ${m.name}?`,
        el('p', 'This is the machine this page belongs to. Your passkey signs its removal, after which it no longer speaks as you, and once your other machines and your colleagues have the removal it erases its key. Your other machines mark where its turns stop counting in each room they hold: after the last of its turns they hold.', P),
        button('Remove this machine', () => removeSign(machine, '')), button('Back', () => list()));
      return;
    }
    show(`Could someone other than you still use ${m.name}?`,
      el('p', 'It could if it works or could be made to work, it has not been wiped, and it is not in your hands. Your passkey signs the removal, and from then on your machines and your colleagues refuse it.', P),
      button('Yes, or I do not know', () => removePropose(machine, 'others')),
      button('No: it was wiped or destroyed', () => removePropose(machine, 'wiped')),
      button('No: it is in my hands', () => removePropose(machine, 'held')),
      button('Back', () => list()),
      el('p', 'A machine in your hands is asked to erase its key the next time it answers.', DIM));
  }

  // Each room the machine proposes says which of the removed machine's turns is the last that counts
  // and lists its newest turns there, newest first, with none of them as the earliest choice (D-220).
  async function removePropose(machine, answer, msg) {
    const p = await api.post('/machines/remove/propose', { machine, answer });
    if (p.error) { list(p.error); return; }
    const rooms = p.rooms || [];
    if (!rooms.length) { removeSign(machine, answer); return; }
    const picked = rooms.map((r) => r.proposed);
    const blocks = rooms.map((r, i) => {
      const block = el('div', undefined, 'margin:0 0 12px');
      const says = el('span', cutoffSentence(r, r.proposed));
      const head = el('p', undefined, P);
      head.append(el('b', r.roomName), ': ', says);
      block.append(head);
      const choice = (value, checked, text) => {
        const label = el('label', undefined, 'display:block;margin:2px 0');
        const x = el('input');
        x.type = 'radio';
        x.name = 'cut' + i;
        x.value = String(value);
        x.checked = checked;
        x.onchange = () => { picked[i] = value; says.textContent = cutoffSentence(r, value); };
        label.append(x, ' ', text);
        return label;
      };
      const at = shownTurn(r, r.proposed);
      (r.turns || []).forEach((t, k) => {
        block.append(choice(turnValue(r, k), k === at, `${turnTime(t.at)} · ${t.kind === 'USER_PROMPT' ? 'prompt' : 'assistant'} ${t.outline ? 'text not yet on this machine' : t.text}`));
      });
      block.append(choice(0, r.proposed <= 0, 'None of its turns'));
      return block;
    });
    show(`Remove ${p.name}: where its turns stop counting, room by room.`,
      el('p', (answer === 'others'
        ? 'Someone other than you could be using it, so none of its turns count unless you pick one. Pick a turn only if you are sure that turn and every one before it were yours.'
        : 'Each room counts its turns up to the last one held here. You can pick an earlier turn, but never a later one.')
        + ' If you change none, each of your machines marks the rooms it holds this way.', DIM),
      ...blocks,
      button(`Remove ${p.name}`, () => {
        const cutoffs = {};
        let changed = false;
        rooms.forEach((r, i) => { cutoffs[r.room] = picked[i]; changed = changed || picked[i] !== r.proposed; });
        removeSign(machine, answer, changed ? cutoffs : null, (e) => removePropose(machine, answer, e));
      }),
      button('Back', () => list()), ...errorLine(msg));
  }

  async function removeSign(machine, answer, cutoffs, onError) {
    const body = { machine, answer };
    if (cutoffs) body.cutoffs = cutoffs;
    if (removeNext) body.nextDefault = removeNext;
    sign(await api.post('/machines/remove', body), onError || ((e) => list(e)));
  }

  // The signing page sent the user back with the passkey's signature, which the machine checks
  // against the record it waits on, and either asks for the next record or finishes the act.
  async function signedNow(s) {
    show('Your machines', el('p', 'Giving your machine your passkey\'s signature…'));
    const res = await api.post('/identity/passkey/signed', {
      id: s.id, authenticatorData: s.authenticatorData, clientDataJSON: s.clientDataJSON, signature: s.signature,
    });
    sign(res, (e) => list(e));
  }

  if (signed) signedNow(signed); else list();
}
