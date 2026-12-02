// How a page of the user's view reads a room its own machine does not hold, from a machine of the
// user's that joined it (D-375, a user's page reads each ordinary room of theirs from a machine of
// theirs that holds it), shared by the daemon's own page (elsewhere-page.js) and a hosted user's page
// (web/hosted/hosted.js). The machine's side is cmd/cogmer/readelsewhere.go.
//
// The page dials the machine through the relay with the Noise handshake of D-341, asks its own
// machine to sign a request for that session, and opens the session with "read <request>". Its own
// machine signs and carries nothing of the room, since the session is sealed between the page and
// the machine it reads from.

import { connect, dialURL } from './relay-client.js';

const enc = new TextEncoder();
const dec = new TextDecoder();

function b64u(bytes) {
  let s = '';
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

// openElsewhere opens a read of room, an entry of the rooms list that another machine holds, with
// the first of the machines that joined it to answer. relay is where the page dials a machine, sign
// asks the page's own machine for a request and resolves to its answer, {request} or {error}, and
// ViewConn speaks the daemon's lines (poll.js). It resolves to the session and the machine read from,
// and rejects with each machine's reason when none answers.
export async function openElsewhere(room, { relay, sign, ViewConn = globalThis.cogmerPoll.ViewConn, WebSocketImpl }) {
  const reasons = [];
  for (const m of room.machines || []) {
    if (m.here) continue;
    let conn = null;
    try {
      conn = await connect(dialURL(relay, m.key), m.key, { WebSocketImpl });
      const signed = await sign({ room: room.roomId, machine: m.key, session: b64u(conn.handshakeHash) });
      if (!signed || signed.error || !signed.request) throw new Error((signed && signed.error) || 'this page\'s machine signed nothing');
      const vc = new ViewConn(conn, null);
      const r = await vc.ask(enc.encode('read ' + JSON.stringify(signed.request) + '\n'));
      if (r.status !== 200) throw new Error(dec.decode(r.body).trim() || 'refused');
      return { session: vc, machine: m };
    } catch (err) {
      if (conn) conn.close();
      reasons.push('your ' + m.name + ': ' + err.message);
    }
  }
  throw new Error(reasons.length ? reasons.join('; ') : 'no other machine of yours holds this room');
}

// elsewhereReader gives a request(path) for the room that answers as a ViewConn does, from a session
// opened when it is first needed and opened again after one fails, and request.close() ends it.
// opened(machine) is told which machine the room is read from each time a session opens.
export function elsewhereReader(room, opts) {
  let open = null;
  async function request(path) {
    if (!open) {
      open = openElsewhere(room, opts).then((s) => { if (opts.opened) opts.opened(s.machine); return s; });
      open.catch(() => { open = null; });
    }
    const s = await open;
    try {
      return await s.session.get(path);
    } catch (err) {
      s.session.close();
      open = null;
      throw err;
    }
  }
  request.close = () => {
    if (open) open.then((s) => s.session.close(), () => {});
    open = null;
  };
  return request;
}

// where is what the page says above a room it reads from another machine.
export function where(machine) {
  return 'This room is held on your ' + machine.name + ', and this page reads it from there. This machine keeps none of it.';
}
