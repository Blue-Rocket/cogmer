//go:build chrome

package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A colleague with an identity pastes the join command with the invitation link into a session, and
// accepts the invitation with one tap on its page in Chrome, which says the session joins by itself
// once the inviting user lets them in. When that session has been in another room by then, the page
// says it did not join and to send the join command in another session (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in), since a session is in one room at most (D-016, a session is in one room at most, and never joins a second).
func TestChromeAnAcceptedInvitationSaysWhereTheSessionThatSentTheJoinStands(t *testing.T) {
	a, b, _, pb, room := linkPair(t)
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
	b.use(t)
	if err := recordWaitingJoin(b.d.homeDirectory(), mustParseLink(t, invitation), "pasted", time.Now()); err != nil {
		t.Fatal(err)
	}
	site := newCloudPageSite(t, base)
	br := openChrome(t, site)
	br.importPasskey(pb.key, b.d.id.Passkey, "colleague")
	br.open(invitation)
	known, _ := json.Marshal(map[string]any{"user": b.d.id.User, "credential": b.d.id.Passkey, "machines": []string{b.d.id.PeerID}})
	if _, err := eval[any](br, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	br.waitFor("the confirmation", `document.body.innerText.includes("Yes, it is from them, with my passkey")`)
	br.click("the confirmation", `//button[normalize-space()="Yes, it is from them, with my passkey"]`)
	br.waitFor("the reply to send back", `document.body.innerText.includes("Send this reply back")`)
	later, _ := eval[string](br, `document.getElementById("later").innerText`)
	if !strings.Contains(later, "The session where you sent the join command joins "+room.RoomName+" by itself") || strings.Contains(later, "No session joins by itself") {
		t.Errorf("the step for later reads %q", later)
	}
	reply, _ := eval[string](br, `document.getElementById("replyLink").textContent`)

	// The session is put in a room of the user's own before the inviting user lets them in.
	own, err := b.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.BindSession("pasted", own.RoomID); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if _, err := a.d.actOnLink(mustParseLink(t, reply), time.Now()); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	b.use(t)
	br.waitFor("the page saying the session did not join", `document.body.innerText.includes("let you in to `+room.RoomName+`") &&
		document.body.innerText.includes("has been in `+own.RoomName+`, and a session is in one room at most, so it did not join `+room.RoomName+`")`)
	if shown, _ := eval[string](br, `document.getElementById("notes").innerText`); !strings.Contains(shown, "send /cogmer:room-join "+room.RoomName+" in the session you want") {
		t.Errorf("the page does not say to send the join command in another session: %q", shown)
	}
}

// A page that sends a browser to the signing page with an invitation of its choosing leaves nothing in
// the browser for a later first run to accept: the signing page names the invitation it was carried
// while the page is open, and writes it nowhere until the passkey signs it, so that only an invitation
// the user confirmed or signed is ever accepted (D-466, a session whose user sent the join with an
// invitation before being let in joins the room once let in), as a link is confirmed only on its own
// page (D-404, an invitation link and its reply verify two colleagues over a channel they trust).
func TestChromeAnInvitationCarriedToTheSigningPageIsKeptNowhereUntilSigned(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	link, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, frag, _ := parseLink(link)
	_, _, base := useTestRelay(t)
	site := newCloudPageSite(t, base)
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<!doctype html><title>a page</title>"))
	}))
	t.Cleanup(local.Close)
	b := openChrome(t, site)
	templates, _ := json.Marshal([]map[string]any{{"scheme": custodyScheme, "machine": "ed25519:new-computer", "name": "laptop", "serial": 1, "where": CustodyControlled}})
	b.open(signBase(testDomain) + "/sign/#" + url.Values{"mode": {"create"}, "return": {local.URL + "/identity"},
		"templates": {base64.RawURLEncoding.EncodeToString(templates)}, "invitation": {frag}}.Encode())
	b.waitFor("the signing page naming the invitation it was carried", `document.body.innerText.includes("is carried through")`)
	if kept, _ := eval[bool](b, `localStorage.getItem("cogmer.pendingAccept") === null && localStorage.getItem("cogmer.pendingLink") === null`); !kept {
		t.Error("the signing page kept the invitation it was carried in the browser before any passkey signed it")
	}
}
