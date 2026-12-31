//go:build chrome

package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// On the identity page in Chrome, the step that invites a colleague makes the invitation link itself,
// from the name the user calls the colleague, through the route the room's page makes one with, once
// the user's passkey approves the card the click puts on the page. That one tap, on the signing page,
// approves inviting someone to the room, with the warning that a page's click asked for it, and the
// identity page the signing page brings the user back to shows the link, which carries the passkey's
// approval of the room (D-404, an invitation link and its reply verify two colleagues over a channel
// they trust, with no call) (D-429, with no command waiting, the identity page shows the next step of
// making a room, inviting a colleague and letting them in) (D-499, making an invitation link takes the
// user's passkey, which signs the room the link invites to).
func TestChromeTheIdentityPageMakesTheFirstInvitationLink(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	_, _, base := useTestRelay(t)
	site := newCloudPageSite(t, base)
	// The computer serves its own page on loopback, as its daemon does, and its guard takes requests
	// from that origin alone.
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))

	br := openChrome(t, site)
	br.importPasskey(p.key, a.d.id.Passkey, "inviter")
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
	// A click on the computer's own page goes straight to the signing page, with no question on the page
	// first, and makes the link only once the user's passkey approves it there, since any program on the
	// computer can make the page's request.
	br.waitFor("the signing page asking to invite someone to the room", `location.hostname.startsWith('sign.') && document.body.innerText.includes('Invite someone to \u201c`+room.RoomName+`\u201d') && document.body.innerText.includes('For: Ben')`)
	if warned, _ := eval[bool](br, `document.body.innerText.includes("Asked from your cogmer page. If you didn't just click Make the link, choose No")`); !warned {
		t.Error("the signing page does not say a page's click asked for the link")
	}
	if made, _ := a.d.linksWaiting(time.Now()); len(made) != 0 {
		t.Fatalf("the click made a link before the passkey approved it: %+v", made)
	}
	br.click("the signing page's button", `//button[@id="go" and normalize-space()="Yes, sign with my passkey"]`)
	br.waitFor("the identity page showing the link", `location.origin === `+jsString(local.URL)+` && !!document.querySelector('.card code') && document.querySelector('.card code').textContent.includes('/i#')`)
	link, _ := eval[string](br, `document.querySelector('.card code').textContent`)
	if !isLinkArg(link, linkKindInvitation) {
		t.Fatalf("the identity page shows the link %q", link)
	}
	pl := mustParseLink(t, link)
	if pl.Machine != a.d.id.PeerID || pl.Room != room.RoomID || pl.approvedBy(a.d.id.User) != nil {
		t.Errorf("the link names machine %s and room %s, want this machine and its room, approved by the passkey", pl.Machine, pl.Room)
	}
	if made, _ := a.d.linksWaiting(time.Now()); len(made) != 1 || made[0].For != "Ben" {
		t.Errorf("the machine holds the invitations %+v, want one for Ben awaiting its reply", made)
	}
	if used, err := webauthnUses(br); err != nil || used != 1 {
		t.Errorf("the authenticator gave %d assertions, want the one tap (%v)", used, err)
	}
}

// An invitation the user typed in a session on the computer asks for one tap on the signing page,
// which shows inviting someone to the room with no warning, and that page, the one the user is looking
// at, then shows the link with a button that copies it. The link works whether or not the user goes
// back to their page: a colleague accepts it and the inviting machine takes their reply. Going back
// lists the invitation on the user's page (D-499, making an invitation link takes the user's passkey,
// which signs the room the link invites to).
func TestChromeATypedInvitationShowsItsLinkOnTheSigningPageAfterOneTap(t *testing.T) {
	a, b, pa, _, room := linkPair(t)
	_, _, base := useTestRelay(t)
	site := newCloudPageSite(t, base)
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	a.use(t)
	sid := "s-typed"
	if err := a.d.members.BindSession(sid, room.RoomID); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, inSession(t, sid), sid, userPrompt("u1", "typed", "invite Cal"), pendingCall("invite"))
	if _, err := a.d.members.spendMessage(sid, userMessage{ID: "claude:u1"}, actInvite); err != nil {
		t.Fatal(err)
	}
	var res linkInviteResponse
	a.local(t, "/link/invite", linkInviteRequest{Room: room.RoomID, Name: "Cal", Session: sid, Names: []string{"Cal"}}, &res)
	if res.SignURL == "" {
		t.Fatalf("the typed request was answered %+v", res)
	}

	br := openChrome(t, site)
	br.importPasskey(pa.key, a.d.id.Passkey, "inviter")
	br.open(res.SignURL)
	br.waitFor("the signing page asking to invite someone to the room", `document.body.innerText.includes('Invite someone to \u201c`+room.RoomName+`\u201d') && document.body.innerText.includes('For: Cal')`)
	// The user asked in their own words and the assistant ran the command, which the page says calmly.
	if shown, _ := eval[string](br, `document.body.innerText`); strings.Contains(shown, "Warning") ||
		!strings.Contains(shown, "You did not type this. Your assistant asked for it after a message of yours that asks for it") {
		t.Errorf("the signing page does not say calmly that the assistant ran a request the user asked for in words: %q", shown)
	}
	// It is put as a question, with No first, large and focused, and the passkey's answer small beneath it.
	if asked, _ := eval[bool](br, `document.getElementById('title').innerText === 'Invite Cal to \u201c`+room.RoomName+`\u201d?' && document.getElementById('stop').innerText === 'No' && document.getElementById('stop').className === 'primary' && document.activeElement === document.getElementById('stop') && document.getElementById('go').className === 'small' && document.getElementById('stop').nextElementSibling === document.getElementById('go')`); !asked {
		t.Errorf("the signing page does not put the invitation as a question with a large No first: %q", func() string { s, _ := eval[string](br, `document.body.innerText`); return s }())
	}
	br.click("the signing page's button", `//button[@id="go" and normalize-space()="Yes, sign with my passkey"]`)
	br.waitFor("the signing page showing the link", `location.hostname.startsWith('sign.') && !!document.getElementById('inviteLink') && document.body.innerText.includes('Your invitation link')`)
	if copy, _ := eval[bool](br, `!!document.getElementById('copyLink') && document.getElementById('copyLink').innerText === 'Copy link'`); !copy {
		t.Error("the signing page shows no button that copies the link")
	}
	// The invitation is made, so the page offers no No, which would read as undoing it.
	if no, _ := eval[bool](br, `!document.getElementById('stop').hidden && document.getElementById('stop').offsetParent !== null`); no {
		t.Error("the page showing the made invitation still offers No")
	}
	link, _ := eval[string](br, `document.getElementById('inviteLink').textContent`)
	pl := mustParseLink(t, link)
	if pl.Room != room.RoomID || pl.approvedBy(a.d.id.User) != nil || pl.Machine != a.d.id.PeerID {
		t.Fatalf("the signing page shows the link %q, want one to the room from this machine, approved by the passkey", link)
	}
	if used, err := webauthnUses(br); err != nil || used != 1 {
		t.Errorf("the authenticator gave %d assertions, want the one tap (%v)", used, err)
	}
	// The link works though the user never went back to their page.
	b.use(t)
	accepted, err := b.d.actOnLink(pl, time.Now())
	if err != nil {
		t.Fatalf("the colleague could not accept the link the signing page showed: %v", err)
	}
	a.use(t)
	if ask := a.d.previewReply(mustParseLink(t, accepted.Reply), time.Now()); ask.Refused != "" {
		t.Fatalf("the inviting machine refused the reply to the link the signing page showed: %+v", ask)
	}
	br.click("going back to the user's page", `//button[@id="go" and normalize-space()="Back to your page"]`)
	br.waitFor("the room's page", `location.origin === `+jsString(local.URL)+` && location.pathname.startsWith('/room/')`)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if made, _ := a.d.linksWaiting(time.Now()); len(made) == 1 && made[0].For == "Cal" {
			break
		}
		if time.Now().After(deadline) {
			made, _ := a.d.linksWaiting(time.Now())
			t.Fatalf("once the user went back their page lists %+v, want Cal's invitation awaiting its reply", made)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// A click on the computer's room page that invites a colleague by link goes straight to the signing
// page, with no card on the room page first, and the signing page brings the user back to the same room
// page, which shows the link under the button they pressed, with a button that copies it (D-499, making an
// invitation link takes the user's passkey, which signs the room the link invites to).
func TestChromeAnInvitationAskedForOnTheRoomPageShowsItsLinkThere(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	_, _, base := useTestRelay(t)
	site := newCloudPageSite(t, base)
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	roomPage := local.URL + "/room/" + url.PathEscape(room.RoomName)

	br := openChrome(t, site)
	br.importPasskey(p.key, a.d.id.Passkey, "inviter")
	br.open(roomPage)
	invite := `//div[@id="invite"]//button[normalize-space()="Invite a colleague by link"]`
	br.waitFor("the room's invitation by link", `!!document.evaluate(`+jsString(invite)+`, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue`)
	br.click("Invite a colleague by link", invite)
	br.do("typing the colleague's name", chromedp.SendKeys(chromedp.CSS(`#inviteName`), "Ben"))
	br.click("Make the link", `//div[@id="invite"]//button[normalize-space()="Make the link"]`)
	br.waitFor("the signing page asking to invite someone to the room", `location.hostname.startsWith('sign.') && document.body.innerText.includes('Invite someone to \u201c`+room.RoomName+`\u201d')`)
	if warned, _ := eval[bool](br, `document.body.innerText.includes("Asked from your room page. If you didn't just click Make the link, choose No")`); !warned {
		t.Error("the signing page does not name the room page and its button")
	}
	br.click("the signing page's button", `//button[@id="go" and normalize-space()="Yes, sign with my passkey"]`)
	br.waitFor("the room page showing the link", `location.href === `+jsString(roomPage)+` && !!document.querySelector('#invite .link')`)
	link, _ := eval[string](br, `document.querySelector('#invite .link').textContent`)
	if pl := mustParseLink(t, link); pl.Room != room.RoomID || pl.approvedBy(a.d.id.User) != nil {
		t.Fatalf("the room page shows the link %q, want one to the room approved by the passkey", link)
	}
	card, _ := eval[string](br, `document.getElementById('invite').innerText`)
	for _, want := range []string{"Copy link", "Send this link to Ben yourself"} {
		if !strings.Contains(card, want) {
			t.Errorf("the room page's invitation reads %q, want %q", card, want)
		}
	}
	if used, err := webauthnUses(br); err != nil || used != 1 {
		t.Errorf("the authenticator gave %d assertions, want the one tap (%v)", used, err)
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
			"or once they send /cogmer:room-join " + room.RoomName + " in a Claude Code session or $cogmer room-join " + room.RoomName + " in Codex"} {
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

// A new attempt at making a link takes away the error the last one left, and an attempt that takes longer
// than usual says so while the page waits, rather than showing "Making the link…" alone.
func TestChromeASlowInvitationSaysSoAndAnOldErrorGoes(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	_, _, base := useTestRelay(t)
	site := newCloudPageSite(t, base)
	routes := a.d.LocalRoutes()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A request that names a colleague waits, as one does on a machine that is slow to answer.
		if r.URL.Path == "/link/invite" {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "Ben") {
				select {
				case <-release:
				case <-time.After(20 * time.Second):
				}
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		routes.ServeHTTP(w, r)
	}))
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))

	br := openChrome(t, site)
	br.open(local.URL + "/room/" + url.PathEscape(room.RoomName))
	invite := `//div[@id="invite"]//button[normalize-space()="Invite a colleague by link"]`
	br.waitFor("the room's invitation by link", `!!document.evaluate(`+jsString(invite)+`, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue`)
	br.click("Invite a colleague by link", invite)
	makeLink := `//div[@id="invite"]//button[normalize-space()="Make the link"]`
	br.click("Make the link with no name", makeLink)
	br.waitFor("the page saying no link was made", `!!document.querySelector('#invite .err')`)
	br.do("typing the colleague's name", chromedp.SendKeys(chromedp.CSS(`#inviteName`), "Ben"))
	br.click("Make the link", makeLink)
	if stale, _ := eval[bool](br, `!!document.querySelector('#invite .err')`); stale {
		t.Error("the error from the attempt before stays on the page once a new attempt starts")
	}
	br.waitFor("the page saying the link is taking longer than usual", `!!document.getElementById('inviteStatus') && document.getElementById('inviteStatus').innerText.includes('taking longer than usual')`)
	if stale, _ := eval[bool](br, `!!document.querySelector('#invite .err')`); stale {
		t.Error("an error shows while the new attempt is still waiting")
	}
}
