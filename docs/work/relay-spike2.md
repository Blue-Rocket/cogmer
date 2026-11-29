# Relay spike 2

Working material for the open item "A relay change would break addresses users already hold" in
`docs/open.md`, deleted with it. It records what the second spike showed: two cogmer machines syncing
through the relay with peer TLS inside it, a direct dial that falls back to the relay, and what the relay
costs for each idle page. Every run was local, on 2026-11-29, on the maintainer's development server: 4
vCPUs reported as DO-Regular, Linux 6.8.0-149 on x86_64, Go 1.27.3, from the branch `relay-spike2` off
`host-probes` at `9fac232`. Nothing ran on the droplet or in a cloud session.

## What was built

The relay in `docs/work/relay-spike/cmd/relay` registers a machine's Ed25519 key only when the machine signs the relay's
challenge with it, pings every connection every 30 seconds and closes one that does not answer within 15,
and limits connections in all, from one address, new connections from one address each second, dials to
one key at once and the size of a message. A dial that asks with `hold=1` is held while no machine has
registered the key, and any other is refused at once with 404. It has no byte limits, which Draft E of
`docs/work/relay-design.md` adds. Its tests in `docs/work/relay-spike/cmd/relay/main_test.go` cover a registration signed by another key, a
refused dial, the limit for one address and a dialer that answers no ping.

`cmd/cogmer/relayspike.go`, built only with `-tags relayspike`, registers a machine's key with the relay
named by `COGMER_RELAY_URL` as a `net.Listener`, and dials `cr://<key>` through the relay. The daemon's peer
TLS wraps that listener as it wraps the TCP one, and `clientFor` reaches the dialer through
`ParseEndpoint`, which now accepts any scheme the build registered a dialer for. The default build
registers the same two as before, so it behaves as it did. For the test, `cr://<key>@<host:port>` carries
a direct name in the address, where `docs/work/relay-design.md` puts it in the machine's signed record. The dialer dials
the name first and, after `relayFallbackAfter` (1 second) with no connection, the relay as well, and keeps
the first to connect.

The page's client in `docs/work/relay-spike/page/client.js` and the stand-in daemon now take the machine's Ed25519 key and use
its X25519 form for the Noise handshake, so a machine has one key.

## What was seen

`go test -tags relayspike -run 'Relay|DirectName|ThroughTheRelay' ./cmd/cogmer` passed its four spike
tests. Two in-process daemons, each with its own state directory, identity and store, served their peer
routes over TLS on their relay listeners, and each pulled the other's turn at its `cr://` address through
the relay process, converging on the same two events in the same order. A machine that registered its own
key, dialed with the pin set to another machine's key, completed no handshake. A machine with a direct
name was reached there and not through the relay. A direct name that never answered fell back to the
relay in 1.005s, one refused at once fell back in 6ms, and the dial after a fallback went to the relay at
once.

`node docs/work/relay-spike/page/interop.test.mjs` read the sample room through the relay with the machine named by its Ed25519
key, so the JavaScript and Go conversions to X25519 agree. With the page dialing before the machine
registered, the relay held it and sent `waiting`, and the handshake completed 0.65s later, when the
machine registered.

`docs/work/relay-spike/cmd/loadgen` held idle pages through a fresh relay process for each run and read the relay's VmRSS and CPU
time from `/proc` every 10 seconds for 600 seconds. A relayed page completed its handshake and one request
and then idled, so the relay held two WebSockets for it; a held page dialed a key no machine had
registered. Each run checked the relay's counts before sampling and at every sample, and at the end every
relayed page answered a request and every held page completed its handshake when the machine registered.
No page was lost in any run. The relay held 7.8 to 8.0MB before any connection. Each run's samples are
in `docs/work/relay-spike/spike2-results.jsonl`, one line a run.

| mode | pages | RSS above the start after 600s | for each page | CPU seconds an hour | for each page |
|---|---|---|---|---|---|
| relayed | 1 | 1.78MB | | 0.36 | 0.36 |
| relayed | 100 | 12.4MB | 124KB | 4.92 | 0.049 |
| relayed | 1,000 | 98.8MB | 98.8KB | 29.3 | 0.029 |
| held | 1 | 1.16MB | | 0.24 | 0.24 |
| held | 100 | 7.4MB | 74KB | 1.68 | 0.017 |
| held | 1,000 | 51.1MB | 51.1KB | 12.0 | 0.012 |

The memory rose for about three minutes after the pages connected, while the first pings ran, and then
stayed within 1.2MB: at 1,000 relayed pages from 87.7MB at 10s to 105.6MB at 190s and 106.8MB at 550s, and
at 1,000 held pages from 47.8MB to 58.8MB at 190s and 58.9MB at 550s. With one page, the cost is the
relay's own first allocations, so no figure for each page is given. 1,000 pages connected in 1.03s
relayed and 0.29s held.

## What it does not show

The relay spoke plain WebSocket on loopback, with no TLS, so neither the memory nor the CPU of TLS for each
connection is counted; in front of the relay, a proxy that ends TLS would hold that cost instead. The
pages and the machine ran on the same server as the relay, which measured only the relay process. Nothing
was carried while the pages idled except the relay's pings, so the CPU of relaying turns is not measured,
and the cost of a page that reconnects every 30 to 60 seconds, the other answer to Draft G of
`docs/work/relay-design.md`, was not measured. The two daemons that synced ran in one test process, not as two `cogmer
daemon` processes, since the default build's `runDaemon` was left unchanged.
