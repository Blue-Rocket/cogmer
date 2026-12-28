//go:build chrome

package main

import (
	"net/url"
	"strings"
	"testing"
)

// The room's page says under the room's name, where no list has to be opened to read it, that the
// user's session here is paused, and how to pause, resume and leave, and the rooms pane marks the room
// paused; both draw again as the session pauses and resumes (D-462, pausing makes a session's turns
// private while the session goes on receiving its room).
func TestChromeTheRoomPageShowsAPausedSessionAndHowToPauseUnderItsName(t *testing.T) {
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

	const standing = `document.getElementById('standing').innerText`
	const pane = `document.getElementById('roomList').innerText`
	b.waitFor("the hint under the room's name", `!document.getElementById('standing').hidden && `+standing+`.includes('/cogmer:room-pause')`)
	shown, err := eval[string](b, standing)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/cogmer:room-pause", "/cogmer:room-resume", "/cogmer:room-leave", "$cogmer room-pause"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the room's page does not say %q under its name: %q", want, shown)
		}
	}
	if strings.Contains(shown, "session here is paused") {
		t.Errorf("the room's page says a session is paused before any is: %q", shown)
	}
	if inGuests, _ := eval[bool](b, `document.getElementById('guestList').textContent.includes('/cogmer:room-pause')`); inGuests {
		t.Error("the hint is still in the collapsed guest list")
	}

	if _, err := h.d.members.PauseSession("p"); err != nil {
		t.Fatal(err)
	}
	h.d.notify()
	b.waitFor("the line under the room's name saying the session is paused", standing+`.includes('Your session here is paused')`)
	b.waitFor("the rooms pane marking the room paused", pane+`.includes('paused')`)
	if _, err := h.d.members.ResumeSession("p"); err != nil {
		t.Fatal(err)
	}
	h.d.notify()
	b.waitFor("the line no longer saying it", `!`+standing+`.includes('session here is paused')`)
	b.waitFor("the rooms pane no longer marking it", `!`+pane+`.includes('paused')`)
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

// A colleague whose machine answers and has the room, with no session of theirs in it, is shown in the
// header as having the room and no session there yet, and as an ordinary colleague once a session of
// theirs is in it (D-464, accepting an invitation by link is a pending join). The reader's own turn is
// "you", as the room's changes the reader made are, and never the reader's name (D-198), and the guest
// list is headed by who is in the room, the founder among them.
func TestChromeTheRoomPageShowsAColleagueWithNoSessionAndCallsTheReaderYou(t *testing.T) {
	h := newHostedMachine(t)
	// The user has chosen a name, which their turns carry, so that a turn shown as "you" shows it in
	// place of that name.
	h.d.id.UserDisplayName, h.d.id.NameChosen = "Avery", true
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
	h.d.noteSessions(h.room.RoomID, colleague.PeerID, &sessionsReport{InRoom: 0})
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	b.signInOnTheSigningPage()
	b.waitFor("the room's turn", signedInShowing("a turn of the room"))

	const pane = `document.getElementById('peers').textContent`
	b.waitFor("the colleague shown with the room and no session", pane+`.includes('Dana · their machine has the room, and no session of theirs is in it yet')`)
	who, _ := eval[string](b, `(() => { const t = [...document.querySelectorAll(".turn")].find((x) => x.innerText.includes("a turn of the room")); return t ? t.querySelector(".name").textContent : ""; })()`)
	if who != "you" {
		t.Errorf("the reader's own turn is shown as by %q, want \"you\"", who)
	}
	if head, _ := eval[string](b, `document.querySelector("#guests summary").textContent`); head != "Who is in this room" {
		t.Errorf("the guest list is headed %q", head)
	}
	h.d.markPeerSeen(addr)
	h.d.noteSessions(h.room.RoomID, colleague.PeerID, &sessionsReport{InRoom: 1})
	b.waitFor("the colleague shown as an ordinary colleague", pane+`.includes('Dana · no turns yet')`)
}
