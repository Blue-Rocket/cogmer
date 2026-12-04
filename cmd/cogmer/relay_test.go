package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// useTestRelay runs a relay for one test and has it serve as the relay of the test's domain, which
// the daemon registers with.
func useTestRelay(t *testing.T) (*relayServer, *httptest.Server, string) {
	t.Helper()
	r, s, base := startTestRelay(t, testRelayConfig())
	relayAt(t, testDomain, base)
	return r, s, base
}

// testRelayDomain is the domain each test relay's base serves, as relayAt set it.
var testRelayDomain sync.Map

// relayAt has relay.<domain> reached at base for the rest of the test, as a resolver would send
// the name to the relay that serves it.
func relayAt(t *testing.T, domain, base string) {
	t.Helper()
	saved := relayHostURL
	relayHostURL = func(host string) string {
		if host == "relay."+domain {
			return base
		}
		return saved(host)
	}
	testRelayDomain.Store(base, domain)
	t.Cleanup(func() { relayHostURL = saved; testRelayDomain.Delete(base) })
}

// advertiseAs records addr as the address this process's daemon advertises, as a daemon records
// its relay address when it starts.
func advertiseAs(t *testing.T, addr string) {
	t.Helper()
	if err := recordEndpoint(addr); err != nil {
		t.Fatal(err)
	}
}

// relayDomainAt is the domain whose relay base is, testDomain when no test named one.
func relayDomainAt(base string) string {
	if d, ok := testRelayDomain.Load(base); ok {
		return d.(string)
	}
	return testDomain
}

// serveThroughRelay registers p's machine key with the relay and serves p's peer routes over TLS on
// the connections dialers open through it, as the daemon does, and returns p's relay address.
func serveThroughRelay(t *testing.T, base string, p *offlinePeer) string {
	t.Helper()
	conf, err := p.d.serverConfig()
	if err != nil {
		t.Fatal(err)
	}
	l := listenRelay(base, p.d.id.private, false)
	srv := peerServer(p.d.PeerRoutes())
	go func() { _ = srv.Serve(peerListener(l, conf)) }()
	t.Cleanup(func() { _ = srv.Close(); _ = l.Close() })
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the machine did not register with the relay in 5s")
	}
	return relayEndpoint(p.d.id.private.Public().(ed25519.PublicKey), relayDomainAt(base))
}

func keyOfRelayAddress(t *testing.T, addr string) string {
	t.Helper()
	e, err := ParseEndpoint(addr)
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := splitRelayValue(e.Value)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// A relay address is the machine key, with the relay's host only when the machine's domain is not
// cogmer's, and it reads back as the key it was made from.
func TestARelayAddressIsTheMachineKeyAndNamesOnlyARelayOtherThanCogmers(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	if got, want := relayEndpoint(pub, defaultDomain), "cr://"+relayKey(pub); got != want {
		t.Errorf("cogmer's relay: %q, want %q", got, want)
	}
	other := relayEndpoint(pub, "example.org")
	if other != "cr://"+relayKey(pub)+"@relay.example.org" {
		t.Errorf("another domain's relay: %q", other)
	}
	e, err := ParseEndpoint(other)
	if err != nil || e.Scheme != schemeRelay {
		t.Fatalf("%q parsed as %+v, %v", other, e, err)
	}
	key, host, err := splitRelayValue(e.Value)
	if err != nil || key != relayKey(pub) || host != "relay.example.org" {
		t.Errorf("read back as %q at %q, %v", key, host, err)
	}
	if relayURLFor("") != defaultRelayURL || relayURLFor("relay.example.org") != "wss://relay.example.org" {
		t.Error("an address's relay is not found from its host")
	}
	if relayBaseURL("example.org") != "wss://relay.example.org" || relayBaseURL(defaultDomain) != defaultRelayURL {
		t.Error("a daemon registers somewhere other than its domain's relay")
	}
	if _, _, err := splitRelayValue("not-a-key"); err == nil {
		t.Error("a relay address that names no key was read")
	}
}

// An address that names a relay at a host other than relay.<domain> is read, since a record may
// hold one, and is not dialed, since no daemon registers anywhere but its domain's relay.
func TestAnAddressNamingARelayOutsideEveryDomainIsNotDialed(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	d := theRelayDialer()
	for _, host := range []string{"myrelay.example.org", "relay.example.org:8443", "127.0.0.1:4790"} {
		e, err := ParseEndpoint("cr://" + relayKey(pub) + "@" + host)
		if err != nil {
			t.Fatalf("an address naming %s was not read: %v", host, err)
		}
		_, err = d.Dial(context.Background(), e)
		if err == nil || !strings.Contains(err.Error(), "not the relay of a domain") {
			t.Errorf("an address naming the relay at %s was dialed: %v", host, err)
		}
	}
}

// Two machines exchange a sync through the relay, each polling the other at its key, with TLS pinned
// to the other's key inside the relayed WebSocket (D-338).
func TestTwoMachinesSyncThroughTheRelay(t *testing.T) {
	const roomID, roomName = "room-relay", "relay-room"
	_, _, base := useTestRelay(t)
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
	if got := theRelayDialer().lastPath(keyOfRelayAddress(t, atRelay)); got != "relay" {
		t.Errorf("b reached a by %q, want the relay", got)
	}
}

// A machine that holds a key other than the one dialed is refused by the TLS pin, through the relay
// as over TCP: the relay joins a dialer to whoever registered the key, and only the key's holder can.
func TestTheRelayedConnectionIsPinnedToTheDialedMachinesKey(t *testing.T) {
	_, _, base := useTestRelay(t)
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

// A dial to a machine that is not registered fails at once with the relay's word for it.
func TestADialToAMachineNotRegisteredFailsAtOnceAndSaysWhy(t *testing.T) {
	_, _, base := useTestRelay(t)
	a := newOfflinePeer(t, "room-absent", "absent")
	b := newOfflinePeer(t, "room-absent", "absent")
	introduce(t, a, b, "room-absent")
	addr := relayEndpoint(a.d.id.private.Public().(ed25519.PublicKey), relayDomainAt(base))
	start := time.Now()
	_, err := b.d.pullFrom(addr)
	if err == nil || !strings.Contains(err.Error(), "no machine registered at that key") {
		t.Fatalf("a pull from a machine not registered: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the refusal took %s", took)
	}
}

// A machine with a public name is dialed there, and the relay is not used (D-338).
func TestAMachineWithAPublicNameIsDialedThere(t *testing.T) {
	_, _, base := useTestRelay(t)
	a := newOfflinePeer(t, "room-direct", "direct")
	b := newOfflinePeer(t, "room-direct", "direct")
	introduce(t, a, b, "room-direct")
	atRelay := serveThroughRelay(t, base, a)
	key := keyOfRelayAddress(t, atRelay)
	d := theRelayDialer()
	d.setDirectName(key, a.addr)
	t.Cleanup(func() { d.setDirectName(key, "") })
	a.say(t, "room-direct", "sess-a", EventUserPrompt, "direct")
	if _, err := b.d.pullFrom(atRelay); err != nil {
		t.Fatal(err)
	}
	if got := d.lastPath(key); got != "direct" {
		t.Errorf("a machine with a reachable public name was reached by %q", got)
	}
}

// A public name that does not connect within about a second falls back to the relay, one refused at
// once falls back at once, and a dialer that fell back goes to the relay at once for a while.
func TestAPublicNameThatDoesNotConnectFallsBackToTheRelay(t *testing.T) {
	_, _, base := useTestRelay(t)
	a := newOfflinePeer(t, "room-fallback", "fallback")
	b := newOfflinePeer(t, "room-fallback", "fallback")
	introduce(t, a, b, "room-fallback")
	atRelay := serveThroughRelay(t, base, a)
	key := keyOfRelayAddress(t, atRelay)
	d := theRelayDialer()
	d.setDirectName(key, "192.0.2.1:443")
	saved := relayDirectDial
	t.Cleanup(func() { relayDirectDial = saved; d.setDirectName(key, "") })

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
	health := func() time.Duration {
		conf, err := b.d.clientConfig(a.d.id.PeerID)
		if err != nil {
			t.Fatal(err)
		}
		client, err := clientFor(atRelay, 10*time.Second, conf)
		if err != nil {
			t.Fatal(err)
		}
		defer client.CloseIdleConnections()
		start := time.Now()
		resp, err := client.Get(peerURL("/healthz"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return time.Since(start)
	}
	for _, c := range cases {
		relayDirectDial = c.dial
		d.mu.Lock()
		delete(d.viaRelay, key)
		d.mu.Unlock()
		took := health()
		if got := d.lastPath(key); got != "relay" {
			t.Errorf("%s: reached by %q, want the relay", c.name, got)
		}
		if took < c.min || took > c.max {
			t.Errorf("%s: answered through the relay in %s, want between %s and %s", c.name, took, c.min, c.max)
		}
	}
	relayDirectDial = cases[0].dial
	if took := health(); took >= relayFallbackAfter {
		t.Errorf("a machine that answered through the relay last time waited %s on its name", took)
	}
}

// A machine whose user is reached only through the relay dials an overlay address at the key of the
// machine recorded there, through the relay, and starts no overlay (D-342).
func TestARelayOnlyMachineDialsAnOverlayAddressAtItsMachinesKey(t *testing.T) {
	_, _, base := useTestRelay(t)
	relayAt(t, defaultDomain, base) // where a machine of the move release registers
	a := newOfflinePeer(t, "room-mixed", "mixed")
	b := newOfflinePeer(t, "room-mixed", "mixed")
	introduce(t, a, b, "room-mixed")
	serveThroughRelay(t, base, a)
	const overlay = "tc://an-overlay-address-of-a"
	if err := b.d.members.RecordMachineAddress(a.d.id.PeerID, a.d.id.Peer(), overlay); err != nil {
		t.Fatal(err)
	}
	saved := dialers[schemeTailcat]
	RegisterDialer(schemeTailcat, overlayByRelay{machineAt: b.d.members.MachineAt})
	t.Cleanup(func() { RegisterDialer(schemeTailcat, saved) })

	a.say(t, "room-mixed", "sess-a", EventUserPrompt, "through the relay")
	n, err := b.d.pullFrom(overlay)
	if err != nil || n != 1 {
		t.Fatalf("a pull at the overlay address through the relay took %d, %v", n, err)
	}
	if _, err := b.d.pullFrom("tc://an-address-nobody-holds"); err == nil || !strings.Contains(err.Error(), "only through cogmer's relay") {
		t.Errorf("an overlay address with no machine recorded: %v", err)
	}
}

// The machine an address is recorded for is found by the address, preferring a row that names a
// machine apart from its user.
func TestTheMachineAtAnAddressIsFoundFromTheRecords(t *testing.T) {
	a := newOfflinePeer(t, "room-at", "at")
	m := a.d.members
	if got := m.MachineAt("tc://nobody"); got != "" {
		t.Errorf("an address nobody holds names %q", got)
	}
	user, machine := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.SetMachineEndpoint(user, user, "tc://x"); err != nil {
		t.Fatal(err)
	}
	if got := m.MachineAt("tc://x"); got != user {
		t.Errorf("a bootstrap row names %q, want the key it is recorded under", got)
	}
	if err := m.RecordMachineAddress(machine, user, "tc://x"); err != nil {
		t.Fatal(err)
	}
	if got := m.MachineAt("tc://x"); got != machine {
		t.Errorf("an address recorded for a machine names %q, want the machine", got)
	}
}

// The daemon's registration and dials reach the relay through the proxy the environment names, as a
// cloud session's and a Cowork sandbox's traffic has to, over TLS to the relay.
func TestTheRelayIsReachedThroughAProxy(t *testing.T) {
	r := newRelayServer(testRelayConfig())
	s := httptest.NewTLSServer(r.handler())
	t.Cleanup(s.Close)
	base := "wss" + strings.TrimPrefix(s.URL, "https")
	relayAt(t, testDomain, base)

	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect {
			http.Error(w, "this proxy only tunnels", http.StatusMethodNotAllowed)
			return
		}
		connects.Add(1)
		up, err := net.Dial("tcp", req.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, _ := w.(http.Hijacker)
		down, buf, err := hj.Hijack()
		if err != nil {
			up.Close()
			return
		}
		_, _ = down.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { _, _ = io.Copy(up, buf); up.Close() }()
		go func() { _, _ = io.Copy(down, up); down.Close() }()
	}))
	t.Cleanup(proxy.Close)
	proxyURL, _ := url.Parse(proxy.URL)
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	saved := relayHTTPClient
	relayHTTPClient = &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{RootCAs: roots}}}
	t.Cleanup(func() { relayHTTPClient = saved })

	a := newOfflinePeer(t, "room-proxy", "proxy")
	b := newOfflinePeer(t, "room-proxy", "proxy")
	introduce(t, a, b, "room-proxy")
	atRelay := serveThroughRelay(t, base, a)
	a.say(t, "room-proxy", "sess-a", EventUserPrompt, "through a proxy")
	if n, err := b.d.pullFrom(atRelay); err != nil || n != 1 {
		t.Fatalf("a pull through the relay behind a proxy took %d, %v", n, err)
	}
	if connects.Load() < 3 {
		t.Errorf("the proxy tunneled %d connections, want the registration, the dial and the machine's side", connects.Load())
	}
}

// The self-check passes once the relay holds the registration and a dial of the machine's own key
// gets through, and fails, saying why, when the relay is gone (D-196).
func TestTheSelfCheckDialsTheMachinesOwnKeyThroughTheRelay(t *testing.T) {
	r, s, base := useTestRelay(t)
	a := newOfflinePeer(t, "room-self", "self")
	conf, err := a.d.serverConfig()
	if err != nil {
		t.Fatal(err)
	}
	l := listenRelay(base, a.d.id.private, false)
	t.Cleanup(func() { _ = l.Close() })
	srv := peerServer(a.d.PeerRoutes())
	go func() { _ = srv.Serve(peerListener(l, conf)) }()
	t.Cleanup(func() { _ = srv.Close() })
	check := relaySelfCheck(l)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sc := check(ctx)
	if !sc.Overlay || !sc.Reached || sc.Relay != relayHostOf(base) {
		t.Fatalf("a registered machine's check: %+v", sc)
	}
	s.Close()
	dropRegistrations(r)
	waitUntil(t, "the registration to end", 3*time.Second, func() bool { return l.Registered() == "" })
	ctx2, cancel2 := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel2()
	if sc := check(ctx2); sc.Reached || !strings.Contains(sc.Error, "not registered") {
		t.Errorf("a machine whose relay is gone: %+v", sc)
	}
}

// dropRegistrations closes every machine's control connection, as a relay that restarts does.
func dropRegistrations(r *relayServer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.machines {
		m.c.CloseNow()
	}
}

// A machine registers again when the relay drops its connection.
func TestAMachineRegistersAgainWhenTheRelayDropsIt(t *testing.T) {
	r, _, base := useTestRelay(t)
	_, priv, _ := ed25519.GenerateKey(nil)
	l := listenRelay(base, priv, false)
	t.Cleanup(func() { _ = l.Close() })
	<-l.first
	dropRegistrations(r)
	waitUntil(t, "the registration to end", 2*time.Second, func() bool { return machinesAt(r) == 0 })
	waitUntil(t, "a second registration", 5*time.Second, func() bool { return machinesAt(r) == 1 && l.Registered() != "" })
}

// The status a command reads says whether a relay address leads anywhere, as it does for an overlay
// address.
func TestARelayAddressIsCheckedByTheDaemonBeforeItIsHandedOut(t *testing.T) {
	setHome(t, t.TempDir())
	t.Setenv("COGMER_ADDR", "127.0.0.1:1")
	ok, why, _ := checkReachable("cr://" + strings.Repeat("A", 43))
	if ok || !strings.Contains(why, "not running") {
		t.Errorf("a relay address with no daemon: %v %q", ok, why)
	}
}

// A machine is reached through the relay, and reaches a machine of the move release, which
// advertises an overlay address, at that machine's key: the colleague receives the passkey user's
// turn at the relay address, and the passkey user's machine receives the colleague's at the
// colleague's overlay address, both through the relay (D-342, a machine is reached through its
// domain's relay or at a hosted machine's certified public name).
func TestAPasskeyMadeUserIsReachedOnlyThroughTheRelayAndReachesAnOverlayColleague(t *testing.T) {
	_, _, base := useTestRelay(t)
	relayAt(t, defaultDomain, base) // where a machine of the move release registers
	a := newMachine(t)
	user := makePasskeyUser(t, a, newSoftPasskey(t))
	room := foundAndSay(t, a, "FROM THE PASSKEY")
	ben := newTestUser(t)
	bp := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"), ben)
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {bp.d.members, user}} {
		if err := pair.m.Allow(pair.peer, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	a.use(t)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	store, err := a.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	ap := &offlinePeer{d: a.d, store: store, addr: a.addr}
	atRelay := serveThroughRelay(t, base, ap)
	serveThroughRelay(t, base, bp)

	for i := 0; i < 3 && !has(t, bp, room.RoomID, "FROM THE PASSKEY"); i++ {
		if _, err := bp.d.pullFrom(atRelay); err != nil {
			t.Fatalf("the colleague's pull from the passkey user's relay address: %v", err)
		}
	}
	if !has(t, bp, room.RoomID, "FROM THE PASSKEY") {
		t.Fatal("the colleague did not receive the passkey user's turn through the relay")
	}
	if got := theRelayDialer().lastPath(keyOfRelayAddress(t, atRelay)); got != "relay" {
		t.Errorf("the colleague reached the passkey user's machine by %q, want the relay", got)
	}

	const overlay = "tc://an-overlay-address-of-ben"
	if err := a.d.members.RecordMachineAddress(bp.d.id.PeerID, bp.d.id.Peer(), overlay); err != nil {
		t.Fatal(err)
	}
	saved := dialers[schemeTailcat]
	RegisterDialer(schemeTailcat, overlayByRelay{machineAt: a.d.members.MachineAt})
	t.Cleanup(func() { RegisterDialer(schemeTailcat, saved) })
	bp.say(t, room.RoomID, "sess-b", EventUserPrompt, "FROM THE OVERLAY")
	for i := 0; i < 3 && !has(t, ap, room.RoomID, "FROM THE OVERLAY"); i++ {
		if _, err := a.d.pullFrom(overlay); err != nil {
			t.Fatalf("the passkey user's pull at the colleague's overlay address: %v", err)
		}
	}
	if !has(t, ap, room.RoomID, "FROM THE OVERLAY") {
		t.Fatal("the passkey user did not receive the colleague's turn through the relay")
	}
}
