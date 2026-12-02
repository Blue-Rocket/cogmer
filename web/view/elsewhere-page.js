// The daemon's own page of a room that another machine of the user's holds (D-375, a user's page
// reads each ordinary room of theirs from a machine of theirs that holds it). The daemon serves the
// room page with this script and poll.js before the view's own script, which reads cogmerView. It
// reads the room through elsewhere.js, reaching the relay through the daemon at /relay/dial and having
// the daemon sign each session's request at /room/read, and lists the rooms from the daemon itself.
(function () {
  'use strict';
  const name = decodeURIComponent(location.pathname.slice('/room/'.length));
  const relay = (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/relay';
  const module = import('/script/elsewhere.js');
  const entry = fetch('/rooms', { cache: 'no-store' }).then((r) => r.json()).then((list) => {
    const r = (list || []).find((x) => x.elsewhere && (x.name === name || x.roomId === name));
    if (!r) throw new Error('this room is not on your room list as one another machine of yours holds');
    return r;
  });
  entry.catch(() => { /* each request says why */ });
  const sign = (body) => fetch('/room/read', {
    method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Cogmer': '1' }, body: JSON.stringify(body),
  }).then((r) => r.json());

  const note = document.createElement('div');
  note.id = 'elsewhere';
  note.style.cssText = 'max-width:820px;margin:16px auto 0;padding:8px 12px;font-size:13px;color:var(--dim);border-left:3px solid var(--line);background:var(--card)';
  note.textContent = 'This room is held on another machine of yours. Reaching it…';
  document.addEventListener('DOMContentLoaded', () => {
    const feed = document.getElementById('feed');
    if (feed && feed.parentNode) feed.parentNode.insertBefore(note, feed);
    // The room's export is made where the room is held.
    const exp = document.getElementById('export');
    if (exp) exp.hidden = true;
    if (feed) new MutationObserver(() => window.cogmerPoll.showImages(feed, request)).observe(feed, { childList: true, subtree: true });
  });

  let reader = null;
  async function request(path) {
    if (!reader) {
      const [m, room] = await Promise.all([module, entry]);
      reader = m.elsewhereReader(room, { relay, sign, opened(machine) { note.textContent = m.where(machine); } });
    }
    try {
      return await reader(path);
    } catch (err) {
      note.textContent = 'This room is held on another machine of yours, and this page could not read it there: ' + err.message;
      throw err;
    }
  }

  const earlier = window.cogmerPoll.earlierButton(() => { if (roomStream && roomStream.loadEarlier) roomStream.loadEarlier(); });
  let roomStream = null;
  window.cogmerView = {
    room: name,
    // The rooms pane is this daemon's own list, and the room is read from the machine that holds it.
    stream(path) {
      if (path === '/rooms/stream') return new EventSource(path);
      return window.cogmerPoll.stream(path, request, {
        pollEvery: 3000,
        showEarlier: earlier.show,
        earlierBusy: earlier.busy,
        earlierFailed: earlier.failed,
        room(es) { roomStream = es; },
      });
    },
    roomHref(n) { return '/room/' + encodeURIComponent(n); },
  };
})();
