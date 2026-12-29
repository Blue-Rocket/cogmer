//go:build chrome

package main

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// A hosted page whose machine the account service never certified offers to finish setting it up,
// which has the user's passkey answer a challenge on that page, and keeps what that step discloses
// beneath its button inside one control, closed when the step is offered, under the headings the
// other passkey pages use (D-428, the passkey pages put the action first, and what they disclose below
// it behind one control).
func TestChromeTheHostedFinishStepKeepsWhatItDisclosesBehindOneControl(t *testing.T) {
	h := newHostedMachine(t)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	b.signInOnTheSigningPage()
	b.waitFor("the offer to finish setting up", `(() => { const d = document.getElementById("finishAbout"); return !!d && !d.hidden; })()`)
	if open, _ := eval[bool](b, `document.getElementById("finishAbout").open`); open {
		t.Error("the finish step's control is open when the step is offered")
	}
	held, _ := eval[string](b, `document.getElementById("finishAbout").textContent`)
	for _, want := range []string{"About this step: who serves this page and what they can see", "Your passkey", "Who sees your network address",
		"What this page sends", "answers one challenge from the account service of " + testDomain, "serves this page and its account service, and sees your network address"} {
		if !strings.Contains(held, want) {
			t.Errorf("the finish step's control does not hold %q: %s", want, held)
		}
	}
	if shown, _ := eval[string](b, `document.getElementById("cogmerHostedBanner").innerText`); strings.Contains(shown, "answers one challenge") || !strings.Contains(shown, "Finish setting up this machine") {
		t.Errorf("the banner shows %q, want the button with the disclosure closed beneath it", shown)
	}
}

// The page an invitation link or its reply opens, where the user's passkey confirms it, keeps what it
// discloses, who serves it and who sees the user's network address, inside one control closed when the
// page opens, under the headings the signing page uses and naming the domain it is served at (D-428).
func TestChromeTheLinkPageKeepsWhatItDisclosesBehindOneControl(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, _, base := useTestRelay(t)
	br := openChrome(t, newCloudPageSite(t, base))
	br.open(invitation)
	br.waitFor("the link's page", `!document.getElementById("new").hidden`)
	if open, _ := eval[bool](br, `(() => { const d = document.getElementById("about"); return !d || d.open; })()`); open {
		t.Error("the link page has no closed control for what it discloses")
	}
	held, _ := eval[string](br, `document.getElementById("about").textContent`)
	for _, want := range []string{"About this page: who serves it and what they can see", "Your passkey", "Who sees your network address",
		"Your passkey for " + testDomain + " is your identity in cogmer.", "served from sign." + testDomain, "What this page sends"} {
		if !strings.Contains(held, want) {
			t.Errorf("the link page's control does not hold %q: %s", want, held)
		}
	}
	if strings.Contains(held, "cogmer.ai") {
		t.Errorf("the link page served at %s names cogmer.ai: %s", testDomain, held)
	}
}
