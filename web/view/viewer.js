// The static page that reads a cloud session's room (D-302). It runs before the view's own script,
// defines the cogmerView object that script looks for, and fills it with what a browser can do:
// dial the daemon through the relay with tailcat's WebAssembly build, and speak the port's lines over
// the connection that gives with the ViewConn and the polling of poll.js, which runs before it.
(function () {
  'use strict';
  const { ViewConn, showImages: showImagesBy } = window.cogmerPoll;

  // ---- the browser -------------------------------------------------------------------------------

  const DERP_MAP = 'https://tailcat.dev/derpmap.json';
  const VIEW_PORT = 4784;
  const DIAL_WITHIN = 15000;
  const REQUEST_WITHIN = 10000;
  const POLL_EVERY = 3000;

  const params = new URLSearchParams(location.hash.slice(1));
  const addr = params.get('a');
  const token = params.get('k');
  const room = params.get('r') || '';

  const banner = document.createElement('div');
  banner.id = 'cogmerViewBanner';
  banner.style.cssText = 'position:fixed;top:0;left:0;right:0;z-index:9;padding:.5em 1em;background:#fff3cd;color:#664d03;font:14px system-ui;text-align:center';
  banner.hidden = true;
  document.addEventListener('DOMContentLoaded', () => {
    document.body.appendChild(banner);
    const exp = document.getElementById('export');
    if (exp) exp.hidden = true;
  });
  const detailLine = document.createElement('div');
  detailLine.style.cssText = 'font-size:11px;opacity:.75;margin-top:.2em';
  banner.appendChild(document.createElement('span'));
  banner.appendChild(detailLine);
  const bannerText = banner.firstChild;
  const started = performance.now();
  const trail = [];
  // detail adds a line to what the page says about what it is doing, with the time since it loaded, so
  // that a user whose page does not connect can say where it stopped.
  function detail(text) {
    trail.push(((performance.now() - started) / 1000).toFixed(1) + 's ' + text);
    detailLine.textContent = trail.slice(-4).join(' \u00b7 ') + ' \u00b7 ' + navigator.userAgent.replace(/^Mozilla\/5\.0 /, '').slice(0, 70);
  }
  function say(text) {
    bannerText.textContent = text || '';
    banner.hidden = !text;
  }

  // The banner goes when the page connects, and with it the times, so the steps stay in a dim line at the
  // foot of the page once the room has drawn, which a tap hides. A user timing a first draw on a phone
  // reads it there.
  const timing = document.createElement('div');
  timing.id = 'cogmerViewTiming';
  timing.style.cssText = 'position:fixed;right:8px;bottom:6px;z-index:8;max-width:92vw;font:11px system-ui;opacity:.6;text-align:right';
  timing.hidden = true;
  timing.addEventListener('click', () => { timing.hidden = true; });
  document.addEventListener('DOMContentLoaded', () => document.body.appendChild(timing));
  function showTiming() {
    timing.textContent = trail.join(' · ');
    timing.hidden = false;
  }

  // The button that asks for the turns before the oldest one shown (D-308).
  let roomStream = null;
  const earlier = window.cogmerPoll.earlierButton(() => { if (roomStream && roomStream.loadEarlier) roomStream.loadEarlier(); });

  let ready;
  let http = null;
  let dialAttempt = null;
  let dataSeen = false;
  let asleep = false;

  function loadModule() {
    if (ready) return ready;
    ready = new Promise((resolve, reject) => {
      window.onTailcatReady = () => { detail('module ready'); resolve(); };
      const go = new Go();
      fetch('main.wasm')
        .then((r) => { detail('module fetched'); return WebAssembly.instantiateStreaming(r, go.importObject); })
        .then((r) => go.run(r.instance))
        .catch(reject);
    });
    return ready;
  }

  // startDial dials the daemon, once at a time: the module gives up on its own only after a minute, so
  // the dial in flight is kept until it settles and every caller waits on it. When it succeeds, whenever
  // that is, the connection is kept and the banner goes.
  function startDial() {
    if (!dialAttempt) {
      detail('dialing');
      dialAttempt = tailcatDial({ addr, port: VIEW_PORT, derpMapURL: DERP_MAP })
        .then((conn) => {
          detail('connected');
          http = new ViewConn(conn, token);
          asleep = false;
          say('');
          return http;
        }, (err) => {
          detail('dial failed: ' + err);
          throw err;
        })
        .finally(() => { dialAttempt = null; });
    }
    return dialAttempt;
  }

  // connect gives the connection, dialing if there is none. It says the session is asleep when the dial
  // takes longer than DIAL_WITHIN, and keeps saying so, since every later try finds the same dial, until
  // a dial succeeds.
  function connect() {
    if (http) return Promise.resolve(http);
    if (!addr || !token) return Promise.reject(new Error('this page needs the link from your Claude session'));
    if (!asleep) say('Loading the viewer… the first time this opens on a phone it can take 20 seconds.');
    return loadModule().then(() => {
      if (!asleep) say('Connecting to your session…');
      const limit = new Promise((_, reject) => setTimeout(() => reject(new Error('asleep')), DIAL_WITHIN));
      return Promise.race([startDial(), limit]).catch((err) => {
        if (err.message === 'asleep') {
          asleep = true;
          say('Still connecting to your session. If it is asleep, send a message in its Claude task to wake it; this page keeps trying.');
        } else {
          asleep = true;
          say('Could not reach your session (' + err + '). If it is asleep, send a message in its Claude task to wake it; this page keeps trying.');
        }
        throw err;
      });
    });
  }

  // withTimeout gives a request on a connection that is open a limit of its own. A sleeping session
  // answers nothing and closes nothing, so without it a read waits for ever and the page keeps saying it
  // is live.
  function withTimeout(promise) {
    let timer;
    const limit = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error('the session did not answer')), REQUEST_WITHIN);
    });
    return Promise.race([promise, limit]).finally(() => clearTimeout(timer));
  }

  function request(path) {
    return connect().then((h) => withTimeout(h.get(path))).catch((err) => {
      if (http) { http.close(); http = null; }
      throw err;
    });
  }

  function stream(path) {
    return window.cogmerPoll.stream(path, request, {
      pollEvery: POLL_EVERY,
      firstData() { if (!dataSeen) { dataSeen = true; detail('first data'); showTiming(); } },
      showEarlier: earlier.show,
      earlierBusy: earlier.busy,
      earlierFailed: earlier.failed,
      room(es) { roomStream = es; },
    });
  }

  // A pasted image is an <img> whose address is a route of the daemon, which the browser cannot fetch,
  // so each is fetched through the connection and shown from the bytes.
  const showImages = (root) => showImagesBy(root, request);
  document.addEventListener('DOMContentLoaded', () => {
    const feed = document.getElementById('feed');
    if (feed) new MutationObserver(() => showImages(feed)).observe(feed, { childList: true, subtree: true });
  });

  window.addEventListener('hashchange', () => location.reload());

  // A browser on a phone or a tablet freezes a page that is not shown, and the connections it held are
  // dead when the page is shown again, so a page that has been hidden for a while starts again, and so
  // does one that the browser restores from its cache of pages.
  const RELOAD_AFTER_HIDDEN = 15000;
  let hiddenAt = null;
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) {
      hiddenAt = Date.now();
      return;
    }
    if (hiddenAt !== null && Date.now() - hiddenAt > RELOAD_AFTER_HIDDEN) location.reload();
    hiddenAt = null;
  });
  window.addEventListener('pageshow', (ev) => { if (ev.persisted) location.reload(); });

  window.cogmerView = {
    room,
    stream,
    roomHref(name) {
      const p = new URLSearchParams({ a: addr, k: token, r: name });
      return location.pathname + '#' + p.toString();
    },
  };

  if (!addr || !token) {
    document.addEventListener('DOMContentLoaded', () => say('Open this page from the link a /cogmer: command gives in your Claude session.'));
  }
})();
