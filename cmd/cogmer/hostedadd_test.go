package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// A user who has an identity gets a hosted machine that joins it (D-439, a user with an identity
// gets a hosted machine through the account service, which hands the machine's page the custody
// record): the account service hands the new machine's page the custody record the user's passkey
// signed on the signing page, and the page sends it on the claim session.

// hostedMachineName is what a new hosted machine of domain is called until its user renames it, as
// hostedName in web/hosted/hosted.js and the account service's add name it.
func hostedMachineName(domain string) string {
	if n := "hosted at " + domain; len(n) <= 32 {
		return n
	}
	return "hosted"
}

// hostedCustody is the custody record of machine that p signs, saying where, as the signing page
// hands it back to the account service.
func hostedCustody(t *testing.T, p *softPasskey, machine, where string) MachineCustody {
	t.Helper()
	c := NewCustody("", machine, hostedMachineName(testDomain), 1, where)
	h := c.Hash()
	a := p.assert(t, h[:])
	c.Assertion = &a
	return c
}

// reachOnly points every join at the machines in reach, by key, for the length of the test, and
// has the domain's copy of chains name none.
func reachOnly(t *testing.T, reach map[string]string) {
	t.Helper()
	prevEndpoint, prevLookup := joinEndpoint, taskLookup
	joinEndpoint = func(d *Daemon, m string) string { return reach[m] }
	taskLookup = func(*Daemon, string) ([]filedChain, error) { return nil, nil }
	t.Cleanup(func() { joinEndpoint, taskLookup = prevEndpoint, prevLookup })
}

// A session that holds the claim reaches the join request beside the three that make an identity,
// and still nothing else: not the request a computer's page sends with what the signing page handed
// back, which takes the record from a passkey flow this machine began.
func TestAClaimSessionReachesTheHostedJoinAndNothingElse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	reachOnly(t, nil)
	h := newUnclaimedMachine(t, "the right token")
	k := newPageKey(t)
	status, body := h.claimed(t, ctx, "the right token", k).postJSON("/identity/passkey/join", hostedJoinRequest{})
	var res identityResult
	if status != "200" || json.Unmarshal(body, &res) != nil || res.Error == "" {
		t.Errorf("a claim session's join with no record was answered %s %s", status, body)
	}
	for _, path := range []string{"/identity/passkey/joined", "/identity/state", "/rooms"} {
		if status, _ := h.claimed(t, ctx, "the right token", k).postJSON(path, struct{}{}); status != "404" {
			t.Errorf("a claim session reached %s: %s", path, status)
		}
	}
	if h.d.id.HasUser() {
		t.Fatal("a join with no record made the machine someone's")
	}
}

// The join takes only the passkey's word that this machine's own key runs on a computer the user's
// domain hosts: a record for another key, one that says the user controls the computer, and one the
// passkey did not sign are each refused, and the claim stays for the right record.
func TestAHostedJoinRefusesARecordForAnotherKeyOrThatSaysControlled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	e, p := newMachine(t), newSoftPasskey(t)
	makePasskeyUser(t, e, p)
	h := newUnclaimedMachine(t, "the right token")
	reachOnly(t, map[string]string{e.d.id.PeerID: e.addr})
	k := newPageKey(t)

	unsigned := NewCustody("", h.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted)
	other := newPasskeyUserKey(t)
	for name, c := range map[string]MachineCustody{
		"another key":  hostedCustody(t, p, other, CustodyHosted),
		"controlled":   hostedCustody(t, p, h.d.id.PeerID, CustodyControlled),
		"unsigned":     unsigned,
		"another user": hostedCustody(t, newSoftPasskey(t), h.d.id.PeerID, CustodyHosted),
	} {
		status, body := h.claimed(t, ctx, "the right token", k).postJSON("/identity/passkey/join",
			hostedJoinRequest{Custody: c, User: p.ID(t), Credential: "Y3JlZA", Machines: []string{e.d.id.PeerID}})
		var res identityResult
		_ = json.Unmarshal(body, &res)
		if status != "200" || res.Error == "" || res.Status == "joined" {
			t.Errorf("a record for %s was answered %s %s", name, status, body)
		}
		if h.d.id.HasUser() {
			t.Fatalf("a record for %s made the machine the user's", name)
		}
	}
	if _, err := os.Stat(h.d.claimPath()); err != nil {
		t.Errorf("a refused record took the claim away: %v", err)
	}
}

// newPasskeyUserKey is a machine key no machine of the test holds.
func newPasskeyUserKey(t *testing.T) string {
	t.Helper()
	return testMachine(t).PeerID
}

// The passkey's record of where the new machine runs is enough for the user's machine to add it:
// the new machine becomes the user's, deletes its claim, admits the page's key, tells the page the
// chain the operator certifies, and the user's machine lists it as hosted. A first try while none of
// the user's machines answers leaves the claim, so that the page tries again with the same record.
func TestAHostedJoinMakesTheMachineTheUsersAndEndsItsClaim(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	e, p := newMachine(t), newSoftPasskey(t)
	makePasskeyUser(t, e, p)
	copyAt := newChainCopy(t)
	h := newUnclaimedMachine(t, "the right token")
	h.d.directory = newHTTPDirectory(copyAt.URL)
	k := newPageKey(t)
	cust := hostedCustody(t, p, h.d.id.PeerID, CustodyHosted)
	req := hostedJoinRequest{Custody: cust, User: p.ID(t), Credential: "Y3JlZA", Machines: []string{e.d.id.PeerID}}

	reachOnly(t, map[string]string{})
	status, body := h.claimed(t, ctx, "the right token", k).postJSON("/identity/passkey/join", req)
	var missed identityResult
	if _ = json.Unmarshal(body, &missed); status != "200" || missed.Status != "unanswered" || missed.Error == "" {
		t.Fatalf("a join no machine answered was answered %s %s", status, body)
	}
	if _, err := os.Stat(h.d.claimPath()); err != nil || h.d.id.HasUser() {
		t.Fatalf("a join no machine answered spent the claim (%v) or made a user", err)
	}

	reachOnly(t, map[string]string{e.d.id.PeerID: e.addr})
	s := h.claimed(t, ctx, "the right token", k)
	status, body = s.postJSON("/identity/passkey/join", req)
	var done claimedResult
	if _ = json.Unmarshal(body, &done); status != "200" || done.Status != "created" || done.User != p.ID(t) {
		t.Fatalf("the join did not make the machine the user's: %s %s", status, body)
	}
	if done.Chain == nil || done.Chain.Custody == nil || done.Chain.Custody.Where != CustodyHosted {
		t.Fatalf("the page was not given a chain that says the machine is hosted: %+v", done.Chain)
	}
	if _, err := done.Chain.Verify(p.ID(t), h.d.id.PeerID); err != nil {
		t.Fatalf("the chain the page was given does not certify this machine for the user: %v", err)
	}
	if done.Custody == nil || done.Custody.Hash() != done.Chain.Custody.Hash() {
		t.Errorf("the page was given the custody record %+v for the chain's %+v", done.Custody, done.Chain.Custody)
	}
	if _, err := os.Stat(h.d.claimPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the claim is still in the state directory: %v", err)
	}
	r := h.dialSocket(t, ctx)
	if status, body := r.get("key " + k.public() + " " + k.proof(t, r.hash)); status != "200" {
		t.Fatalf("the page that joined was answered %s %s", status, body)
	}
	found := false
	for _, m := range e.d.machineViews() {
		if m.Machine == h.d.id.PeerID {
			found = m.Name == hostedMachineName(testDomain)
		}
	}
	if !found {
		t.Errorf("the user's machine does not list the hosted machine: %+v", e.d.machineViews())
	}
	if !e.d.userHasHosted() {
		t.Error("the user's machine does not count a hosted machine among the user's")
	}
}

// The identity page offers a hosted machine only to a passkey user of a domain whose hosting service
// says it offers hosting, on a machine that is not a cloud session, while none of the user's machines
// is hosted, and sends the user to the account service of the user's domain.
func TestTheIdentityPageOffersAHostedMachineOnlyWhenItCanBeHad(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	offer := `{"offered":true}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hosting" || offer == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(offer))
	}))
	defer srv.Close()
	e, p := newMachine(t), newSoftPasskey(t)
	if st := e.d.identityState(); st.OfferHosted {
		t.Error("a machine with no user was offered a hosted machine")
	}
	makePasskeyUser(t, e, p)
	if st := e.d.identityState(); st.OfferHosted {
		t.Error("a machine that never heard from its domain offered a hosted machine")
	}
	e.d.fetchHostingOffer(ctx, srv.Client(), srv.URL+"/hosting")
	st := e.d.identityState()
	if !st.OfferHosted || st.AccountPage != "https://account."+testDomain+"/#add" {
		t.Errorf("a domain that offers hosting gave the page %v at %q", st.OfferHosted, st.AccountPage)
	}
	if e.d.identityState().HostedWaitlist {
		t.Error("a domain whose answer names no waitlist put the button on its waitlist")
	}
	// While the domain's waitlist is on, the button still shows, and puts the user on it (D-439).
	offer = `{"offered":true,"waitlist":true}`
	e.d.fetchHostingOffer(ctx, srv.Client(), srv.URL+"/hosting")
	if st := e.d.identityState(); !st.OfferHosted || !st.HostedWaitlist {
		t.Errorf("a domain whose waitlist is on gave the page offer %v and waitlist %v", st.OfferHosted, st.HostedWaitlist)
	}
	for _, body := range []string{"", `{"offered":false}`, `{"offered":false,"waitlist":true}`, `not json`} {
		offer = body
		e.d.fetchHostingOffer(ctx, srv.Client(), srv.URL+"/hosting")
		if e.d.identityState().OfferHosted {
			t.Errorf("a domain that answered %q still offered a hosted machine", body)
		}
	}
	offer = `{"offered":true}`
	e.d.fetchHostingOffer(ctx, srv.Client(), srv.URL+"/hosting")

	e.d.cloud = &cloudSession{setup: &cloudSetup{}}
	if e.d.identityState().OfferHosted {
		t.Error("a cloud session offered a hosted machine")
	}
	e.d.cloud = nil

	h := newUnclaimedMachine(t, "the right token")
	reachOnly(t, map[string]string{e.d.id.PeerID: e.addr})
	status, body := h.claimed(t, ctx, "the right token", newPageKey(t)).postJSON("/identity/passkey/join",
		hostedJoinRequest{Custody: hostedCustody(t, p, h.d.id.PeerID, CustodyHosted), User: p.ID(t), Credential: "Y3JlZA", Machines: []string{e.d.id.PeerID}})
	if status != "200" || !h.d.id.HasUser() {
		t.Fatalf("the hosted machine did not join: %s %s", status, body)
	}
	if e.d.identityState().OfferHosted {
		t.Error("a user who has a hosted machine was offered another")
	}
}

// The identity page offers a hosted machine with one button in the machines view and in the steps
// view, which opens the account service of the user's domain, and shows no such button when the
// daemon does not offer one (D-287, a user with a computer of their own can also have a machine
// hosted).
func TestTheIdentityPageShowsTheHostedButtonInBothViewsInNode(t *testing.T) {
	m := newMachine(t)
	shownWith := func(offer bool, hash string, waitlist ...bool) string {
		var st map[string]any
		if err := json.Unmarshal([]byte(m.local(t, "/identity/state", struct{}{}, nil)), &st); err != nil {
			t.Fatal(err)
		}
		st["hasUser"], st["passkey"], st["displayName"], st["userName"] = true, true, "Ann", "ann"
		st["next"] = map[string]string{"step": "room"}
		if offer {
			st["offerHosted"], st["accountPage"] = true, accountPage(testDomain)
			st["hostedWaitlist"] = len(waitlist) > 0 && waitlist[0]
		}
		raw, _ := json.Marshal(st)
		return showIdentityPage(t, string(raw), hash)
	}
	button := `<a class="button" id="getHosted" href="https://account.` + testDomain + `/#add" target="_blank" rel="noopener">Get a hosted machine</a>`
	for _, hash := range []string{"#machines", ""} {
		if shown := shownWith(true, hash); !strings.Contains(shown, button) {
			t.Errorf("the page opened at %q does not offer a hosted machine:\n%s", hash, shown)
		}
		if shown := shownWith(false, hash); strings.Contains(shown, `id="getHosted"`) {
			t.Errorf("the page opened at %q offers a hosted machine the daemon did not offer", hash)
		}
		// While the domain's waitlist is on, the same button puts the user on the waitlist.
		shown := shownWith(true, hash, true)
		if !strings.Contains(shown, `rel="noopener">Join the waitlist for a hosted machine</a>`) || strings.Contains(shown, "Get a hosted machine") {
			t.Errorf("the page opened at %q while the waitlist is on does not offer the waitlist:\n%s", hash, shown)
		}
	}
}

// A turn that reaches this machine through another, from a machine of a passkey user that never
// sent this machine a request, makes that machine one of the room's sync targets at the relay of its
// user's domain by its key, so that the two exchange turns while the machine between them is off
// (D-103, an address belongs to a machine and is stored in one place) (D-342, a machine is reached through its domain's relay).
// An address a machine's own request gave is kept, and this machine is never its own target.
func TestATurnRelayedFromAMachineNeverReachedMakesItASyncTarget(t *testing.T) {
	const roomID, roomName = "room-relayed", "quiet-relay"
	a := newOfflinePeer(t, roomID, roomName)
	between := newOfflinePeer(t, roomID, roomName)
	b := newOfflinePeer(t, roomID, roomName)
	introduce(t, a, between, roomID)
	introduce(t, between, b, roomID)
	introduce(t, a, b, roomID)
	a.say(t, roomID, "s", EventUserPrompt, "from a, through the machine between")
	if n, err := between.d.pullFrom(a.addr); err != nil || n == 0 {
		t.Fatalf("the machine between took %d from a: %v", n, err)
	}
	if n, err := b.d.pullFrom(between.addr); err != nil || n == 0 {
		t.Fatalf("b took %d from the machine between: %v", n, err)
	}
	pub, err := PublicFromPeerID(a.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	_, dom, _ := splitUserID(a.d.id.User)
	want := relayEndpoint(pub, dom)
	found := false
	for _, e := range b.d.members.RoomPeers(roomID, b.d.id.PeerID) {
		found = found || e == want
	}
	if !found {
		t.Errorf("b's sync targets for the room are %v, without a's machine at its relay, %s", b.d.members.RoomPeers(roomID, b.d.id.PeerID), want)
	}
	if e, _ := b.d.members.MachineEndpoint(b.d.id.PeerID); e == want {
		t.Error("b recorded itself as a target")
	}
	// An address a's own request gives is not replaced by the relay's.
	if err := b.d.members.RecordMachineAddress(a.d.id.PeerID, a.d.id.User, a.addr); err != nil {
		t.Fatal(err)
	}
	a.say(t, roomID, "s", EventUserPrompt, "a again")
	_, _ = between.d.pullFrom(a.addr)
	_, _ = b.d.pullFrom(between.addr)
	if e, _ := b.d.members.MachineEndpoint(a.d.id.PeerID); e != a.addr {
		t.Errorf("b replaced the address a's request gave with %q", e)
	}
}
