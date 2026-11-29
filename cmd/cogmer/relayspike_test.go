//go:build relayspike

package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// startSpikeRelay builds the spike's relay from docs/work/relay-spike and runs it on a port of its own,
// and points COGMER_RELAY_URL at it.
func startSpikeRelay(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "relay")
	build := exec.Command("go", "build", "-o", bin, "./cmd/relay")
	build.Dir = filepath.Join("..", "..", "docs", "work", "relay-spike")
	build.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the spike relay: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "-listen", "127.0.0.1:0")
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	sc := bufio.NewScanner(stderr)
	for sc.Scan() {
		if _, addr, ok := strings.Cut(sc.Text(), "relay listening on "); ok {
			go func() {
				for sc.Scan() {
				}
			}()
			base := "ws://" + addr
			t.Setenv("COGMER_RELAY_URL", base)
			return base
		}
	}
	t.Fatal("the spike relay printed no address")
	return ""
}

// serveThroughRelay registers p's machine key with the relay and serves p's peer routes over TLS on the
// connections dialers open through it, as the daemon serves them on TCP, and returns p's relay endpoint.
func serveThroughRelay(t *testing.T, base string, p *offlinePeer) string {
	t.Helper()
	conf, err := p.d.serverConfig()
	if err != nil {
		t.Fatal(err)
	}
	l := relayListen(base, p.d.id.private)
	srv := peerServer(p.d.PeerRoutes())
	go func() { _ = srv.Serve(tls.NewListener(l, conf)) }()
	t.Cleanup(func() { _ = srv.Close(); _ = l.Close() })
	select {
	case <-l.registered:
	case <-time.After(5 * time.Second):
		t.Fatal("the machine did not register with the relay in 5s")
	}
	return schemeRelay + "://" + l.key
}

func spikeDialer() *relayDialer { return dialers[schemeRelay].(*relayDialer) }

// Two machines exchange a sync through the relay, each polling the other at its key, with TLS pinned to
// the other's key inside the relayed WebSocket.
func TestTwoMachinesSyncThroughTheRelay(t *testing.T) {
	const roomID, roomName = "room-relay", "relay-room"
	base := startSpikeRelay(t)
	a := newOfflinePeer(t, roomID, roomName)
	b := newOfflinePeer(t, roomID, roomName)
	introduce(t, a, b, roomID)
	atRelay := serveThroughRelay(t, base, a)
	btRelay := serveThroughRelay(t, base, b)

	a.say(t, roomID, "sess-a", EventUserPrompt, "from a")
	b.say(t, roomID, "sess-b", EventUserPrompt, "from b")
	for round := 0; round < 8; round++ {
		na, errA := a.d.pullFrom(btRelay)
		nb, errB := b.d.pullFrom(atRelay)
		if errA != nil || errB != nil {
			t.Fatalf("a sync through the relay failed: a from b: %v, b from a: %v", errA, errB)
		}
		if na == 0 && nb == 0 {
			break
		}
	}
	idsA, idsB := eventIDs(t, a.store, roomID), eventIDs(t, b.store, roomID)
	if len(idsA) != 2 || strings.Join(idsA, ",") != strings.Join(idsB, ",") {
		t.Fatalf("the machines did not converge through the relay:\n a: %v\n b: %v", idsA, idsB)
	}
	if got := spikeDialer().lastPath(strings.TrimPrefix(atRelay, "cr://")); got != "relay" {
		t.Errorf("b reached a by %q, want the relay", got)
	}
}

// A machine that holds a key other than the one dialed is refused by the TLS pin, through the relay as
// over TCP: the relay joins a dialer to whoever registered the key, and only the key's holder can.
func TestTheRelayedConnectionIsPinnedToTheDialedMachinesKey(t *testing.T) {
	base := startSpikeRelay(t)
	a := newOfflinePeer(t, "room-pin", "pin")
	b := newOfflinePeer(t, "room-pin", "pin")
	stranger := newOfflinePeer(t, "room-pin", "pin")
	introduce(t, a, b, "room-pin")
	serveThroughRelay(t, base, a)
	atStranger := serveThroughRelay(t, base, stranger)
	if _, err := get(t, b.d, atStranger, a.d.id.PeerID); err == nil {
		t.Error("a machine answering for another key completed a handshake through the relay")
	}
}

// A machine with a direct name is dialed there, and the relay is not used.
func TestAMachineWithADirectNameIsDialedThere(t *testing.T) {
	base := startSpikeRelay(t)
	a := newOfflinePeer(t, "room-direct", "direct")
	b := newOfflinePeer(t, "room-direct", "direct")
	introduce(t, a, b, "room-direct")
	atRelay := serveThroughRelay(t, base, a)
	key := strings.TrimPrefix(atRelay, "cr://")
	a.say(t, "room-direct", "sess-a", EventUserPrompt, "direct")
	if _, err := b.d.pullFrom(atRelay + "@" + a.addr); err != nil {
		t.Fatal(err)
	}
	if got := spikeDialer().lastPath(key); got != "direct" {
		t.Errorf("a machine with a reachable direct name was reached by %q", got)
	}
}

// A direct name that does not connect within about a second falls back to the relay, and one refused at
// once falls back at once.
func TestADirectNameThatDoesNotConnectFallsBackToTheRelay(t *testing.T) {
	base := startSpikeRelay(t)
	a := newOfflinePeer(t, "room-fallback", "fallback")
	b := newOfflinePeer(t, "room-fallback", "fallback")
	introduce(t, a, b, "room-fallback")
	atRelay := serveThroughRelay(t, base, a)
	key := strings.TrimPrefix(atRelay, "cr://")
	d := spikeDialer()
	saved := relayDirectDial
	t.Cleanup(func() { relayDirectDial = saved })

	cases := []struct {
		name     string
		dial     func(ctx context.Context, _ string) (net.Conn, error)
		min, max time.Duration
	}{
		{"a name that never answers", func(ctx context.Context, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}, relayFallbackAfter, relayFallbackAfter + 2*time.Second},
		{"a name refused at once", func(context.Context, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Err: os.ErrPermission}
		}, 0, 900 * time.Millisecond},
	}
	for _, c := range cases {
		relayDirectDial = c.dial
		d.mu.Lock()
		delete(d.viaRelay, key)
		d.mu.Unlock()
		conf, err := b.d.clientConfig(a.d.id.PeerID)
		if err != nil {
			t.Fatal(err)
		}
		client, err := clientFor(atRelay+"@192.0.2.1:443", 10*time.Second, conf)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		resp, err := client.Get(peerURL("/healthz"))
		took := time.Since(start)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		resp.Body.Close()
		client.CloseIdleConnections()
		if got := d.lastPath(key); got != "relay" {
			t.Errorf("%s: reached by %q, want the relay", c.name, got)
		}
		if took < c.min || took > c.max {
			t.Errorf("%s: answered through the relay in %s, want between %s and %s", c.name, took, c.min, c.max)
		}
		t.Logf("%s: answered through the relay in %s", c.name, took.Round(time.Millisecond))
	}

	// Having fallen back, the dialer goes to the relay at once for a while, without waiting on the name.
	relayDirectDial = cases[0].dial
	conf, _ := b.d.clientConfig(a.d.id.PeerID)
	client, _ := clientFor(atRelay+"@192.0.2.1:443", 10*time.Second, conf)
	start := time.Now()
	resp, err := client.Get(peerURL("/healthz"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if took := time.Since(start); took >= relayFallbackAfter {
		t.Errorf("a machine that answered through the relay last time waited %s on its name", took)
	}
}
