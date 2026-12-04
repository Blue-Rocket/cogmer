package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tailscale.com/tailcfg"
)

// A colleague's daemon dials with a client key this machine has never been told,
// because the client generates its own. So the listener must let in a dialer it has
// never seen, or no two machines on different networks ever reach each other. The
// TLS pin and the signed request decide who is a peer, above this.
//
// It needs the public relay, so it runs only when COGMER_NETWORK_TESTS is set.
func TestATunnelAdmitsADialerItHasNeverSeen(t *testing.T) {
	if os.Getenv("COGMER_NETWORK_TESTS") == "" {
		t.Skip("needs the public relay; set COGMER_NETWORK_TESTS=1 to run it")
	}
	t.Setenv("COGMER_HOME", t.TempDir())

	l, endpoint, srv, err := StartTailcat()
	if err != nil {
		t.Fatalf("StartTailcat: %v", err)
	}
	defer srv.Close()
	defer l.Close()

	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = io.WriteString(c, "ok")
		c.Close()
	}()

	e, err := ParseEndpoint(endpoint)
	if err != nil {
		t.Fatalf("ParseEndpoint(%q): %v", endpoint, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := (&tailcatDialer{}).Dial(ctx, e)
	if err != nil {
		t.Fatalf("a dialer the listener had never seen could not open a tunnel: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	got, err := io.ReadAll(conn)
	if err != nil || string(got) != "ok" {
		t.Fatalf("the tunnel opened but carried nothing back: %q, %v", got, err)
	}
}

// Where a machine's network interfaces cannot be read, as in a sandbox that denies netlink
// sockets, the relay library dereferences a nil interface state while measuring the relays.
// The daemon has to go on at its TCP address without the overlay, so the choice of a region
// returns an error, records no region, and the overlay's start fails like any other.
func TestARelayRegionChoiceThatPanicsFailsTheOverlayAndNotTheDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)
	saved := chooseRelayRegion
	t.Cleanup(func() { chooseRelayRegion = saved })
	chooseRelayRegion = func() (*tailcfg.DERPRegion, error) {
		var ifState *struct{ HaveV4 bool }
		_ = ifState.HaveV4 // the nil dereference netcheck makes without interface state
		return nil, nil
	}

	l, _, srv, err := StartTailcat()
	if err == nil {
		srv.Close()
		l.Close()
		t.Fatal("the overlay started although choosing its relay region panicked")
	}
	if !strings.Contains(err.Error(), "panicked") {
		t.Fatalf("the error does not say the choice panicked: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(home, tailcatRegionFile)); !os.IsNotExist(serr) {
		t.Fatalf("a region was recorded although none was chosen: %v", serr)
	}
}

// The overlay runs only for an identity that is not a passkey's, and never in a cloud container,
// whose daemon is a task's or speaks for a passkey identity (D-900, a machine of the move release
// whose identity is not a passkey's runs the overlay as releases before 0.11 ran it).
func TestTheOverlayRunsOnlyForAnIdentityThatIsNotAPasskeysAndNeverInACloudSession(t *testing.T) {
	t.Setenv("CLAUDE_CODE_REMOTE", "")
	t.Setenv(cloudKeyVar, "")
	t.Setenv("COGMER_TAILCAT", "")
	passkey := "p256:" + strings.Repeat("A", 43)
	for _, c := range []struct {
		name string
		user string
		want bool
	}{
		{"a machine with no identity", "", true},
		{"a phrase identity", strings.Repeat("B", 43), true},
		{"a passkey identity", passkey, false},
	} {
		if got := (&Daemon{id: &Identity{User: c.user}}).runsOverlay(); got != c.want {
			t.Errorf("%s outside a cloud session: runs the overlay %v, want %v", c.name, got, c.want)
		}
	}
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	if (&Daemon{id: &Identity{User: strings.Repeat("B", 43)}}).runsOverlay() {
		t.Error("a phrase identity runs the overlay in a cloud session")
	}
	t.Setenv("CLAUDE_CODE_REMOTE", "")
	t.Setenv("COGMER_TAILCAT", "off")
	if (&Daemon{id: &Identity{}}).runsOverlay() {
		t.Error("COGMER_TAILCAT=off left the overlay on")
	}
}
