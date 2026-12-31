package main

import (
	"bytes"
	"strings"
	"testing"
)

// A colleague whose last session leaves the room, by the leave command's own change to their machine's
// state, is shown to the user's session as having no session in the room once their machine next
// answers: the room's status, which is what an assistant asked who is in the room reads, says so beside
// the colleague, as the room's page does, rather than calling them reachable alone (D-133, presence is
// not membership).
func TestTheRoomStatusSaysWhenAColleaguesLastSessionLeft(t *testing.T) {
	const roomID, roomName = "room-left", "quiet-harbour"
	a := newOfflinePeer(t, roomID, roomName)
	b := newOfflinePeer(t, roomID, roomName)
	introduce(t, a, b, roomID)
	if err := b.d.members.SetMachineEndpoint(a.d.id.PeerID, a.d.id.Peer(), a.addr); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		t.Helper()
		_, _ = b.d.pullFrom(a.addr)
		var out bytes.Buffer
		row := guestRow{Name: "Rui", ID: a.d.id.Peer()}
		renderGuests(&out, roomName, []guestRow{row}, b.d.roomPeerStatus(roomID), nil, true)
		return out.String()
	}
	if err := a.d.members.BindSession("s", roomID); err != nil {
		t.Fatal(err)
	}
	if got := status(); !strings.Contains(got, "reachable") || strings.Contains(got, "no session of theirs") {
		t.Fatalf("with the colleague's session in the room, the status reads:\n%s", got)
	}
	if _, err := a.d.members.LeaveSession("s"); err != nil {
		t.Fatal(err)
	}
	if got := status(); !strings.Contains(got, "no session of theirs is in the room now") {
		t.Errorf("after the colleague's last session left, the status reads:\n%s", got)
	}
}
