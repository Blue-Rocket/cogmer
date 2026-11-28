package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
)

// A test never reaches the daemon this machine's account runs, which listens on the
// default addresses. A test that names no addresses of its own gets ones nothing listens
// on: a daemon a test made advertises its peer address as the one it binds when nothing
// else names one, and its colleagues in the test then poll and nudge it there. Every dial
// of a peer, every request through the default HTTP transport and every stop of a daemon
// is also checked, and one aimed at a default port on this machine panics, so a test that
// names the default addresses itself fails where it would have reached the account's
// daemon.
func init() {
	for _, name := range []string{"COGMER_ADDR", "COGMER_PEER_ADDR"} {
		if os.Getenv(name) == "" {
			_ = os.Setenv(name, closedLoopbackAddr())
		}
	}
	reachGuard = refuseTheAccountsDaemon
	t := http.DefaultTransport.(*http.Transport)
	dial := t.DialContext
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		refuseTheAccountsDaemon(addr)
		return dial(ctx, network, addr)
	}
}

// closedLoopbackAddr is an address on this machine that nothing listens on when it is
// returned, so a dial to it is refused at once.
func closedLoopbackAddr() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func refuseTheAccountsDaemon(addr string) {
	if reachesTheAccountsDaemon(addr) {
		panic(fmt.Sprintf("a test reached %s, where this machine's own cogmer daemon listens by default; "+
			"set COGMER_ADDR, COGMER_PEER_ADDR or COGMER_PEER_ENDPOINT to an address made for the test", addr))
	}
}

// reachesTheAccountsDaemon says whether addr is a default daemon port on this machine.
func reachesTheAccountsDaemon(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || (port != portOf(defaultAddr) && port != portOf(defaultPeerAddr)) {
		return false
	}
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func TestATestCannotReachTheAccountsDaemon(t *testing.T) {
	for addr, refused := range map[string]bool{
		defaultAddr:         true,
		defaultPeerAddr:     true,
		"localhost:4783":    true,
		"LOCALHOST:4782":    true,
		"[::1]:4783":        true,
		"127.0.0.2:4782":    true,
		"0.0.0.0:4783":      true,
		":4782":             true,
		"127.0.0.1:47830":   false,
		"127.0.0.1:0":       false,
		"198.51.100.7:4783": false,
		"bob.example:4783":  false,
		"not an address":    false,
		"127.0.0.1:4784":    false,
	} {
		if got := reachesTheAccountsDaemon(addr); got != refused {
			t.Errorf("%s: refused is %v, want %v", addr, got, refused)
		}
	}

	panics := func(what string, reach func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s reached the default address without a panic", what)
			}
		}()
		reach()
	}
	panics("a peer dial", func() {
		_, _ = tcpDialer{}.Dial(context.Background(), Endpoint{Scheme: schemeTCP, Value: defaultPeerAddr})
	})
	panics("a local request", func() {
		_, _ = http.DefaultTransport.(*http.Transport).DialContext(context.Background(), "tcp", defaultAddr)
	})
	panics("stopping the daemon", func() { _, _ = stopDaemonsAt([]string{defaultPeerAddr}) })

	// A test that names no addresses binds and advertises none of the defaults.
	if reachesTheAccountsDaemon(addr()) || reachesTheAccountsDaemon(peerAddr()) {
		t.Errorf("with no addresses named, a test binds %s and %s", addr(), peerAddr())
	}

	// An address made for the test is dialled as before.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := tcpDialer{}.Dial(context.Background(), Endpoint{Scheme: schemeTCP, Value: ln.Addr().String()})
	if err != nil {
		t.Fatalf("an address made for the test was not dialled: %v", err)
	}
	c.Close()
}
