package main

import (
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// An offer sent until a machine of the colleague takes it (D-105, an invitation is delivered to a
// paired guest as an offer over the paired channel; D-464, accepting an invitation by link is a
// pending join).

// newSleepingMachine is newMachine whose peer routes answer nothing but an error while asleep is
// set, as a machine that is asleep or offline gives its callers nothing.
func newSleepingMachine(t *testing.T) (*machine, *atomic.Bool) {
	t.Helper()
	home := t.TempDir()
	setHome(t, home)
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	d := &Daemon{id: bareMachine(t), members: m, stores: map[string]*Store{}, home: filepath.Join(home, stateDirName)}
	d.askRooms = func(_ string, rooms []Room) []Room { return rooms }
	t.Cleanup(d.closeStores)
	t.Cleanup(d.background.Wait)
	asleep := &atomic.Bool{}
	routes := d.PeerRoutes()
	addr := servePeerTLSHandler(t, d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asleep.Load() {
			http.Error(w, "asleep", http.StatusServiceUnavailable)
			return
		}
		routes.ServeHTTP(w, r)
	}))
	d.advertise = addr
	return &machine{d: d, home: home, addr: addr}, asleep
}

// offerShownWaiting reports whether a's page for room says that guest's machines have not taken its offer.
func offerShownWaiting(t *testing.T, a *machine, room Room, guest string) bool {
	t.Helper()
	a.use(t)
	store, err := a.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range a.d.guestView(store, room.RoomID) {
		if g.PeerID == guest {
			return g.OfferWaiting
		}
	}
	t.Fatalf("the room's page does not list %s", PeerName(guest))
	return false
}

// A colleague whose machine is asleep when the inviting user confirms their reply is not let in then,
// and the inviting user's page says the offer is waiting; once the colleague's machine answers again,
// the inviting machine's next pass sends the offer, the colleague's default keeps the room as an
// accepted invitation, and the page stops saying it waits.
func TestAnOfferTheColleaguesMachineMissedAtTheConfirmationReachesItWhenItReturns(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	b, asleep := newSleepingMachine(t)
	newCloudUser(t, b)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	asleep.Store(true)
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	ben := b.d.id.User
	if _, held := b.d.members.RoomByID(room.RoomID); held {
		t.Fatal("the colleague's asleep machine holds the room")
	}
	if !offerShownWaiting(t, a, room, ben) {
		t.Error("the inviting user's page does not say the offer is waiting")
	}

	// A pass before the colleague's machine returns leaves the offer owed.
	a.d.sendOwedOffers(time.Now().Add(2 * offerRetryEvery))
	a.d.background.Wait()
	if !offerShownWaiting(t, a, room, ben) {
		t.Fatal("a failed attempt dropped the owed offer")
	}

	asleep.Store(false)
	a.d.sendOwedOffers(time.Now().Add(4 * offerRetryEvery))
	a.d.background.Wait()
	r, held := b.d.members.RoomByID(room.RoomID)
	if !held || !r.kept() {
		t.Fatalf("once the colleague's machine returned, its default holds the room as %+v (held %v), want it kept", r, held)
	}
	if offerShownWaiting(t, a, room, ben) {
		t.Error("the inviting user's page still says the offer is waiting after it was taken")
	}
	if owed := a.d.members.owedOffers(); len(owed) != 0 {
		t.Errorf("offers are still owed after the colleague took them: %+v", owed)
	}
}

// An owed offer is recorded before it is first sent, so that a restart before any machine of the
// colleague takes it loses nothing, and it is forgotten once the invitation's time has ended.
func TestAnOwedOfferOutlivesARestartAndEndsWithTheInvitation(t *testing.T) {
	a := newMachine(t)
	now := time.Now()
	if err := a.d.members.oweOffer("someone", "room", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	again, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if !again.offerWaiting("someone", "room") || !again.anyOfferOwed(now) {
		t.Fatal("the owed offer did not outlive the store being opened again")
	}
	if again.anyOfferOwed(now.Add(2 * time.Hour)) {
		t.Error("an offer is owed past its invitation's end")
	}
	if err := a.d.members.oweOffer("another", "room", now.Add(30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if again.anyOfferOwed(now.Add(owedPushFor + time.Hour)) {
		t.Error("a hosted machine's file counts an offer as owed longer after it was first owed than any other record")
	}
}

// A colleague the user knows and let in directly, by an invitation the user approved on their page,
// whose machine is asleep at that moment, is told the act could not reach them yet, and is offered the
// room once their machine answers again, by the same path as an offer after a link's reply.
func TestAnInviteActWhoseColleagueIsAsleepIsOfferedWhenTheyReturn(t *testing.T) {
	a := newMachine(t)
	pa := newCloudUser(t, a)
	first := foundAndSay(t, a, "FIRST ROOM")
	b, asleep := newSleepingMachine(t)
	newCloudUser(t, b)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(first.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	ben := b.d.id.User
	if a.d.members.offerWaiting(ben, first.RoomID) {
		t.Fatal("the offer after the link's reply did not reach the colleague's machine while it was awake")
	}

	a.use(t)
	second, err := a.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	asleep.Store(true)
	var asked struct{ ID string }
	a.local(t, "/act/ask", actRequest{Act: actInvite, RoomID: second.RoomID, Peer: ben, Asked: true}, &asked)
	var page passkeyPage
	a.local(t, "/act/approve", map[string]string{"id": asked.ID}, &page)
	if page.Status != "sign" {
		t.Fatalf("the act did not go to the passkey: %+v", page)
	}
	var done actResult
	a.local(t, "/identity/passkey/signed", signedBy(t, pa, "Y3JlZA", page), &done)
	if done.Status != "act" || !strings.Contains(done.Done, "keeps telling them") {
		t.Fatalf("the approved invitation of an asleep colleague says %+v", done)
	}
	if !a.d.members.offerWaiting(ben, second.RoomID) {
		t.Fatal("the invite act's offer is not owed while the colleague's machine sleeps")
	}
	if _, ok := b.d.members.FindOffer(second.RoomName); ok {
		t.Fatal("the asleep machine holds the offer")
	}

	asleep.Store(false)
	a.d.sendOwedOffers(time.Now().Add(2 * offerRetryEvery))
	a.d.background.Wait()
	if _, ok := b.d.members.FindOffer(second.RoomName); !ok {
		t.Fatal("the colleague's machine was not offered the room once it answered again")
	}
	if a.d.members.offerWaiting(ben, second.RoomID) {
		t.Error("the offer is still owed after the colleague's machine took it")
	}
}
