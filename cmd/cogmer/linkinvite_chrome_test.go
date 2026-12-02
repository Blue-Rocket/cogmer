//go:build chrome

package main

import (
	"encoding/json"
	"testing"
	"time"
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
