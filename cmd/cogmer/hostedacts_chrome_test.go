//go:build chrome

package main

import (
	"net/url"
	"testing"
	"time"
)

// Each act on a room that a hosted page's click sends to the signing page, inviting a colleague the user
// knows and removing one, is followed in Chrome through the signing page's Yes and back: the signing page
// brings the user back to the one page a hosted machine serves, which opens the room again, hands the
// passkey's answer to the machine and says what was done, and the machine has done it (D-478, an act that
// changes who may read a room or whom the user knows completes only on the user's passkey or a
// colleague's own act; D-452, the hosted machine's page offers what a computer's pages offer). A test that
// catches the signing page's address and signs in Go would pass with a return address the machine does
// not serve.
func TestChromeEachRoomActOnAHostedPageCompletesThroughTheSigningPage(t *testing.T) {
	h := newHostedMachine(t)
	if err := h.d.members.StoreChain(*h.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	certifiedAtThePage(h.d)
	room, err := h.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.d.members.BindSession("s2", room.RoomID); err != nil {
		t.Fatal(err)
	}
	h.post(promptReq{Host: "claude", SessionID: "s2", PromptID: "p1", Prompt: "a turn in the room the acts come from"})
	ben, cy := newPasskeyTestUser(t, "ben"), newTestUser(t)
	if err := h.d.members.Allow(ben.id, "Ben"); err != nil {
		t.Fatal(err)
	}
	if err := h.d.members.Allow(cy.id, "Cy"); err != nil {
		t.Fatal(err)
	}
	if err := h.d.InviteUser(room.RoomID, cy.id); err != nil {
		t.Fatal(err)
	}
	admitted := func(user string) bool {
		store, err := h.d.storeFor(room.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		g, _, err := h.d.resolveRoomGuests(store, room.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		return g.Admitted[user]
	}
	if !admitted(cy.id) || admitted(ben.id) {
		t.Fatal("the room does not start with Cy in it and Ben out of it")
	}

	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {room.RoomName}}.Encode())
	b.signInOnTheSigningPage()
	b.waitFor("the room's turn", signedInShowing("a turn in the room the acts come from"))
	yes := func(what string) {
		t.Helper()
		b.waitFor("the signing page asking to "+what, `location.hostname.startsWith('sign.') && !!document.querySelector('#go:not([hidden])')`)
		b.click("the signing page's Yes", `//button[@id="go"]`)
		b.waitFor("the hosted page again, in the room", `location.hostname === `+jsString(chromePageHost)+` && `+signedInShowing("a turn in the room the acts come from"))
	}
	waitUntil := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the machine did not %s", what)
			}
		}
	}

	// Removing a colleague, from the Remove beside them.
	b.waitFor("Cy's Remove button", `!!document.querySelector('#guestList button.removeGuest')`)
	if _, err := eval[bool](b, `(document.getElementById('guests').open = true)`); err != nil {
		t.Fatal(err)
	}
	// No on the signing page brings the user back with nothing done and nothing left waiting for a later
	// answer of the passkey's.
	b.click("Cy's Remove button", `//button[contains(@class,"removeGuest")]`)
	b.waitFor("the signing page asking to remove Cy", `location.hostname.startsWith('sign.') && !!document.querySelector('#stop:not([hidden])')`)
	b.click("the signing page's No", `//button[@id="stop"]`)
	b.waitFor("the hosted page again after No, in the room", `location.hostname === `+jsString(chromePageHost)+` && `+signedInShowing("a turn in the room the acts come from"))
	if kept, _ := eval[bool](b, `sessionStorage.getItem('cogmer.act') !== null`); kept {
		t.Error("the act the user said No to is still kept for the passkey's next answer")
	}
	if !admitted(cy.id) {
		t.Fatal("No removed Cy")
	}
	b.waitFor("Cy's Remove button again", `!!document.querySelector('#guestList button.removeGuest')`)
	if _, err := eval[bool](b, `(document.getElementById('guests').open = true)`); err != nil {
		t.Fatal(err)
	}
	b.click("Cy's Remove button", `//button[contains(@class,"removeGuest")]`)
	yes("remove Cy")
	waitUntil("remove Cy", func() bool { return !admitted(cy.id) })
	b.waitFor("Cy shown as removed", `document.getElementById('guestList').textContent.includes('removed by you')`)

	// Inviting a colleague the user knows, by typing their name into Invite a colleague by link.
	invite := `//div[@id="invite"]//button[normalize-space()="Invite a colleague by link"]`
	b.waitFor("the room's invitation by link", `!!document.evaluate(`+jsString(invite)+`, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue`)
	// The room's page redraws the card as the machine's state arrives, so the click is made until the
	// field it opens is there.
	b.waitFor("the name field", `!!document.getElementById('inviteName') || (document.evaluate(`+jsString(invite)+`, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue.click(), false)`)
	if _, err := eval[bool](b, `(document.getElementById('inviteName').value = 'Ben', [...document.querySelectorAll('#invite button')].find(x => x.textContent === 'Make the link').click(), true)`); err != nil {
		t.Fatal(err)
	}
	yes("invite Ben")
	waitUntil("invite Ben", func() bool { return admitted(ben.id) })
	b.waitFor("the page saying Ben is invited", `document.getElementById('invite').innerText.includes('Ben')`)
	if used, err := webauthnUses(b); err != nil || used != 3 {
		t.Errorf("the authenticator gave %d assertions, want 3: the sign-in, the removal and the invitation (%v)", used, err)
	}
}
