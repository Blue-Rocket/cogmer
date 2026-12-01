package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// An offer of an enclave carries its founding, which the invited user's machine keeps with
// the offer only when it hashes to the room offered, and the user is told before joining that
// the room is an enclave and that it keeps no copy on their machine that someone else holds,
// so that a cloud session of theirs takes its history from the machines the enclave admits
// (D-371, a hosted user's cloud session in an enclave syncs with the machines the enclave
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
	held := heldMachine(t, bo, "server", "acme.test")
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
	note := m.offerEnclaveNote(bo.id, got.Enclave)
	if !strings.Contains(note, "an enclave") || !strings.Contains(note, "keeps no copy on your ‘server’, held by acme.test") {
		t.Errorf("the user with a machine someone else holds is told %q", note)
	}
	if note := m.offerEnclaveNote(ana.id, got.Enclave); !strings.Contains(note, "an enclave") || strings.Contains(note, "no copy") {
		t.Errorf("a user with no machine someone else holds is told %q", note)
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
