# Relay spike

Material for the open item "A relay change would break addresses users already hold" in `docs/open.md`,
deleted with it. It asks whether a relay cogmer runs could give the page that reads a cloud session's room a
small client in place of tailcat's 27 MB browser build.

- `cmd/relay` joins a dialer's WebSocket to a machine's: a machine keeps a control connection at
  `/serve?key=K`, where K is its Ed25519 key in base64url, and signs the relay's challenge to register K;
  a dialer opens `/dial?key=K`, the relay tells the machine `dial <id>`, the machine opens
  `/accept?id=<id>`, and the relay copies messages both ways and reads none of them. It pings every
  connection, limits connections in all, from one address and to one key, and holds a dial that asks with
  `hold=1` while K is not registered. `/stats` gives its counts. Its tests cover the registration, the
  refusal, the limit for one address and the ping.
- `cmd/responder` stands in for a daemon: it registers its key, answers each dial with
  Noise_NK_25519_AESGCM_SHA256 under the key's X25519 form and then speaks D-301's lines, serving one
  sample room of 40 turns, 24,582 bytes. Its key file holds an Ed25519 seed, so a key file from the first
  spike, which held an X25519 key, is read as a different key.
- `cmd/loadgen` holds idle page connections through the relay and samples the relay's memory and CPU,
  for spike 2 (`../relay-spike2.md`).
- `noise` is the handshake in Go with the standard library, with a test that runs both ends and refuses a
  first message made for another key, and the conversion of an Ed25519 key to X25519 with its test.
- `relayclient` is a machine's registration in Go, and `standin` the stand-in daemon's side of a page's
  session.
- `../relay-design.md` holds the draft decisions for the build.
- `page/client.js` is the browser's side with WebCrypto and no library, about 5 KB, and `page/index.html`
  times the page's start, the relay connection, the handshake and the first data. The link's key is the
  machine's Ed25519 key, which the client converts to X25519.
  `node page/interop.test.mjs <relay> <key>` runs the client against a running relay and responder.

It is its own Go module, so the repository's `go test ./...` does not build it. Build it with
`go build ./cmd/...` here. On the droplet the relay runs on `127.0.0.1:8091` behind Caddy as
`relay.probe.cogmer.ai`, and the responder beside it, both from `~/relay-spike`, detached:

```sh
cd ~/relay-spike && setsid nohup ./relay -listen 127.0.0.1:8091 >> relay.log 2>&1 < /dev/null &
cd ~/relay-spike && setsid nohup ./responder -relay ws://127.0.0.1:8091 -key responder.key >> responder.log 2>&1 < /dev/null &
```

The page is `https://probe.cogmer.ai/relay/#key=<the responder's key>`, which `responder.log` prints. The
droplet runs the first spike's build, whose relay takes no registration, so running this one there means
replacing both programs and the page.
The responder runs on the same machine as the relay, so a run here measures the client's cost and not the
distance between a relay and a daemon.
