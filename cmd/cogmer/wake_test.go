package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// testOperator is an operator under a root the test makes the program's, which certifies
// the machines it hosts (D-357, a hosted machine is marked by a certificate from its
// operator's key, carried in its chain with the operator's certificate).
type testOperator struct {
	key  stateKey
	cert OperatorCert
}

func newTestOperator(t *testing.T) *testOperator {
	t.Helper()
	root := newSoftRoot(t)
	withRoots(t, root)
	key := stateKeyFrom("operator/test")
	now := time.Now()
	return &testOperator{key: key, cert: signOperator(t, root, testDomain, key, now.Add(-time.Hour), now.Add(time.Hour))}
}

// hostedMachine is machine for one this operator hosts at publicName.
func (o *testOperator) hostedMachine(t *testing.T, u *testUser, name, publicName string) *Identity {
	t.Helper()
	id := u.machine(t, name)
	pub, err := PublicFromPeerID(id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	id.Chain.Hosting = &Hosting{Operator: o.cert, Machine: CertifyHosted(o.key.priv, testDomain, u.id, pub, publicName)}
	return id
}

// wakeHost stands for the wake host of testDomain, and for the relay of cogmer's domain that a
// ping for a machine of testDomain goes to from a user of cogmer's (D-408, a daemon reaches a
// machine on another domain through its own domain's relay), and counts the pings for each public
// name.
type wakeHost struct {
	mu    sync.Mutex
	pings map[string]int
}

func newWakeHost(t *testing.T) *wakeHost {
	t.Helper()
	h := &wakeHost{pings: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.ContentLength > 0 {
			http.Error(w, "an empty POST", http.StatusBadRequest)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if r.URL.Path == "/wake" {
			if r.URL.Query().Get("via") != testDomain {
				http.Error(w, "a wake for another domain", http.StatusBadRequest)
				return
			}
			name = r.URL.Query().Get("name")
		}
		h.mu.Lock()
		h.pings[name]++
		h.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	at, _ := url.Parse(srv.URL)
	savedClient, savedRelay := wakeClient, relayHostURL
	wakeClient = &http.Client{Timeout: wakePingTimeout, Transport: wakeHostAt{at}}
	relayHostURL = func(host string) string {
		if host == "relay."+defaultDomain {
			return "ws://" + at.Host
		}
		return savedRelay(host)
	}
	t.Cleanup(func() { wakeClient, relayHostURL = savedClient, savedRelay })
	return h
}

// wakeHostAt sends a ping addressed to the wake host of testDomain to the test's server at, and
// refuses one addressed to any other host.
type wakeHostAt struct{ at *url.URL }

func (w wakeHostAt) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != "wake."+testDomain {
		return nil, errors.New("a ping to " + req.URL.Scheme + "://" + req.URL.Host + ", not to the wake host of " + testDomain)
	}
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host, req.Host = w.at.Scheme, w.at.Host, ""
	return http.DefaultTransport.RoundTrip(req)
}

func (h *wakeHost) count(name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pings[name]
}

func (h *wakeHost) total() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.pings {
		n += c
	}
	return n
}

// keepRecords stores a machine's chain among its user's records on p, as the chain a
// request carries leaves it, and the address it was reached at.
func keepRecords(t *testing.T, p *offlinePeer, id *Identity, addr string) {
	t.Helper()
	if err := p.d.members.StoreChain(*id.Chain); err != nil {
		t.Fatal(err)
	}
	if err := p.d.members.RecordMachineAddress(id.PeerID, id.User, addr); err != nil {
		t.Fatal(err)
	}
}

// A nudge to a machine whose operator certified it at a public name is preceded by an
// empty POST naming that name at the wake host, and a nudge to a machine that names none sends nothing
// there (D-350, a sender wakes a hosted machine before a request that must reach it, and
// never before a poll).
func TestANudgeWakesAHostedMachineFirstAndASelfHostedOneNever(t *testing.T) {
	wake := newWakeHost(t)
	op := newTestOperator(t)
	ana, ben, cai := newTestUser(t), newPasskeyTestUser(t, "ben"), newTestUser(t)
	sender := newUserPeer(t, trustRoom, trustRoomName, ana.machine(t, "laptop"))
	hostedID := op.hostedMachine(t, ben, "hosted", "b3n."+testDomain)
	hosted := newUserPeer(t, trustRoom, trustRoomName, hostedID)
	hosted.d.home = t.TempDir() // where it keeps the file of what it owes (D-351)
	selfID := cai.machine(t, "desktop")
	self := newUserPeer(t, trustRoom, trustRoomName, selfID)
	introduceUsers(t, sender, hosted, trustRoom)
	introduceUsers(t, sender, self, trustRoom)
	keepRecords(t, sender, hostedID, hosted.addr)
	keepRecords(t, sender, selfID, self.addr)

	if _, err := sender.d.sendNudge(hosted.addr, trustRoom); err != nil {
		t.Fatalf("the nudge to the hosted machine: %v", err)
	}
	if n := wake.count("b3n." + testDomain); n != 1 {
		t.Errorf("a nudge to the hosted machine sent %d pings to its public name, want 1", n)
	}
	if _, err := sender.d.sendNudge(self.addr, trustRoom); err != nil {
		t.Fatalf("the nudge to the self-hosted machine: %v", err)
	}
	if n := wake.total(); n != 1 {
		t.Errorf("a nudge to a machine that names no public name sent a ping: %d pings in all", n)
	}
}

// A poll of a hosted machine sends no ping, so that a colleague's polls never keep a
// hosted machine running (D-350, a sender wakes a hosted machine before a request that
// must reach it, and never before a poll).
func TestAPollOfAHostedMachineSendsNoPing(t *testing.T) {
	wake := newWakeHost(t)
	op := newTestOperator(t)
	ana, ben := newTestUser(t), newPasskeyTestUser(t, "ben")
	poller := newUserPeer(t, trustRoom, trustRoomName, ana.machine(t, "laptop"))
	hostedID := op.hostedMachine(t, ben, "hosted", "p0ll."+testDomain)
	hosted := newUserPeer(t, trustRoom, trustRoomName, hostedID)
	hosted.d.home = t.TempDir() // where it keeps the file of what it owes (D-351)
	introduceUsers(t, poller, hosted, trustRoom)
	keepRecords(t, poller, hostedID, hosted.addr)
	// Written without the nudge a session's write sends, which would wake the poller's
	// address and is not what this test is about.
	seq, err := hosted.d.members.ReserveSequence(trustRoom, hostedID.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hosted.store.AppendAs(seq, hostedID, nil, trustRoom, "s", EventUserPrompt, "written on the hosted machine", nil); err != nil {
		t.Fatal(err)
	}

	if _, err := poller.d.pullFrom(hosted.addr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(contents(heldEvents(t, poller, trustRoom)), "written on the hosted machine") {
		t.Fatal("the poll did not reach the hosted machine, so this test shows nothing")
	}
	if poller.d.hostedNameAt(hosted.addr) != "p0ll."+testDomain {
		t.Fatal("the poller does not know the hosted machine's public name, so this test shows nothing")
	}
	if n := wake.count("p0ll." + testDomain); n != 0 {
		t.Errorf("a poll sent %d pings", n)
	}
}

// A request to a woken machine is sent again while the machine cannot be reached, as
// while it starts and has not registered with the relay, and a request to a machine that
// was not woken, or one refused for another reason, is sent once.
func TestARequestToAWokenMachineIsSentAgainWhileItStarts(t *testing.T) {
	old := wakeRetryEvery
	wakeRetryEvery = time.Millisecond
	t.Cleanup(func() { wakeRetryEvery = old })
	unreachable := &url.Error{Op: "Post", URL: "https://peer/offer", Err: errors.New("the relay has no such key")}
	sends := 0
	failTwice := func() error {
		sends++
		if sends <= 2 {
			return unreachable
		}
		return nil
	}
	if err := whileStarting(true, failTwice); err != nil || sends != 3 {
		t.Errorf("a woken machine was sent the request %d times: %v", sends, err)
	}
	sends = 0
	if err := whileStarting(false, failTwice); err == nil || sends != 1 {
		t.Errorf("a machine that was not woken was sent the request %d times", sends)
	}
	sends = 0
	refused := func() error { sends++; return errors.New("401 Unauthorized") }
	if err := whileStarting(true, refused); err == nil || sends != 1 {
		t.Errorf("a refused request was sent %d times", sends)
	}
}

// A release build pings whatever its environment says, and only a development or test build
// lets a test of several machines that runs no wake host stop the pings (D-350, a sender wakes a
// hosted machine before a request that must reach it).
func TestOnlyATestBuildCanStopThePings(t *testing.T) {
	t.Setenv("COGMER_TEST_NO_WAKE", "1")
	if !wakeOnIf(false) {
		t.Error("a release build sent no ping because its environment said so")
	}
	if wakeOnIf(true) {
		t.Error("a test build that runs no wake host still pings")
	}
	t.Setenv("COGMER_TEST_NO_WAKE", "")
	if !wakeOnIf(true) {
		t.Error("a test build sends no ping with nothing set")
	}
}

// The wake host is under the domain the root certified for the machine's operator, so
// cogmer's own machines are woken at wake.cogmer.ai (D-350, a sender wakes a hosted
// machine before a request that must reach it, and never before a poll).
func TestTheWakeHostIsUnderTheOperatorsDomain(t *testing.T) {
	if got := wakeURL("cogmer.ai", "k3x9q.cogmer.ai"); got != "https://wake.cogmer.ai/k3x9q.cogmer.ai" {
		t.Errorf("a machine cogmer hosts is woken at %s", got)
	}
	if got := wakeURL("hosting.example.net", "m1.hosting.example.net"); got != "https://wake.hosting.example.net/m1.hosting.example.net" {
		t.Errorf("a machine another operator hosts is woken at %s", got)
	}
}

// sniServer serves p's peer routes over TLS on a TCP listener of its own, as the proxy at
// a hosted machine's public name passes a connection through to it, and records the name
// and the ALPN protocols each handshake asked for.
type sniServer struct {
	addr   string
	mu     sync.Mutex
	names  []string
	protos [][]string
}

func newSNIServer(t *testing.T, p *offlinePeer) *sniServer {
	t.Helper()
	conf, err := p.d.serverConfig()
	if err != nil {
		t.Fatal(err)
	}
	s := &sniServer{}
	withSNI := conf.Clone()
	withSNI.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		s.mu.Lock()
		s.names = append(s.names, h.ServerName)
		s.protos = append(s.protos, append([]string{}, h.SupportedProtos...))
		s.mu.Unlock()
		return conf, nil
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := peerServer(p.d.PeerRoutes())
	go func() { _ = srv.Serve(peerListener(l, withSNI)) }()
	t.Cleanup(func() { _ = srv.Close() })
	s.addr = l.Addr().String()
	return s
}

func (s *sniServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.names...)
}

func (s *sniServer) offered() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string{}, s.protos...)
}

// hostedDialFixture is a poller and a hosted machine, with the poller's dialer asking the
// poller for public names and its direct dials going to the hosted machine's sniServer.
type hostedDialFixture struct {
	poller, hosted *offlinePeer
	hostedID       *Identity
	sni            *sniServer
	dialed         *[]string
}

func newHostedDialFixture(t *testing.T, name string) *hostedDialFixture {
	t.Helper()
	op := newTestOperator(t)
	ana, ben := newTestUser(t), newPasskeyTestUser(t, "ben")
	f := &hostedDialFixture{dialed: &[]string{}}
	f.poller = newUserPeer(t, trustRoom, trustRoomName, ana.machine(t, "laptop"))
	f.hostedID = op.hostedMachine(t, ben, "hosted", name)
	f.hosted = newUserPeer(t, trustRoom, trustRoomName, f.hostedID)
	f.hosted.d.home = t.TempDir()
	introduceUsers(t, f.poller, f.hosted, trustRoom)
	f.sni = newSNIServer(t, f.hosted)
	var mu sync.Mutex
	saved := relayDirectDial
	relayDirectDial = func(ctx context.Context, hostport string) (net.Conn, error) {
		mu.Lock()
		*f.dialed = append(*f.dialed, hostport)
		mu.Unlock()
		var nd net.Dialer
		return nd.DialContext(ctx, "tcp", f.sni.addr) // the proxy at the public name, standing in
	}
	d := theRelayDialer()
	d.setNameOf(f.poller.d.directNameOf)
	t.Cleanup(func() { relayDirectDial = saved; d.setNameOf(nil) })
	return f
}

// A hosted machine is dialed at the public name its operator's certificate gives it, on
// port 443, before the relay, and the handshake names it so that the proxy in front of
// hosted machines can route by it; a machine that is not hosted has no name (D-338, a
// dialer reaches a machine through the relay by its key, and first at a public name when
// it knows one).
func TestAHostedMachineIsDialedAtItsPublicName(t *testing.T) {
	_, _, base := useTestRelay(t)
	f := newHostedDialFixture(t, "d1al."+testDomain)
	atRelay := serveThroughRelay(t, base, f.hosted)
	keepRecords(t, f.poller, f.hostedID, atRelay)
	key := keyOfRelayAddress(t, atRelay)
	d := theRelayDialer()
	t.Cleanup(func() { d.setDirectName(key, "") })

	if _, err := f.poller.d.pullFrom(atRelay); err != nil {
		t.Fatal(err)
	}
	if got := d.lastPath(key); got != "direct" {
		t.Errorf("the hosted machine was reached by %q", got)
	}
	if got := *f.dialed; len(got) == 0 || got[0] != "d1al."+testDomain+":443" {
		t.Errorf("the direct dials went to %v", got)
	}
	if got := f.sni.seen(); len(got) == 0 || got[0] != "d1al."+testDomain {
		t.Errorf("the handshakes at the public name named %v", got)
	}

	cai := newTestUser(t)
	selfID := cai.machine(t, "desktop")
	keepRecords(t, f.poller, selfID, "127.0.0.1:1")
	if got := f.poller.d.directNameOf(strings.TrimPrefix(selfID.PeerID, keyPrefix)); got != "" {
		t.Errorf("a machine that is not hosted is given the public name %q", got)
	}
}

// A direct dial at a hosted machine's public name offers the peer ALPN protocol and only it,
// so that the proxy at that name passes it through to the machine rather than ending its TLS
// for the user's page (D-338, a dialer reaches a machine through the relay by its key, and
// first at a public name when it knows one).
func TestADirectDialOffersThePeerProtocol(t *testing.T) {
	_, _, base := useTestRelay(t)
	f := newHostedDialFixture(t, "alpn."+testDomain)
	atRelay := serveThroughRelay(t, base, f.hosted)
	keepRecords(t, f.poller, f.hostedID, atRelay)
	key := keyOfRelayAddress(t, atRelay)
	d := theRelayDialer()
	t.Cleanup(func() { d.setDirectName(key, "") })

	if _, err := f.poller.d.pullFrom(atRelay); err != nil {
		t.Fatal(err)
	}
	if got := d.lastPath(key); got != "direct" {
		t.Fatalf("the hosted machine was reached by %q", got)
	}
	got := f.sni.offered()
	if len(got) == 0 {
		t.Fatal("no handshake reached the public name")
	}
	for _, p := range got {
		if len(p) != 1 || p[0] != peerALPN {
			t.Errorf("a direct dial offered %v, want only %q", p, peerALPN)
		}
	}
}

// A machine with a public name that the relay refuses as unregistered is dialed at its
// name at once, even within the window after a dial that went through the relay, so that
// a poll of a stopped hosted machine reaches what can wake it (D-338, a dialer reaches a
// machine through the relay by its key, and first at a public name when it knows one).
func TestARelayRefusalSendsAHostedMachinesDialToItsNameAtOnce(t *testing.T) {
	_, _, base := useTestRelay(t)
	f := newHostedDialFixture(t, "st0pped."+testDomain)
	pub, err := PublicFromPeerID(f.hostedID.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	unregistered := relayEndpoint(pub, relayDomainAt(base)) // the machine never registers, as a stopped one
	keepRecords(t, f.poller, f.hostedID, unregistered)
	key := keyOfRelayAddress(t, unregistered)
	d := theRelayDialer()
	d.note(key, "relay") // the last dial went through the relay a moment ago
	t.Cleanup(func() { d.setDirectName(key, "") })

	if _, err := f.poller.d.pullFrom(unregistered); err != nil {
		t.Fatal(err)
	}
	if got := d.lastPath(key); got != "direct" {
		t.Errorf("after the relay refused, the hosted machine was reached by %q", got)
	}
	if got := *f.dialed; len(got) != 1 || got[0] != "st0pped."+testDomain+":443" {
		t.Errorf("the direct dials went to %v", got)
	}
}

// A new machine added with the passkey alone wakes a machine of the user's that the domain's copy
// of chains files as hosted before it asks that machine to add it, and wakes no machine the copy
// files as not hosted (D-350, a sender wakes a hosted machine before a request that must reach it).
func TestAnAddWakesAHostedMachineBeforeAskingIt(t *testing.T) {
	wake := newWakeHost(t)
	op := newTestOperator(t)
	a, b, p := newMachine(t), newMachine(t), newSoftPasskey(t)
	user := makePasskeyUser(t, a, p)
	pub, err := PublicFromPeerID(a.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	const name = "j01n." + testDomain
	hosting := Hosting{Operator: op.cert, Machine: CertifyHosted(op.key.priv, testDomain, user, pub, name)}
	saved := taskLookup
	taskLookup = func(_ *Daemon, _ string) ([]filedChain, error) {
		return []filedChain{{User: user, Hosting: []Hosting{hosting}}}, nil
	}
	t.Cleanup(func() { taskLookup = saved })
	// The pings counted when the hosted machine is asked to add the new one.
	pingsAtJoin := -1
	a.addr = servePeerTLSHandler(t, a.d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/self/join" && pingsAtJoin < 0 {
			pingsAtJoin = wake.count(name)
		}
		a.d.PeerRoutes().ServeHTTP(w, r)
	}))
	if res := joinWith(t, a, b, "desk", p); res.Status != "joined" {
		t.Fatalf("the machine was not added: %+v", res)
	}
	if pingsAtJoin != 1 {
		t.Errorf("the hosted machine was asked to add the new one after %d pings to its public name, want 1", pingsAtJoin)
	}

	taskLookup = func(_ *Daemon, _ string) ([]filedChain, error) { return []filedChain{{User: user}}, nil }
	c := newMachine(t)
	if res := joinWith(t, a, c, "spare", p); res.Status != "joined" {
		t.Fatalf("the second machine was not added: %+v", res)
	}
	if n := wake.total(); n != 1 {
		t.Errorf("an add through a machine the copy files as not hosted sent a ping: %d pings in all", n)
	}
}

// A new task whose user's only machine is a stopped hosted machine wakes it before its first request
// for the user's lists, from the custody record and the hosting certificate the domain's copy of
// chains files, as it would after a fetch, and dials it first at its public name (D-350, a sender
// wakes a hosted machine before a request that must reach it, and never before a poll).
func TestANewTaskWakesItsUsersHostedMachineBeforeItsFirstFetch(t *testing.T) {
	wake := newWakeHost(t)
	useTestRelay(t)
	op := newTestOperator(t)
	a := newMachine(t)
	p := newCloudUser(t, a)
	user := a.d.id.User
	dir := newFakeDirectory()
	a.d.directory = dir
	a.d.publishChain()
	filed, err := dir.Lookup(a.d.id.Passkey)
	if err != nil || len(filed) != 1 || len(filed[0].custodies()) != 1 {
		t.Fatalf("the copy holds %+v, %v", filed, err)
	}
	pub, err := PublicFromPeerID(a.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	const name = "t4sk." + testDomain
	filed[0].Hosting = []Hosting{{Operator: op.cert, Machine: CertifyHosted(op.key.priv, testDomain, user, pub, name)}}
	saved := taskLookup
	taskLookup = func(_ *Daemon, _ string) ([]filedChain, error) { return filed, nil }
	t.Cleanup(func() { taskLookup = saved })

	// The hosted machine never registers with the relay, as a stopped one, so the fetch is refused.
	c := pendingTask(t)
	rec := taskRecord(t, p, c.d.id.PeerID, time.Now().Add(time.Hour), "", "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: a.d.id.Passkey}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ms := c.d.loadTask().Machines
	if len(ms) != 1 || ms[0].Machine != a.d.id.PeerID {
		t.Fatalf("the task reaches %+v", ms)
	}
	if err := c.d.fetchListsFrom(ms[0]); err == nil {
		t.Fatal("a fetch from a machine that never registered was answered, so this test shows nothing")
	}
	if n := wake.count(name); n != 1 {
		t.Errorf("the task's first fetch from its user's hosted machine sent %d pings to its public name, want 1", n)
	}
	if got := c.d.directNameOf(keyOfRelayAddress(t, ms[0].Endpoint)); got != name+":443" {
		t.Errorf("the task dials its user's hosted machine first at %q", got)
	}
}
