package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"relayspike/relayclient"
)

func testRelay(t *testing.T, cfg config) (*relay, string) {
	t.Helper()
	if cfg.pingEvery == 0 {
		cfg.pingEvery, cfg.pingWait = time.Minute, time.Second
	}
	if cfg.maxConns == 0 {
		cfg.maxConns, cfg.maxPerIP, cfg.maxPerKey, cfg.newPerSecond, cfg.newBurst, cfg.readLimit = 100, 100, 100, 100, 100, 1<<20
	}
	r := newRelay(cfg)
	mux := http.NewServeMux()
	mux.HandleFunc("/serve", r.serve)
	mux.HandleFunc("/accept", r.accept)
	mux.HandleFunc("/dial", r.dial)
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return r, "ws" + strings.TrimPrefix(s.URL, "http")
}

// A machine registers a key only by signing the relay's challenge with that key.
func TestAKeyIsRegisteredOnlyByWhoeverHoldsIt(t *testing.T) {
	r, base := testRelay(t, config{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	victim, _, _ := ed25519.GenerateKey(rand.Reader)
	_, thief, _ := ed25519.GenerateKey(rand.Reader)
	c, _, err := websocket.Dial(ctx, base+"/serve?key="+base64.RawURLEncoding.EncodeToString(victim), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, msg, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	nonce, _ := strings.CutPrefix(string(msg), "challenge ")
	host := strings.TrimPrefix(base, "ws://")
	c.Write(ctx, websocket.MessageBinary, ed25519.Sign(thief, []byte(RegisterLabel+"\n"+host+"\n"+nonce)))
	if _, msg, err := c.Read(ctx); err == nil {
		t.Fatalf("the relay answered %q to a signature by another key", msg)
	}
	r.mu.Lock()
	n := len(r.machines)
	r.mu.Unlock()
	if n != 0 {
		t.Fatal("a key was registered by a machine that does not hold it")
	}

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	go relayclient.Serve(ctx, base, priv, func(*websocket.Conn) {})
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		n = len(r.machines)
		r.mu.Unlock()
		if n == 1 {
			return
		}
	}
	t.Fatal("a machine holding its key could not register it")
}

// A dial that does not ask to be held, to a key nobody has registered, is refused at once, even by a
// relay that holds the dials that ask.
func TestADialToAnAbsentMachineIsRefusedUnlessItAsksToBeHeld(t *testing.T) {
	_, base := testRelay(t, config{hold: time.Minute})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, resp, err := websocket.Dial(ctx, base+"/dial?key="+relayclient.Key(pub), nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("want 404, got %v %v", resp, err)
	}
}

// One address holds no more connections than the limit allows.
func TestOneAddressIsLimitedInConnections(t *testing.T) {
	_, base := testRelay(t, config{maxConns: 100, maxPerIP: 3, maxPerKey: 100, newPerSecond: 100, newBurst: 100, readLimit: 1 << 20})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i := 0; i < 3; i++ {
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		go relayclient.Serve(ctx, base, priv, func(*websocket.Conn) {})
	}
	time.Sleep(300 * time.Millisecond)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, resp, err := websocket.Dial(ctx, base+"/serve?key="+relayclient.Key(pub), nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("a fourth connection from one address: want 429, got %v %v", resp, err)
	}
}

// A connection that stops answering pings is closed.
func TestAConnectionThatStopsAnsweringIsClosed(t *testing.T) {
	r, base := testRelay(t, config{pingEvery: 50 * time.Millisecond, pingWait: 50 * time.Millisecond, hold: time.Minute})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	c, _, err := websocket.Dial(ctx, base+"/dial?hold=1&key="+relayclient.Key(pub), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	// Nothing reads c on this side, so no ping is answered.
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		r.mu.Lock()
		n := r.conns
		r.mu.Unlock()
		if n == 0 {
			return
		}
	}
	t.Fatal("a held dialer that answered no ping was still held after 2s")
}
