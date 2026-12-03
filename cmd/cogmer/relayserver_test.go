package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// testRelayConfig is the relay's own configuration with limits wide enough that only the limit a
// test sets is met.
func testRelayConfig() relayConfig {
	c := defaultRelayConfig()
	c.pingEvery, c.pingWait = time.Minute, time.Second
	c.maxPerIP, c.newPerSecond, c.newBurst = 1000, 1000, 1000
	c.answerWait = 3 * time.Second
	// The servers of a test are on loopback, which the relay's own client refuses to reach.
	c.certClient = &http.Client{Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c
}

// startTestRelay runs a relay on a port of its own and returns it with its ws:// URL.
func startTestRelay(t *testing.T, cfg relayConfig) (*relayServer, *httptest.Server, string) {
	t.Helper()
	r := newRelayServer(cfg)
	s := httptest.NewServer(r.handler())
	t.Cleanup(s.Close)
	return r, s, "ws" + strings.TrimPrefix(s.URL, "http")
}

func relayCount(r *relayServer, f func(*relayServer) int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return f(r)
}

func waitUntil(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("%s did not happen within %s", what, within)
}

func machinesAt(r *relayServer) int {
	return relayCount(r, func(r *relayServer) int { return len(r.machines) })
}

// registerByHand opens a machine's control connection and answers the challenge with a signature
// made by sign, and returns the connection and the relay's answer.
func registerByHand(t *testing.T, ctx context.Context, base string, pub ed25519.PublicKey, sign ed25519.PrivateKey) (*websocket.Conn, string, error) {
	t.Helper()
	c, _, err := websocket.Dial(ctx, base+"/serve?key="+keyText(pub), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, msg, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	challenge, ok := strings.CutPrefix(string(msg), "challenge ")
	if !ok {
		t.Fatalf("the relay opened with %q, not a challenge", msg)
	}
	if err := c.Write(ctx, websocket.MessageBinary, ed25519.Sign(sign, relayMessage(hostOfURL(base), challenge))); err != nil {
		t.Fatal(err)
	}
	_, msg, err = c.Read(ctx)
	return c, string(msg), err
}

// A key is registered only by a machine that signs the relay's challenge with it.
func TestTheRelayRegistersAKeyOnlyForWhoeverHoldsIt(t *testing.T) {
	r, _, base := startTestRelay(t, testRelayConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	victim, _, _ := ed25519.GenerateKey(rand.Reader)
	_, thief, _ := ed25519.GenerateKey(rand.Reader)
	if _, answer, err := registerByHand(t, ctx, base, victim, thief); err == nil {
		t.Fatalf("the relay answered %q to a signature by another key", answer)
	}
	if n := machinesAt(r); n != 0 {
		t.Fatal("a key was registered by a machine that does not hold it")
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	c, answer, err := registerByHand(t, ctx, base, pub, priv)
	if err != nil || answer != "ok" {
		t.Fatalf("a machine holding its key was refused: %q %v", answer, err)
	}
	defer c.CloseNow()
	go func() { _, _, _ = c.Read(ctx) }()
	waitUntil(t, "the registration", 2*time.Second, func() bool { return machinesAt(r) == 1 })
}

// A signature made for one relay registers nothing at another, since the relay's host is signed.
func TestARegistrationSignedForAnotherRelayIsRefused(t *testing.T) {
	_, _, base := startTestRelay(t, testRelayConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	c, _, err := websocket.Dial(ctx, base+"/serve?key="+keyText(pub), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_, msg, _ := c.Read(ctx)
	challenge, _ := strings.CutPrefix(string(msg), "challenge ")
	_ = c.Write(ctx, websocket.MessageBinary, ed25519.Sign(priv, relayMessage("relay.example", challenge)))
	if _, answer, err := c.Read(ctx); err == nil {
		t.Fatalf("a signature for another relay's host was answered %q", answer)
	}
}

// A dial to a key no machine has registered is refused at once, and never held (D-337).
func TestTheRelayRefusesADialToAnAbsentKeyAtOnce(t *testing.T) {
	_, _, base := startTestRelay(t, testRelayConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	start := time.Now()
	_, err := testDial(ctx, base, keyText(pub), relayProtoTLS)
	if status := refusedWith(err); status != http.StatusNotFound {
		t.Fatalf("want 404, got %v", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("the refusal took %s", took)
	}
}

// A machine that the relay has told "ok" is reached at once, however long the relay takes to enter
// its key, since whoever the machine tells dials it straight away and would otherwise be refused
// with 404 (D-337, the relay refuses a dial to a key no machine has registered at once).
func TestAMachineIsReachedAsSoonAsTheRelayAcceptsItsRegistration(t *testing.T) {
	r, _, base := startTestRelay(t, testRelayConfig())
	r.beforeRegister = func() { time.Sleep(300 * time.Millisecond) }
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	l := listenRelay(base, priv, false)
	t.Cleanup(func() { _ = l.Close() })
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the machine did not register with the relay in 5s")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := testDial(ctx, base, keyText(priv.Public().(ed25519.PublicKey)), relayProtoTLS)
	if err != nil {
		t.Fatalf("a dial just after the machine was told it is registered: %v", err)
	}
	_ = c.Close()
}

// testDial dials key through the relay at base for proto, as a machine or a page does, and returns
// the joined WebSocket as a connection.
func testDial(ctx context.Context, base, key, proto string) (net.Conn, error) {
	q := url.Values{"key": {key}, "proto": {proto}}
	c, resp, err := websocket.Dial(ctx, base+"/dial?"+q.Encode(), nil)
	if err != nil {
		if resp != nil {
			return nil, dialRefused(resp.StatusCode)
		}
		return nil, err
	}
	return websocket.NetConn(context.Background(), c, websocket.MessageBinary), nil
}

type dialRefused int

func (d dialRefused) Error() string { return fmt.Sprintf("the relay refused the dial with %d", int(d)) }

// refusedWith is the status a relay refused a dial with, or 0 when it did not.
func refusedWith(err error) int {
	var d dialRefused
	if errors.As(err, &d) {
		return int(d)
	}
	return 0
}

func keyText(pub ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(pub) }

func hostOfURL(base string) string {
	u, _ := url.Parse(base)
	return u.Host
}

// A dial names its protocol, and the relay passes it to the machine with the dial.
func TestTheRelayJoinsADialerToTheMachineAndPassesTheProtocol(t *testing.T) {
	r, _, base := startTestRelay(t, testRelayConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ctl, answer, err := registerByHand(t, ctx, base, pub, priv)
	if err != nil || answer != "ok" {
		t.Fatalf("registration: %q %v", answer, err)
	}
	defer ctl.CloseNow()
	machineSide := make(chan string, 1)
	go func() {
		_, msg, err := ctl.Read(ctx)
		if err != nil {
			return
		}
		f := strings.Fields(string(msg))
		if len(f) != 3 || f[0] != "dial" {
			machineSide <- "bad: " + string(msg)
			return
		}
		a, _, err := websocket.Dial(ctx, base+"/accept?id="+f[1], nil)
		if err != nil {
			return
		}
		defer a.CloseNow()
		_, got, err := a.Read(ctx)
		if err != nil {
			return
		}
		_ = a.Write(ctx, websocket.MessageBinary, append([]byte("echo "), got...))
		machineSide <- f[2]
		_, _, _ = a.Read(ctx)
	}()
	if _, err := testDial(ctx, base, keyText(pub), ""); err == nil {
		t.Error("a dial that names no protocol was relayed")
	}
	conn, err := testDial(ctx, base, keyText(pub), "test9")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "echo hello" {
		t.Fatalf("the machine's answer came back as %q %v", buf[:n], err)
	}
	if proto := <-machineSide; proto != "test9" {
		t.Errorf("the machine was told the dial is for %q", proto)
	}
	if n := relayCount(r, func(r *relayServer) int { return r.relayed }); n != 1 {
		t.Errorf("the relay counts %d relayed connections, want 1", n)
	}
}

// A later registration of a key replaces the earlier one, whose connection is closed.
func TestALaterRegistrationOfAKeyReplacesTheEarlier(t *testing.T) {
	r, _, base := startTestRelay(t, testRelayConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	first, _, err := registerByHand(t, ctx, base, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _, _, _ = first.Read(ctx); close(ended) }()
	second, _, err := registerByHand(t, ctx, base, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	defer second.CloseNow()
	go func() { _, _, _ = second.Read(ctx) }()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("the earlier registration's connection stayed open")
	}
	if n := machinesAt(r); n != 1 {
		t.Errorf("%d registrations of one key", n)
	}
}

// One address holds no more connections than the limit allows, and the address a proxy in front
// forwards is the one counted when the relay is told to read it.
func TestTheRelayLimitsTheConnectionsOfOneAddress(t *testing.T) {
	for _, forwarded := range []bool{false, true} {
		cfg := testRelayConfig()
		cfg.maxPerIP, cfg.forwardedFor = 2, forwarded
		_, _, base := startTestRelay(t, cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		header := func(ip string) *websocket.DialOptions {
			if !forwarded {
				return nil
			}
			return &websocket.DialOptions{HTTPHeader: http.Header{"X-Forwarded-For": {"203.0.113.9, " + ip}}}
		}
		for i := 0; i < 2; i++ {
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			c, _, err := websocket.Dial(ctx, base+"/serve?key="+keyText(pub), header("198.51.100.1"))
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
		}
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		_, resp, err := websocket.Dial(ctx, base+"/serve?key="+keyText(pub), header("198.51.100.1"))
		if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
			t.Errorf("forwarded=%v: a third connection from one address: want 429, got %v %v", forwarded, resp, err)
		}
		if forwarded {
			c, _, err := websocket.Dial(ctx, base+"/serve?key="+keyText(pub), header("198.51.100.2"))
			if err != nil {
				t.Errorf("a connection forwarded for another address was refused: %v", err)
			} else {
				c.CloseNow()
			}
		}
		cancel()
	}
}

// New connections from one address are limited to a rate, with a burst.
func TestTheRelayLimitsNewConnectionsFromOneAddress(t *testing.T) {
	cfg := testRelayConfig()
	cfg.newPerSecond, cfg.newBurst = 0.01, 3
	_, _, base := startTestRelay(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i := 0; i < 3; i++ {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		c, _, err := websocket.Dial(ctx, base+"/serve?key="+keyText(pub), nil)
		if err != nil {
			t.Fatalf("connection %d of the burst: %v", i+1, err)
		}
		c.CloseNow()
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, resp, err := websocket.Dial(ctx, base+"/serve?key="+keyText(pub), nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("a connection past the burst: want 429, got %v %v", resp, err)
	}
}

// startEchoMachine registers a key and answers every dial by sending back what it receives.
func startEchoMachine(t *testing.T, ctx context.Context, base string) ed25519.PublicKey {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ctl, answer, err := registerByHand(t, ctx, base, pub, priv)
	if err != nil || answer != "ok" {
		t.Fatalf("registration: %q %v", answer, err)
	}
	t.Cleanup(func() { ctl.CloseNow() })
	go func() {
		for {
			_, msg, err := ctl.Read(ctx)
			if err != nil {
				return
			}
			f := strings.Fields(string(msg))
			go func() {
				a, _, err := websocket.Dial(ctx, base+"/accept?id="+f[1], nil)
				if err != nil {
					return
				}
				defer a.CloseNow()
				for {
					typ, m, err := a.Read(ctx)
					if err != nil {
						return
					}
					if a.Write(ctx, typ, m) != nil {
						return
					}
				}
			}()
		}
	}()
	return pub
}

// One key's relayed connections carry no more bytes in a day than the limit, and a dial to a key
// that has carried them is refused until the day ends.
func TestTheRelayLimitsTheBytesOneKeyCarriesInADay(t *testing.T) {
	cfg := testRelayConfig()
	cfg.keyBytesPerDay = 100 << 10
	_, _, base := startTestRelay(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pub := startEchoMachine(t, ctx, base)
	conn, err := testDial(ctx, base, keyText(pub), "echo")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	chunk := make([]byte, 16<<10)
	buf := make([]byte, len(chunk))
	carried := 0
	for i := 0; i < 20; i++ {
		if _, err := conn.Write(chunk); err != nil {
			break
		}
		got := 0
		for got < len(chunk) {
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, err := conn.Read(buf)
			if err != nil {
				break
			}
			got += n
		}
		if got < len(chunk) {
			break
		}
		carried += 2 * len(chunk)
	}
	if carried > int(cfg.keyBytesPerDay) {
		t.Fatalf("one key carried %d bytes against a limit of %d", carried, cfg.keyBytesPerDay)
	}
	if carried == 0 {
		t.Fatal("nothing was carried under the limit")
	}
	_, err = testDial(ctx, base, keyText(pub), "echo")
	if refusedWith(err) != http.StatusTooManyRequests {
		t.Errorf("a dial to a key over its day's bytes: want 429, got %v", err)
	}
}

// A relayed connection carries bytes no faster than its rate once its burst is spent.
func TestTheRelayLimitsTheRateOfARelayedConnection(t *testing.T) {
	cfg := testRelayConfig()
	cfg.bytesPerSecond, cfg.bytesBurst = 64<<10, 64<<10
	_, _, base := startTestRelay(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pub := startEchoMachine(t, ctx, base)
	conn, err := testDial(ctx, base, keyText(pub), "echo")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// 64KB out and 64KB back is the burst, and 32KB more each way waits a second at the rate.
	start := time.Now()
	chunk := make([]byte, 32<<10)
	buf := make([]byte, len(chunk))
	for i := 0; i < 3; i++ {
		if _, err := conn.Write(chunk); err != nil {
			t.Fatal(err)
		}
		for got := 0; got < len(chunk); {
			n, err := conn.Read(buf)
			if err != nil {
				t.Fatal(err)
			}
			got += n
		}
	}
	if took := time.Since(start); took < 800*time.Millisecond {
		t.Errorf("192KB passed a relay limited to 64KB a second after a 64KB burst in %s", took)
	}
}

// A connection that stops answering pings is closed, and a machine's registration ends with it.
func TestTheRelayClosesAConnectionThatStopsAnswering(t *testing.T) {
	cfg := testRelayConfig()
	cfg.pingEvery, cfg.pingWait = 50*time.Millisecond, 50*time.Millisecond
	r, _, base := startTestRelay(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	c, answer, err := registerByHand(t, ctx, base, pub, priv)
	if err != nil || answer != "ok" {
		t.Fatalf("registration: %q %v", answer, err)
	}
	defer c.CloseNow()
	// Nothing reads c on this side from here, so no ping is answered.
	waitUntil(t, "the end of a registration that answers no ping", 2*time.Second, func() bool {
		return relayCount(r, func(r *relayServer) int { return r.conns }) == 0 && machinesAt(r) == 0
	})
}

// The health endpoint answers with the relay's counts.
func TestTheRelaysHealthEndpointAnswersWithItsCounts(t *testing.T) {
	r, s, base := startTestRelay(t, testRelayConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	startEchoMachine(t, ctx, base)
	waitUntil(t, "the registration", 2*time.Second, func() bool { return machinesAt(r) == 1 })
	resp, err := http.Get(s.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var counts map[string]int
	if err := json.NewDecoder(resp.Body).Decode(&counts); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("health: %d %v", resp.StatusCode, err)
	}
	if counts["machines"] != 1 || counts["conns"] != 1 {
		t.Errorf("health counts %v, want one machine on one connection", counts)
	}
}
