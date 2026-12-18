//go:build chrome

package main

import (
	"crypto/ed25519"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// An invitation link and its reply are each confirmed with one tap of a passkey on their pages in
// Chrome: the colleague's page asks the colleague's machine through the relay what to ask, the
// passkey signs the link and the machine's challenge, and the page shows the reply to send back;
// the inviting user's page does the same with the reply, and the colleague is on the room's guest
// list (D-404, an invitation link and its reply verify two colleagues over a channel they trust,
// with no call).
func TestChromeConfirmsAnInvitationLinkAndItsReplyWithOneTapEach(t *testing.T) {
	a, b, pa, pb, room := linkPair(t)
	_, _, base := useTestRelay(t)
	for _, m := range []*machine{a, b} {
		l := listenRelay(base, m.d.id.private, true)
		t.Cleanup(func() { _ = l.Close() })
		go m.d.ServeReads(l.View())
		select {
		case <-l.first:
		case <-time.After(5 * time.Second):
			t.Fatal("a machine did not register with the relay")
		}
	}
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	site := newCloudPageSite(t, base)

	remember := func(br *chromeBrowser, m *machine) {
		known, _ := json.Marshal(map[string]any{"user": m.d.id.User, "credential": m.d.id.Passkey, "machines": []string{m.d.id.PeerID}})
		if _, err := eval[any](br, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
			t.Fatal(err)
		}
	}

	colleague := openChrome(t, site)
	colleague.importPasskey(pb.key, b.d.id.Passkey, "colleague")
	colleague.open(invitation)
	remember(colleague, b)
	colleague.waitFor("the colleague's machine saying what to ask",
		`document.body.innerText.includes("Join `+room.RoomName+`") && document.body.innerText.includes("Yes, it is from them, with my passkey")`)
	colleague.click("the confirmation", `//button[normalize-space()="Yes, it is from them, with my passkey"]`)
	colleague.waitFor("the reply to send back", `document.body.innerText.includes("Send this reply back")`)
	reply, err := eval[string](colleague, `document.getElementById("replyLink").textContent`)
	if err != nil || !isLinkArg(reply, linkKindReply) {
		t.Fatalf("the page shows the reply %q (%v)", reply, err)
	}
	if b.d.members.VerifiedBy(a.d.id.User) != verifiedByLink {
		t.Error("the colleague's machine did not record the inviting user as verified by link")
	}

	inviter := openChrome(t, site)
	inviter.importPasskey(pa.key, a.d.id.Passkey, "inviter")
	inviter.open(reply)
	remember(inviter, a)
	inviter.waitFor("the inviting machine asking whether to add Ben",
		`document.body.innerText.includes("Add Ben to `+room.RoomName+`?")`)
	inviter.click("the confirmation", `//button[normalize-space()="Yes, add them, with my passkey"]`)
	inviter.waitFor("the page saying Ben is added", `document.body.innerText.includes("Ben is added to `+room.RoomName+`")`)
	if a.d.members.VerifiedBy(b.d.id.User) != verifiedByLink {
		t.Error("the inviting machine did not record the colleague as verified by link")
	}
	for _, br := range []*chromeBrowser{colleague, inviter} {
		if held, err := webauthnUses(br); err != nil || held != 1 {
			t.Errorf("Chrome's authenticator gave %d assertions, want the one tap (%v)", held, err)
		}
	}
}

// A user whose only machine is hosted invites a colleague by link from the room on their hosted
// page in Chrome: the page makes the link over its signed-in session and shows the invitation as
// awaiting a reply, the colleague confirms it on its page with their passkey, and the user opens the
// reply in the browser where their hosted page is, whose page asks the hosted machine, which made the
// invitation, what to ask; one tap of the passkey adds the colleague, and the hosted page then shows
// them among the room's colleagues with no invitation awaiting a reply (D-452, the hosted machine's page
// offers what a computer's pages offer; D-404, an invitation link and its reply verify two colleagues
// over a channel they trust, with no call).
func TestChromeAHostedOnlyUserInvitesAColleagueByLinkFromTheHostedPage(t *testing.T) {
	h := newHostedMachine(t)
	h.d.advertise = relayEndpoint(h.d.id.private.Public().(ed25519.PublicKey), testDomain)
	if err := h.d.members.StoreChain(*h.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	certifiedAtThePage(h.d)
	b := newMachine(t)
	pb := newCloudUser(t, b)
	l := listenRelay(h.relay, b.d.id.private, true)
	t.Cleanup(func() { _ = l.Close() })
	go b.d.ServeReads(l.View())
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the colleague's machine did not register with the relay")
	}
	site := newChromeSite(t, h)
	site.serve("sign."+testDomain, signPagesHandler(t, h.relay))

	inviter := openChrome(t, site)
	inviter.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	inviter.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	inviter.signInOnTheSigningPage()
	invite := `//div[@id="invite"]//button[normalize-space()="Invite a colleague by link"]`
	inviter.waitFor("the room's invitation by link", `!!document.evaluate(`+jsString(invite)+`, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue`)
	inviter.click("Invite a colleague by link", invite)
	inviter.waitFor("the field for the colleague's name", `!!document.getElementById("inviteName")`)
	inviter.do("typing the colleague's name", chromedp.SendKeys(chromedp.CSS(`#inviteName`), "Ben"))
	inviter.click("Make the link", `//div[@id="invite"]//button[normalize-space()="Make the link"]`)
	inviter.waitFor("the link and the invitation awaiting a reply", `(() => { const i = document.getElementById("invite");
		return !!i.querySelector(".link") && i.innerText.includes("Invited Ben by link, waiting for their reply"); })()`)
	invitation, err := eval[string](inviter, `document.querySelector("#invite .link").textContent`)
	if err != nil || !isLinkArg(invitation, linkKindInvitation) {
		t.Fatalf("the hosted page shows the link %q (%v)", invitation, err)
	}
	if p := mustParseLink(t, invitation); p.Machine != h.d.id.PeerID || p.Room != h.room.RoomID {
		t.Fatalf("the link names machine %s and room %s, want the hosted machine and its room", p.Machine, p.Room)
	}

	remember := func(br *chromeBrowser, user, credential, machine string) {
		known, _ := json.Marshal(map[string]any{"user": user, "credential": credential, "machines": []string{machine}})
		if _, err := eval[any](br, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
			t.Fatal(err)
		}
	}
	colleague := openChrome(t, site)
	colleague.importPasskey(pb.key, b.d.id.Passkey, "colleague")
	colleague.open(invitation)
	remember(colleague, b.d.id.User, b.d.id.Passkey, b.d.id.PeerID)
	colleague.waitFor("the colleague's machine saying what to ask", `document.body.innerText.includes("Yes, it is from them, with my passkey")`)
	colleague.click("the confirmation", `//button[normalize-space()="Yes, it is from them, with my passkey"]`)
	colleague.waitFor("the reply to send back", `document.body.innerText.includes("Send this reply back")`)
	reply, err := eval[string](colleague, `document.getElementById("replyLink").textContent`)
	if err != nil || !isLinkArg(reply, linkKindReply) {
		t.Fatalf("the colleague's page shows the reply %q (%v)", reply, err)
	}

	// The browser that holds the hosted page remembers the hosted machine at the domain's signing
	// pages, as the signing page remembers a machine whose place it signed when the machine was
	// claimed in that browser.
	inviter.open(reply)
	remember(inviter, h.d.id.User, h.d.id.Passkey, h.d.id.PeerID)
	inviter.waitFor("the hosted machine asking whether to add Ben", `document.body.innerText.includes("Add Ben to `+h.room.RoomName+`?")`)
	inviter.click("the confirmation", `//button[normalize-space()="Yes, add them, with my passkey"]`)
	inviter.waitFor("the page saying Ben is added", `document.body.innerText.includes("Ben is added to `+h.room.RoomName+`")`)
	if h.d.members.VerifiedBy(b.d.id.User) != verifiedByLink {
		t.Error("the hosted machine did not record the colleague as verified by link")
	}
	if !h.d.members.IsGuest(h.room.RoomID, b.d.id.User) {
		t.Error("the hosted machine did not put the colleague on the room's guest list")
	}

	inviter.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	inviter.waitFor("the room naming Ben among its colleagues and no invitation awaiting a reply", `(() => {
		const p = document.getElementById("peers"), i = document.getElementById("invite");
		return !!p && p.textContent.includes("Ben") && !!i && !i.hidden && !i.innerText.includes("waiting for their reply"); })()`)
	if used, err := webauthnUses(inviter); err != nil || used != 2 {
		t.Errorf("the inviting user's authenticator gave %d assertions, want 2: the sign-in and the reply (%v)", used, err)
	}
}
