//go:build chrome

package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Once a room-create typed before the identity existed has run, the identity page shows what it
// did, with the room linked to its page and none of the raw output the user does not need, points to that page's Invite a
// colleague by link rather than to the command that makes a link, and does not say that nothing
// needs typing beside a command to type (D-394, a command typed on a computer before the identity
// exists runs once the identity is made).
func TestChromeTheRoomMadeCardLinksTheRoomAndPointsToItsInviteButton(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	printed := "created " + room.RoomName + "\n  " + room.RoomID + "\n" + "this session is now in " + room.RoomName + ".\n" + watchLine(room.RoomName) + "\n" +
		sharingChoices() + stopForTheDay(room.RoomName, true) + "\ninvite a colleague, by the name you call them:\n" + commandText("  /cogmer:room-invite <name>")
	if err := a.d.savePendingCommand(pendingCommand{Intent: taskIntent{Op: "create", Session: "s1", Host: "claude", Done: printed}, Asked: time.Now()}); err != nil {
		t.Fatal(err)
	}

	br := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	br.open(local.URL + "/identity")
	br.waitFor("the card of the command that ran", `!!document.querySelector(".card.ok")`)
	card, _ := eval[string](br, `document.querySelector(".card.ok").innerText`)
	href, _ := eval[string](br, `(() => { const a = document.querySelector(".card.ok a"); return a ? a.getAttribute("href") : ""; })()`)
	if href != "/room/"+room.RoomName {
		t.Errorf("the card's link goes to %q, want the room's page", href)
	}
	for _, want := range []string{room.RoomName + " is made, and your session is in it.", "Watch it on " + room.RoomName + "'s page.", "invite a colleague with Invite a colleague by link on " + room.RoomName + "'s page"} {
		if !strings.Contains(card, want) {
			t.Errorf("the card does not say %q: %q", want, card)
		}
	}
	// The room's identifier and the lines its assistant answers from are left out, since the user needs
	// none of them here.
	for _, not := range []string{"http://", "/cogmer:room-invite", "Nothing more needs typing there.", room.RoomID, "created ", "To keep this session", "To stop", "this session is now in"} {
		if strings.Contains(card, not) {
			t.Errorf("the card still says %q: %q", not, card)
		}
	}
}
