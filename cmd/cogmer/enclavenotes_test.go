package main

import (
	"strings"
	"testing"
)

// An enclave's page on the user's machines that hold it says which removed machine it waits for a
// cutoff for, until one arrives (D-444, each machine of the user that finds no cutoff following
// from a removal notice in a room whose structure it holds posts one), and a cloud session's page
// says when none of the user's machines keeps the enclave (D-442, every non-cloud machine of a user
// holds the structure of the user's ordinary rooms, and an enclave the user joined only from cloud
// sessions reaches none of them).

// enclaveNoteOn is the note m's page of room gives: the room page's when m holds the room's turns,
// and the structure page's when m holds only its structure.
func enclaveNoteOn(t *testing.T, m *machine, room Room) string {
	t.Helper()
	m.use(t)
	if r, ok := m.d.members.StructureRoomByID(room.RoomID); ok {
		st, err := m.d.structureSnapshot(r)
		if err != nil {
			t.Fatal(err)
		}
		return st.Structure.Waits
	}
	st, err := m.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	return st.EnclaveNote
}

// A removal of a machine that wrote in an enclave makes the enclave's page, on the machine that
// holds its turns and on the one that holds only its structure, say that it waits for a cutoff for
// that machine, and each page stops saying so once its machine holds one; a retirement makes no
// page wait.
func TestAnEnclavesPageSaysItWaitsForACutoffUntilOneArrives(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	c := newMachine(t)
	addMachine(t, a, c, "tablet")
	a.use(t)
	enclave, err := a.d.FoundRoom(false, true)
	if err != nil {
		t.Fatal(err)
	}
	say1(t, a, enclave, "FROM THE LAPTOP")
	a.d.exchangeSelfLists()
	joinByName(t, b, enclave.RoomName, "b-session")
	pullOn(t, b, a.addr)
	say1(t, b, enclave, "FROM THE DESK")
	pullOn(t, a, b.addr)
	keepAddresses(t, a, b, c)
	a.use(t)
	a.d.exchangeSelfLists()
	pullOn(t, c, a.addr)
	if _, ok := c.d.members.StructureRoomByID(enclave.RoomID); !ok {
		t.Fatal("the third machine does not hold the enclave for its structure, so this test shows nothing")
	}
	if got := lastHeld(t, c, enclave, b.d.id.PeerID); got == 0 {
		t.Fatal("the third machine holds no turn of the machine to remove, so this test shows nothing")
	}
	for _, m := range []*machine{a, c} {
		if note := enclaveNoteOn(t, m, enclave); note != "" {
			t.Fatalf("before any removal the enclave's page says %q", note)
		}
	}

	u := &passkeyUser{key: p}
	putNotice(t, a, u.retire(t, b.d.id.PeerID))
	if note := enclaveNoteOn(t, a, enclave); note != "" {
		t.Errorf("a retirement makes the enclave's page say %q", note)
	}

	notice := u.remove(t, b.d.id.PeerID)
	want := "This enclave waits for a cutoff for the removed machine ‘desk’."
	for _, m := range []*machine{a, c} {
		putNotice(t, m, notice)
		if note := enclaveNoteOn(t, m, enclave); note != want {
			t.Errorf("with no cutoff the enclave's page says %q, not %q", note, want)
		}
	}

	a.use(t)
	if n := a.d.postCutoffs(); n != 1 {
		t.Fatalf("the machine that holds the turns posted %d cutoffs, not one", n)
	}
	if note := enclaveNoteOn(t, a, enclave); note != "" {
		t.Errorf("with its cutoff posted the enclave's page says %q", note)
	}
	if note := enclaveNoteOn(t, c, enclave); note != want {
		t.Errorf("the structure holder's page, which holds no cutoff yet, says %q", note)
	}
	pullOn(t, c, a.addr)
	if note := enclaveNoteOn(t, c, enclave); note != "" {
		t.Errorf("with the cutoff fetched the structure holder's page says %q", note)
	}
}

// A cloud session's page of an enclave the user joined only from cloud sessions says that none of
// the user's machines keeps it, and stops saying so once a machine of the user's that the enclave
// admits has joined it.
func TestAnEnclaveNoneOfTheUsersMachinesKeepsSaysSoOnTheCloudSessionsPage(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	if enclaveRefusalOf(a.d.id, false, nil) != "" {
		t.Fatal("the enclave does not admit the user's machine, so this test shows nothing")
	}
	nonce := []byte("sixteen bytes!!!")
	founding := &EnclaveFounding{Founder: testIdentity(t).PeerID, Nonce: nonce}
	id := RoomIDForEnclave(founding.Founder, nonce, nil)
	room := Room{RoomID: id, RoomName: "misty-canyon"}
	c := approvedTask(t, a, id)
	c.use(t)
	if err := c.d.members.RecordRoom(id, room.RoomName, false); err != nil {
		t.Fatal(err)
	}
	if err := c.d.members.RecordEnclaveFounding(id, founding); err != nil {
		t.Fatal(err)
	}
	// The task's store holds none of the enclave's guest events, so its fetch would leave the
	// enclave out; the machine is given it as a fetch that named it would give it.
	a.use(t)
	if err := a.d.recordTaskRooms(*c.d.id.Chain, c.d.id.PeerID, []taskRoom{{Room: id, Name: room.RoomName, Enclave: founding}}); err != nil {
		t.Fatal(err)
	}
	fetchFrom(t, c, a)
	if v, ok := c.d.members.roomEntryOf(c.d.id.User, id); !ok || !v.Cloud || v.Enclave == nil {
		t.Fatalf("the session's lists hold the enclave as %+v, %v", v, ok)
	}
	c.use(t)
	st, err := c.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enclave || st.EnclaveNote != noMachineKeepsText {
		t.Fatalf("the cloud session's page of the enclave says %q, enclave %v", st.EnclaveNote, st.Enclave)
	}

	a.use(t)
	if err := a.d.members.RecordRoomOnList(a.d.id, id, room.RoomName, withMachine(a.d.id.PeerID)); err != nil {
		t.Fatal(err)
	}
	fetchFrom(t, c, a)
	c.use(t)
	if st, err = c.d.snapshot(room); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(st.EnclaveNote, "None of your machines") {
		t.Errorf("with the user's machine in the enclave the cloud session's page says %q", st.EnclaveNote)
	}
}
