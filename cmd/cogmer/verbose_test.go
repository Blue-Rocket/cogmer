package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// The verbose log is never on for cogmer.ai, however the domain is written, and a relay or a
// daemon that is not told its domain cannot show that it is not cogmer.ai's (D-407, the relay
// and the daemon log verbosely only when told to, and never for cogmer.ai).
func TestTheVerboseLogIsRefusedForCogmerAI(t *testing.T) {
	for _, d := range []string{"cogmer.ai", "COGMER.AI", "cogmer.ai.", " cogmer.ai ", ""} {
		if l, err := openVerbose(true, "relay", d); err == nil || l != nil {
			t.Errorf("a verbose log opened for %q", d)
		}
	}
	if l, err := openVerbose(false, "relay", "cogmer.ai"); err != nil || l != nil {
		t.Fatalf("a log left off is not simply off for cogmer.ai: %v", err)
	}
	if l, err := openVerbose(true, "relay", "cogmer.dev"); err != nil || l == nil {
		t.Fatalf("a staging domain was refused: %v", err)
	}
	var nothing *verboseLog
	nothing.printf("a line from a log that is off") // must not panic
}

// `cogmer relay -verbose` refuses to start for cogmer.ai, or without the domain it serves, and
// starts for another domain.
func TestTheRelayRefusesToStartVerboseForCogmerAI(t *testing.T) {
	if os.Getenv("COGMER_TEST_RELAY_ARGS") != "" {
		runRelay(strings.Fields(os.Getenv("COGMER_TEST_RELAY_ARGS")))
		return
	}
	run := func(args string) (string, int) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestTheRelayRefusesToStartVerboseForCogmerAI$")
		cmd.Env = append(os.Environ(), "COGMER_TEST_RELAY_ARGS="+args)
		var out strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
			return out.String(), cmd.ProcessState.ExitCode()
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			return out.String(), -1 // still serving
		}
	}
	for _, args := range []string{"-verbose -domain cogmer.ai -listen 127.0.0.1:0", "-verbose -listen 127.0.0.1:0"} {
		out, code := run(args)
		if code != 2 || !strings.Contains(out, "verbose") {
			t.Errorf("cogmer relay %s exited %d, want 2 with a refusal:\n%s", args, code, out)
		}
	}
	out, code := run("-verbose -domain cogmer.dev -listen 127.0.0.1:0")
	if code != -1 || !strings.Contains(out, "logging verbosely for cogmer.dev") {
		t.Errorf("cogmer relay for a staging domain exited %d:\n%s", code, out)
	}
}

// A line never carries an email address or a query, which an error can quote, and keeps a
// user's identifier and a relay address, which name public keys.
func TestAVerboseLineHidesEmailAddressesAndQueries(t *testing.T) {
	var got []string
	l := &verboseLog{component: "test", out: func(s string) { got = append(got, s) }}
	l.printf("sign-up of someone@example.org failed: Get \"wss://relay.example.test/accept?id=0123abcd\": refused")
	l.printf("user p256:AbC_dEf@example.test at cr://Zm9vYmFy@relay.example.test")
	if strings.Contains(got[0], "someone@") || strings.Contains(got[0], "0123abcd") {
		t.Errorf("a line kept an address or a query: %s", got[0])
	}
	if !strings.Contains(got[0], "@example.org") || !strings.Contains(got[0], "/accept?<query>") {
		t.Errorf("a line lost the address's domain or the route: %s", got[0])
	}
	if !strings.Contains(got[1], "p256:AbC_dEf@example.test") || !strings.Contains(got[1], "cr://Zm9vYmFy@relay.example.test") {
		t.Errorf("a line hid a public key: %s", got[1])
	}
}

// Two machines register with a relay, dial each other through it and sync a room, with the
// relay's and the daemons' verbose logs on. The lines name the requests, the connections with
// their addresses, the registrations and dials by machine key and the sync decisions, and none
// holds a private key, a signature, a dial's identifier, the room's identifier or what was said.
func TestVerboseLinesFromARealSyncCarryNoSecrets(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	out := func(s string) { mu.Lock(); lines = append(lines, s); mu.Unlock() }
	vlog = &verboseLog{component: "daemon", out: out}
	t.Cleanup(func() { vlog = nil })

	r := newRelayServer(testRelayConfig())
	r.v = &verboseLog{component: "relay", out: out}
	s := httptest.NewUnstartedServer(r.handler())
	s.Config.ConnState = r.v.connState("relay")
	s.Start()
	t.Cleanup(s.Close)
	base := "ws" + strings.TrimPrefix(s.URL, "http")
	relayAt(t, testDomain, base)

	roomID := "room-" + verboseRandom(t)
	a := newOfflinePeer(t, roomID, "verbose")
	b := newOfflinePeer(t, roomID, "verbose")
	introduce(t, a, b, roomID)
	atRelay := serveThroughRelay(t, base, a)
	serveThroughRelay(t, base, b)

	said := "said-" + verboseRandom(t)
	a.say(t, roomID, "sess-a", EventUserPrompt, said)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { b.d.syncPeer(atRelay, 50*time.Millisecond, stop); close(done) }()
	waitUntil(t, "b to take a's turn through the relay", 10*time.Second, func() bool {
		return len(eventIDs(t, b.store, roomID)) == 1
	})
	close(stop)
	<-done
	// The relay logs a dial's request when the dial's connection ends, and b keeps its
	// connection to a (D-303, a machine keeps one connection to each address it polls), so it is
	// closed here.
	b.d.dropSyncClient(atRelay)
	waitUntil(t, "the relay to log the dial's request", 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(strings.Join(lines, "\n"), "verbose relay: request /dial")
	})

	mu.Lock()
	all := strings.Join(lines, "\n")
	mu.Unlock()
	keyA := relayKey(a.d.id.private.Public().(ed25519.PublicKey))
	if testing.Verbose() {
		t.Log(all)
	}
	for _, want := range []string{
		"verbose relay: registered key=" + keyA, "verbose relay: dial joined key=" + keyA,
		"verbose relay: request /dial", "verbose relay: connection open",
		"verbose daemon: relay registered with", "verbose daemon: dial key=" + keyA,
		"verbose daemon: sync decision for", "verbose daemon: sync poll of",
		"verbose daemon: request /sync on=peer",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no line holds %q", want)
		}
	}
	var secrets []string
	for _, p := range []*offlinePeer{a, b} {
		priv := []byte(p.d.id.private)
		for _, k := range [][]byte{priv, priv[:32]} {
			secrets = append(secrets, base64.StdEncoding.EncodeToString(k), base64.RawURLEncoding.EncodeToString(k), hex.EncodeToString(k))
		}
	}
	secrets = append(secrets, roomID, said)
	for _, sec := range secrets {
		if strings.Contains(all, sec) {
			t.Errorf("a verbose line holds a secret %.12s…", sec)
		}
	}
	// A signature is 86 characters of base64url and a dial's identifier 32 of hex, and no
	// line carries anything that long but a machine key, which is 43.
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`[A-Za-z0-9_-]{60,}`), regexp.MustCompile(`[0-9a-f]{32}`)} {
		if m := re.FindString(all); m != "" {
			t.Errorf("a verbose line holds %q, which may be a signature or a dial's identifier", m)
		}
	}
}

func verboseRandom(t *testing.T) string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
