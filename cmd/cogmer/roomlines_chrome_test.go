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
	if left, _ := eval[bool](b, pane+`.includes('no session of theirs is in the room now')`); left {
		t.Error("the page says a colleague whose session is in the room has none there")
	}
	r.d.markPeerSeen(addr)
	r.d.noteSessions(r.room.RoomID, r.alice.PeerID, &sessionsReport{InRoom: 0})
	r.d.notify()
	b.waitFor("the colleague shown as having left", pane+`.includes('no session of theirs is in the room now')`)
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
