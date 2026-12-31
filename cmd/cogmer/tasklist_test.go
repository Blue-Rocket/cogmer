package main

import (
	"testing"
	"time"
)

// The user's cloud sessions on the machines page (D-502, a user sees every cloud session that speaks
// for them and ends any of them with their passkey).

// renewableTask is a task a's user's passkey approved for no room, whose approval runs out within the
// time a machine renews it in, and that knows a as its user's one machine.
func renewableTask(t *testing.T, a *machine) *machine {
	t.Helper()
	p := passkeyOf(a)
	c := pendingTask(t)
	user := a.d.id.User
	realLookup := taskLookup
	taskLookup = func(*Daemon, string) ([]filedChain, error) {
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	t.Cleanup(func() { taskLookup = realLookup })
	rec := taskRecord(t, p, c.d.id.PeerID, time.Now().Add(time.Hour), "", "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "cred"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	c.use(t)
	return c
}

// sessionsOn is the cloud sessions m's machines page lists.
func sessionsOn(t *testing.T, m *machine) []cloudSessionView {
	t.Helper()
	var st identityState
	m.local(t, "/identity/state", struct{}{}, &st)
	return st.Sessions
}

// A cloud session that asked one of the user's machines for the lists is listed on that machine's
// page with when it last asked; once the user ends it there with their passkey, the page no longer
// lists it, the machine refuses its chain for a live act and for a renewal, and its next fetch of the
// lists is refused, so that nothing renews it again.
func TestAnEndedCloudSessionIsRefusedAndNoMachineRenewsIt(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	c := renewableTask(t, a)
	user, key := a.d.id.User, c.d.id.PeerID
	due := *c.d.id.Chain
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatalf("the session's fetch failed before it was ended: %v", err)
	}
	if c.d.id.Chain.Renewal == nil {
		t.Fatal("the user's machine did not renew the session before it was ended")
	}
	listed := sessionsOn(t, a)
	if len(listed) != 1 || listed[0].Session != key || listed[0].Asked == "" || listed[0].Until != c.d.id.Chain.Renewal.Expires {
		t.Fatalf("the machines page lists %+v", listed)
	}

	var page passkeyPage
	a.local(t, "/machines/end-session", endSessionRequest{Session: key}, &page)
	if page.Status != "sign" || page.Error != "" {
		t.Fatalf("the page was not sent to the signing page to end the session: %+v", page)
	}
	var res identityResult
	a.localSign(t, p, page.Credential, page, &res)
	if res.Status != "removed" {
		t.Fatalf("ending the session answered %+v", res)
	}

	if got := sessionsOn(t, a); len(got) != 0 {
		t.Errorf("the machines page still lists an ended session: %+v", got)
	}
	now := time.Now()
	if _, err := a.d.members.checkLiveChain(user, key, *c.d.id.Chain, now); err == nil {
		t.Error("an ended session was taken for a live act")
	}
	if _, err := a.d.members.checkLiveChainFor(user, key, due, now, true); err == nil {
		t.Error("an ended session was taken for a renewal")
	}
	before := c.d.id.Chain.Renewal.Expires
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err == nil {
		t.Error("the user's machine answered an ended session's fetch of the lists")
	}
	if after := c.d.id.Chain.Renewal.Expires; after != before {
		t.Errorf("an ended session was renewed until %s", after)
	}
	var again passkeyPage
	a.local(t, "/machines/end-session", endSessionRequest{Session: key}, &again)
	if again.Error == "" {
		t.Error("the page offered to end a session that is ended already")
	}
}

// A colleague who holds the notice that ends a session refuses the session for every live act, and
// counts none of its events past the room's cutoff, whatever renewal it carries.
func TestAColleagueWhoHoldsTheEndingNoticeRefusesTheSession(t *testing.T) {
	f := newTaskFixture(t)
	c := f.chain(t, time.Now().Add(time.Hour), "")
	laptop := stateKeyFrom("task-user/laptop")
	cust := *testCustody(t, f.u.p.key, f.u.id(), laptop.priv)
	r := RenewTask(laptop.priv, f.u.id(), cust, f.task.id, time.Now().Add(taskCertTTL))
	c.Renewal = &r
	st := Resolve(f.u.id(), RecordSet{Custody: []MachineCustody{cust}})
	if _, err := st.Check(c, f.task.id); err != nil {
		t.Fatalf("the session was refused before it was ended: %v", err)
	}
	ended := Resolve(f.u.id(), RecordSet{Custody: []MachineCustody{cust}, Removals: []Removal{f.u.p.remove(t, f.task.id)}})
	if _, err := ended.Check(c, f.task.id); err == nil {
		t.Error("a colleague holding the notice took the ended session")
	}
	if ended.CountsTask(f.task.id, "some-room", 1) {
		t.Error("a colleague holding the notice and no cutoff counted the ended session's event")
	}
}

// The user's machines exchange the passkey's certificates of the user's cloud sessions, so that a
// session that reached only one machine is listed on the page of another, and a session a machine
// never heard of is not listed with when it asked.
func TestACloudSessionThatReachedOneMachineIsListedOnAnother(t *testing.T) {
	a, b := twoCloudMachines(t)
	keepAddresses(t, a, b)
	c := renewableTask(t, a)
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatal(err)
	}
	if got := sessionsOn(t, b); len(got) != 0 {
		t.Fatalf("the other machine lists %+v before the exchange", got)
	}
	if err := b.d.exchangeWith(a.d.id.PeerID, a.addr); err != nil {
		t.Fatalf("the user's machines did not exchange their records: %v", err)
	}
	got := sessionsOn(t, b)
	if len(got) != 1 || got[0].Session != c.d.id.PeerID || got[0].Asked != "" {
		t.Errorf("the other machine lists %+v", got)
	}
}
