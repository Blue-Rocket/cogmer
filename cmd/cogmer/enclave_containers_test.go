//go:build docker

package main

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

var enclaveCreatedLine = regexp.MustCompile(`(?m)^created the enclave (\S+)`)

// joinAs has m's session join room, and fails the test unless it did.
func (m *box) joinAs(t *testing.T, session, room string) {
	t.Helper()
	if out := m.mustCLI(session, "join", room); !strings.Contains(out, "joined "+room) {
		t.Fatalf("%s did not join %s:\n%s", m.name, room, out)
	}
}

// TestContainerAnEnclaveAdmitsControlledMachinesAndHoldsTurnsFromNewcomers runs three users'
// machines and one more of bob's, on a computer someone else holds. Alice founds an enclave, and
// bob, admitted later, never receives what alice said before him (D-376). Cal, admitted after
// bob, receives alice's turns at once, since alice invited him, and bob's only once bob
// acknowledges him (D-377). Bob's held machine joins the enclave and receives nothing (D-374).
func TestContainerAnEnclaveAdmitsControlledMachinesAndHoldsTurnsFromNewcomers(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	alice, bob, cal := c.start("alice", img), c.start("bob", img), c.start("cal", img)
	alice.createUser("Alice", "alice-laptop")
	bob.createUser("Bob", "bob-desktop")
	calUser := cal.createUser("Cal", "cal-desktop")
	pairBoxes(t, alice, bob, "bob", "alice")
	pairBoxes(t, alice, cal, "cal", "alice")
	pairBoxes(t, bob, cal, "cal", "bob")

	out := alice.mustCLI("alice-1", "create", "--enclave")
	m := enclaveCreatedLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("create --enclave printed no enclave:\n%s", out)
	}
	room := m[1]
	alice.turn("alice-1", "ALICE BEFORE BOB", "noted")
	if out := alice.mustCLI("alice-1", "invite", "bob"); !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach bob:\n%s", out)
	}
	bob.joinAs(t, "bob-1", room)
	alice.turn("alice-1", "ALICE AFTER BOB", "noted")
	eventually(t, 90*time.Second, "alice's turn after bob's admission reaching bob", func() (bool, string) {
		return bob.viewHas(room, "ALICE AFTER BOB"), "not in bob's view"
	})
	if bob.viewHas(room, "ALICE BEFORE BOB") {
		t.Error("bob received a turn written before his admission")
	}

	// Bob's machine on a computer someone else holds joins the enclave and is refused it.
	server := c.start("bob-server", img)
	addBoxMachineHeld(t, bob, server, "bob-server", "acme.test")
	server.joinAs(t, "server-1", room)

	if out := alice.mustCLI("alice-1", "invite", "cal"); !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach cal:\n%s", out)
	}
	cal.joinAs(t, "cal-1", room)
	// Bob's machine learns of cal's admission before bob speaks.
	alice.turn("alice-1", "ALICE AFTER CAL", "noted")
	eventually(t, 90*time.Second, "cal's admission reaching bob", func() (bool, string) {
		return bob.viewHas(room, "ALICE AFTER CAL"), "not in bob's view"
	})
	bob.turn("bob-1", "BOB BEFORE ACKNOWLEDGING", "noted")
	eventually(t, 90*time.Second, "bob's turn reaching alice", func() (bool, string) {
		return alice.viewHas(room, "BOB BEFORE ACKNOWLEDGING"), "not in alice's view"
	})
	alice.turn("alice-1", "ALICE LAST", "noted")
	eventually(t, 90*time.Second, "alice's turns reaching cal", func() (bool, string) {
		return cal.viewHas(room, "ALICE LAST"), "not in cal's view"
	})
	if cal.viewHas(room, "BOB BEFORE ACKNOWLEDGING") {
		t.Fatal("cal received bob's turn before bob acknowledged him")
	}
	if cal.viewHas(room, "ALICE BEFORE BOB") {
		t.Error("cal received a turn written before his admission")
	}

	var res guestChangeResponse
	bob.mustPost("/room/guests", guestChangeRequest{Op: "ack", RoomID: room, User: calUser}, &res)
	if res.Error != "" {
		t.Fatalf("bob could not acknowledge cal: %s", res.Error)
	}
	eventually(t, 90*time.Second, "bob's held turn reaching cal once bob acknowledged him", func() (bool, string) {
		return cal.viewHas(room, "BOB BEFORE ACKNOWLEDGING"), "not in cal's view"
	})

	for _, e := range server.view(room) {
		if strings.HasPrefix(e.Content, "ALICE") || strings.HasPrefix(e.Content, "BOB") {
			t.Fatalf("bob's machine on a computer someone else holds holds the enclave's turn %q", e.Content)
		}
	}
}

// addBoxMachineHeld is addBoxMachine for a machine whose user's passkey says it runs on a
// computer holder holds.
func addBoxMachineHeld(t *testing.T, existing, fresh *box, name, holder string) {
	t.Helper()
	addBoxMachineWith(t, existing, fresh, name, createRequest{Custody: CustodyHeld, Holder: holder})
}
