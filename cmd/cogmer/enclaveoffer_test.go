package main

import (
	"encoding/json"
	"testing"
)

// An offer of an enclave carries its founding, which the invited user's machine keeps with
// the offer only when it hashes to the room offered, and the user is told before joining that
// the room is an enclave, that their hosted machine whose domain it does not allow will keep no copy of it, and
// where their cloud sessions get its history: their colleagues' computers and their own, or the
// machines the enclave allows when it allows an operator (D-371, a hosted user's cloud session in an enclave syncs with the machines the enclave
// admits). An ordinary room's offer carries none.
func TestAnEnclavesOfferTellsTheInvitedUserBeforeJoining(t *testing.T) {
	ana := newPasskeyTestUser(t, "ana")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	o, err := a.d.signOffer(room, "ana.example:7777")
	if err != nil {
		t.Fatal(err)
	}
	if !o.Enclave.founds(room.RoomID) {
		t.Fatalf("the enclave's offer carries no founding of it: %+v", o.Enclave)
	}

	bo := newPasskeyTestUser(t, "bo")
	held := hostedCustodyMachine(t, bo, "server")
	m := a.d.members
	if err := m.StoreChain(*held.Chain); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordOffer(Offer{RoomID: room.RoomID, RoomName: room.RoomName, Host: ana.id, Endpoint: "e", Enclave: o.Enclave}); err != nil {
		t.Fatal(err)
	}
	got, ok := m.FindOffer(room.RoomName)
	if !ok || !got.Enclave.founds(room.RoomID) {
		t.Fatalf("the offer kept is %+v", got)
	}
	want := "This room is an enclave: its turns are kept only on computers the people in it control. Your ‘server’, hosted by example.test, won't keep a copy. Your cloud sessions get the room's history from your colleagues' computers and your own, so a new session sees earlier turns only while one of those is on."
	if note := m.offerEnclaveNote(bo.id, got.Enclave); note != want {
		t.Errorf("the user with a hosted machine is told %q", note)
	}
	if note := m.offerEnclaveNote(ana.id, got.Enclave); note != "This room is an enclave: its turns are kept only on computers the people in it control." {
		t.Errorf("a user with no hosted machine is told %q", note)
	}
	allowing := EnclaveFounding{Custodians: []string{"acme.example"}}
	want = "This room is an enclave: its turns are kept only on computers the people in it control, or by acme.example. Your ‘server’, hosted by example.test, won't keep a copy. Your cloud sessions get the room's history from the machines the enclave allows, so a new session sees earlier turns only while one of those is on."
	if note := m.offerEnclaveNote(bo.id, &allowing); note != want {
		t.Errorf("the user is told of an enclave that allows an operator %q", note)
	}

	forged := *o.Enclave
	forged.Custodians = []string{"acme.test"}
	if err := m.RecordOffer(Offer{RoomID: room.RoomID, RoomName: room.RoomName, Host: ana.id, Endpoint: "e", Enclave: &forged}); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.FindOffer(room.RoomName); got.Enclave != nil {
		t.Errorf("a founding that does not hash to the room was kept: %+v", got.Enclave)
	}
	if forged.founds(room.RoomID) {
		t.Error("a founding with another list of custodians founds the room, so a host could widen the enclave")
	}
	if m.offerEnclaveNote(bo.id, nil) != "" {
		t.Error("an ordinary room's offer was described as an enclave")
	}
}

// A user's lists carry an offered enclave's founding to the user's other machines, which take
// it only when it founds the room (D-371).
func TestTheUsersListsCarryAnOfferedEnclavesFounding(t *testing.T) {
	ana := newPasskeyTestUser(t, "ana")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	o, err := a.d.signOffer(room, "e")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		f    *EnclaveFounding
		kept bool
	}{"its founding": {o.Enclave, true}, "a forged founding": {&EnclaveFounding{Founder: ana.id, Nonce: []byte("x")}, false}} {
		raw, _ := json.Marshal(roomOffer{ana.id, "e", c.f})
		entry := entryRoom + room.RoomID + ":" + fieldOffer
		l := rebuildLists(map[string]ListChange{entry: {Entry: entry, Value: string(raw)}})
		if got := l.rooms[room.RoomID].Enclave; (got != nil) != c.kept {
			t.Errorf("%s: the lists took %+v", name, got)
		}
	}
}

// A machine that joins a room an offer proved an enclave records it as an enclave before any of
// its guest events arrive, so that a machine the enclave refuses, which never receives them,
// knows the room is one; a founding that does not found the room records nothing (D-374).
func TestJoiningAnOfferedEnclaveRecordsItAsOne(t *testing.T) {
	ana := newPasskeyTestUser(t, "ana")
	a, _ := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	m := a.d.members
	nonce := []byte("cal's founding value")
	f := &EnclaveFounding{Founder: "user-cal", Nonce: nonce, Custodians: []string{"acme.test"}}
	room := RoomIDForEnclave("user-cal", nonce, f.Custodians)
	forged := *f
	forged.Custodians = []string{"evil.test"}
	for _, g := range []*EnclaveFounding{nil, &forged} {
		if err := m.RecordEnclaveFounding(room, g); err != nil || m.IsEnclave(room) {
			t.Fatalf("a founding %+v that does not found the room recorded it as an enclave: %v", g, err)
		}
	}
	if err := m.RecordEnclaveFounding(room, f); err != nil || !m.IsEnclave(room) {
		t.Fatalf("the offered enclave was not recorded as one: %v", err)
	}
	if got := m.EnclaveCustodians(room); len(got) != 1 || got[0] != "acme.test" {
		t.Errorf("the offered enclave allows %v", got)
	}
}
