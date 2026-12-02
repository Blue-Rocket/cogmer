package main

import (
	"bytes"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"
)

// A connection is built once and kept (D-303), so one that is stuck fails for as long as the
// daemon runs. After a few minutes of failures it is discarded, at most every few minutes (D-210).
func TestAConnectionHeldToAPeerThatKeepsFailingIsDiscarded(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	discards := func() int { return strings.Count(logged.String(), "discarded the connection held to it") }

	d := &Daemon{}
	const addr = "relay://SOMEKEY"
	failFor := func(down time.Duration) {
		d.peerMu.Lock()
		d.peerStateLocked(addr).downSince = time.Now().Add(-down)
		d.peerMu.Unlock()
		d.markPeerUnreachable(addr, errors.New("e"))
	}
	failFor(0) // the first failure starts the outage
	failFor(2 * time.Minute)
	if n := discards(); n != 0 {
		t.Fatalf("the connection was discarded after two minutes of failures: %d", n)
	}
	failFor(4 * time.Minute)
	if n := discards(); n != 1 || !strings.Contains(logged.String(), "discarded the connection held to it after 4m") {
		t.Fatalf("after four minutes the connection was discarded %d times: %s", n, logged.String())
	}
	failFor(4*time.Minute + 30*time.Second)
	if n := discards(); n != 1 {
		t.Errorf("the connection was discarded again within five minutes: %d", n)
	}
	d.peerMu.Lock()
	d.peerStateLocked(addr).rebuilt = time.Now().Add(-rebuildEvery - time.Minute)
	d.peerMu.Unlock()
	failFor(10 * time.Minute)
	if n := discards(); n != 2 {
		t.Errorf("a connection still failing after the interval was discarded %d times in all, want 2", n)
	}
}
