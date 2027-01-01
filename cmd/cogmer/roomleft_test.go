package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
	// The leave command has the daemon write that the session left (D-521, a session leaving its room
	// is recorded in the room for every colleague).
	rec := httptest.NewRecorder()
	a.d.handleSessionLeft(rec, httptest.NewRequest(http.MethodPost, "/room/session/left", strings.NewReader(`{"session":"s"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("writing that the session left answered %d: %s", rec.Code, rec.Body)
	}
	if got := status(); !strings.Contains(got, "reachable, and their session left the room at ") {
		t.Errorf("after the colleague's last session left, the status reads:\n%s", got)
	}
}

// A request to write that a session left, for a session still in its room, writes nothing, so that no
// request makes the room say a session left that is in it (D-521).
func TestNoDepartureIsWrittenForASessionStillInItsRoom(t *testing.T) {
	a := newOfflinePeer(t, "room-stay", "still-harbour")
	if err := a.d.members.BindSession("s", "room-stay"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	a.d.handleSessionLeft(rec, httptest.NewRequest(http.MethodPost, "/room/session/left", strings.NewReader(`{"session":"s"}`)))
	if rec.Code == http.StatusOK {
		t.Fatalf("a departure was written for a session in its room")
	}
	evs, err := a.store.SessionLeftEvents("room-stay")
	if err != nil || len(evs) != 0 {
		t.Fatalf("the room holds %d departures (%v)", len(evs), err)
	}
}

// What a colleague's line says of their sessions is worked out once, and says nothing from a report
// that lapsed, since a lapse is not a departure (D-133, presence is not membership).
func TestPresenceSaysNothingFromALapsedReport(t *testing.T) {
	now := time.Now()
	turn := now.Add(-time.Hour)
	p := uiPeer{PeerID: "u", Online: true}
	if got := presenceOf(p, turn, time.Time{}, now); got != "" {
		t.Errorf("with no current report the line says %q", got)
	}
	p.sessionsKnown = true
	if got := presenceOf(p, turn, time.Time{}, now); !strings.Contains(got, "no session of theirs") {
		t.Errorf("with a current report of none the line says %q", got)
	}
	if got := presenceOf(p, turn, now.Add(-time.Minute), now); !strings.HasPrefix(got, "their session left the room at ") {
		t.Errorf("after a departure the line says %q", got)
	}
	if got := presenceOf(p, now, now.Add(-time.Minute), now); strings.Contains(got, "left") {
		t.Errorf("with a turn after the departure the line says %q", got)
	}
	p.Sessions = 1
	if got := presenceOf(p, turn, now.Add(-time.Minute), now); got != "a session of theirs is in the room" {
		t.Errorf("with a session in the room the line says %q", got)
	}
	p.Online = false
	if got := presenceOf(p, turn, time.Time{}, now); got != "" {
		t.Errorf("for a colleague not reached the line says %q", got)
	}
}

// A colleague the user verified directly, whose machine's address is also recorded as their user's
// bootstrap address by the invitation link or the room's offer, is still said to have a session in the
// room when their machine reports one: the room's status reads the machine's report under the
// machine's own key whichever way the address was first learned (D-133, presence is not membership).
func TestTheRoomStatusSaysADirectlyVerifiedColleaguesSessionIsInTheRoom(t *testing.T) {
	c := newChainRoom(t)
	c.vouchAll(t)
	c.syncLinks(t)
	targets := c.tara.d.roomTargets(c.room.RoomID)
	if len(targets) == 0 {
		t.Fatal("Tara's machine has no address for the room")
	}
	addr := targets[0]
	if got := c.tara.d.members.EndpointMachines()[addr]; got != c.ben.d.id.PeerID {
		t.Fatalf("the room's address is recorded for %q, want Ben's machine", got)
	}
	// What confirming an invitation link's reply records: the same address under Ben's user.
	if err := c.tara.d.members.SetPeerEndpoint(c.benU.id, addr); err != nil {
		t.Fatal(err)
	}
	c.tara.d.markPeerSeen(addr)
	c.tara.d.noteSessions(c.room.RoomID, c.ben.d.id.PeerID, &sessionsReport{InRoom: 1})
	var out bytes.Buffer
	renderGuests(&out, c.room.RoomName, []guestRow{{Name: "Ben", ID: c.benU.id, Trust: "verified by you"}},
		c.tara.d.roomPeerStatus(c.room.RoomID), nil, true)
	if !strings.Contains(out.String(), "reachable, and a session of theirs is in the room") {
		t.Errorf("with Ben's session in the room, Tara's status reads:\n%s", out.String())
	}
}
