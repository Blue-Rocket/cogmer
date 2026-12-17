// How a static page reads the room over a connection to the daemon (D-302), shared by the page that
// reads a cloud session's room (D-382, web/sign/cloud.js) and a hosted user's page (D-345,
// web/hosted/hosted.js). It
// defines window.cogmerPoll: ViewConn, which speaks the daemon's lines over a connection, and stream,
// which polls a snapshot in place of holding a stream open. It is a plain script, so that it runs
// before the view's own script on the first page and before the modules on the second.
(function () {
  'use strict';
  const enc = new TextEncoder();
  const dec = new TextDecoder();
  function concat(a, b) {
    const out = new Uint8Array(a.length + b.length);
    out.set(a, 0);
    out.set(b, a.length);
    return out;
  }

  // ViewConn speaks the daemon's lines over a connection with read() and write(). The only parsing is a
  // line and a length: the connection opens with a line that says who the page is, each request is a
  // path on a line, or POST, a path and the length of a body on a line and then the body, and each answer
  // is a line of the status, the media type and the length of the body, then the body. Requests are made
  // one at a time. A request that fails leaves the connection unusable, and the caller dials another.
  // With an opening line, as the cloud session's page opens with its token, the line is sent and no
  // answer is read; a hosted page sends its sign-in with ask() and reads the answer.
  class ViewConn {
    constructor(conn, opening) {
      this.conn = conn;
      this.buf = new Uint8Array(0);
      this.queue = Promise.resolve();
      this.opened = opening == null ? Promise.resolve() : conn.write(enc.encode(opening + '\n'));
    }

    // ask sends bytes and reads the one answer to them, after every request before it.
    ask(bytes) {
      const run = () => this._ask(bytes);
      const p = this.queue.then(run, run);
      this.queue = p.catch(() => {});
      return p;
    }

    get(path) {
      return this.ask(enc.encode(path + '\n'));
    }

    post(path, body) {
      const b = enc.encode(body);
      return this.ask(concat(enc.encode('POST ' + path + ' ' + b.length + '\n'), b));
    }

    async _fill() {
      const chunk = await this.conn.read();
      if (chunk === null) throw new Error('the connection closed');
      this.buf = concat(this.buf, chunk);
    }

    async _line() {
      for (;;) {
        const i = this.buf.indexOf(10);
        if (i >= 0) {
          const line = dec.decode(this.buf.subarray(0, i));
          this.buf = this.buf.subarray(i + 1);
          return line;
        }
        await this._fill();
      }
    }

    async _take(n) {
      while (this.buf.length < n) await this._fill();
      const out = this.buf.slice(0, n);
      this.buf = this.buf.subarray(n);
      return out;
    }

    async _ask(bytes) {
      await this.opened;
      await this.conn.write(bytes);
      const [status, type, length] = (await this._line()).split(' ');
      const body = await this._take(parseInt(length, 10));
      return { status: parseInt(status, 10), type, body };
    }

    close() {
      try { this.conn.close(); } catch (e) { /* closing a connection that is gone */ }
    }
  }

  // pollTarget is the snapshot a stream's path stands for, or null for a path with none.
  function pollTarget(path) {
    if (path.startsWith('/stream?')) return '/snapshot?' + path.slice('/stream?'.length);
    if (path === '/rooms/stream') return '/rooms';
    return null;
  }

  // stream stands for an EventSource of path: it asks for the snapshot path stands for every pollEvery
  // milliseconds through request(path), which resolves to an answer of ViewConn, and calls the view's
  // onopen, onmessage and onerror as an EventSource would. on holds what the page does besides:
  // firstData() at the first answer, showEarlier(total, count, more) when what the page holds of a room
  // changes, earlierBusy(busy) and earlierFailed() around a request for earlier turns, and room(es) for
  // the stream of a room, whose loadEarlier() asks for the turns before the oldest it holds.
  function stream(path, request, on) {
    const pollEvery = on.pollEvery || 3000;
    const target = pollTarget(path);
    const es = { onopen: null, onmessage: null, onerror: null, closed: false, close() { this.closed = true; clearTimeout(timer); } };
    let timer = null;
    let opened = false;
    let last = null;
    // A room's state is asked for with the hash of the one this page holds, and the daemon answers that
    // it is unchanged in a few bytes when it is, with only the age of the lists, which moves as the room
    // sits quiet (D-307). The page puts that age into the state it holds.
    //
    // The daemon sends the newest turns of a room and not all of them, and the turns before the oldest the
    // page holds when it asks (D-308). The page keeps every turn it has fetched, each with the place it
    // sorts in, and hands them to the room's drawing as one list. A newer page replaces the turns from its
    // first on, and an earlier page goes in front.
    const isRoom = target !== null && target.startsWith('/snapshot?');
    let state = null;
    let etag = '';
    let lastLists = '';
    let loaded = [];
    let more = false;
    let firstState = true;
    let noArrival = false;
    function composed() {
      const s = Object.assign({}, state, { events: loaded, noArrival: noArrival, atStart: !more });
      noArrival = false;
      return JSON.stringify(s);
    }
    function emit() {
      if (es.onmessage) es.onmessage({ data: composed() });
      if (on.showEarlier) on.showEarlier(state ? state.total : 0, loaded.length, more);
    }
    if (isRoom) {
      es.loadEarlier = async () => {
        if (!loaded.length) return;
        if (on.earlierBusy) on.earlierBusy(true);
        try {
          const first = loaded[0].o;
          const r = await request(target + '&before=' + encodeURIComponent(first));
          if (r.status !== 200) throw new Error('status ' + r.status);
          const page = JSON.parse(dec.decode(r.body));
          loaded = (page.events || []).filter((e) => e.o < first).concat(loaded);
          more = !!page.hasEarlier;
          noArrival = true;
          const y = window.scrollY;
          const h = document.documentElement.scrollHeight;
          emit();
          window.scrollTo(0, y + document.documentElement.scrollHeight - h);
        } catch (err) {
          if (on.earlierFailed) on.earlierFailed(err);
        } finally {
          if (on.earlierBusy) on.earlierBusy(false);
        }
      };
      if (on.room) on.room(es);
    }
    async function tick() {
      if (es.closed) return;
      try {
        const r = await request(isRoom && etag ? target + '&since=' + etag : target);
        if (r.status !== 200) throw new Error('status ' + r.status);
        if (es.closed) return;
        if (!opened) { opened = true; if (on.firstData) on.firstData(); if (es.onopen) es.onopen(); }
        const text = dec.decode(r.body);
        if (isRoom) {
          const got = JSON.parse(text);
          if (got.unchanged && state) {
            const lists = JSON.stringify(got.lists || null);
            if (lists !== lastLists) {
              lastLists = lists;
              if (got.lists) state.lists = got.lists; else delete state.lists;
              emit();
            }
          } else {
            state = got;
            etag = got.etag || '';
            lastLists = JSON.stringify(got.lists || null);
            const win = got.events || [];
            if (win.length) loaded = loaded.filter((e) => e.o < win[0].o).concat(win);
            else loaded = [];
            // The turns the page holds that no newer page carries follow what the room says of them: a
            // turn that appears nowhere goes, and one that does not count is marked.
            if (got.hidden && got.hidden.length) {
              const hidden = new Set(got.hidden);
              loaded = loaded.filter((e) => !hidden.has(e.eventId));
            }
            const marks = got.marks || {};
            loaded.forEach((e) => { if (marks[e.eventId]) e.marked = marks[e.eventId]; else delete e.marked; });
            if (firstState) { firstState = false; more = !!got.hasEarlier; }
            const whole = JSON.stringify(got);
            if (whole !== last) { last = whole; emit(); }
          }
        } else if (text !== last) {
          last = text;
          if (es.onmessage) es.onmessage({ data: text });
        }
        timer = setTimeout(tick, pollEvery);
      } catch (err) {
        if (es.closed) return;
        if (es.onerror) es.onerror(err);
      }
    }
    if (target === null) setTimeout(() => es.onerror && es.onerror(new Error('no such stream')), 0);
    else setTimeout(tick, 0);
    return es;
  }

  // showImages fetches each pasted image under root through request, since an <img> whose address is a
  // route of the daemon is one the browser cannot fetch, and shows it from the bytes.
  function showImages(root, request) {
    root.querySelectorAll('img[src^="/image/"]').forEach((img) => {
      const path = img.getAttribute('src');
      img.removeAttribute('src');
      request(path).then((r) => {
        if (r.status === 200) img.src = URL.createObjectURL(new Blob([r.body], { type: r.type || 'image/png' }));
      }).catch(() => {});
    });
  }

  // earlierButton is the button that asks for the turns before the oldest one shown. It sits above the
  // feed and not in it, since the room's drawing puts each turn at its own place among the feed's
  // children (D-308).
  function earlierButton(onClick) {
    const b = document.createElement('button');
    b.id = 'cogmerViewEarlier';
    b.type = 'button';
    b.style.cssText = 'display:none;margin:12px auto;padding:8px 14px;font:13px var(--body,system-ui);cursor:pointer';
    b.addEventListener('click', onClick);
    document.addEventListener('DOMContentLoaded', () => {
      const feed = document.getElementById('feed');
      if (feed && feed.parentNode) feed.parentNode.insertBefore(b, feed);
    });
    return {
      el: b,
      show(total, count, more) {
        b.style.display = more ? 'block' : 'none';
        if (more) b.textContent = 'Show earlier turns (' + Math.max(0, total - count) + ' not shown)';
      },
      busy(on) { b.disabled = on; },
      failed() { b.textContent = 'Could not load earlier turns. Tap to try again.'; },
    };
  }

  window.cogmerPoll = { ViewConn, pollTarget, stream, showImages, earlierButton };
})();
