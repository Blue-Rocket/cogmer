//go:build chrome

package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// On the identity page in Chrome, the step that invites a colleague makes the invitation link itself,
// from the name the user calls the colleague, through the route the room's page makes one with, and
// shows the link with a button that copies it; the steps then move on to letting the colleague in and
// keep the link shown until the user says they are done with it. The command that does the same in a
// session is given as the other way (D-404, an invitation link and its reply verify two colleagues
// over a channel they trust, with no call; D-429, with no command waiting, the identity page shows the
// next step of making a room, inviting a colleague and letting them in).
func TestChromeTheIdentityPageMakesTheFirstInvitationLink(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	_, _, base := useTestRelay(t)
	site := newCloudPageSite(t, base)
	// The computer serves its own page on loopback, as its daemon does, and its guard takes requests
	// from that origin alone.
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))

	br := openChrome(t, site)
	br.open(local.URL + "/identity")
	br.waitFor("the step that invites a colleague", `document.body.textContent.includes("Step 2 of 3") && !!document.getElementById("inviteName")`)
	if labelled, err := eval[string](br, `(() => { const f = document.getElementById("inviteName"); return f && f.labels && f.labels.length ? f.labels[0].innerText : ""; })()`); err != nil || !strings.Contains(labelled, "What do you call the colleague") {
		t.Errorf("the name field is labelled %q (%v)", labelled, err)
	}
	step, _ := eval[string](br, `document.querySelector(".step").innerText`)
	for _, want := range []string{"Make a link for them to " + room.RoomName, "Make the link", "/cogmer:room-invite <name>"} {
		if !strings.Contains(step, want) {
			t.Errorf("the step that invites a colleague reads %q, want %q", step, want)
		}
	}
	if strings.Contains(step, "In the same session") {
		t.Errorf("the step still sends the user to the session they set up from: %q", step)
	}

	br.do("typing the colleague's name", chromedp.SendKeys(chromedp.CSS(`#inviteName`), "Ben"))
	br.click("Make the link", `//button[@id="makeInvite"]`)
	br.waitFor("the link, on the step that lets them in", `document.body.textContent.includes("Step 3 of 3") && !!document.querySelector('button[data-copy^="https://sign."]')`)
	link, err := eval[string](br, `document.querySelector('button[data-copy^="https://sign."]').dataset.copy`)
	if err != nil || !isLinkArg(link, linkKindInvitation) {
		t.Fatalf("the page shows the link %q (%v)", link, err)
	}
	if p := mustParseLink(t, link); p.Machine != a.d.id.PeerID || p.Room != room.RoomID {
		t.Errorf("the link names machine %s and room %s, want this machine and its room", p.Machine, p.Room)
	}
	if copy, _ := eval[string](br, `document.querySelector('button[data-copy^="https://sign."]').textContent`); copy != "Copy link" {
		t.Errorf("the link's button reads %q", copy)
	}
	if made, _ := a.d.linksWaiting(time.Now()); len(made) != 1 || made[0].For != "Ben" {
		t.Errorf("the machine holds the invitations %+v, want one for Ben awaiting its reply", made)
	}
	// The page asks the daemon every few seconds where the user stands, and the link stays shown.
	time.Sleep(4 * time.Second)
	if shown, _ := eval[bool](br, `!!document.querySelector('button[data-copy^="https://sign."]')`); !shown {
		t.Error("the link was gone after the page asked the daemon again")
	}
	// The button beside the link says what pressing it means: the user has sent the link.
	if label, _ := eval[string](br, `document.getElementById("linkDone").textContent`); label != "I\u2019ve sent it" {
		t.Errorf("the button that puts the link away reads %q", label)
	}
	br.click("I've sent it", `//button[@id="linkDone"]`)
	if shown, _ := eval[bool](br, `!!document.querySelector('button[data-copy^="https://sign."]')`); shown {
		t.Error("the link is still shown after I've sent it")
	}
}

// Once the inviting user lets a colleague in, the identity page says how a session of the colleague's
// comes into the room in words true whichever way the colleague took, since the inviting machine
// cannot tell: the session where they pasted the invitation's join command joins at their next
// message there, and any other joins when they send the room's join command in it (D-466, a session
// whose user sent the join with an invitation before being let in joins the room once let in). A reply
// that named a host puts the hosted machine's page first, and one that named none leaves it out (D-465,
// a reply link says when the replier's machine is hosted, and the inviting user is told before
// admitting them).
func TestChromeTheInvitingUsersPageSaysHowTheColleaguesSessionJoinsEitherWay(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		a, b, _, pb, room := linkPair(t)
		if hosted {
			c := signedTestCustody(t, pb, NewCustody(b.d.id.User, b.d.id.PeerID, hostedMachineName, 1, CustodyHosted), b.d.id.private)
			b.d.id.Chain.Custody = &c
		}
		now := time.Now()
		invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
		if err != nil {
			t.Fatal(err)
		}
		res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
			t.Fatal(err)
		}
		a.d.background.Wait()
		_, _, base := useTestRelay(t)
		site := newCloudPageSite(t, base)
		local := httptest.NewServer(a.d.LocalRoutes())
		t.Cleanup(local.Close)
		t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))

		br := openChrome(t, site)
		br.open(local.URL + "/identity")
		br.waitFor("the step after letting Ben in", `document.body.textContent.includes("Ben can join now") || document.body.textContent.includes("Ben’s machine has the room")`)
		sub, _ := eval[string](br, `document.querySelector(".sub").innerText`)
		for _, want := range []string{"once they send a message in the session where they pasted the invitation’s join command",
			"or once they send /cogmer:room-join " + room.RoomName + " in a session"} {
			if !strings.Contains(sub, want) {
				t.Errorf("hosted %v: the step after letting Ben in reads %q, want %q", hosted, sub, want)
			}
		}
		if first := "joins once they open " + room.RoomName + " on their hosted machine’s page"; strings.Contains(sub, first) != hosted {
			t.Errorf("hosted %v: the step after letting Ben in reads %q, want the hosted machine's page first only for a hosted reply", hosted, sub)
		}
		if strings.Contains(sub, "brings Claude in") || (!hosted && strings.Contains(sub, "hosted machine")) {
			t.Errorf("hosted %v: the step after letting Ben in reads %q", hosted, sub)
		}
	}
}
