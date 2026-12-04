package main

import (
	"crypto/ed25519"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// servePeerTLS runs a daemon's peer routes behind the TLS a real peer listener
// would present, and returns the address to dial.
func servePeerTLS(t *testing.T, d *Daemon) string {
	t.Helper()
	return servePeerTLSHandler(t, d, d.PeerRoutes())
}

// servePeerTLSHandler is the same for a harness that wraps the routes — the offline tests gate
// them behind a reachability switch. The daemon is served as a daemon serves its peers, through a
// relay at its machine key (D-342, a machine is reached through its domain's relay or at a hosted
// machine's certified public name): it registers with the test process's peers relay, and the
// address returned is its relay address there. A test that serves one daemon a second time, as a
// harness that answers in its place does, has the second server registered at a key of its own,
// since a relay holds one registration for each key; the peer TLS inside is the daemon's either
// way.
func servePeerTLSHandler(t *testing.T, d *Daemon, h http.Handler) string {
	t.Helper()
	conf, err := d.serverConfig()
	if err != nil {
		t.Fatal(err)
	}
	at := d.id.private
	if _, again := peersServed.LoadOrStore(d.id.PeerID, true); again {
		_, at, _ = ed25519.GenerateKey(nil)
	} else {
		t.Cleanup(func() { peersServed.Delete(d.id.PeerID) })
	}
	l := listenRelay(peersRelayBase(), at, false)
	srv := peerServer(h)
	go func() { _ = srv.Serve(peerListener(l, conf)) }()
	t.Cleanup(func() { _ = srv.Close(); _ = l.Close() })
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the machine did not register with the peers relay in 5s")
	}
	return relayEndpoint(at.Public().(ed25519.PublicKey), peersTestDomain)
}

// servePeerListener serves a daemon's peer routes on a loopback TCP listener over TLS, as the
// peer listener does behind the proxy in front of hosted machines, and returns its host and port,
// which a test gives the relay dialer as a hosted machine's public name (D-338, a dialer reaches a
// machine through the relay by its key, and first at a public name when it knows one). It is no
// endpoint: no daemon dials a TCP address it was given.
func servePeerListener(t *testing.T, d *Daemon) string {
	t.Helper()
	conf, err := d.serverConfig()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := peerServer(d.PeerRoutes())
	go func() { _ = srv.Serve(peerListener(raw, conf)) }()
	t.Cleanup(func() { _ = srv.Close() })
	return raw.Addr().String()
}

// peersServed holds the key of each daemon a test serves through the peers relay at its own key.
var peersServed sync.Map

// peersTestDomain is the domain of the relay every machine a test serves with servePeerTLSHandler
// registers with. It is a domain of its own, so that a test that runs a relay for testDomain is
// not disturbed by it.
const peersTestDomain = "peers.example.test"

var (
	peersRelayOnce sync.Once
	peersRelayURL  string
)

// peersRelayBase is the ws:// URL of the test process's peers relay, which is started at its first
// use and runs until the process ends, with limits no test reaches.
func peersRelayBase() string {
	peersRelayOnce.Do(func() {
		c := testRelayConfig()
		c.maxConns, c.maxPerIP, c.maxPerKey = 1<<20, 1<<20, 1<<20
		c.newPerSecond, c.newBurst = 1<<20, 1<<20
		c.bytesPerSecond, c.bytesBurst, c.keyBytesPerDay = 1<<40, 1<<40, 1<<50
		s := httptest.NewServer(newRelayServer(c).handler())
		peersRelayURL = "ws" + strings.TrimPrefix(s.URL, "http")
	})
	return peersRelayURL
}

// installPeersRelay has relay.<peersTestDomain> reached at the peers relay for the whole process.
// TestMain calls it before any test, so that a test that replaces relayHostURL and restores it
// leaves this in place.
func installPeersRelay() {
	next := relayHostURL
	relayHostURL = func(host string) string {
		if host == "relay."+peersTestDomain {
			return peersRelayBase()
		}
		return next(host)
	}
}

func get(t *testing.T, d *Daemon, addr, expect string) (int, error) {
	t.Helper()
	conf, err := d.clientConfig(expect)
	if err != nil {
		t.Fatal(err)
	}
	c, err := clientFor(addr, 3*time.Second, conf)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Get(peerURL("/healthz"))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

// Every peer connection is TLS pinned to a key this machine has RECORDED — not to
// one it has verified. Verification is what this connection carries, so requiring
// it would be a deadlock (D-101). What keeps an unverified peer harmless is a layer
// up: D-054 refuses its events either way.
func TestARecordedButUnverifiedPeerCanConnect(t *testing.T) {
	server, _ := testDaemon(t)
	client, _ := testDaemon(t)
	if err := server.members.Allow(client.id.PeerID, "c"); err != nil {
		t.Fatal(err)
	}
	if err := client.members.Allow(server.id.PeerID, "s"); err != nil {
		t.Fatal(err)
	}

	// Neither has verified the other, and that is the case under test rather than
	// an oversight: verification happens OVER this connection, so a pin that
	// required it would make the only route to it unreachable and nobody could
	// ever pair. If this test is ever seen failing, the fix is not to verify the
	// peers here (D-101).
	if server.members.IsVerified(client.id.PeerID) || client.members.IsVerified(server.id.PeerID) {
		t.Fatal("this test is meaningless unless both peers are unverified")
	}

	addr := servePeerTLS(t, server)
	code, err := get(t, client, addr, server.id.PeerID)
	if err != nil {
		t.Fatalf("a recorded but unverified peer could not connect, so pairing can never complete: %v", err)
	}
	if code != http.StatusOK {
		t.Errorf("got %d, want 200", code)
	}
}

// A stranger has nothing to pin to. Refusing at the handshake is earlier and
// cheaper than refusing after a body has been read, and it means an unknown peer
// never reaches a route at all.
func TestAStrangerCompletesNoHandshake(t *testing.T) {
	server, _ := testDaemon(t)
	stranger, _ := testDaemon(t)
	// The stranger knows the server, so the refusal can only come from the
	// server's side of the pin.
	if err := stranger.members.Allow(server.id.PeerID, "s"); err != nil {
		t.Fatal(err)
	}

	addr := servePeerTLS(t, server)
	if _, err := get(t, stranger, addr, server.id.PeerID); err == nil {
		t.Fatal("a peer the server does not know completed a connection")
	}
}

// When a dial is for one named peer, reaching a different key at that address is
// refused — which is what an address quietly changing hands looks like.
func TestAnAddressAnsweringForAnotherKeyIsRefused(t *testing.T) {
	server, _ := testDaemon(t)
	client, _ := testDaemon(t)
	other, _ := testDaemon(t)
	for _, p := range []string{client.id.PeerID, other.id.PeerID} {
		if err := server.members.Allow(p, testLabel(p)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{server.id.PeerID, other.id.PeerID} {
		if err := client.members.Allow(p, testLabel(p)); err != nil {
			t.Fatal(err)
		}
	}

	addr := servePeerTLS(t, server)
	// Both ends know each other, so only the expectation can refuse this.
	_, err := get(t, client, addr, other.id.PeerID)
	if err == nil {
		t.Fatal("an address answering for a different key was accepted")
	}
	if !strings.Contains(err.Error(), "different key") {
		t.Errorf("refused for the wrong reason: %v", err)
	}
}

// A peer server negotiates the peer ALPN protocol with a daemon that offers it, and
// accepts a daemon that offers none, as an older one does (D-338, a dialer reaches a
// machine through the relay by its key, and first at a public name when it knows one).
func TestAPeerServerNegotiatesThePeerProtocolAndAcceptsNone(t *testing.T) {
	server, _ := testDaemon(t)
	client, _ := testDaemon(t)
	if err := server.members.Allow(client.id.PeerID, "c"); err != nil {
		t.Fatal(err)
	}
	if err := client.members.Allow(server.id.PeerID, "s"); err != nil {
		t.Fatal(err)
	}
	addr := servePeerListener(t, server)
	for _, offer := range [][]string{{peerALPN}, nil} {
		conf, err := client.clientConfig(server.id.PeerID)
		if err != nil {
			t.Fatal(err)
		}
		conf.NextProtos = offer
		conn, err := tls.Dial("tcp", addr, conf)
		if err != nil {
			t.Fatalf("a handshake offering %v was refused: %v", offer, err)
		}
		got := conn.ConnectionState().NegotiatedProtocol
		_ = conn.Close()
		want := ""
		if offer != nil {
			want = peerALPN
		}
		if got != want {
			t.Errorf("offering %v negotiated %q, want %q", offer, got, want)
		}
	}
}

// The scheme is what makes http.Transport perform the handshake. A peer URL that
// reverted to http would disable every check above and nothing else would fail.
func TestPeerURLsAreHTTPS(t *testing.T) {
	if !strings.HasPrefix(peerURL("/sync"), "https://") {
		t.Fatalf("peerURL is %q; TLS would be skipped entirely", peerURL("/sync"))
	}
}
