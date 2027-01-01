// The card an act waiting for the user is shown on, on the room's page and on the identity page,
// both served by this machine alone (D-482, a request the user's message did not make is put to the
// user as a question whose safe answer is the easier one). The daemon writes every word of it from
// what it knows to be true; this script only lays it out. The safe answer is the large, focused
// button, which Enter and Escape choose; the other answer is a small link that leads to the passkey,
// and is never a code the user types.
const actCardStyle = `
.actcard-veil{position:fixed;inset:0;background:rgba(15,20,30,.55);display:flex;align-items:center;justify-content:center;z-index:50;padding:16px}
.actcard{background:var(--card,#fff);color:var(--fg,#1f2a44);max-width:520px;width:100%;border-radius:16px;padding:28px 26px 22px;box-shadow:0 18px 48px rgba(0,0,0,.35);border:3px solid var(--edge,#c9cbc2)}
.actcard.alarm{border-color:var(--stop,#9b2226)}
.actcard h2{margin:0 0 14px;font:700 26px/32px var(--display,system-ui,sans-serif)}
.actcard p{margin:0 0 12px;font-size:16px;line-height:24px}
.actcard .never{font-weight:700;color:var(--stop,#9b2226)}
.actcard .safe{display:block;width:100%;margin:18px 0 12px;padding:16px;font:700 20px/24px var(--display,system-ui,sans-serif);border-radius:12px;border:0;background:var(--primary,#1f2a44);color:var(--on-primary,#f2f2ee);cursor:pointer}
.actcard .go{display:inline-block;font-size:12px;color:var(--dim,#5a6274);background:none;border:0;padding:2px 0;text-decoration:underline;cursor:pointer}
.actcard .approved{font-size:14px;color:var(--ok,#24543a)}
`;

// actNode makes an element with its class and its text, written as text and never read as markup:
// the names on a card are the user's own, but a room's name or a name an assistant asked for is text
// a colleague may have chosen.
function actNode(tag, cls, text){
  const e = document.createElement(tag);
  if(cls) e.className = cls;
  if(text != null) e.textContent = String(text);
  return e;
}

// actCardNode lays out one card.
function actCardNode(c){
  const veil = actNode('div', 'actcard-veil');
  const card = actNode('div', 'actcard' + (c.asked ? '' : ' alarm'));
  card.setAttribute('role', 'alertdialog');
  card.setAttribute('aria-modal', 'true');
  const h = actNode('h2', '', c.heading);
  h.id = 'actcard-heading';
  card.setAttribute('aria-labelledby', h.id);
  card.append(h);
  if(c.unasked) card.append(actNode('p', 'never', c.unasked));
  // Where the colleague's machine runs, in one line, before anything admits them (D-506, a colleague is
  // shown where a newcomer's machine runs before admitting them).
  if(c.host){ const hl = actNode('p', 'host', 'Host: ' + c.host); hl.id = 'actcard-host'; card.append(hl); }
  for(const s of (c.stakes || [])) card.append(actNode('p', '', s));
  const safe = actNode('button', 'safe', c.approved ? 'Close' : c.safe);
  safe.type = 'button';
  card.append(safe);
  if(!c.approved){
    const go = actNode('button', 'go', c.go);
    go.type = 'button';
    card.append(go);
  }
  veil.append(card);
  return veil;
}

// showActCards puts the first waiting card over the page, or removes it when none waits. onGo is
// called with the card's identifier when the user takes the small answer; post sends a request with
// the page's own header.
function showActCards(cards, onGo, post){
  if(!document.getElementById('actcard-style')){
    const st = document.createElement('style'); st.id = 'actcard-style'; st.textContent = actCardStyle; document.head.append(st);
  }
  let host = document.getElementById('actcards');
  if(!host){ host = document.createElement('div'); host.id = 'actcards'; document.body.append(host); }
  const waiting = (cards || []).filter(c => !c.approved);
  const c = waiting[0];
  if(!c){ host.replaceChildren(); host.dataset.shown = ''; return; }
  if(host.dataset.shown === c.id) return;
  host.dataset.shown = c.id;
  const veil = actCardNode(c);
  host.replaceChildren(veil);
  const safe = veil.querySelector('.safe'), go = veil.querySelector('.go');
  const no = () => { host.replaceChildren(); host.dataset.shown = ''; Promise.resolve(post('/act/dismiss', {id: c.id})).catch(() => {}); };
  safe.onclick = no;
  safe.focus();
  veil.addEventListener('keydown', e => {
    if(e.key === 'Escape' || (e.key === 'Enter' && e.target !== go)){ e.preventDefault(); no(); }
  });
  if(go) go.onclick = () => onGo(c.id);
}

// showAskCard puts one card the page itself asks over the page, such as one before ending a cloud
// session, laid out and answered as an act's card is: the safe answer is the large, focused button,
// which Enter and Escape choose and which only closes the card, and onGo is called when the user
// takes the small answer.
function showAskCard(c, onGo){
  if(!document.getElementById('actcard-style')){
    const st = document.createElement('style'); st.id = 'actcard-style'; st.textContent = actCardStyle; document.head.append(st);
  }
  let host = document.getElementById('askcard');
  if(!host){ host = document.createElement('div'); host.id = 'askcard'; document.body.append(host); }
  const veil = actCardNode(c);
  host.replaceChildren(veil);
  const safe = veil.querySelector('.safe'), go = veil.querySelector('.go');
  const close = () => host.replaceChildren();
  safe.onclick = close;
  safe.focus();
  veil.addEventListener('keydown', e => {
    if(e.key === 'Escape' || (e.key === 'Enter' && e.target !== go)){ e.preventDefault(); close(); }
  });
  go.onclick = () => { close(); onGo(); };
}
