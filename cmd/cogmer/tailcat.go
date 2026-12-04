package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"tailscale.com/tailcfg"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/types/key"
	"tailscale.com/wgengine/filter"
)

// Reaching a peer on another network (§4).
//
// Two people working from home are behind two routers and neither can bind an
// address the other can reach. An SSH tunnel works around it only by a person
// performing NAT traversal by hand, which for a pair who pair daily is the product
// failing at its first step (D-068).
//
// Tailcat is Tailscale's data plane -- WireGuard, hole punching, DERP -- with no
// control plane, no account and no tailnet. A peer publishes an address, the other
// dials it, DERP carries the introduction, and the path upgrades to direct UDP
// when it can.
//
// **Connectivity is near-certain and directness is not.** Any router permits
// outbound connections, which is what a relay needs, so the floor is a working
// path with relay latency added. What is uncertain is how often the upgrade to
// direct succeeds through consumer routers, and that is a question about latency
// rather than correctness. For turns of about a kilobyte it is unlikely to matter.
//
// It sits UNDER everything and decides nothing (D-019, D-068). A tailcat
// connection reaches the door. A signed request (D-044), the guest list (D-045)
// and a person's verification (D-054) decide whether anyone comes in -- unchanged,
// and applied to this connection exactly as to a TCP one, because both arrive at
// the same handler through the same listener interface.
//
// Two identities, two jobs, never to be conflated: tailcat holds a WireGuard key
// for its tunnel, and a peerId is an Ed25519 key that signs events and is what two
// people compare two words against (D-042).
//
// Confined to this file on purpose. Tailcat promises no API stability -- "the Go
// API, CLI flags and output, and wire format may all change" -- so what that buys
// is that a breaking change has one place to land.

// tailcatPort is the port inside the tunnel. It is not an address on any machine
// and never leaves one, so a fixed number is fine and one fewer thing to publish.
const tailcatPort = 4783

const tailcatRegionFile = "tailcat-region.json"

// A cloud session carries its relay connection as a WebSocket (D-217).
//
// A Claude Code cloud session sends everything through an HTTPS proxy that passes
// ordinary requests and breaks the relay's own protocol upgrade. From one, the relay
// map and the relay hosts answered and a tunnel timed out, and the same tunnel carried
// as a WebSocket reached a daemon on another machine (e415f1d). Tailscale's relay
// client offers WebSocket behind the ts_debug_websockets build tag, which
// scripts/release.sh sets, and behind this variable, which is read at each connection
// and so is set here, before any is made. Outside a cloud session nothing changes, and
// a value the user set is left alone.
const relayWebSocketVar = "TS_DEBUG_DERP_WS_CLIENT"

func init() { relayAsWebSocketInCloud(os.Getenv, os.Setenv) }

// relayAsWebSocketInCloud sets relayWebSocketVar in a cloud session where nothing has
// set it, and reports whether it did.
func relayAsWebSocketInCloud(getenv func(string) string, setenv func(string, string) error) bool {
	if getenv("CLAUDE_CODE_REMOTE") != "true" || getenv(relayWebSocketVar) != "" {
		return false
	}
	return setenv(relayWebSocketVar, "1") == nil
}

// relayMode says how the relay connection is carried, for the daemon's log, so that a
// cloud session's log shows whether the switch above took effect.
func relayMode() string {
	if v := os.Getenv(relayWebSocketVar); v != "" {
		return fmt.Sprintf("as a WebSocket (%s=%s; it takes effect only in a build with the ts_debug_websockets tag)", relayWebSocketVar, v)
	}
	return "as the relay's own protocol"
}

const tailcatKeyFile = "tailcat.key"

// tailcatEnabled reports whether to offer a tailcat endpoint. On unless refused:
// the case it serves is the one that exists, and a peer that does not need it
// pays for a listener nobody dials.
func tailcatEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("COGMER_TAILCAT")), "off")
}

func init() { RegisterDialer(schemeTailcat, &tailcatDialer{}) }

// tailcatDialer keeps one client per peer, for as long as the daemon runs.
//
// A client is not a connection. Constructing one starts a userspace WireGuard
// stack, probes the network, chooses a DERP region and completes a handshake --
// seconds of work. Doing that per dial made every sync round pay first-contact
// cost, which at a one-second poll meant it never finished paying: the first
// attempt was still handshaking when the next began. Observed as every sync
// timing out while the peer was plainly reachable.
//
// Cached, the cost is paid once and subsequent dials ride the established tunnel.
type tailcatDialer struct {
	mu      sync.Mutex
	clients map[string]*tailcat.Client
}

func (d *tailcatDialer) clientFor(addr string) *tailcat.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.clients == nil {
		d.clients = map[string]*tailcat.Client{}
	}
	if c, ok := d.clients[addr]; ok {
		return c
	}
	c := newRelayClient(addr)
	d.clients[addr] = c
	return c
}

func (d *tailcatDialer) Dial(ctx context.Context, e Endpoint) (net.Conn, error) {
	conn, err := d.clientFor(e.Value).DialTCPPort(ctx, tailcatPort)
	if err != nil {
		return nil, fmt.Errorf("tailcat: %w", err)
	}
	return conn, nil
}

// loadTailcatKey keeps the tunnel key across restarts, so that a peer's published
// address stays the one others recorded.
//
// Separate from identity.key, which holds the peer identity. A single file for
// both would invite treating them as one thing, and they are not: losing this one
// costs a stale endpoint, and losing that one costs the identity every event was
// signed with.
func loadTailcatKey() (key.NodePrivate, error) {
	path := filepath.Join(homeDir(), tailcatKeyFile)
	if b, err := os.ReadFile(path); err == nil {
		var k key.NodePrivate
		if err := k.UnmarshalText([]byte(strings.TrimSpace(string(b)))); err == nil {
			return k, nil
		}
		// Unreadable rather than absent. Minting a new one changes the published
		// address, which is recoverable, where refusing to start is not.
	}

	k := tailcat.NewPrivateKey().Private
	text, err := k.MarshalText()
	if err != nil {
		return k, err
	}
	if err := ensureStateDir(); err != nil {
		return k, err
	}
	// 0600, like identity.key: holding it is holding the tunnel.
	if err := os.WriteFile(path, append(text, '\n'), 0o600); err != nil {
		return k, err
	}
	return k, nil
}

type tailcatAddr string

func (a tailcatAddr) Network() string { return schemeTailcat }
func (a tailcatAddr) String() string  { return string(a) }

// StartTailcat begins listening and returns the endpoint to advertise.
func StartTailcat() (net.Listener, string, *tailcat.Server, error) {
	k, err := loadTailcatKey()
	if err != nil {
		return nil, "", nil, err
	}
	l := &connListener{conns: make(chan net.Conn), closed: make(chan struct{})}
	region, rerr := loadTailcatRegion()
	if rerr != nil {
		return nil, "", nil, rerr
	}
	s := &tailcat.Server{
		Key:    k,
		Region: region,
		// No pre-shared key, so the published address contains no secret and is
		// identical on every start (D-104). With one, the library mints a fresh
		// key at each Start and the address changes, which silently invalidates
		// every pairing string and invitation this machine has issued.
		DisablePresharedKey: true,
		// Any dialer may open a tunnel, because a dialer's key is generated at its
		// first use and no colleague's pairing string can carry it. The TLS pin
		// refuses a key this machine has not recorded before a request is read
		// (D-157), so a stranger gets as far as the handshake and no further.
		// Silenced: tailcat narrates its startup at a volume suited to a CLI, and
		// this is a daemon whose log a person reads to learn about peers.
		Logf: func(string, ...any) {},
		// Two gates, because they fail differently and the difference matters when
		// something is wrong. The packet filter drops without a reply, so a client
		// dialing anything else times out; OnTCP returning nil sends a reset, which
		// says "not here" promptly.
		ServedTCPPorts: []filter.PortRange{{First: tailcatPort, Last: tailcatPort}},
		OnTCP: func(port uint16) func(net.Conn) {
			if port != tailcatPort {
				return nil
			}
			return func(c net.Conn) {
				select {
				case l.conns <- c:
				case <-l.closed:
					c.Close()
				}
			}
		},
	}
	if err := s.Start(); err != nil {
		return nil, "", nil, err
	}
	addr := string(s.TailcatAddr())
	if addr == "" {
		s.Close()
		return nil, "", nil, errors.New("tailcat started but published no address")
	}
	l.addr = tailcatAddr(addr)
	return l, Endpoint{Scheme: schemeTailcat, Value: addr}.String(), s, nil
}

// loadTailcatRegion pins the relay this node publishes.
//
// The address names a rendezvous: where this node can be found so an introduction
// can happen, not where it is. Left unpinned the library re-chooses by latency at
// every start, with a random fallback when the probe fails, so the published
// address could differ after a restart on another network — and a changed address
// strands everybody holding the old one (D-187).
//
// Pinned, a machine that travels keeps an address its colleagues can still use, at
// the cost of a relay that may no longer be the nearest. That is the right trade:
// the relay carries an introduction and the path upgrades to direct afterwards, so
// the penalty is a slower handshake rather than a slower session.
func loadTailcatRegion() (*tailcfg.DERPRegion, error) {
	path := filepath.Join(homeDir(), tailcatRegionFile)
	if b, err := os.ReadFile(path); err == nil {
		var r tailcfg.DERPRegion
		if json.Unmarshal(b, &r) == nil && r.RegionID != 0 {
			return &r, nil
		}
	}
	r, err := chooseRelayRegionSafely()
	if err != nil {
		return nil, err
	}
	if buf, err := json.MarshalIndent(r, "", "  "); err == nil {
		_ = ensureStateDir()
		_ = os.WriteFile(path, buf, 0o600)
	}
	return r, nil
}

// chooseRelayRegion measures the relays from this machine and returns the nearest. A
// variable, so that a test can make it fail the way a sandbox makes it fail.
var chooseRelayRegion = func() (*tailcfg.DERPRegion, error) {
	ci := &tailcat.ConnInfo{RegionID: -1}
	if err := ci.Expand(context.Background(), tailcat.ExpandForServer); err != nil {
		return nil, err
	}
	if len(ci.Region) == 0 {
		return nil, errors.New("no relay region could be chosen")
	}
	return ci.Region[0], nil
}

// chooseRelayRegionSafely turns a panic in the choice into an error. Where the machine's
// network interfaces cannot be read, as in a sandbox that denies netlink sockets, the
// relay library's measurement dereferences the interface state it could not read, and
// the panic would end the daemon. An error leaves the daemon serving at its TCP address
// without the overlay, as any other failure to start the overlay does.
func chooseRelayRegionSafely() (r *tailcfg.DERPRegion, err error) {
	defer func() {
		if p := recover(); p != nil {
			r, err = nil, fmt.Errorf("choosing a relay region panicked: %v", p)
		}
	}()
	return chooseRelayRegion()
}

// newRelayProbe returns what the server reports as its relay right now, which is
// empty when it is not attached. It opens no connection, so it is cheap enough to
// ask every minute.
func newRelayProbe(srv *tailcat.Server) func() string {
	return func() string { return srv.Status().Self.Relay }
}

// newSelfCheck returns the check for a running server. It dials the server's own
// published address with a client of its own, which is what a colleague does, so a
// pass means a colleague can get this far. The dial opens a TCP connection and
// closes it, and sends nothing.
func newSelfCheck(srv *tailcat.Server, endpoint string) func(context.Context) SelfCheck {
	return func(ctx context.Context) SelfCheck {
		sc := SelfCheck{Overlay: true}
		// The attachment takes a few seconds after the server starts, and the check
		// waits for it as long as it is allowed to, since a daemon that was just
		// started has not failed to attach.
		for {
			if sc.Relay = srv.Status().Self.Relay; sc.Relay != "" {
				break
			}
			select {
			case <-ctx.Done():
				sc.Error = "not attached to a relay"
				return sc
			case <-time.After(100 * time.Millisecond):
			}
		}
		e, err := ParseEndpoint(endpoint)
		if err != nil {
			sc.Error = err.Error()
			return sc
		}
		start := time.Now()
		c := newRelayClient(e.Value)
		defer c.Close()
		conn, err := c.DialTCPPort(ctx, tailcatPort)
		sc.TookMs = time.Since(start).Milliseconds()
		if err != nil {
			sc.Error = err.Error()
			return sc
		}
		_ = conn.Close()
		sc.Reached = true
		return sc
	}
}

// newRelayClient is a client of the relay library with its output filtered (the overlay is
// confined to this file, D-068).
func newRelayClient(addr string) *tailcat.Client {
	c := tailcat.NewClient(tailcat.Addr(addr))
	c.Logf = relayLibraryLogf(log.Printf)
	return c
}

// relayLibraryNoise names the prefixes of the relay library's own output that say nothing a
// person reading the log about a failed connection needs. They were about two thirds of the
// file.
var relayLibraryNoise = []string{"netstack:", "wg:", "[v1]", "magicsock:", "netcheck:"}

// relayLibraryLogf is the logger given to the relay library's clients. It drops the library's
// routine lines and passes the rest to the daemon's log.
func relayLibraryLogf(out func(string, ...any)) func(string, ...any) {
	return func(format string, args ...any) {
		line := strings.TrimSpace(fmt.Sprintf(format, args...))
		for _, p := range relayLibraryNoise {
			if strings.HasPrefix(line, p) {
				return
			}
		}
		out("%s", line)
	}
}
