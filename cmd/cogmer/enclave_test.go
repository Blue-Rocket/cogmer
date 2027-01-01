package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// newEnclaveFounder is newFounder for a machine that founds an enclave.
func newEnclaveFounder(t *testing.T, id *Identity, u *testUser) (*offlinePeer, Room) {
	t.Helper()
	setHome(t, t.TempDir())
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	d := &Daemon{id: id, members: m, stores: map[string]*Store{}}
	d.askRooms = func(_ string, rooms []Room) []Room { return rooms }
	t.Cleanup(d.closeStores)
	r, err := d.FoundRoom(false, true)
	if err != nil {
		t.Fatal(err)
	}
	up := &atomic.Bool{}
	up.Store(true)
	addr := servePeerTLSHandler(t, d, d.PeerRoutes())
	return &offlinePeer{d: d, store: d.stores[r.RoomID], addr: addr, up: up}, r
}

// hostedCustodyMachine is a machine of a passkey user whose passkey says it is hosted, and whose
// chain carries the certificates of the operator of the user's domain, under the test root.
func hostedCustodyMachine(t *testing.T, u *testUser, name string) *Identity {
	t.Helper()
	id := u.machine(t, name)
	c := NewCustody(u.id, id.PeerID, name, 1, CustodyHosted).SignedBy(id.private)
	h := c.Hash()
	a := u.passkey.key.assert(t, h[:])
	c.Assertion = &a
	_, domain, err := splitUserID(u.id)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := PublicFromPeerID(id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	chain := *id.Chain
	chain.Custody = &c
	chain.Hosting = &Hosting{Operator: testDomainCert(t, domain),
		Machine: CertifyHosted(stateKeyFrom("operator/"+domain).priv, domain, u.id, pub, "k3x9q."+domain)}
	id.Chain = &chain
	return id
}

// An enclave's type is fixed by its identifier: a founding self-invitation that says the room
// is an enclave counts only when the identifier is hashed under the enclave's tag, one that
// does not say so counts only under the ordinary tag, and an invitation of anyone else that
// says so is discarded (D-374, an enclave is a room type fixed at creation, which admits only
// machines on computers their users control or hosted by operators it allows).
func TestAnEnclavesTypeIsFixedByItsIdentifier(t *testing.T) {
	const ana, ben = "user-ana", "user-ben"
	nonce := []byte("a founding value")
	found := func(enclave bool) GuestEvent {
		return GuestEvent{EventID: "1", Author: ana, Machine: "m", Sequence: 1, Kind: GuestInvite, Subject: ana, Nonce: nonce, Enclave: enclave}
	}
	for _, c := range []struct {
		name    string
		room    string
		enclave bool
		founded bool
	}{
		{"an enclave under the enclave's tag", RoomIDForEnclave(ana, nonce, nil), true, true},
		{"an ordinary room under the ordinary tag", RoomIDFor(ana, nonce), false, true},
		{"an enclave under the ordinary tag", RoomIDFor(ana, nonce), true, false},
		{"an ordinary room under the enclave's tag", RoomIDForEnclave(ana, nonce, nil), false, false},
	} {
		g := ResolveGuests(c.room, []GuestEvent{found(c.enclave)})
		if g.Admitted[ana] != c.founded {
			t.Errorf("%s: founded is %v", c.name, g.Admitted[ana])
		}
		if g.Enclave != (c.founded && c.enclave) {
			t.Errorf("%s: the list says enclave %v", c.name, g.Enclave)
		}
	}
	room := RoomIDForEnclave(ana, nonce, nil)
	other := GuestEvent{EventID: "2", Author: ana, Machine: "m", Sequence: 2, Kind: GuestInvite, Subject: ben, Enclave: true}
	if g := ResolveGuests(room, []GuestEvent{found(true), other}); g.Admitted[ben] {
		t.Error("an invitation of another user that says the room is an enclave counted")
	}
	// An acknowledgment changes nobody's place on the list.
	ack := GuestEvent{EventID: "3", Author: ana, Machine: "m", Sequence: 3, Kind: GuestAck, Subject: ben}
	if g := ResolveGuests(room, []GuestEvent{found(true), ack}); g.Admitted[ben] || len(g.Discarded) > 0 {
		t.Errorf("an acknowledgment changed the list: %+v", g)
	}
}

// An enclave admits a machine whose user's passkey says the user controls the computer it runs
// on, and a cloud session's key, and refuses a hosted machine its list does not allow and one
// that says nothing (D-374).
func TestAnEnclaveAdmitsOnlyMachinesOnComputersTheirUsersControl(t *testing.T) {
	controlled := &MachineCustody{Where: CustodyControlled}
	hosted := &MachineCustody{Where: CustodyHosted}
	for _, c := range []struct {
		name string
		link ChainLink
		ok   bool
	}{
		{"a machine on a computer its user controls", ChainLink{Kind: KindMachine, Custody: controlled}, true},
		{"a cloud task", ChainLink{Kind: KindTask}, true},
		{"a hosted machine", ChainLink{User: "p256:AAAA@acme.test", Kind: KindMachine, Custody: hosted, Hosted: &HostedLink{Domain: "acme.test"}}, false},
		{"a machine that says nothing", ChainLink{Kind: KindMachine}, false},
	} {
		if err := admitsToEnclave(c.link, nil); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	ana, ben := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	if !a.d.members.IsEnclave(room.RoomID) {
		t.Fatal("the founded enclave is not an enclave")
	}
	b := newUserPeer(t, room.RoomID, room.RoomName, hostedCustodyMachine(t, ben, "server"))
	introduceUsers(t, a, b, room.RoomID)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	a.say(t, room.RoomID, "a-session", EventUserPrompt, "SAID IN THE ENCLAVE")
	if n := pull(t, b, a); n != 0 {
		t.Errorf("a hosted machine took %d events of the enclave", n)
	}
	// The refusal says in plain words what the enclave allows and which operator it would have to
	// allow for this machine to hold it, which the page's box for that operator does.
	_, domain, _ := splitUserID(ben.id)
	if why := b.d.enclaveRefusal(nil); why == "" {
		t.Error("a hosted machine says it may hold an enclave")
	} else if !strings.Contains(why, "allows no hosted machine") || !strings.Contains(why, "operator of "+domain+" can be held here") ||
		strings.Contains(why, "nobody else") {
		t.Errorf("a hosted machine is refused the enclave in the words: %s", why)
	}
	if _, err := b.d.FoundRoom(false, true); err == nil {
		t.Error("a hosted machine founded an enclave")
	}

	b2 := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desk"))
	copyColleague(t, b2, a, room.RoomID)
	pull(t, b2, a)
	if !has(t, b2, room.RoomID, "SAID IN THE ENCLAVE") {
		t.Error("a machine on a computer its user controls did not receive the enclave's turn")
	}
}

// A newcomer to an enclave receives its turns only from their admission on (D-376), and a
// guest's turns after a newcomer's admission reach the newcomer only once that guest
// acknowledges them, the guest who invited them counting as having done so (D-377).
func TestANewcomerToAnEnclaveReceivesTurnsFromTheirAdmissionAndEachGuestsOnceAcknowledged(t *testing.T) {
	ana, ben, cal := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben"), newPasskeyTestUser(t, "cal")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desk"))
	c := newUserPeer(t, room.RoomID, room.RoomName, cal.machine(t, "desk"))
	introduceUsers(t, a, b, room.RoomID)
	introduceUsers(t, a, c, room.RoomID)
	introduceUsers(t, b, c, room.RoomID)

	a.say(t, room.RoomID, "a", EventUserPrompt, "BEFORE BEN")
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	a.say(t, room.RoomID, "a", EventUserPrompt, "AFTER BEN")
	pull(t, b, a)
	if has(t, b, room.RoomID, "BEFORE BEN") {
		t.Error("the newcomer received a turn written before their admission")
	}
	if !has(t, b, room.RoomID, "AFTER BEN") {
		t.Fatal("the newcomer did not receive the inviter's turn after their admission")
	}

	if err := a.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if got := b.d.members.Pending(room.RoomID); len(got) != 1 || got[0] != cal.id {
		t.Fatalf("ben's machine holds %v to acknowledge", got)
	}
	if line := b.d.newcomerNotice(room, "ben-session"); !strings.Contains(line, "joined the enclave") {
		t.Errorf("ben's session is told %q", line)
	}
	if line := b.d.newcomerNotice(room, "ben-session"); line != "" {
		t.Errorf("ben's session is told twice: %q", line)
	}
	b.say(t, room.RoomID, "b", EventUserPrompt, "BEN BEFORE ACKNOWLEDGING")
	a.say(t, room.RoomID, "a", EventUserPrompt, "ANA AFTER INVITING CAL")
	pull(t, a, b)
	if !has(t, a, room.RoomID, "BEN BEFORE ACKNOWLEDGING") {
		t.Fatal("a guest already in the enclave did not receive ben's turn")
	}
	pull(t, c, a)
	if !has(t, c, room.RoomID, "ANA AFTER INVITING CAL") {
		t.Error("the newcomer did not receive the turn of the guest who invited them")
	}
	if has(t, c, room.RoomID, "BEN BEFORE ACKNOWLEDGING") {
		t.Error("the newcomer received ben's turn before ben acknowledged them")
	}

	if err := b.d.AckNewcomer(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	if got := b.d.members.Pending(room.RoomID); len(got) != 0 {
		t.Errorf("ben's machine still holds %v to acknowledge", got)
	}
	pull(t, a, b)
	pull(t, c, a)
	if !has(t, c, room.RoomID, "BEN BEFORE ACKNOWLEDGING") {
		t.Error("ben's held turn did not reach the newcomer once ben acknowledged them")
	}
	if has(t, c, room.RoomID, "BEFORE BEN") {
		t.Error("the newcomer received a turn written before their admission")
	}
}

// An enclave serves an image's bytes to a guest only when a turn that names it is one the guest
// receives: a newcomer is refused an image only a turn from before their admission names, and
// is refused an image only a held turn names until its author acknowledges them, as a
// refusal that reads as an image not held (D-376, a newcomer to an enclave receives its turns
// only from their admission on; D-377, in an enclave a guest's turns are held from a newcomer
// until the guest acknowledges them).
func TestAnEnclaveServesAGuestOnlyTheImagesOfTurnsTheGuestReceives(t *testing.T) {
	ana, ben, cal := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben"), newPasskeyTestUser(t, "cal")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desk"))
	c := newUserPeer(t, room.RoomID, room.RoomName, cal.machine(t, "desk"))
	introduceUsers(t, a, b, room.RoomID)
	introduceUsers(t, a, c, room.RoomID)
	introduceUsers(t, b, c, room.RoomID)
	share := func(p *offlinePeer, shade uint8) imageRef {
		t.Helper()
		data := pngBytes(t, shade)
		ref := imageRef{N: 1, SHA256: hashOf(data), Type: "image/png", Size: int64(len(data))}
		if err := p.store.SaveImage(ref.SHA256, ref.Type, data); err != nil {
			t.Fatal(err)
		}
		if _, err := p.d.appendLocal(p.store, room, "s", EventUserPrompt, "[Image #1] look",
			map[string]any{"images": []imageRef{ref}}); err != nil {
			t.Fatal(err)
		}
		return ref
	}

	early := share(a, 31)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	late := share(a, 32)
	notHeld := blobAs(t, a.d, b.d.id, room.RoomID, hashOf([]byte("never stored")), 0)
	if w := blobAs(t, a.d, b.d.id, room.RoomID, early.SHA256, 0); w.Code != notHeld.Code || w.Body.String() != notHeld.Body.String() {
		t.Errorf("the newcomer asking for an image from before their admission gets %d %q, and one not held gets %d %q",
			w.Code, w.Body.String(), notHeld.Code, notHeld.Body.String())
	}
	if w := blobAs(t, a.d, b.d.id, room.RoomID, late.SHA256, 0); w.Code != 200 {
		t.Errorf("the newcomer is refused an image from after their admission: %d", w.Code)
	}

	pull(t, b, a)
	if err := a.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if got := b.d.members.Pending(room.RoomID); len(got) != 1 || got[0] != cal.id {
		t.Fatalf("ben's machine holds %v to acknowledge", got)
	}
	held := share(b, 33)
	if w := blobAs(t, b.d, c.d.id, room.RoomID, held.SHA256, 0); w.Code != 404 {
		t.Errorf("the newcomer is served an image of a turn held from them: %d", w.Code)
	}
	if w := blobAs(t, b.d, a.d.id, room.RoomID, held.SHA256, 0); w.Code != 200 {
		t.Errorf("a guest already in the enclave is refused the image: %d", w.Code)
	}
	if err := b.d.AckNewcomer(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	if w := blobAs(t, b.d, c.d.id, room.RoomID, held.SHA256, 0); w.Code != 200 {
		t.Errorf("the newcomer is refused the image once its author acknowledged them: %d", w.Code)
	}
}

// A turn written in an ordinary room carries no enclave audience, so nothing of an ordinary
// room changes.
func TestAnOrdinaryRoomsTurnsCarryNoEnclaveAudience(t *testing.T) {
	ana := newPasskeyTestUser(t, "ana")
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	a.say(t, rooms[0].RoomID, "a", EventUserPrompt, "ORDINARY")
	for _, e := range heldEvents(t, a, rooms[0].RoomID) {
		if _, ok := audienceOf(e.Metadata); ok {
			t.Errorf("a turn of an ordinary room carries an enclave audience: %s", e.Metadata)
		}
	}
}

// An enclave is never exported (D-374).
func TestAnEnclaveIsNotExported(t *testing.T) {
	ana := newPasskeyTestUser(t, "ana")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	w := httptest.NewRecorder()
	a.d.handleExport(w, httptest.NewRequest(http.MethodGet, "/export?room="+room.RoomName, nil))
	if w.Code != http.StatusForbidden {
		t.Errorf("exporting an enclave answered %d: %s", w.Code, w.Body.String())
	}
	o, rooms := newFounder(t, ana.machine(t, "desk"), ana, 1)
	w = httptest.NewRecorder()
	o.d.handleExport(w, httptest.NewRequest(http.MethodGet, "/export?room="+rooms[0].RoomName, nil))
	if w.Code != http.StatusOK {
		t.Errorf("exporting an ordinary room answered %d", w.Code)
	}
}

// An enclave's list of custodian domains is fixed with its type by its identifier, and admits a
// hosted machine only when its user's domain is on the list and the machine carries that
// domain's operator certificate, and the list names only domains whose root certificate this
// machine holds (D-374).
func TestAnEnclaveAllowsOnlyCustodianDomainsOnItsListAndCertified(t *testing.T) {
	const ana = "user-ana"
	nonce := []byte("a founding value")
	room := RoomIDForEnclave(ana, nonce, []string{"acme.test"})
	found := GuestEvent{EventID: "1", Author: ana, Machine: "m", Sequence: 1, Kind: GuestInvite, Subject: ana, Nonce: nonce, Enclave: true, Custodians: []string{"acme.test"}}
	if g := ResolveGuests(room, []GuestEvent{found}); !g.Enclave || len(g.Custodians) != 1 || g.Custodians[0] != "acme.test" {
		t.Fatalf("the enclave's founding gives %+v", g)
	}
	other := found
	other.Custodians = []string{"evil.test"}
	if g := ResolveGuests(room, []GuestEvent{other}); g.Admitted[ana] {
		t.Error("a founding with another list of custodians founded the enclave")
	}
	if checkCustodianList([]string{"b.test", "a.test"}) == nil || checkCustodianList([]string{"Acme.Test"}) == nil {
		t.Error("an unsorted list, or one with a domain not in lower case, was accepted")
	}

	hosted := &MachineCustody{Where: CustodyHosted}
	controlled := &MachineCustody{Where: CustodyControlled}
	const acmeUser, otherUser = "p256:AAAA@acme.test", "p256:AAAA@other.test"
	for _, c := range []struct {
		name string
		link ChainLink
		ok   bool
	}{
		{"hosted by an allowed domain whose certificate it carries", ChainLink{User: acmeUser, Kind: KindMachine, Custody: hosted, Hosted: &HostedLink{Domain: "acme.test"}}, true},
		{"hosted by an allowed domain with no certificate", ChainLink{User: acmeUser, Kind: KindMachine, Custody: hosted}, false},
		{"hosted by an allowed domain, with another domain's certificate", ChainLink{User: acmeUser, Kind: KindMachine, Custody: hosted, Hosted: &HostedLink{Domain: "other.test"}}, false},
		{"hosted by a domain not on the list", ChainLink{User: otherUser, Kind: KindMachine, Custody: hosted, Hosted: &HostedLink{Domain: "other.test"}}, false},
		{"on a computer its user controls", ChainLink{User: otherUser, Kind: KindMachine, Custody: controlled}, true},
	} {
		if err := admitsToEnclave(c.link, []string{"acme.test"}); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	u := newPasskeyTestUser(t, "ana")
	a, _ := newEnclaveFounder(t, u.machine(t, "laptop"), u)
	if _, err := a.d.FoundRoom(false, true, "acme.test"); err == nil {
		t.Error("an enclave allowed a domain whose certificate this machine does not hold")
	}
	_, own, _ := UserKey(u.id)
	raw, _ := json.Marshal(testDomainCert(t, own))
	if err := os.WriteFile(filepath.Join(a.d.homeDirectory(), domainCertFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := a.d.custodianCandidates(); len(got) != 1 || got[0] != own {
		t.Fatalf("the machine offers %v", got)
	}
	r, err := a.d.FoundRoom(false, true, own)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.d.members.EnclaveCustodians(r.RoomID); len(got) != 1 || got[0] != own {
		t.Errorf("the founded enclave allows %v", got)
	}
}

// A machine of a guest's that joins an enclave after a newcomer was admitted, as a new cloud
// session does, holds its turns from the newcomer as the guest's other machine does, from the
// newcomers the guest's own earlier turn names as unacknowledged (D-377).
func TestAGuestsLateMachineHoldsTurnsFromANewcomerTheGuestHasNotAcknowledged(t *testing.T) {
	ana, ben, cal := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben"), newPasskeyTestUser(t, "cal")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desk"))
	c := newUserPeer(t, room.RoomID, room.RoomName, cal.machine(t, "desk"))
	introduceUsers(t, a, b, room.RoomID)
	introduceUsers(t, a, c, room.RoomID)
	introduceUsers(t, b, c, room.RoomID)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if err := a.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	b.say(t, room.RoomID, "b", EventUserPrompt, "FROM BEN'S DESK")
	pull(t, a, b)

	b2 := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "cloud"))
	copyColleague(t, b2, a, room.RoomID)
	pull(t, b2, a)
	if !has(t, b2, room.RoomID, "FROM BEN'S DESK") {
		t.Fatal("ben's later machine did not receive his earlier turn")
	}
	b2.say(t, room.RoomID, "b2", EventUserPrompt, "FROM BEN'S LATER MACHINE")
	pull(t, a, b2)
	pull(t, c, a)
	if has(t, c, room.RoomID, "FROM BEN'S LATER MACHINE") {
		t.Error("ben's later machine's turn reached cal before ben acknowledged him")
	}
}
