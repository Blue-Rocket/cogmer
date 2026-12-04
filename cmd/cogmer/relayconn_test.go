package main

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// setRelayTimes sets the daemon's ping interval and wait for one test.
func setRelayTimes(t *testing.T, every, wait time.Duration) {
	t.Helper()
	savedEvery, savedWait := relayPingEvery, relayPingWait
	relayPingEvery, relayPingWait = every, wait
	t.Cleanup(func() { relayPingEvery, relayPingWait = savedEvery, savedWait })
}

// fakeRelay is a relay that registers every key without checking it, counts the registrations,
// sends each registration the frames a test gives it, and records the identifiers machines accept.
// With deaf set, it stops reading a registration once it has sent "ok", so it answers no ping, as
// a relay that is gone without closing does.
type fakeRelay struct {
	deaf bool

	mu         sync.Mutex
	registered int
	accepted   []string
	frames     chan string
	done       chan struct{}
}

func startFakeRelay(t *testing.T, deaf bool) (*fakeRelay, string) {
	t.Helper()
	f := &fakeRelay{deaf: deaf, frames: make(chan string, 16), done: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("/serve", func(w http.ResponseWriter, req *http.Request) {
		c, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := req.Context()
		if c.Write(ctx, websocket.MessageText, []byte("challenge x")) != nil {
			return
		}
		if _, _, err := c.Read(ctx); err != nil {
			return
		}
		if c.Write(ctx, websocket.MessageText, []byte("ok")) != nil {
			return
		}
		f.mu.Lock()
		f.registered++
		f.mu.Unlock()
		if !f.deaf {
			go func() {
				for {
					if _, _, err := c.Read(ctx); err != nil {
						return
					}
				}
			}()
		}
		for {
			select {
			case frame := <-f.frames:
				if c.Write(ctx, websocket.MessageText, []byte(frame)) != nil {
					return
				}
			case <-ctx.Done():
				return
			case <-f.done:
				return
			}
		}
	})
	mux.HandleFunc("/accept", func(w http.ResponseWriter, req *http.Request) {
		f.mu.Lock()
		f.accepted = append(f.accepted, req.URL.Query().Get("id"))
		f.mu.Unlock()
		http.Error(w, "no dial", http.StatusNotFound)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(func() { close(f.done); s.Close() })
	return f, "ws" + strings.TrimPrefix(s.URL, "http")
}

func (f *fakeRelay) registrations() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.registered
}

func (f *fakeRelay) acceptedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.accepted...)
}

// A daemon whose relay stops answering pings registers again within a ping interval and a ping's
// wait, here 200ms and 200ms standing for 30s and 15s, and the second of wait before it registers
// again (D-415, a daemon pings its relay every 30 seconds and registers again when an answer
// does not come within 15 seconds).
func TestADaemonRegistersAgainWhenItsRelayStopsAnsweringPings(t *testing.T) {
	setRelayTimes(t, 200*time.Millisecond, 200*time.Millisecond)
	f, base := startFakeRelay(t, true)
	_, priv, _ := ed25519.GenerateKey(nil)
	l := listenRelay(base, priv, false)
	t.Cleanup(func() { _ = l.Close() })
	waitUntil(t, "the first registration", 5*time.Second, func() bool { return f.registrations() == 1 })
	start := time.Now()
	waitUntil(t, "a second registration", 3*time.Second, func() bool { return f.registrations() >= 2 })
	if took := time.Since(start); took < 200*time.Millisecond {
		t.Errorf("the daemon registered again after %s, before a ping could have gone unanswered", took)
	}
}

// A daemon's pings are answered by the relay as it is, which reads every registration, so a
// registration holds across many of them.
func TestTheRelayAnswersADaemonsPingsAndTheRegistrationHolds(t *testing.T) {
	setRelayTimes(t, 50*time.Millisecond, 200*time.Millisecond)
	r, _, base := startTestRelay(t, testRelayConfig())
	_, priv, _ := ed25519.GenerateKey(nil)
	l := listenRelay(base, priv, false)
	t.Cleanup(func() { _ = l.Close() })
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the machine did not register with the relay in 5s")
	}
	time.Sleep(time.Second)
	if l.Registered() == "" || machinesAt(r) != 1 {
		t.Fatal("the registration did not hold across 20 pings")
	}
	l.mu.Lock()
	lastErr := l.lastErr
	l.mu.Unlock()
	if lastErr != nil {
		t.Fatalf("the registration was lost: %v", lastErr)
	}
}

// A dial frame is acted on by its first three words, so that a relay can add words to it, and a
// frame of fewer words is passed over.
func TestADialFrameWithMoreWordsIsAnsweredAndOneWithFewerIsNot(t *testing.T) {
	f, base := startFakeRelay(t, false)
	_, priv, _ := ed25519.GenerateKey(nil)
	l := listenRelay(base, priv, false)
	t.Cleanup(func() { _ = l.Close() })
	waitUntil(t, "the registration", 5*time.Second, func() bool { return f.registrations() == 1 })
	f.frames <- "dial short"
	f.frames <- "dial"
	f.frames <- "dial plain " + relayProtoTLS
	f.frames <- "dial extended " + relayProtoTLS + " via relay-2 more"
	waitUntil(t, "two accepts", 5*time.Second, func() bool { return len(f.acceptedIDs()) == 2 })
	time.Sleep(100 * time.Millisecond)
	// Each dial is answered on a goroutine of its own, so the accepts arrive in either order.
	got := f.acceptedIDs()
	slices.Sort(got)
	if len(got) != 2 || got[0] != "extended" || got[1] != "plain" {
		t.Fatalf("the machine accepted %q, and should accept only plain and extended", got)
	}
}

// The wait between registrations is a random time between half and the whole of a wait that
// doubles from a second to 30 seconds, and starts at a second again after a registration that held
// for a minute, so that machines a relay drops together return at different times, and a machine
// that has run long returns as fast as a new one.
func TestTheWaitBetweenRegistrationsDoublesStartsAgainAndVaries(t *testing.T) {
	var w relayWait
	for i, whole := range []time.Duration{1, 2, 4, 8, 16, 30, 30} {
		whole *= time.Second
		if d := w.after(0); d < whole/2 || d > whole {
			t.Fatalf("wait %d was %s, outside %s to %s", i, d, whole/2, whole)
		}
	}
	if d := w.after(59 * time.Second); d < 15*time.Second {
		t.Fatalf("a registration held for 59s set the wait back, to %s", d)
	}
	if d := w.after(time.Minute); d < 500*time.Millisecond || d > time.Second {
		t.Fatalf("after a registration that held a minute, the wait was %s, not 0.5s to 1s", d)
	}
	seen := map[time.Duration]bool{}
	for range 20 {
		w = relayWait{}
		seen[w.after(0)] = true
	}
	if len(seen) < 10 {
		t.Fatalf("20 first waits took only %d values", len(seen))
	}
}
