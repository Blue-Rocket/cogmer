// The machines page's confirmation of an invitation link or its reply (D-404, an invitation link
// and its reply verify two colleagues over a channel they trust). The link is after # and never
// leaves this computer but to its own daemon; the button sends it with the header that only this
// daemon's own pages can send.
(function () {
  const link = location.hash.slice(1);
  const ask = document.getElementById('ask');
  const notes = document.getElementById('notes');
  const go = document.getElementById('go');
  const out = document.getElementById('out');

  function post(path, body) {
    return fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cogmer': '1' },
      body: JSON.stringify(body),
    }).then((r) => {
      if (!r.ok) return r.text().then((t) => { throw new Error(t); });
      return r.json();
    });
  }

  function para(text, cls) {
    const p = document.createElement('p');
    p.textContent = text;
    if (cls) p.className = cls;
    notes.appendChild(p);
  }

  function shown(res) {
    out.textContent = '';
    const p = document.createElement('p');
    if (res.kind === 'i') {
      p.textContent = 'Confirmed. Send this reply back to ' + (res.from || 'them') + ' the way the invitation reached you, in the same chat or email:';
      const code = document.createElement('p');
      const c = document.createElement('code');
      c.textContent = res.reply;
      code.appendChild(c);
      out.append(p, code);
      const after = document.createElement('p');
      after.className = 'note';
      after.textContent = 'You join ' + res.roomName + ' once they open it; until then your rooms list it as waiting for them.';
      out.appendChild(after);
    } else {
      p.textContent = res.added + ' is added to ' + res.roomName + ', and the invitation goes to their machines now.';
      out.appendChild(p);
    }
  }

  if (!link) {
    ask.textContent = 'This page opens an invitation or reply link';
    para('Open the link you were sent, and choose this computer on its page.');
    return;
  }
  post('/link/preview', { link }).then((a) => {
    ask.textContent = a.ask || 'This link cannot be confirmed';
    for (const n of a.notes || []) para(n, 'note');
    if (a.refused) { para(a.refused, 'stop'); return; }
    go.textContent = a.kind === 'r' ? 'Yes, add them' : 'Yes, it is from them';
    go.hidden = false;
    go.onclick = () => {
      go.disabled = true;
      post('/link/accept', { link }).then((res) => {
        if (res.error) { out.className = 'stop'; out.textContent = res.error; go.disabled = false; return; }
        go.hidden = true;
        shown(res);
      }, (e) => { out.className = 'stop'; out.textContent = e.message; go.disabled = false; });
    };
  }, (e) => { ask.textContent = 'This computer could not read the link'; para(e.message, 'stop'); });
})();
