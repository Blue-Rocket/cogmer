package main

import (
	"strings"
	"testing"
)

// /cogmer:room-list prints the rooms as one list, as the user's pages show them, with a room a
// colleague let the user in to and a room the user is joining as rows of it, each marked in the
// pages' words, and with no heading setting either apart from the joined rooms (D-188, a waiting
// offer is shown with the rooms).
func TestTheRoomListIsOneListWithEachRowMarkedByItsState(t *testing.T) {
	m := testMembership(t)
	id := testMachine(t)
	joined, err := createTestRoom(m, id.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	host := testMachine(t)
	if err := m.RecordOffer(Offer{RoomID: uuidV4(), RoomName: "offered-room", Host: host.Peer(), Endpoint: "e"}); err != nil {
		t.Fatal(err)
	}
	confirmed := []linkWaiting{{Room: uuidV4(), RoomName: "joining-room", From: "bo", Reply: "https://example.test/reply"}}

	out, err := roomListText(m, id, joined.RoomID, confirmed)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "\n\n") || strings.Contains(out, ":\n") {
		t.Errorf("the room list is split under headings:\n%s", out)
	}
	rows := map[string]string{}
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if f := strings.Fields(strings.TrimPrefix(l, "*")); len(f) > 0 {
			rows[f[0]] = l
		}
	}
	if l := rows[joined.RoomName]; !strings.HasPrefix(l, "*") || !strings.Contains(l, " joined ") {
		t.Errorf("the session's room is not marked as joined and as this session's: %q", l)
	}
	if l := rows["offered-room"]; !strings.Contains(l, m.ShownAs(host.Peer())+" let you in.") || !strings.Contains(l, "/cogmer:room-join offered-room") {
		t.Errorf("the offered room is not marked as let in, with how to join it: %q", l)
	}
	if l := rows["joining-room"]; !strings.Contains(l, `joining, waiting for "bo" to let you in.`) || !strings.Contains(l, "https://example.test/reply") {
		t.Errorf("the room being joined is not marked as waiting, with the reply: %q", l)
	}
	if len(rows) != 3 {
		t.Errorf("the list has %d rows, want 3:\n%s", len(rows), out)
	}
}
