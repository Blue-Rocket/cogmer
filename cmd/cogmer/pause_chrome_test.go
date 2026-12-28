//go:build chrome

package main

import (
	"net/url"
	"strings"
	"testing"
)

// The room's page says beside the user that their session here is paused, and tells every user,
// beside their own name, how to pause, resume and leave (D-462, pausing makes a session's turns
// private while the session goes on receiving its room).
func TestChromeTheRoomPageShowsAPausedSessionAndHowToPause(t *testing.T) {
	h := newHostedMachine(t)
	// A room founded here keeps its guest list as events, which is the list the page shows.
	room, err := h.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.d.members.BindSession("p", room.RoomID); err != nil {
		t.Fatal(err)
	}
	h.post(promptReq{Host: "claude", SessionID: "p", PromptID: "p1", Prompt: "a turn before the pause"})
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {room.RoomName}}.Encode())
	b.signInOnTheSigningPage()
	b.waitFor("the room's turn", signedInShowing("a turn before the pause"))

	const guests = `document.getElementById('guestList').textContent`
	b.waitFor("the hint beside the user", guests+`.includes('/cogmer:room-pause')`)
	shown, err := eval[string](b, guests)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/cogmer:room-pause", "/cogmer:room-resume", "/cogmer:room-leave", "$cogmer room-pause"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the guest list does not say %q: %q", want, shown)
		}
	}
	if strings.Contains(shown, "session here is paused") {
		t.Errorf("the guest list says a session is paused before any is: %q", shown)
	}

	if _, err := h.d.members.PauseSession("p"); err != nil {
		t.Fatal(err)
	}
	h.d.notify()
	b.waitFor("the user's line saying their session is paused", guests+`.includes('your session here is paused')`)
	if _, err := h.d.members.ResumeSession("p"); err != nil {
		t.Fatal(err)
	}
	h.d.notify()
	b.waitFor("the user's line no longer saying it", `!`+guests+`.includes('session here is paused')`)
}

// A colleague's machine that answers and says its session in the room is paused is shown as paused
// on the room's page, and the word goes when it says the session resumed (D-462).
func TestChromeTheRoomPageShowsAColleaguesPausedSession(t *testing.T) {
	h := newHostedMachine(t)
	h.post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: "a turn of the room"})
	colleague := newTestUser(t).machine(t, "colleague's laptop")
	const addr = "cr://BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB@relay.example.test"
	if err := h.d.members.Allow(colleague.Peer(), "Dana"); err != nil {
		t.Fatal(err)
	}
	if err := h.d.members.Invite(h.room.RoomID, colleague.Peer()); err != nil {
		t.Fatal(err)
	}
	if err := h.d.members.SetMachineEndpoint(colleague.PeerID, colleague.Peer(), addr); err != nil {
		t.Fatal(err)
	}
	h.d.markPeerSeen(addr)
	h.d.noteSessions(h.room.RoomID, colleague.PeerID, &sessionsReport{InRoom: 1, Paused: 1})
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	b.signInOnTheSigningPage()
	b.waitFor("the room's turn", signedInShowing("a turn of the room"))

	const pane = `document.getElementById('peers').textContent`
	b.waitFor("the colleague shown as paused", pane+`.includes('Dana · paused')`)
	h.d.markPeerSeen(addr)
	h.d.noteSessions(h.room.RoomID, colleague.PeerID, &sessionsReport{InRoom: 1, Paused: 0})
	b.waitFor("the colleague no longer shown as paused", pane+`.includes('Dana') && !`+pane+`.includes('paused')`)
}
