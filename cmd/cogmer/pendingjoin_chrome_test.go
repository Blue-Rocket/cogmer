//go:build chrome

package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A colleague whose only machine is hosted accepts an invitation on its page in Chrome. The page that
// gives the reply says it was accepted, says how Claude is brought in, which no session does by
// itself, and links to the hosted machine's page, where the room is listed at once as joining and
// waiting for the inviting user. Once the inviting user confirms the reply, the hosted machine joins
// the room with no session, its page shows the inviting user's turn and offers to bring Claude in
// from Claude Code on the web or Cowork, and the invitation opened again says the colleague is in and
// asks nothing (D-464, accepting an invitation by link is a pending join).
func TestChromeAHostedOnlyColleagueSeesTheRoomPendingThenReadsItWithNoSession(t *testing.T) {
	h := newHostedMachine(t)
	if err := h.d.members.StoreChain(*h.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	// The hosted machine takes the inviting user's offer over its peer routes, at the address its
	// reply carries, which present the chain the user's passkey certified, since the page's public
	// name, which names the machine's page, is no operator's certificate.
	h.d.advertise = servePeerTLSHandler(t, h.d, h.d.PeerRoutes())
	certifiedAtThePage(h.d)
	h.d.settleDefault()
	if def := h.d.members.defaultMachine(h.d.id.User); def != h.d.id.PeerID {
		t.Fatalf("the hosted machine is not its user's default: %q", def)
	}
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Avery", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	site := newChromeSite(t, h)
	site.serve("sign."+testDomain, signPagesHandler(t, h.relay))

	br := openChrome(t, site)
	br.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	br.open(invitation)
	known, _ := json.Marshal(map[string]any{"user": h.d.id.User, "credential": h.d.id.Passkey, "machines": []string{h.d.id.PeerID}})
	if _, err := eval[any](br, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	br.waitFor("the hosted machine saying what to ask", `document.body.innerText.includes("Yes, it is from them, with my passkey")`)
	br.click("the confirmation", `//button[normalize-space()="Yes, it is from them, with my passkey"]`)
	br.waitFor("the reply to send back", `document.body.innerText.includes("Send this reply back")`)
	heading, _ := eval[string](br, `document.getElementById("ask").textContent`)
	if !strings.HasPrefix(heading, "You accepted") {
		t.Errorf("the page's heading over the reply is %q, want that the invitation was accepted", heading)
	}
	if shown, _ := eval[string](br, `document.body.innerText`); !strings.Contains(shown, "No session joins by itself") || strings.Contains(shown, "Confirm only") {
		t.Errorf("the reply's page says %q, want how to bring Claude in and nothing left to check", shown)
	}
	page, _ := eval[string](br, `(() => { const a = [...document.querySelectorAll("a.button")].find((x) => x.innerText.includes("machine")); return a ? a.href : ""; })()`)
	if !strings.HasPrefix(page, "https://"+chromePageHost+"/") {
		t.Errorf("the reply's page links to %q, want the hosted machine's page", page)
	}
	reply, err := eval[string](br, `document.getElementById("replyLink").textContent`)
	if err != nil || !isLinkArg(reply, linkKindReply) {
		t.Fatalf("the page shows the reply %q (%v)", reply, err)
	}

	br.open("https://" + chromePageHost + "/")
	br.signInOnTheSigningPage()
	br.waitFor("the room listed as joining and waiting for the inviting user", `(() => {
		const l = document.getElementById("roomList");
		return !!l && l.innerText.includes(`+jsString(room.RoomName)+`) && l.innerText.includes("waiting for") && !l.innerText.includes("No rooms yet")
			&& l.innerText.includes("Copy the reply"); })()`)

	a.use(t)
	if _, err := a.d.actOnLink(mustParseLink(t, reply), time.Now()); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	if r, held := h.d.members.RoomByID(room.RoomID); !held || !r.kept() {
		t.Fatalf("the hosted machine holds the room as %+v (%v), want it kept as the default", r, held)
	}
	if _, err := h.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if n := len(h.d.members.SessionIDsInRoom(room.RoomID)); n != 0 {
		t.Errorf("%d sessions were put in the room", n)
	}

	br.open("https://" + chromePageHost + "/#" + url.Values{"r": {room.RoomName}}.Encode())
	br.waitFor("the inviting user's turn on the hosted page, with no session", `document.getElementById("feed").innerText.includes("FROM THE INVITER")`)
	web, _ := eval[string](br, `(() => { const a = [...document.querySelectorAll("#standing a")].find((x) => x.innerText === "Open in Claude Code on the web"); return a ? a.href : ""; })()`)
	q := strings.ReplaceAll(url.QueryEscape("/cogmer:room-join "+room.RoomName), "+", "%20")
	if want := "https://claude.ai/code/new?q=" + q; web != want {
		t.Errorf("the room's page opens Claude Code on the web at %q, want %q", web, want)
	}
	cowork, _ := eval[string](br, `(() => { const a = [...document.querySelectorAll("#standing a")].find((x) => x.innerText === "Open in Cowork"); return a ? a.getAttribute("href") : ""; })()`)
	if want := "claude://cowork/new?q=" + q; cowork != want {
		t.Errorf("the room's page opens Cowork at %q, want %q", cowork, want)
	}

	br.open(invitation)
	if _, err := eval[any](br, `location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	br.waitFor("the invitation opened again saying the colleague is in", `document.getElementById("ask").textContent.startsWith("You are in")`)
	if offered, _ := eval[bool](br, `!document.getElementById("passkey").hidden`); offered {
		t.Error("the invitation opened again offers to accept it again")
	}
}
