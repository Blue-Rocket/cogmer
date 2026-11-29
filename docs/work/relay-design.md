# Draft decisions for cogmer's relay

Working material for the open item "A relay change would break addresses users already hold" in
`docs/open.md`, deleted with it. Each draft below follows the decision template, with its field names in plain text since working
material bolds none, and becomes an entry in `docs/decisions/` when the build starts, with its number
then. The evidence each cites is in
`docs/work/relay-spike2.md` until a commit records it. The last two sections list the decisions and
sections of the specification the build reverses or rewrites, and the questions still open.

A sleeping hosted machine is woken by a request of its own, which the user chose on 2026-11-29: a sender
posts an empty request to `wake.cogmer.ai/<machine>` before it nudges, and the nudge is then sent again as
D-306 (a machine nudges the machines it shares a room with when it writes an event) has it. Nothing in the
relay wakes a machine, every request to a machine goes on the one connection D-303 (a machine keeps one
connection to each address it polls) keeps, and no machine has a waking name of its own.

## Draft A: a machine's address is its machine key, and cogmer's relay serves it unless the address names another

Date: 2026-11-29 · Status: not built · Areas: transport, identity

Decision. A machine's address is `cr://<key>`, where the key is the machine's Ed25519 key in
base64url, the key it signs with and its TLS certificate carries (D-101, peer connections are TLS pinned
to a key this machine has recorded), and it is reached through the relay network cogmer runs at
`relay.cogmer.ai`. An address `cr://<key>@<host>` names another relay, for a user who runs their own. No
address names a server of cogmer's, so cogmer can move, add or replace relay servers and nothing a user
holds changes, and an address is the same at every start, on every network and after every update.

Rejected.
- *A region number and a relay map that cogmer serves.* Every address would still name a region, so
  retiring a region would break the addresses that name it.
- *Keys only, with a lookup of which relay holds a key now, in DNS or a service.* The service learns who
  looks for whom, and a relay network that finds a key itself needs no such service.
- *A key of the machine's own for the relay, apart from the machine key.* It would have to be certified
  and carried in every record that names the machine, where the machine key is already.

Limits. An address with no relay depends on the one relay network cogmer runs. A machine that cogmer's
relay cannot reach, or a user who would rather not use it, still has a TCP address and
`COGMER_PEER_ENDPOINT`, and §4 (networking) requires no provider. Because the address is the machine key,
a machine can be dialed through cogmer's relay by anyone who knows its key, which every colleague does.

## Draft B: a machine registers its key with the relay by signing the relay's challenge, and the relay asks nothing else

Date: 2026-11-29 · Status: not built · Areas: transport, trust

Decision. A daemon keeps one WebSocket open to `relay.cogmer.ai/serve?key=<key>`. The relay sends a
challenge of 32 random bytes, the daemon signs `cogmer-relay-register-v1`, the relay's host and the
challenge, each on a line, with its machine key, and the relay registers the key only when the signature
verifies, so no one can take a machine's dials without its private key. A later registration of a key
replaces the earlier one. The relay asks for no certificate chain, so it learns a machine key and never
the user it belongs to or which machines share a user. The relay pings each connection every 30 seconds
and closes one that does not answer within 15, and the daemon registers again after 1 second, doubling to
30 seconds, while it cannot. A refused or failed registration is logged at a slow repeat, and the
self-check (D-196, an overlay address is reachable when a connection from outside gets through it) dials
the machine's own key through the relay.

Rejected.
- *Registering a key without proof.* The relay would hand a colleague's polls to whoever registered the
  key last. The TLS pin stops the impostor reading them, but the machine's colleagues could not reach it.
- *Requiring the machine's certificate chain at registration.* The relay could refuse keys that no cogmer
  user certifies, and it would learn every machine's user and which machines are one user's, which is the
  one thing about a user that the address does not already tell it.

Limits. Anyone can register any key they generate, so the limits of Draft E are what stop the relay
being used as a pipe by programs other than cogmer.

## Draft C: a dialer reaches a machine through the relay by its key, and first at a public name when the machine's signed record names one

Date: 2026-11-29 · Status: not built · Areas: transport, sync

Decision. A dialer opens `relay.cogmer.ai/dial?key=<key>&proto=tls1`. The relay sends the registered
machine `dial <id> tls1` on its connection, with 128 random bits as the identifier, the machine opens
`/accept?id=<id>`, and the relay copies binary messages between the two WebSockets and reads none of them.
Peer TLS pinned to the machine's key (D-101) runs inside them as it runs over TCP, and the daemon serves
the same routes on them through the same `tls.NewListener`. A dial to a key no machine has registered is
refused at once with 404. A machine with a public name, which a hosted machine's signed record carries, is
dialed at that name on port 443 first, and when no connection is made within about a second the relay is
dialed as well and the first to connect is kept. The dialer remembers which worked for each machine, a
daemon with its kept connection (D-303, a machine keeps one connection to each address it polls) and a
page in its storage, and after falling back it dials the relay at once for ten minutes, or until the
network changes, before trying the name again. A machine with a public name registers with the relay as
well, for dialers whose path to the name is refused. In the spike, a name that never answered fell back to
the relay in 1.005s and one refused at once in 6ms (`docs/work/relay-spike2.md`).

Rejected.
- *A direct path between two computers found by hole punching, as the overlay finds one.* It needs a
  second protocol and a userspace network stack in every daemon, and a user's traffic of a few megabytes
  an hour gains little from it.
- *Multiplexing dials over the machine's registration connection.* It would save the machine's second
  WebSocket for each relayed connection, about 48KB of relay memory, and a round trip when a
  connection opens, and it needs flow control for each stream, which the separate WebSocket gets from TCP.
- *Holding a machine's dial until the machine registers.* A colleague's poll would wait on a stopped
  machine, and polls arrive every 20 to 60 seconds (D-305, an address is polled less often while its rooms
  are quiet), so held polls would pile up.

Limits. Two computers on one network meet through the relay unless another candidate, a TCP address
or local discovery (D-138, local discovery locates a room and never admits anyone), gives them a direct
one. Opening a relayed connection takes one round trip more than a direct one, for the relay's word to the
machine and the machine's new WebSocket.

## Draft D: the relay sees which network addresses connect to which machine keys, and when and how much, and nothing inside

Date: 2026-11-29 · Status: not built · Areas: transport, trust

Decision. The relay is cogmer's, and `plugin/README.md` tells a user what it sees. For each machine
registered, it sees the machine key, the machine's network address and when it is connected. For each
dial, it sees the dialer's network address, the key dialed, whether the dialer is a page or a machine, when
and for how long, and how many bytes pass each way. It does not see who the dialer is, since a machine's
certificate travels inside TLS 1.3 and a page holds no key, nor any room, user or turn. The relay keeps no
log of connections, which is a promise a user cannot check in the code and is stated in the account of
what the hosting service keeps. It benefits the user, as D-115 (a centralized component must trace to a
disclosed tradeoff that benefits the person) asks: two people behind routers or in sandboxes reach each
other, an organization owner allows two names, `cogmer.ai` and `*.cogmer.ai`, for everything cogmer
reaches, and the page that reads a room loads a client of about 5KB in place of a 27MB module.

Rejected.
- *Tailcat's free relays beside cogmer's.* Every address would still name a relay cogmer does not run,
  and an owner would allow five more hosts.

Limits. A recording of relayed traffic is protected by TLS and Noise on elliptic curves only, so not
against a later quantum computer.

## Draft E: the relay limits connections, new connections, dials to one key, message size and bytes

Date: 2026-11-29 · Status: not built · Areas: transport

Decision. The relay limits the connections it holds in all, the connections from one network address
to 64, new connections from one address to 5 a second with bursts of 40, dials relayed or held for one key
at once to 256, and a message to 1MiB, and it closes a connection that answers no ping. It also limits the
bytes a relayed connection carries to 256KB a second with bursts of 8MB, which carries an image in a few
seconds, and the bytes one key carries to 2GB a day, both set well above cogmer's own traffic: a hosted user sent 2.89MB an hour with a turn a
minute in each room on 2026-11-27 (`docs/work/hosting-fitness-runs-2026-11-27.md`). Anyone can register a
key and dial it, so the byte limits are what keep the relay from carrying other programs' traffic at
cogmer's cost. Behind a load balancer the relay reads the dialer's address from the PROXY protocol header.

Limits. A limit for each address counts a whole office behind one router, or every cloud task leaving
through one proxy, as one address, so the limits are set from what such an address does and raised when a
refusal is seen.

## Draft F: a page uses the same relay and dial, with a Noise handshake to the machine key's X25519 form

Date: 2026-11-29 · Status: not built · Areas: transport, view, trust

Decision. A page opens `relay.cogmer.ai/dial?key=<key>&proto=noise1`, and the machine answers the
dial on the listener that serves the page. The page and the machine run Noise_NK_25519_AESGCM_SHA256, in
which the page knows the machine's static key from its link and holds none of its own, and then exchange
D-301's lines (D-301, a cloud session's daemon serves its room in lines, with a token made from the cloud
key), so the token, or a hosted page's sign-in, still decides who reads the room. The static key is the
X25519 form of the machine key: the private scalar is the first half of SHA-512 of the Ed25519 seed, and
the public key is the Montgomery form of the Edwards point, which the page computes from the link's key in
about 15 lines of JavaScript. One key serves as the address, the TLS pin and the page's handshake, and the
JavaScript and Go conversions agreed on 2026-11-29 (`docs/work/relay-spike2.md`). The client is WebCrypto with no library,
about 5KB. The `proto` field names the protocol and its version, so a later protocol is added beside it.

Rejected.
- *A second key for the page's handshake, carried in the machine's signed record.* The page would need the
  record before it could connect, and the record would need a field and a check of its own.
- *TLS in the page over the relayed WebSocket.* The page would carry a TLS implementation, which is more
  code in the browser than Noise is.
- *Telling a page from a machine by its first message.* A Noise first message is 48 bytes and a TLS
  ClientHello is longer, which would work, but nothing would name a version.

Limits. The same Ed25519 key signs and, in its X25519 form, answers a Diffie-Hellman handshake. This
is the use libsodium's conversion functions are for, and no published attack combines the two uses, but
the conversion needs review before release. A page's dial tells the relay that a page is reading.

## Draft G: what the relay does with a page's dial while the machine is not registered

Date: 2026-11-29 · Status: not built · Areas: transport, view, hosting

Decision. This draft is the first question below, written for each answer.

If the relay holds: a page's dial asks to be held with `hold=1`, and while no machine has registered the
key the relay sends the page the text message `waiting` and keeps its WebSocket open, pinging it as any
other, for up to an hour. When the machine registers, the relay passes the dial to it at once and the
handshake the page sent goes through, so an open page shows a turn as soon as its machine has woken and
registered. Holding a page cost the relay 51KB of memory and 0.012 CPU seconds an hour each, at
1,000 pages held at once, before TLS (`docs/work/relay-spike2.md`). A machine's dials are never held.

If the relay refuses: a dial to a key no machine has registered gets 404 at once, as the proxy in front of
hosted machines refuses a page while its machine is stopped, and the page connects again every 30 to 60
seconds while it is shown. An open page shows a turn written while its machine slept up to a minute after
the machine wakes, and the relay holds nothing for a page whose machine is stopped.

## Draft H: addresses move to the relay in three releases, and a machine's relay address is derived from its key

Date: 2026-11-29 · Status: not built · Areas: transport, sync, release

Decision. Because an address is the machine key (Draft A), a daemon can dial any machine whose key it
holds at `cr://<key>` without being told, and the move needs no message between machines.

1. The first release registers with the relay and keeps the overlay listening, and goes on advertising its
   overlay address in sync requests, pairing strings and invitations. It dials each machine it knows at
   `cr://<machine key>` first and at the stored overlay address when the relay answers 404, which is what
   a machine on an older version gets, and remembers which worked as Draft C has it.
2. A later release advertises `cr://<key>` and keeps the overlay listening, for colleagues who have not
   updated.
3. A last release drops the overlay. At its first start it rewrites every stored overlay address to
   `cr://<machine key>`, since each address belongs to one machine whose key is the row's (D-103, an
   address belongs to a machine and is stored in one place), and a pairing string carries
   `<user key>@cr://<machine key>`.

The first release cannot advertise the new form, because a daemon on an older version records any address
a sync request carries and polls it, so it would replace a colleague's overlay address that works with one
it cannot dial (`RecordMachineAddress` in `cmd/cogmer/membership.go`, read on 2026-11-29).

Limits. After the last release, a colleague still on a version before the first cannot reach this
machine and is not reached by it. A pairing string or invitation from before the second release that was
never used fails after the last, since a colleague's pairing string names the user's key and not the
machine's (`pairingString` in `cmd/cogmer/main.go` is given `Identity.Peer`, which is the user's key once the
user identity is made, read on 2026-11-29). The time between releases is the second question
below.

## What the build reverses or rewrites

- D-068 (tailcat is the cross-network transport, behind our own dialer) is reversed, and its replacing
  entry is Draft C, whose rejection of hole punching carries the reason.
- D-062 (tailcat's own client allowlist is not used, so admission has one authority) is withdrawn with the
  overlay, and Draft B states that the relay admits any key that proves itself.
- D-187 (the overlay's relay region is chosen once and stored with the node key) is withdrawn, replaced by
  Draft A.
- D-104 (the overlay address holds no secret and is the same at every start) is rewritten to Draft A's
  address, which holds no secret since it is a public key, and loses its pre-shared key.
- D-192 (the public relay is an accepted dependency, and `plugin/README.md` discloses it) is rewritten to
  Draft D, and `plugin/README.md` with it.
- D-157 (the overlay listener admits any dialer) is rewritten to the relay listener.
- D-196 (an overlay address is reachable when a connection from outside gets through it) and D-197 (the
  daemon asks itself whether it can be reached) are rewritten so that being attached is being registered
  and the check dials the machine's own key through the relay.
- D-210 (the daemon says where a connection to a peer fails) is rewritten, since its three pings are the
  overlay's.
- D-217 (a cloud session's daemon carries its relay connection as a WebSocket) is withdrawn: every daemon
  reaches the relay by WebSocket, which needs no Tailscale debug setting and no `ts_debug_websockets` tag
  in `scripts/release.sh`, so the reason its rejection of WebSocket everywhere gave no longer holds.
- D-301 (a cloud session's daemon serves its room on a second overlay port) is rewritten to Draft F's
  dial, and D-302 (a cloud session's room is read on a static page) loses tailcat's browser build.
- D-288 (a Cowork cloud session that holds a cloud value starts the daemon), whose limits have the daemon
  reach a colleague only where the sandbox may reach the relay's hosts, and D-306 (a machine nudges the
  machines it shares a room with when it writes an event), whose limits have a cloud session nudge over
  its relay connection, have their limits rewritten to cogmer's relay.
- D-019 (no network provider is required) and D-091 (identity is advertised and location is discovered)
  are rewritten, since the order of attempts loses internet peer-to-peer except at a public name, and an
  address that names a node is the machine key.
- §4 (networking) changes in the commit that builds this: "Preference order" loses internet peer-to-peer
  between computers, and "What kind of address it is" describes an address that is a machine key and a
  relay network rather than node keys and a relay.

## Questions still open

These change what users see or the architecture.

1. Does the relay hold a page's dial while its machine is not registered, or refuse it (Draft G)? Holding
   shows an open page a turn as soon as its machine wakes and costs the relay 51KB and 0.012 CPU
   seconds an hour for each page held, before TLS, which at 1,000 pages is 51MB and 12 CPU seconds an hour. Refusing costs nothing while the machine sleeps,
   matches what the proxy in front of hosted machines does, and shows the turn up to a minute later.
2. How long do the three releases of Draft H take? A colleague who has not updated by the last loses
   their connection to everyone who has, and nothing counts how many daemons run an older version.
3. Should the relay refuse keys that no cogmer user certifies (Draft B)? It would let the relay turn away
   traffic that is not cogmer's, at the cost of learning every machine's user. The draft says no, and
   relies on byte limits instead.

These are decided in the drafts and are small enough to change later: the X25519 form of the machine key
for the page (Draft F), a WebSocket for each relayed connection rather than multiplexing (Draft C), a
`proto` field in the dial, the ping interval of 30 seconds, and the limits' numbers. One more waits on
growth rather than on a choice: a relay network of several servers has to find which server holds a key,
either by each machine registering with every server in the network or by the servers sharing a table of
keys, and one server holds tens of thousands of idle pages before that matters: 1,000 relayed pages held
98.8MB and took 29.3 CPU seconds an hour, before TLS (`docs/work/relay-spike2.md`).
