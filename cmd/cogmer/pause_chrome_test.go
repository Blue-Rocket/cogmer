//go:build chrome

package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A hosted page shows a paused session of its machine under the room's name, by its machine and the
// start of the last prompt it shared, and marks the session's latest shared turn, with no button
// anywhere, since only a page the session's machine serves, or that reaches it directly, pauses or
// resumes it; the commands to type are given, and the rooms pane marks the room paused; all of it
// draws again as the session pauses and resumes (D-462, pausing makes a session's turns private while
// the session goes on receiving its room).
func TestChromeAHostedPageShowsAPausedSessionWithNoButtons(t *testing.T) {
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
	const buttons = `document.querySelectorAll('button.pause, button.resume').length`
	b.waitFor("the commands under the room's name", `!document.getElementById('standing').hidden && `+standing+`.includes('/cogmer:room-pause')`)
	shown, err := eval[string](b, standing)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/cogmer:room-pause", "/cogmer:room-resume", "/cogmer:room-leave", "$cogmer room-pause"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the room's page does not say %q under its name: %q", want, shown)
		}
	}
	if strings.Contains(shown, "Paused") {
		t.Errorf("the room's page says a session is paused before any is: %q", shown)
	}
	if n, _ := eval[int](b, buttons); n != 0 {
		t.Errorf("the hosted page shows %d pause or resume buttons while the session shares", n)
	}

	if _, err := h.d.members.PauseSession("p"); err != nil {
		t.Fatal(err)
	}
	h.d.notify()
	machine := h.d.thisMachineName()
	b.waitFor("the line under the room's name saying the session is paused",
		standing+`.includes(`+jsString("Paused: your session on "+machine+" that last shared \u201ca turn before the pause\u201d.")+`)`)
	b.waitFor("the session's latest shared turn marked paused", `(() => { const t = [...document.querySelectorAll('.turn')].find((x) => x.innerText.includes('a turn before the pause')); return !!t && t.innerText.includes('paused after this, so later turns stay on '+`+jsString(machine)+`); })()`)
	b.waitFor("the rooms pane marking the room paused", pane+`.includes('paused')`)
	if n, _ := eval[int](b, buttons); n != 0 {
		t.Errorf("the hosted page shows %d pause or resume buttons while the session is paused", n)
	}
	if shown, _ := eval[string](b, `document.body.innerText`); strings.Contains(shown, "session here") {
		t.Errorf("the page says \"session here\": %q", shown)
	}
	if _, err := h.d.members.ResumeSession("p"); err != nil {
		t.Fatal(err)
	}
	h.d.notify()
	b.waitFor("the line no longer saying it", `!`+standing+`.includes('Paused')`)
	b.waitFor("the turn no longer marked", `!document.body.innerText.includes('paused after this')`)
	b.waitFor("the rooms pane no longer marking it", `!`+pane+`.includes('paused')`)
}

// latestTurnWith is a page expression that is the turn holding text s.
func latestTurnWith(s string) string {
	return `[...document.querySelectorAll('.turn')].find((x) => x.querySelector('.body').innerText.includes(` + jsString(s) + `))`
}

// On a computer's own room page, the latest turn its session shared carries the one button, after the
// session's answer, and an older turn of the session's and a colleague's turn carry none. A click
// pauses the session, so that its next turn is withheld; the page then says under the room's name
// that the session is paused, by the start of its last shared prompt, and marks the turn paused after
// it; Resume sharing there shares the session's next turn again, which then carries the button
// (D-462, pausing makes a session's turns private while the session goes on receiving its room).
func TestChromeTheComputersPagePausesTheSessionFromItsLatestTurnAndResumesItFromTheTop(t *testing.T) {
	r := newPauseRig(t)
	r.prompt("p0", "an older prompt")
	r.answer("p0", "AN OLDER ANSWER")
	r.prompt("p1", "the latest shared prompt")
	r.answer("p1", "THE LATEST ANSWER")
	r.colleagueSays("A COLLEAGUE'S LATER TURN")
	// The computer serves its own page on loopback, as its daemon does.
	local := httptest.NewServer(r.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(r.room.RoomName))
	b.waitFor("the room's turns", `document.body.innerText.includes("A COLLEAGUE'S LATER TURN")`)

	const standing = `document.getElementById('standing').innerText`
	b.waitFor("one Pause sharing button, on the latest turn, after the answer",
		`document.querySelectorAll('button.pause').length === 1 && (() => { const t = `+latestTurnWith("THE LATEST ANSWER")+`; const b = t && t.querySelector('button.pause'); return !!b && b.textContent === 'Pause sharing' && !!(t.querySelector('.body').compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING); })()`)
	for _, other := range []string{"AN OLDER ANSWER", "an older prompt", "the latest shared prompt", "A COLLEAGUE'S LATER TURN"} {
		if has, _ := eval[bool](b, `!!(`+latestTurnWith(other)+`).querySelector('button')`); has {
			t.Errorf("the turn %q carries a button", other)
		}
	}
	if shown, _ := eval[string](b, standing); strings.Contains(shown, "Paused") {
		t.Errorf("the page says a session is paused while it shares: %q", shown)
	}

	b.click("the latest turn's Pause sharing", `//button[normalize-space()="Pause sharing"]`)
	machine := r.d.thisMachineName()
	b.waitFor("the line under the room's name saying the session is paused, with its own Resume sharing",
		standing+`.includes(`+jsString("Paused: your session on "+machine+" that last shared “the latest shared prompt”. Its turns stay on that computer, and your colleagues’ turns still reach it.")+`) && !!document.querySelector('#standing button.resume')`)
	b.waitFor("the latest turn marked paused, with Resume sharing", `(() => { const t = `+latestTurnWith("THE LATEST ANSWER")+`; return t.innerText.includes('paused after this, so later turns stay on this computer') && !!t.querySelector('button.resume'); })()`)
	if !r.d.members.SessionPaused("mine") {
		t.Fatal("the click did not pause the session")
	}
	// The second click of a double-click lands on the Resume sharing drawn where Pause sharing was, and
	// does nothing, so the session stays paused.
	if _, err := eval[bool](b, `(() => { (`+latestTurnWith("THE LATEST ANSWER")+`).querySelector('button.resume').click(); return true; })()`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if !r.d.members.SessionPaused("mine") {
		t.Fatal("a second click just after the pause resumed the session")
	}
	time.Sleep(500 * time.Millisecond)
	r.prompt("p2", "PRIVATE AFTER THE CLICK")
	r.answer("p2", "PRIVATE ANSWER AFTER THE CLICK")
	if r.sent("PRIVATE AFTER THE CLICK") || r.sent("PRIVATE ANSWER AFTER THE CLICK") {
		t.Error("a turn taken after the click was sent")
	}

	b.click("Resume sharing under the room's name", `//div[@id="standing"]//button[normalize-space()="Resume sharing"]`)
	b.waitFor("no line under the room's name saying the session is paused", `!`+standing+`.includes('Paused') && !document.body.innerText.includes('paused after this')`)
	if r.d.members.SessionPaused("mine") {
		t.Fatal("the click did not resume the session")
	}
	r.prompt("p3", "SHARED AFTER RESUMING")
	if !r.sent("SHARED AFTER RESUMING") {
		t.Fatal("a turn taken after resuming was not sent")
	}
	b.waitFor("the button on the new latest turn", `document.querySelectorAll('button.pause').length === 1 && !!(`+latestTurnWith("SHARED AFTER RESUMING")+`).querySelector('button.pause')`)
}

// A cloud session's own page, which reaches the session directly, gives the session's latest turn the
// button that pauses it, and a click pauses the session; while the session is asleep the page's
// Resume sharing is disabled and says that pausing works once it is running (D-462).
func TestChromeACloudSessionsPagePausesTheSessionAndDisablesItsButtonsWhileAsleep(t *testing.T) {
	_, c, p, room, base := cloudServing(t)
	site := newCloudPageSite(t, base)
	b := openChrome(t, site)
	b.importPasskey(p.key, b64Strict.EncodeToString([]byte("the user's passkey")), "cloud-user")
	// say1 writes the turn as session s-<the machine's name> did.
	sid := "s-" + c.d.id.PeerName
	if err := c.d.members.BindSession(sid, room.RoomID); err != nil {
		t.Fatal(err)
	}
	say1(t, c, room, "THE CLOUD SESSION'S TURN")
	var link viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &link)
	b.open(link.URL)
	b.click("the page's sign-in button", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the session's turn with its Pause sharing button", `(() => { const t = `+latestTurnWith("THE CLOUD SESSION'S TURN")+`; return !!t && !!t.querySelector('button.pause'); })()`)
	if n, _ := eval[int](b, `document.querySelectorAll('button.pause').length`); n != 1 {
		t.Errorf("the cloud session's page shows %d Pause sharing buttons, want 1", n)
	}

	b.click("the turn's Pause sharing", `//button[normalize-space()="Pause sharing"]`)
	deadline := time.Now().Add(15 * time.Second)
	for !c.d.members.SessionPaused(sid) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if !c.d.members.SessionPaused(sid) {
		t.Fatal("the click on the cloud session's page did not pause the session")
	}
	b.waitFor("the line under the room's name with Resume sharing", `document.getElementById('standing').innerText.includes('Paused: your session on') && !!document.querySelector('#standing button.resume')`)

	site.pause()
	b.waitFor("Resume sharing disabled while the session is asleep, saying why",
		`(() => { const b = document.querySelector('#standing button.resume'); return !!b && b.disabled && document.getElementById('standing').innerText.includes(`+jsString("the session is asleep; pausing works once it’s running")+`); })()`)
	if !c.d.members.SessionPaused(sid) {
		t.Error("the session is no longer paused")
	}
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
