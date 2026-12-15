package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// A machine whose rooms name only its own user shared nothing, and one whose room names another
// user shared, which the host agent reads as JSON (D-400, `cogmer shared` says whether a machine
// shared a room with a colleague).
func TestSharedSaysWhetherARoomHeldHereNamesAColleague(t *testing.T) {
	m := newMachine(t)
	newCloudUser(t, m)
	room, err := createTestRoom(m.d.members, m.d.id.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.d.members.Invite(room.RoomID, m.d.id.User); err != nil {
		t.Fatal(err)
	}
	r, err := sharedState(m.d.members, m.d.id)
	if err != nil || r.Shared || r.Rooms != 0 || r.User != m.d.id.User {
		t.Fatalf("a room of the user alone reads as %+v %v", r, err)
	}
	colleague := newPasskeyUser(t, "colleague").id(t)
	if err := m.d.members.Invite(room.RoomID, colleague); err != nil {
		t.Fatal(err)
	}
	r, err = sharedState(m.d.members, m.d.id)
	if err != nil || !r.Shared || r.Rooms != 1 || r.Colleagues != 1 {
		t.Fatalf("a room with a colleague reads as %+v %v", r, err)
	}
	raw, _ := json.Marshal(r)
	if !strings.Contains(string(raw), `"shared":true`) {
		t.Errorf("the JSON is %s", raw)
	}
}
