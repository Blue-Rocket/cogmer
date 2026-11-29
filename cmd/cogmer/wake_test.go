package main

import (
	"context"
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
	return &testOperator{key: key, cert: signOperator(t, root, "cogmer", "cogmer", key, now.Add(-time.Hour), now.Add(time.Hour))}
}

// hostedMachine is machine for one this operator hosts at publicName.
func (o *testOperator) hostedMachine(t *testing.T, u *testUser, name, publicName string) *Identity {
	t.Helper()
	id := u.machine(t, name)
	pub, err := PublicFromPeerID(id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	id.Chain.Hosting = &Hosting{Operator: o.cert, Machine: CertifyHosted(o.key.priv, "cogmer", u.id, pub, publicName)}
	return id
}

// wakeHost stands for the wake host, and counts the pings for each public name.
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
		h.mu.Lock()
		h.pings[strings.TrimPrefix(r.URL.Path, "/")]++
		h.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("COGMER_WAKE_URL", srv.URL)
	return h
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
	ana, ben, cai := newTestUser(t), newTestUser(t), newTestUser(t)
	sender := newUserPeer(t, trustRoom, trustRoomName, ana.machine(t, "laptop"), ana)
	hostedID := op.hostedMachine(t, ben, "hosted", "b3n.cogmer.ai")
	hosted := newUserPeer(t, trustRoom, trustRoomName, hostedID, ben)
	hosted.d.home = t.TempDir() // where it keeps the file of what it owes (D-351)
	selfID := cai.machine(t, "desktop")
	self := newUserPeer(t, trustRoom, trustRoomName, selfID, cai)
	introduceUsers(t, sender, hosted, trustRoom)
	introduceUsers(t, sender, self, trustRoom)
	keepRecords(t, sender, hostedID, hosted.addr)
	keepRecords(t, sender, selfID, self.addr)

	if _, err := sender.d.sendNudge(hosted.addr, trustRoom); err != nil {
		t.Fatalf("the nudge to the hosted machine: %v", err)
	}
	if n := wake.count("b3n.cogmer.ai"); n != 1 {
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
	ana, ben := newTestUser(t), newTestUser(t)
	poller := newUserPeer(t, trustRoom, trustRoomName, ana.machine(t, "laptop"), ana)
	hostedID := op.hostedMachine(t, ben, "hosted", "p0ll.cogmer.ai")
	hosted := newUserPeer(t, trustRoom, trustRoomName, hostedID, ben)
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
	if poller.d.hostedNameAt(hosted.addr) != "p0ll.cogmer.ai" {
		t.Fatal("the poller does not know the hosted machine's public name, so this test shows nothing")
	}
	if n := wake.count("p0ll.cogmer.ai"); n != 0 {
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

// COGMER_WAKE=off stops every ping.
func TestWakeOffSendsNoPing(t *testing.T) {
	wake := newWakeHost(t)
	t.Setenv("COGMER_WAKE", "off")
	op := newTestOperator(t)
	ana, ben := newTestUser(t), newTestUser(t)
	sender := newUserPeer(t, trustRoom, trustRoomName, ana.machine(t, "laptop"), ana)
	hostedID := op.hostedMachine(t, ben, "hosted", "0ff.cogmer.ai")
	hosted := newUserPeer(t, trustRoom, trustRoomName, hostedID, ben)
	hosted.d.home = t.TempDir()
	introduceUsers(t, sender, hosted, trustRoom)
	keepRecords(t, sender, hostedID, hosted.addr)
	if _, err := sender.d.sendNudge(hosted.addr, trustRoom); err != nil {
		t.Fatal(err)
	}
	if n := wake.count("0ff.cogmer.ai"); n != 0 {
		t.Errorf("with COGMER_WAKE=off a nudge sent %d pings", n)
	}
}

// The wake host is under the domain the root certified for the machine's operator, so
// cogmer's own machines are woken at wake.cogmer.ai (D-350, a sender wakes a hosted
// machine before a request that must reach it, and never before a poll).
func TestTheWakeHostIsUnderTheOperatorsDomain(t *testing.T) {
	t.Setenv("COGMER_WAKE_URL", "")
	if got := wakeURL("cogmer.ai", "k3x9q.cogmer.ai"); got != "https://wake.cogmer.ai/k3x9q.cogmer.ai" {
		t.Errorf("a machine cogmer hosts is woken at %s", got)
	}
	if got := wakeURL("hosting.example.net", "m1.hosting.example.net"); got != "https://wake.hosting.example.net/m1.hosting.example.net" {
		t.Errorf("a machine another operator hosts is woken at %s", got)
	}
}

// A hosted machine is dialed at the public name its operator's certificate gives it, on
// port 443, before the relay, and a machine that is not hosted is dialed through the
// relay (D-338, a dialer reaches a machine through the relay by its key, and first at a
// public name when it knows one).
func TestAHostedMachineIsDialedAtItsPublicName(t *testing.T) {
	_, _, base := useTestRelay(t)
	op := newTestOperator(t)
	ana, ben, cai := newTestUser(t), newTestUser(t), newTestUser(t)
	poller := newUserPeer(t, trustRoom, trustRoomName, ana.machine(t, "laptop"), ana)
	hostedID := op.hostedMachine(t, ben, "hosted", "d1al.cogmer.ai")
	hosted := newUserPeer(t, trustRoom, trustRoomName, hostedID, ben)
	hosted.d.home = t.TempDir()
	selfID := cai.machine(t, "desktop")
	introduceUsers(t, poller, hosted, trustRoom)
	atRelay := serveThroughRelay(t, base, hosted)
	keepRecords(t, poller, hostedID, atRelay)
	keepRecords(t, poller, selfID, "127.0.0.1:1")

	d := theRelayDialer()
	var dialed []string
	var mu sync.Mutex
	saved := relayDirectDial
	relayDirectDial = func(ctx context.Context, hostport string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, hostport)
		mu.Unlock()
		var nd net.Dialer
		return nd.DialContext(ctx, "tcp", hosted.addr) // the proxy at the public name, standing in
	}
	d.setNameOf(poller.d.directNameOf)
	key := keyOfRelayAddress(t, atRelay)
	t.Cleanup(func() { relayDirectDial = saved; d.setNameOf(nil); d.setDirectName(key, "") })

	if _, err := poller.d.pullFrom(atRelay); err != nil {
		t.Fatal(err)
	}
	if got := d.lastPath(key); got != "direct" {
		t.Errorf("the hosted machine was reached by %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(dialed) == 0 || dialed[0] != "d1al.cogmer.ai:443" {
		t.Errorf("the direct dials went to %v", dialed)
	}
	if got := poller.d.directNameOf(strings.TrimPrefix(selfID.PeerID, keyPrefix)); got != "" {
		t.Errorf("a machine that is not hosted is given the public name %q", got)
	}
}
