//go:build chrome

package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A colleague who has taken part and whose machine, reachable, reports no session of theirs in the room
// any more, as when they left it, is shown so beside their last turn (D-464, accepting an invitation by
// link is a pending join).
func TestChromeTheRoomPageSaysWhenAColleaguesSessionsHaveLeft(t *testing.T) {
	r := newPauseRig(t)
	if err := r.d.members.Invite(r.room.RoomID, r.alice.Peer()); err != nil {
		t.Fatal(err)
	}
	const addr = "cr://BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB@relay.example.test"
	if err := r.d.members.SetMachineEndpoint(r.alice.PeerID, r.alice.Peer(), addr); err != nil {
		t.Fatal(err)
	}
	r.colleagueSays("A COLLEAGUE'S TURN")
	r.d.markPeerSeen(addr)
	r.d.noteSessions(r.room.RoomID, r.alice.PeerID, &sessionsReport{InRoom: 1})
	local := httptest.NewServer(r.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(r.room.RoomName))
	const pane = `document.getElementById('peers').textContent`
	b.waitFor("the colleague with their last turn", pane+`.includes('alice · last turn')`)
	if left, _ := eval[bool](b, pane+`.includes('no session of theirs')`); left {
		t.Error("the page says a colleague whose session is in the room has none there")
	}
	r.d.markPeerSeen(addr)
	r.d.noteSessions(r.room.RoomID, r.alice.PeerID, &sessionsReport{InRoom: 0})
	r.d.notify()
	b.waitFor("the colleague shown with no session in the room", pane+`.includes('no session of theirs is in the room on the machines this one reaches')`)
}

// A user removed from a room, with a session of theirs still in it, is not told how to pause or resume
// it, since a removed user has nothing to pause.
func TestChromeARemovedUsersPageGivesNoWayToPause(t *testing.T) {
	c := newChainRoom(t)
	c.tara.d.home = t.TempDir()
	c.vouchAll(t)
	c.sayAll(t)
	c.syncLinks(t)
	if err := c.cleo.d.members.BindSession("cleos", c.room.RoomID); err != nil {
		t.Fatal(err)
	}
	if err := c.tara.d.RevokeUser(c.room.RoomID, c.cleoU.id); err != nil {
		t.Fatal(err)
	}
	c.syncLinks(t)
	setHome(t, homeOf(c.cleo))
	local := httptest.NewServer(c.cleo.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(c.room.RoomName))
	b.waitFor("the page saying the user was removed", `document.body.innerText.includes('You were removed from this room')`)
	if hint, _ := eval[bool](b, `document.body.innerText.includes('To pause or resume')`); hint {
		t.Error("a removed user's page tells them how to pause or resume their session")
	}
}

// The list of who is in the room says beside a colleague who has taken part, and whose reachable machine
// reports no session of theirs in the room any more, that none is, as the line beside their last turn
// does, so that the list does not read as if they were still taking part (D-133, presence is not
// membership).
func TestChromeTheRoomsListSaysWhenAColleaguesSessionsHaveLeft(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	if err := a.d.members.Allow(ben.id, "Ben"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.MarkVerified(ben.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	desk := ben.machine(t, "desk")
	if _, err := a.store.Append(1, desk, room.RoomID, "ben-session", EventUserPrompt, "BEN'S TURN", nil); err != nil {
		t.Fatal(err)
	}
	const addr = "cr://BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB@relay.example.test"
	if err := a.d.members.SetMachineEndpoint(desk.PeerID, ben.id, addr); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.RecordRoomMachine(room.RoomID, desk.PeerID, ben.id); err != nil {
		t.Fatal(err)
	}
	a.d.markPeerSeen(addr)
	a.d.noteSessions(room.RoomID, desk.PeerID, &sessionsReport{InRoom: 1})
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(room.RoomName))
	const list = `document.getElementById('guestList').textContent`
	b.waitFor("the room's list naming Ben as having taken part", list+`.includes('has taken part')`)
	if left, _ := eval[bool](b, list+`.includes('no session of theirs')`); left {
		t.Error("the list says a colleague whose session is in the room has none there")
	}
	a.d.markPeerSeen(addr)
	a.d.noteSessions(room.RoomID, desk.PeerID, &sessionsReport{InRoom: 0})
	a.d.notify()
	b.waitFor("the list saying Ben has no session in the room", list+`.includes('no session of theirs is in the room on the machines this one reaches')`)
}
