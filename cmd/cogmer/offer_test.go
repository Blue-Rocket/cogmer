package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"
)

// introduceDaemons makes two daemons know, verify and be able to reach each other,
// which is the state pairing leaves them in.
func introduceDaemons(t *testing.T, a, b *Daemon, aAddr, bAddr string) {
	t.Helper()
	for _, p := range []struct {
		from, to *Daemon
		addr     string
	}{{a, b, bAddr}, {b, a, aAddr}} {
		if err := p.from.members.Allow(p.to.id.Peer(), "colleague"); err != nil {
			t.Fatal(err)
		}
		if err := p.from.members.SetPeerEndpoint(p.to.id.Peer(), p.addr); err != nil {
			t.Fatal(err)
		}
		if err := p.from.members.MarkVerified(p.to.id.Peer()); err != nil {
			t.Fatal(err)
		}
	}
}

// An invitation reaches the guest over the channel pairing established, so forming
// a room costs one command rather than a command plus a pasted string (D-105).
func TestAnInvitationArrivesOverTheChannel(t *testing.T) {
	host, _ := testDaemon(t)
	guest, _ := testDaemon(t)
	hostAddr := servePeerTLS(t, host)
	guestAddr := servePeerTLS(t, guest)
	introduceDaemons(t, host, guest, hostAddr, guestAddr)

	room, err := createTestRoom(host.members, host.id.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := host.members.Invite(room.RoomID, guest.id.Peer()); err != nil {
		t.Fatal(err)
	}
	if err := host.deliverOffer(guest.id.Peer(), room); err != nil {
		t.Fatalf("delivery failed: %v", err)
	}

	offers := guest.members.Offers()
	if len(offers) != 1 {
		t.Fatalf("guest has %d offers, want 1", len(offers))
	}
	if offers[0].RoomName != room.RoomName || offers[0].Host != host.id.Peer() {
		t.Errorf("offer is %+v; want %s from the host", offers[0], room.RoomName)
	}

	// An offer is not a room. The offered room must not be recorded, synchronized
	// or displayed until the guest accepts, because none of that has been agreed
	// to. (The guest has a room of its own from the fixture; it is this one that
	// must be absent.)
	if _, ok := guest.members.RoomByID(room.RoomID); ok {
		t.Error("the offered room was recorded before anybody accepted it")
	}
	if _, ok := guest.members.FindOffer(room.RoomName); !ok {
		t.Error("the offer cannot be found by the name the guest was shown")
	}
}

// A host withholds until verification, and an offer that arrives early is refused
// rather than stored: accepting it would produce the silent room the withholding
// exists to prevent (D-105, an invitation is delivered to a paired guest as an offer over the paired channel).
func TestAnOfferFromAnUnverifiedPeerIsRefused(t *testing.T) {
	host, _ := testDaemon(t)
	guest, _ := testDaemon(t)
	hostAddr := servePeerTLS(t, host)
	guestAddr := servePeerTLS(t, guest)

	// Each records the other — enough to connect, since the pin is on recorded
	// rather than verified (D-101) — but the guest never verifies the host, as a guest
	// that recorded the host and confirmed no link from them has not (D-054,
	// verification gates synchronization and injection, not just a marker).
	if err := host.members.Allow(guest.id.Peer(), "g"); err != nil {
		t.Fatal(err)
	}
	if err := host.members.SetPeerEndpoint(guest.id.Peer(), guestAddr); err != nil {
		t.Fatal(err)
	}
	if err := host.members.MarkVerified(guest.id.Peer()); err != nil {
		t.Fatal(err)
	}
	if err := guest.members.Allow(host.id.Peer(), "h"); err != nil {
		t.Fatal(err)
	}
	if err := guest.members.SetPeerEndpoint(host.id.Peer(), hostAddr); err != nil {
		t.Fatal(err)
	}

	room, _ := createTestRoom(host.members, host.id.Peer(), false)
	_ = host.members.Invite(room.RoomID, guest.id.Peer())
	if err := host.deliverOffer(guest.id.Peer(), room); err == nil {
		t.Fatal("an offer from an unverified peer was accepted")
	}
	if len(guest.members.Offers()) != 0 {
		t.Error("it was stored anyway")
	}
}

// Completing a verification delivers whatever was waiting, so invite-then-verify
// ends with a working room rather than a silent one (D-105, an invitation is delivered to a paired guest as an offer over the paired channel).
func TestVerifyingDeliversWhatWasWaiting(t *testing.T) {
	host, _ := testDaemon(t)
	guest, _ := testDaemon(t)
	hostAddr := servePeerTLS(t, host)
	guestAddr := servePeerTLS(t, guest)
	introduceDaemons(t, host, guest, hostAddr, guestAddr)

	// Two rooms admitted before the guest could be told about either.
	var names []string
	for i := 0; i < 2; i++ {
		r, err := createTestRoom(host.members, host.id.Peer(), false)
		if err != nil {
			t.Fatal(err)
		}
		if err := host.members.Invite(r.RoomID, guest.id.Peer()); err != nil {
			t.Fatal(err)
		}
		names = append(names, r.RoomName)
	}

	host.deliverPending(guest.id.Peer())

	if got := len(guest.members.Offers()); got != 2 {
		t.Fatalf("%d offers delivered, want %d", got, len(names))
	}
	for _, n := range names {
		if _, ok := guest.members.FindOffer(n); !ok {
			t.Errorf("%s was admitted and never offered", n)
		}
	}
}

// An unverified peer is a state; one holding up an invitation is a reason. The
// count is what lets /cogmer:peer-list tell which colleagues verifying would release
// an invitation to, which it names rather than counts (D-188).
func TestWithheldInvitationsAreCounted(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	peer := testUserID(t)
	if err := m.Allow(peer, "alice"); err != nil {
		t.Fatal(err)
	}
	if n := m.WithheldFor(peer); n != 0 {
		t.Fatalf("nothing admitted yet and %d withheld", n)
	}

	for i := 0; i < 2; i++ {
		r, err := createTestRoom(m, self.Peer(), false)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Invite(r.RoomID, peer); err != nil {
			t.Fatal(err)
		}
	}
	if n := m.WithheldFor(peer); n != 2 {
		t.Errorf("withheld = %d, want 2", n)
	}

	// Verifying releases them, so there is nothing left to report. A count that
	// survived verification would be a standing reproach for work already done.
	if err := m.MarkVerified(peer); err != nil {
		t.Fatal(err)
	}
	if n := m.WithheldFor(peer); n != 0 {
		t.Errorf("withheld = %d after verifying, want 0", n)
	}
}

// An offer from a machine that presents no chain is refused, even from a key recorded and
// verified, since such a machine speaks for no passkey user, and a machine with no user
// identity makes no offer (D-370, a passkey user counts only with a stamp from cogmer's stamp
// service).
func TestAnOfferWithNoChainIsRefused(t *testing.T) {
	guest, _ := testDaemon(t)
	bare, room := testDaemon(t)
	bare.id = bareMachine(t) // a machine before its user signs in
	if err := guest.members.Allow(bare.id.PeerID, "bare"); err != nil {
		t.Fatal(err)
	}
	if err := guest.members.MarkVerified(bare.id.PeerID); err != nil {
		t.Fatal(err)
	}
	if _, err := bare.signOffer(room, ""); err == nil {
		t.Error("a machine with no user identity signed an offer")
	}
	ts, nonce := time.Now().UTC().Format(time.RFC3339Nano), "bm9uY2U"
	o := offerRequest{Protocol: wireVersion, PeerID: bare.id.PeerID, RoomID: room.RoomID, RoomName: room.RoomName,
		Timestamp: ts, Nonce: nonce, Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(bare.id.private,
			offerBytes(bare.id.PeerID, room.RoomID, room.RoomName, "", ts, nonce)))}
	w := post(t, guest.handleOffer, o)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "no chain") {
		t.Errorf("an offer with no chain was answered %d %q, want %d for having none", w.Code, w.Body.String(), http.StatusForbidden)
	}
	if len(guest.members.Offers()) != 0 {
		t.Error("an offer with no chain was kept")
	}
}

// A colleague's machine offers each room it shares with the user once the two verify each other, which
// can be long after somebody else let the user in. An offer of a room the user's machine already holds
// is not recorded, and one recorded before is not taken by a join by name, which would otherwise name
// the offer's sender as the colleague who invited the user.
func TestAnOfferOfARoomAlreadyHeldIsNotTakenForTheInvitation(t *testing.T) {
	host, _ := testDaemon(t)
	guest, _ := testDaemon(t)
	hostAddr := servePeerTLS(t, host)
	guestAddr := servePeerTLS(t, guest)
	introduceDaemons(t, host, guest, hostAddr, guestAddr)

	room, err := createTestRoom(host.members, host.id.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := host.members.Invite(room.RoomID, guest.id.Peer()); err != nil {
		t.Fatal(err)
	}
	if err := guest.members.promoteRoom(guest.id.PeerID, room.RoomID, room.RoomName, false); err != nil {
		t.Fatal(err)
	}
	if err := host.deliverOffer(guest.id.Peer(), room); err != nil {
		t.Fatalf("delivery failed: %v", err)
	}
	if _, ok := guest.members.FindOffer(room.RoomName); ok {
		t.Error("an offer of a room the guest's machine already holds was recorded")
	}

	// One recorded before is dropped, not taken.
	if err := guest.members.RecordOffer(Offer{RoomID: room.RoomID, RoomName: room.RoomName, Host: host.id.Peer()}); err != nil {
		t.Fatal(err)
	}
	if o, ok := offerToJoin(guest.members, room.RoomName); ok {
		t.Errorf("a join by name took an offer of a room already held, from %s", o.Host)
	}
	if _, ok := guest.members.FindOffer(room.RoomName); ok {
		t.Error("the offer of a room already held was left waiting")
	}
}
