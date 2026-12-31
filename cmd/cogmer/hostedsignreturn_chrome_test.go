//go:build chrome

package main

import (
	"net/url"
	"testing"
)

// A room's act on a hosted page sends the user to the signing page, which brings them back to the
// page's address with no room in it, after Yes or after No; the hosted page then opens the room the
// act was asked from, rather than the machine's front page.
func TestChromeAHostedPageOpensTheRoomAgainAfterTheSigningPage(t *testing.T) {
	h := newHostedMachine(t)
	h.post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: "a turn in the room the act came from"})
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	b.signInOnTheSigningPage()
	b.waitFor("the room's turn", signedInShowing("a turn in the room the act came from"))
	// What the signing page's No does: it goes to the address the page gave, with nothing after it.
	if _, err := eval[bool](b, `window.__before = true, window.cogmerGoSign(location.origin + '/'), true`); err != nil {
		t.Fatal(err)
	}
	b.waitFor("the room the act came from, opened again", `!window.__before && document.readyState === 'complete' && `+signedInShowing("a turn in the room the act came from"))
}
