package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// forwardFixture is two relays on two domains the root certifies, the own relay at ownDomain and
// the far one at testDomain, a server of each domain's operator certificate, and the far domain's
// wake host.
type forwardFixture struct {
	root          *softPasskey
	own, far      *relayServer
	ownBase       string // ws:// or wss://
	farBase       string // ws://
	farOperator   *testOperator
	ownOperator   *testOperator
	certs         map[string]OperatorCert
	wake          *wakeHost
	farRelayCalls *sync.Map
	// wakeFor is what each post to the far domain's wake host said it was for, in order.
	wakeFor []string
}

const ownDomain = "own.test"

func newForwardFixture(t *testing.T, ownTLS bool) *forwardFixture {
	t.Helper()
	f := &forwardFixture{root: newSoftRoot(t), certs: map[string]OperatorCert{}, farRelayCalls: &sync.Map{}}
	withRoots(t, f.root)
	now := time.Now()
	f.ownOperator = &testOperator{key: stateKeyFrom("operator/own")}
	f.ownOperator.cert = signOperator(t, f.root, ownDomain, f.ownOperator.key, now.Add(-time.Hour), now.Add(time.Hour))
	f.farOperator = &testOperator{key: stateKeyFrom("operator/far")}
	f.farOperator.cert = signOperator(t, f.root, testDomain, f.farOperator.key, now.Add(-time.Hour), now.Add(time.Hour))
	f.certs[ownDomain], f.certs[testDomain] = f.ownOperator.cert, f.farOperator.cert

	certSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := f.certs[strings.Trim(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(c)
	}))
	t.Cleanup(certSrv.Close)

	f.wake = &wakeHost{pings: map[string]int{}}
	wakeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.wake.mu.Lock()
		f.wake.pings[strings.TrimPrefix(r.URL.Path, "/")]++
		f.wakeFor = append(f.wakeFor, r.Header.Get(relayWakeForHeader))
		f.wake.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(wakeSrv.Close)

	farCfg := testRelayConfig()
	farCfg.domain, farCfg.wakeBase = testDomain, wakeSrv.URL
	// A peer relay's bucket refills slowly here, so that it stays after its connections end and
	// shows whom the far relay counted them against.
	farCfg.peerNewPerSecond, farCfg.peerNewBurst = 0.001, 1000
	farCfg.certURL = func(d string) string { return certSrv.URL + "/" + d }
	f.far = newRelayServer(farCfg)
	farSrv := httptest.NewServer(f.far.handler())
	t.Cleanup(farSrv.Close)
	f.farBase = "ws" + strings.TrimPrefix(farSrv.URL, "http")

	ownCfg := testRelayConfig()
	ownCfg.domain = ownDomain
	ownCfg.certURL = func(d string) string { return certSrv.URL + "/" + d }
	ownCfg.peerRelay = func(d string) string {
		f.farRelayCalls.Store(d, true)
		if d == testDomain {
			return farSrv.URL
		}
		return "http://127.0.0.1:1" // a relay of a domain the test runs none for
	}
	f.own = newRelayServer(ownCfg)
	relayPub, relayPriv, _ := ed25519.GenerateKey(nil)
	f.own.ident.Store(&relayIdentity{priv: relayPriv, creds: relayCredentials{Operator: f.ownOperator.cert,
		Relay: CertifyRelay(f.ownOperator.key.priv, ownDomain, relayPub, now.Add(-time.Hour), now.Add(time.Hour))}})
	var ownSrv *httptest.Server
	if ownTLS {
		ownSrv = httptest.NewTLSServer(f.own.handler())
		f.ownBase = "wss" + strings.TrimPrefix(ownSrv.URL, "https")
	} else {
		ownSrv = httptest.NewServer(f.own.handler())
		f.ownBase = "ws" + strings.TrimPrefix(ownSrv.URL, "http")
	}
	t.Cleanup(ownSrv.Close)
	return f
}

// dialer points the daemon's relay dialer at the own relay as its user's.
func (f *forwardFixture) dialer(t *testing.T) *relayDialer {
	t.Helper()
	d := theRelayDialer()
	d.setOwn(f.ownBase, ownDomain)
	t.Cleanup(func() { d.setOwn("", "") })
	relayAt(t, ownDomain, f.ownBase)
	return d
}

// farAddress is the relay address of p registered at the far relay, as a colleague's record
// names it: at relay.<domain>.
func (f *forwardFixture) farAddress(t *testing.T, p *offlinePeer) string {
	t.Helper()
	serveThroughRelay(t, f.farBase, p)
	return relayEndpoint(p.d.id.private.Public().(ed25519.PublicKey), testDomain)
}

// A machine whose relay is on another domain is dialed through the dialer's own relay, which
// forwards the dial to the other domain's relay, and the two machines sync with peer TLS pinned
// to each other's key running end to end inside (D-408, a daemon reaches a machine on another
// domain through its own domain's relay, which forwards to that domain's relay).
func TestADialToAnotherDomainIsForwardedByTheOwnRelayWithPeerTLSEndToEnd(t *testing.T) {
	f := newForwardFixture(t, false)
	const roomID = "room-forward"
	a := newOfflinePeer(t, roomID, "forward")
	b := newOfflinePeer(t, roomID, "forward")
	stranger := newOfflinePeer(t, roomID, "forward")
	introduce(t, a, b, roomID)
	atB := f.farAddress(t, b)
	f.dialer(t)

	b.say(t, roomID, "sess-b", EventUserPrompt, "from another domain")
	if n, err := a.d.pullFrom(atB); err != nil || n != 1 {
		t.Fatalf("a pull forwarded to the other domain's relay took %d, %v", n, err)
	}
	if _, ok := f.farRelayCalls.Load(testDomain); !ok {
		t.Error("the own relay did not forward to the other domain's relay")
	}
	if got := theRelayDialer().lastPath(keyOfRelayAddress(t, atB)); got != "relay" {
		t.Errorf("b was reached by %q, want the relay", got)
	}
	if relayCount(f.far, func(r *relayServer) int {
		if r.buckets["relay of "+ownDomain] == nil {
			return 0
		}
		return 1
	}) != 1 {
		t.Error("the far relay did not count the forwarded dial as the own domain's relay")
	}

	// The pin holds through two relays: a machine registered at the far relay under its own key is
	// refused when a is told it is b.
	atStranger := f.farAddress(t, stranger)
	if _, err := get(t, a.d, atStranger, b.d.id.PeerID); err == nil {
		t.Error("a forwarded connection to a machine holding another key passed the pin")
	}
}

// The relay forwards only to a domain whose operator certificate the root signed, counts now and
// is not revoked, and refuses a dial or a wake request for any other at once (D-408).
func TestTheRelayForwardsOnlyToADomainTheRootCertifiesNow(t *testing.T) {
	f := newForwardFixture(t, false)
	now := time.Now()
	ended := &testOperator{key: stateKeyFrom("operator/ended")}
	f.certs["ended.test"] = signOperator(t, f.root, "ended.test", ended.key, now.Add(-2*time.Hour), now.Add(-time.Hour))
	revoked := &testOperator{key: stateKeyFrom("operator/revoked")}
	f.certs["revoked.test"] = signOperator(t, f.root, "revoked.test", revoked.key, now.Add(-time.Hour), now.Add(time.Hour))
	if took, err := f.own.holdRevocations(signRevocations(t, f.root, 1, revoked.key.id)); err != nil || !took {
		t.Fatalf("the relay did not take the revocation list: %v %v", took, err)
	}
	otherRoot := newSoftRoot(t)
	forged := &testOperator{key: stateKeyFrom("operator/forged")}
	f.certs["forged.test"] = signOperator(t, otherRoot, "forged.test", forged.key, now.Add(-time.Hour), now.Add(time.Hour))

	pub, _, _ := ed25519.GenerateKey(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, via := range []string{"uncertified.test", "ended.test", "revoked.test", "forged.test"} {
		q := url.Values{"key": {keyText(pub)}, "proto": {relayProtoTLS}, "via": {via}}
		_, resp, err := websocket.Dial(ctx, f.ownBase+"/dial?"+q.Encode(), nil)
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Errorf("a dial forwarded to %s: %v, status %v, want 403", via, err, resp)
		}
		wq := url.Values{"name": {"m1." + via}, "via": {via}}
		wr, err := http.Post(httpOf(f.ownBase)+"/wake?"+wq.Encode(), "", nil)
		if err != nil || wr.StatusCode != http.StatusForbidden {
			t.Errorf("a wake request forwarded to %s: %v %v, want 403", via, err, wr)
		} else {
			wr.Body.Close()
		}
		if _, ok := f.farRelayCalls.Load(via); ok {
			t.Errorf("the relay contacted the relay of %s", via)
		}
	}
	// The certified domain is forwarded to, and its absent machine refused as the far relay
	// refuses it, with 404 (D-337).
	q := url.Values{"key": {keyText(pub)}, "proto": {relayProtoTLS}, "via": {testDomain}}
	if _, resp, err := websocket.Dial(ctx, f.ownBase+"/dial?"+q.Encode(), nil); err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Errorf("a dial forwarded to a certified domain for an absent key: %v, %v, want 404", err, resp)
	}
}

// A relay that presents a key its operator's key certifies is counted by the relay it forwards to
// as that operator's relay, under the peer limits, and a request with no proof, a proof for
// another relay or a tampered one is counted by its address under the address's limits (D-408;
// D-339, the relay limits connections, new connections, dials to one key, message size and
// bytes).
func TestARelayProvesItsOperatorAndIsLimitedAsAPeer(t *testing.T) {
	f := newForwardFixture(t, false)
	f.far.cfg.maxPerIP, f.far.cfg.peerMaxConns = 1, 3
	u, _ := url.Parse("http://relay." + testDomain + "/dial?key=k&proto=tls1")
	signedFor := func(domain string, target *url.URL) *http.Request {
		req := httptest.NewRequest(http.MethodGet, u.String(), nil)
		req.Header.Set(relayPeerHeader, f.own.ident.Load().header(domain, target, time.Now()))
		return req
	}
	signed := func(target *url.URL) *http.Request { return signedFor(testDomain, target) }
	first := signed(u)
	if got := f.far.peerDomain(first); got != ownDomain {
		t.Fatalf("a signed request is counted as the relay of %q, want %s", got, ownDomain)
	}
	if got := f.far.peerDomain(first); got != "" {
		t.Errorf("a proof taken once counted again as the relay of %q", got)
	}
	if got := f.far.peerDomain(signedFor("elsewhere.test", u)); got != "" {
		t.Errorf("a proof made for another relay counted as the relay of %q", got)
	}
	// A proof the relay of elsewhere.test received counts at no other relay, whatever host the
	// request names.
	elsewhere, _ := url.Parse("http://relay.elsewhere.test/dial?key=k&proto=tls1")
	misused := httptest.NewRequest(http.MethodGet, elsewhere.String(), nil)
	misused.Header.Set(relayPeerHeader, f.own.ident.Load().header("elsewhere.test", elsewhere, time.Now()))
	if got := f.far.peerDomain(misused); got != "" {
		t.Errorf("a proof made for the relay of elsewhere.test counted here as the relay of %q", got)
	}
	other, _ := url.Parse("http://relay." + testDomain + "/dial?key=other&proto=tls1")
	if got := f.far.peerDomain(signed(other)); got != "" {
		t.Errorf("a proof made for another dial counted as the relay of %q", got)
	}
	old := httptest.NewRequest(http.MethodGet, u.String(), nil)
	old.Header.Set(relayPeerHeader, f.own.ident.Load().header(testDomain, u, time.Now().Add(-10*time.Minute)))
	if got := f.far.peerDomain(old); got != "" {
		t.Errorf("a proof ten minutes old counted as the relay of %q", got)
	}
	// A relay key that its own operator did not certify proves nothing.
	_, strayPriv, _ := ed25519.GenerateKey(nil)
	stray := &relayIdentity{priv: strayPriv, creds: f.own.ident.Load().creds}
	sreq := httptest.NewRequest(http.MethodGet, u.String(), nil)
	sreq.Header.Set(relayPeerHeader, stray.header(testDomain, u, time.Now()))
	if got := f.far.peerDomain(sreq); got != "" {
		t.Errorf("a key the operator did not certify counted as the relay of %q", got)
	}

	var releases []func()
	defer func() {
		for _, r := range releases {
			r()
		}
	}()
	for i := 0; i < 3; i++ {
		rel, ok := f.far.admit(httptest.NewRecorder(), signed(u))
		if !ok {
			t.Fatalf("connection %d from the peer relay was refused under a limit of 3", i+1)
		}
		releases = append(releases, rel)
	}
	if _, ok := f.far.admit(httptest.NewRecorder(), signed(u)); ok {
		t.Error("a fourth connection from the peer relay was admitted under a limit of 3")
	}
	rel, ok := f.far.admit(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, u.String(), nil))
	if !ok {
		t.Fatal("the first connection from an address was refused while the peer relay was at its limit")
	}
	releases = append(releases, rel)
	if _, ok := f.far.admit(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, u.String(), nil)); ok {
		t.Error("a second connection from one address was admitted under a limit of 1")
	}
}

// A wake request for a hosted machine on another domain goes to the daemon's own relay, which
// passes it to the relay of the machine's domain, which posts it to that domain's wake host
// (D-408; D-350, a sender wakes a hosted machine before a request that must reach it).
func TestAWakeForAnotherDomainGoesThroughBothRelays(t *testing.T) {
	f := newForwardFixture(t, false)
	sendWakeThroughRelay(f.ownBase, testDomain, "m1."+testDomain)
	if n := f.wake.count("m1." + testDomain); n != 1 {
		t.Errorf("the far domain's wake host was posted %d times for the machine, want 1", n)
	}
	// The far relay wakes only a name under its own domain.
	resp, err := http.Post(httpOf(f.farBase)+"/wake?name=m1.elsewhere.test", "", nil)
	if err != nil || resp.StatusCode == http.StatusAccepted {
		t.Errorf("the far relay passed on a wake for a name outside its domain: %v %v", err, resp)
	} else {
		resp.Body.Close()
	}
}

// A daemon in a sandbox whose proxy refuses every host but its own domain's relay reaches a hosted
// colleague on another domain, waking it and nudging it, while contacting no host outside its own
// domain: not the other domain's relay, not its wake host and not the machine's public name
// (D-408; D-401, a daemon reaches its user's domain only at names under it).
func TestADaemonReachesAColleagueOnAnotherDomainContactingOnlyItsOwnDomain(t *testing.T) {
	t.Setenv("COGMER_WAKE_URL", "")
	f := newForwardFixture(t, true)
	ana, ben := newTestUser(t), newPasskeyTestUser(t, "ben")
	sender := newUserPeer(t, trustRoom, trustRoomName, ana.machine(t, "laptop"), ana)
	hostedID := f.farOperator.hostedMachine(t, ben, "hosted", "b3n."+testDomain)
	hosted := newUserPeer(t, trustRoom, trustRoomName, hostedID, ben)
	hosted.d.home = t.TempDir()
	introduceUsers(t, sender, hosted, trustRoom)
	atHosted := f.farAddress(t, hosted) // registered before the sandbox's proxy is in place
	keepRecords(t, sender, hostedID, atHosted)

	ownHost := hostOfURL(f.ownBase)
	var mu sync.Mutex
	var seen []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		seen = append(seen, req.Host)
		mu.Unlock()
		if req.Method != http.MethodConnect || req.Host != ownHost {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		up, err := net.Dial("tcp", req.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		down, buf, err := w.(http.Hijacker).Hijack()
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
	ownCert := f.ownTLSCert(t)
	roots.AddCert(ownCert)
	tr := egressTransport()
	tr.Proxy = http.ProxyURL(proxyURL)
	tr.TLSClientConfig = &tls.Config{RootCAs: roots}
	tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	saved := relayHTTPClient
	relayHTTPClient = &http.Client{Transport: tr}
	t.Cleanup(func() { relayHTTPClient = saved })
	refusedHosts.mu.Lock()
	refusedHosts.at = map[string]time.Time{}
	refusedHosts.mu.Unlock()

	d := f.dialer(t)
	// The sender's user is on cogmer.ai, whose relay the own relay stands for here.
	relayAt(t, defaultDomain, f.ownBase)
	var directMu sync.Mutex
	var direct []string
	savedDirect := relayDirectDial
	relayDirectDial = func(ctx context.Context, hostport string) (net.Conn, error) {
		directMu.Lock()
		direct = append(direct, hostport)
		directMu.Unlock()
		return nil, &net.OpError{Op: "dial", Err: os.ErrPermission}
	}
	d.setNameOf(sender.d.directNameOf)
	t.Cleanup(func() {
		relayDirectDial = savedDirect
		d.setNameOf(nil)
		d.setDirectName(keyOfRelayAddress(t, atHosted), "")
	})

	if _, err := sender.d.sendNudge(atHosted, trustRoom); err != nil {
		t.Fatalf("the nudge to the hosted colleague on another domain: %v", err)
	}
	if n := f.wake.count("b3n." + testDomain); n != 1 {
		t.Errorf("the other domain's wake host was posted %d times, want 1", n)
	}
	hosted.say(t, trustRoom, "sess-h", EventUserPrompt, "from a hosted machine on another domain")
	if _, err := sender.d.pullFrom(atHosted); err != nil {
		t.Fatalf("a poll of the hosted colleague on another domain: %v", err)
	}
	directMu.Lock()
	if len(direct) != 0 {
		t.Errorf("the daemon dialed the public name outside its domain: %v", direct)
	}
	directMu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 {
		t.Fatal("nothing went through the sandbox's proxy")
	}
	for _, h := range seen {
		if h != ownHost {
			t.Errorf("the daemon asked the proxy for %s, outside its own domain's relay at %s", h, ownHost)
		}
	}
	if got := refusedHosts.list(); len(got) != 0 {
		t.Errorf("the proxy refused %v", got)
	}
}

// ownTLSCert is the certificate of the own relay's TLS server.
func (f *forwardFixture) ownTLSCert(t *testing.T) *x509.Certificate {
	t.Helper()
	conn, err := tls.Dial("tcp", hostOfURL(f.ownBase), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0]
}

// `cogmer relay-certify`'s files are what the relay loads: the key it made and the credentials the
// operator's key signed, which verify now and name that key; a relay of another domain is refused.
func TestARelayLoadsTheKeyAndCertificateItsOperatorGaveIt(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t, root)
	op := stateKeyFrom("operator/certify")
	now := time.Now()
	cert := signOperator(t, root, ownDomain, op, now.Add(-time.Hour), now.Add(time.Hour))
	dir := t.TempDir()
	keyPath, credPath := filepath.Join(dir, "relay.key"), filepath.Join(dir, "relay-cert.json")
	seedText := strings.TrimRight(encodeSeed(t, ed25519.NewKeyFromSeed(make([]byte, 32))), "\n")
	if err := os.WriteFile(keyPath, []byte(seedText+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	priv, err := loadRelayKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	creds := relayCredentials{Operator: cert, Relay: CertifyRelay(op.priv, ownDomain, priv.Public().(ed25519.PublicKey), now.Add(-time.Minute), now.Add(time.Hour))}
	raw, _ := json.Marshal(creds)
	if err := os.WriteFile(credPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRelayIdentity(keyPath, credPath, nil); err != nil {
		t.Fatalf("the relay refused the credentials its operator gave it: %v", err)
	}
	r := newRelayServer(defaultRelayConfig())
	r.cfg.domain = "elsewhere.test"
	if err := r.startForwarding(keyPath, credPath, "off"); err != nil {
		t.Fatalf("a relay with a certificate of another domain did not start for its own: %v", err)
	}
	if _, err := r.forwardingIdentity(); err == nil {
		t.Error("a relay of elsewhere.test forwards with a certificate of own.test")
	}
	creds.Relay.NotAfter = certTime(now.Add(-time.Second))
	raw, _ = json.Marshal(creds)
	_ = os.WriteFile(credPath, raw, 0o644)
	if _, err := loadRelayIdentity(keyPath, credPath, nil); err == nil {
		t.Error("the relay loaded a certificate whose signature no longer matches its fields")
	}
	// The operator key reads in the forms an operator may keep it in.
	for _, form := range []string{encodeSeed(t, op.priv), "\n" + hex.EncodeToString(op.priv.Seed()) + "\n", base64.StdEncoding.EncodeToString(op.priv)} {
		p := filepath.Join(dir, "op.key")
		_ = os.WriteFile(p, []byte(form), 0o600)
		got, err := readOperatorKey(p)
		if err != nil || !got.Equal(op.priv) {
			t.Errorf("the operator key %q read as %v, %v", form, got, err)
		}
	}
}

func encodeSeed(t *testing.T, priv ed25519.PrivateKey) string {
	t.Helper()
	return base64.RawURLEncoding.EncodeToString(priv.Seed()) + "\n"
}

// A colleague whose domain's certificate the own relay does not accept now is dialed at that
// domain's relay itself, which a computer reaches, so that a domain whose certificate ended keeps
// its users' colleagues on other domains (D-408; D-368, a user's identifier names the domain their
// passkey belongs to).
func TestADialTheOwnRelayRefusesToForwardGoesToTheOtherRelayItself(t *testing.T) {
	f := newForwardFixture(t, false)
	delete(f.certs, testDomain) // the far domain's certificate is gone
	const roomID = "room-unforwarded"
	a := newOfflinePeer(t, roomID, "unforwarded")
	b := newOfflinePeer(t, roomID, "unforwarded")
	introduce(t, a, b, roomID)
	atB := f.farAddress(t, b)
	f.dialer(t)
	var asked []string
	saved := relayHostURL
	relayHostURL = func(host string) string {
		asked = append(asked, host)
		if host == "relay."+testDomain {
			return f.farBase
		}
		return saved(host)
	}
	t.Cleanup(func() { relayHostURL = saved })

	b.say(t, roomID, "sess-b", EventUserPrompt, "from a domain no longer certified")
	if n, err := a.d.pullFrom(atB); err != nil || n != 1 {
		t.Fatalf("a pull after the own relay refused to forward took %d, %v", n, err)
	}
	if len(asked) != 1 || asked[0] != "relay."+testDomain {
		t.Errorf("after the refusal the dialer reached %v, want the far domain's relay", asked)
	}
}

// writeRelayCreds writes credentials certifying the key in keyPath for ownDomain from from until
// until to credPath, whole, as relay-certify.sh replaces them.
func writeRelayCreds(t *testing.T, op *testOperator, keyPath, credPath string, from, until time.Time) relayCredentials {
	t.Helper()
	priv, err := loadRelayKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	creds := relayCredentials{Operator: op.cert, Relay: CertifyRelay(op.key.priv, ownDomain, priv.Public().(ed25519.PublicKey), from, until)}
	raw, _ := json.Marshal(creds)
	if err := os.WriteFile(credPath+".new", raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(credPath+".new", credPath); err != nil {
		t.Fatal(err)
	}
	return creds
}

// A relay presents renewed credentials once it reads its files again, with no restart, keeps
// presenting the last ones that verified while new files do not, and forwards nothing once what it
// holds has ended (D-408).
func TestARelayTakesRenewedCredentialsWithoutARestart(t *testing.T) {
	f := newForwardFixture(t, false)
	dir := t.TempDir()
	keyPath, credPath := filepath.Join(dir, "relay.key"), filepath.Join(dir, "relay-cert.json")
	if err := os.WriteFile(keyPath, []byte(encodeSeed(t, ed25519.NewKeyFromSeed(make([]byte, 32)))), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	first := writeRelayCreds(t, f.ownOperator, keyPath, credPath, now.Add(-time.Minute), now.Add(10*time.Minute))
	f.own.cfg.credsEvery = time.Hour
	if err := f.own.startForwarding(keyPath, credPath, "off"); err != nil {
		t.Fatal(err)
	}
	if id, err := f.own.forwardingIdentity(); err != nil || id.creds.Relay != first.Relay {
		t.Fatalf("the relay started presenting %v, %v, want its certificate", id, err)
	}

	renewed := writeRelayCreds(t, f.ownOperator, keyPath, credPath, now.Add(-time.Minute), now.Add(30*time.Minute))
	f.own.checkCredentials(time.Now())
	if id, err := f.own.forwardingIdentity(); err != nil || id.creds.Relay != renewed.Relay {
		t.Fatalf("after renewal the relay presents %v, %v, want the renewed certificate", id, err)
	}
	// A dial forwarded now carries the renewed certificate, which the far relay accepts.
	u, _ := url.Parse("http://relay." + testDomain + "/dial?key=k&proto=tls1")
	req := httptest.NewRequest(http.MethodGet, u.String(), nil)
	id, _ := f.own.forwardingIdentity()
	req.Header.Set(relayPeerHeader, id.header(testDomain, u, time.Now()))
	if got := f.far.peerDomain(req); got != ownDomain {
		t.Errorf("the far relay counted the renewed relay as %q, want the relay of %s", got, ownDomain)
	}

	if err := os.WriteFile(credPath, []byte("half a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.own.checkCredentials(time.Now())
	if id, err := f.own.forwardingIdentity(); err != nil || id.creds.Relay != renewed.Relay {
		t.Errorf("with credentials that do not verify the relay presents %v, %v, want the last that did", id, err)
	}
	f.own.checkCredentials(now.Add(31 * time.Minute))
	if _, err := f.own.forwardingIdentity(); err == nil {
		t.Error("the relay still forwards once its certificate has ended")
	}
}

// A relay whose certificate has ended starts all the same and serves its own domain's machines,
// and refuses with 403 to forward a dial or a wake request, so that a daemon dials the other
// domain's relay itself (D-408).
func TestARelayWithAnEndedCertificateServesItsOwnDomainAndForwardsNothing(t *testing.T) {
	f := newForwardFixture(t, false)
	f.own.ident.Store(nil)
	dir := t.TempDir()
	keyPath, credPath := filepath.Join(dir, "relay.key"), filepath.Join(dir, "relay-cert.json")
	if err := os.WriteFile(keyPath, []byte(encodeSeed(t, ed25519.NewKeyFromSeed(make([]byte, 32)))), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	writeRelayCreds(t, f.ownOperator, keyPath, credPath, now.Add(-2*time.Hour), now.Add(-time.Hour))
	f.own.cfg.credsEvery = time.Hour
	if err := f.own.startForwarding(keyPath, credPath, "off"); err != nil {
		t.Fatalf("a relay with an ended certificate did not start: %v", err)
	}

	const roomID = "room-ended-cert"
	a := newOfflinePeer(t, roomID, "ended-cert")
	b := newOfflinePeer(t, roomID, "ended-cert")
	introduce(t, a, b, roomID)
	key := relayKey(b.d.id.private.Public().(ed25519.PublicKey))
	serveThroughRelay(t, f.ownBase, b)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := dialThroughRelay(ctx, f.ownBase, key, relayProtoTLS)
	if err != nil {
		t.Fatalf("the relay did not relay a dial to its own domain's machine: %v", err)
	}
	c.Close()

	var refused relayStatusError
	if _, err := dialRelayOnce(ctx, f.ownBase, key, relayProtoTLS, testDomain); !errors.As(err, &refused) || refused.status != http.StatusForbidden {
		t.Errorf("a dial to forward was answered %v, want 403", err)
	}
	resp, err := http.Post(httpOf(f.ownBase)+"/wake?"+url.Values{"via": {testDomain}, "name": {"m1." + testDomain}}.Encode(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || f.wake.count("m1."+testDomain) != 0 {
		t.Errorf("a wake request to forward was answered %s and reached the far wake host %d times", resp.Status, f.wake.count("m1."+testDomain))
	}
}

// The relay tells its own domain's wake host whom each wake request is for, the address of the
// client that asked or the relay of the domain that forwarded it, so that the wake host gives each
// an allowance of its own, and tells the other domain's relay nothing of the client (D-350, a
// sender wakes a hosted machine before a request that must reach it; D-408).
func TestTheRelayTellsTheWakeHostWhomAWakeIsFor(t *testing.T) {
	f := newForwardFixture(t, false)
	sendWakeThroughRelay(f.ownBase, testDomain, "m1."+testDomain)
	resp, err := http.Post(httpOf(f.farBase)+"/wake?name=m2."+testDomain, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	f.wake.mu.Lock()
	got := append([]string(nil), f.wakeFor...)
	f.wake.mu.Unlock()
	if want := []string{"relay." + ownDomain, "127.0.0.1"}; !slices.Equal(got, want) {
		t.Errorf("the wake host was told the wakes were for %q, want %q", got, want)
	}
}

// Each address may ask the relay for wakeBurst wake requests at once, and the relay of another
// domain that proves its operator is limited as a peer, not as an address (D-339, the relay
// limits connections, new connections, dials to one key, message size and bytes).
func TestTheRelayLimitsTheWakeRequestsOfEachAddress(t *testing.T) {
	f := newForwardFixture(t, false)
	f.far.cfg.wakeBurst, f.far.cfg.wakePerSecond = 2, 0.001
	post := func(name string) int {
		resp, err := http.Post(httpOf(f.farBase)+"/wake?name="+name, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for i := 0; i < 2; i++ {
		if got := post("m1." + testDomain); got != http.StatusAccepted {
			t.Fatalf("wake request %d from an address was answered %d under an allowance of 2", i+1, got)
		}
	}
	if got := post("m1." + testDomain); got != http.StatusTooManyRequests {
		t.Errorf("a third wake request from an address was answered %d, want 429", got)
	}
	for i := 0; i < 3; i++ {
		sendWakeThroughRelay(f.ownBase, testDomain, "m2."+testDomain)
	}
	if n := f.wake.count("m2." + testDomain); n != 3 {
		t.Errorf("the far wake host was posted %d of 3 wakes the relay of %s forwarded, past the allowance of one address", n, ownDomain)
	}
}

// A dial that names another domain is admitted before the relay fetches that domain's certificate,
// the fetch follows no redirect, and the refusal carries nothing the fetch returned, so that a
// client cannot use the relay to send requests elsewhere or read what they answer (D-408, a daemon
// reaches a machine on another domain through its own domain's relay).
func TestARelayFetchesACertificateOnlyForAnAdmittedDialAndFollowsNoRedirect(t *testing.T) {
	var internalHits, certHits sync.Map
	count := func(m *sync.Map) int {
		n := 0
		m.Range(func(any, any) bool { n++; return true })
		return n
	}
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		internalHits.Store(r.URL.String()+time.Now().String(), true)
		_, _ = w.Write([]byte(`{"secret_field_name":"x"}`))
	}))
	t.Cleanup(internal.Close)
	certSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		certHits.Store(r.URL.Path, true)
		http.Redirect(w, r, internal.URL+"/latest/meta-data", http.StatusFound)
	}))
	t.Cleanup(certSrv.Close)
	cfg := testRelayConfig()
	cfg.domain = "own.test"
	cfg.newPerSecond, cfg.newBurst = 0.0001, 1
	cfg.certURL = func(d string) string { return certSrv.URL + "/" + d }
	r := newRelayServer(cfg)
	h := r.handler()
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	var answers []string
	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://relay.own.test/dial?key="+key+"&proto=tls1&via=n"+string(rune('a'+i))+".attacker.test", nil)
		req.RemoteAddr = "203.0.113.9:1234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		answers = append(answers, strings.TrimSpace(w.Body.String()))
	}
	if n := count(&certHits); n > 1 {
		t.Errorf("20 dials from one address under a burst of 1 fetched %d certificates", n)
	}
	if n := count(&internalHits); n != 0 {
		t.Errorf("the relay followed a redirect to another server %d times", n)
	}
	for _, a := range answers {
		if strings.Contains(a, "secret_field_name") || strings.Contains(a, "302") || strings.Contains(a, "Found") {
			t.Errorf("the relay told the client what the fetch returned: %q", a)
		}
	}
}

// The relay's own client for certificates connects to no loopback, private or link-local address.
func TestTheRelaysCertificateClientReachesNoPrivateAddress(t *testing.T) {
	for _, a := range []string{"127.0.0.1:443", "10.1.2.3:443", "192.168.0.1:443", "169.254.169.254:80", "[::1]:443", "100.100.100.200:80", "0.0.0.0:443", "[fd00::1]:443"} {
		if err := refusePrivateAddress("tcp", a, nil); err == nil {
			t.Errorf("the relay would fetch a certificate from %s", a)
		}
	}
	if err := refusePrivateAddress("tcp", "93.184.216.34:443", nil); err != nil {
		t.Errorf("the relay refuses a public address: %v", err)
	}
}
