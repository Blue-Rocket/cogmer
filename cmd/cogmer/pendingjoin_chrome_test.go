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
// gives the reply says it was accepted, offers copying the reply as its main action, puts bringing
// Claude in apart from it as the later step, by the hosted page's buttons, and names the hosted
// machine's page by its address, where the room is listed at once as joining and waiting for the
// inviting user. Once the inviting user confirms the reply, the page of the reply, still open, says
// the inviting user let the colleague in; the hosted machine joins the room with no session; its
// page lists the room and says in it that the inviting user let the colleague in, calls the colleague
// "you" in the room's history, shows the inviting user's turn, and offers to bring Claude in from
// Claude Code on the web or Cowork after the one-time step of adding cogmer to Claude, which closes
// once done; and the invitation opened again says the colleague is in and asks nothing (D-464,
// accepting an invitation by link is a pending join).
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
	if shown, _ := eval[string](br, `document.body.innerText`); !strings.Contains(shown, "No session joins by itself") || strings.Contains(shown, "Confirm only") ||
		strings.Contains(shown, "in a session on this computer") || !strings.Contains(shown, "Open in Cowork") {
		t.Errorf("the reply's page says %q, want how to bring Claude in from the hosted page's buttons and nothing left to check", shown)
	}
	// Copying the reply is the step for now and the page's main action, and bringing Claude in is a
	// section of its own for later, which holds the link to the hosted machine's page, named by its
	// address and opening in a tab of its own, beside the account service's page.
	if main, _ := eval[bool](br, `document.getElementById("copyReply").classList.contains("main")`); !main {
		t.Error("copying the reply is not the reply page's main action")
	}
	if later, _ := eval[string](br, `document.getElementById("later").hidden ? "" : document.getElementById("laterHead").textContent`); !strings.HasPrefix(later, "Later, once") {
		t.Errorf("the step after being let in is headed %q, want it to read as later", later)
	}
	page, _ := eval[string](br, `(() => { const a = document.querySelector("#later a#machinePage"); return a && a.target === "_blank" && a.textContent === `+jsString(chromePageHost)+` ? a.href : ""; })()`)
	if !strings.HasPrefix(page, "https://"+chromePageHost+"/") {
		t.Errorf("the reply's page links to %q, want the hosted machine's page by its address, in a tab of its own", page)
	}
	if acct, _ := eval[string](br, `(() => { const a = [...document.querySelectorAll("#later a")].find((x) => x.textContent.startsWith("account.")); return a ? a.href : ""; })()`); acct != "https://account."+testDomain+"/" {
		t.Errorf("the reply's page names the account service's page as %q", acct)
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

	// The front page with no room picked says the user waits to be let in to the room, which cannot be
	// opened yet, and that the page sends nothing.
	if note, _ := eval[string](br, `document.getElementById("frontNote").textContent`); !strings.Contains(note, "to let you in to "+room.RoomName) ||
		!strings.Contains(note, "sends nothing") {
		t.Errorf("the front page says %q beside a room the user waits to be let in to", note)
	}

	// The invitation opened again shows the reply, and stays open while the inviting user confirms it.
	br.open(invitation)
	if _, err := eval[any](br, `location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	br.waitFor("the reply shown again", `document.body.innerText.includes("Send this reply back")`)
	a.use(t)
	if _, err := a.d.actOnLink(mustParseLink(t, reply), time.Now()); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	inviter := h.d.members.calledOrKey(a.d.id.User)
	br.waitFor("the reply's page saying the inviting user let the colleague in", `document.getElementById("ask").textContent === `+jsString(inviter+" let you in to "+room.RoomName))
	if hidden, _ := eval[bool](br, `document.getElementById("reply").hidden && document.getElementById("later").hidden`); !hidden {
		t.Error("the reply's page still asks to send the reply once the colleague is let in")
	}
	if r, held := h.d.members.RoomByID(room.RoomID); !held || !r.kept() {
		t.Fatalf("the hosted machine holds the room as %+v (%v), want it kept as the default", r, held)
	}
	if _, err := h.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if n := len(h.d.members.SessionIDsInRoom(room.RoomID)); n != 0 {
		t.Errorf("%d sessions were put in the room", n)
	}

	br.open("https://" + chromePageHost + "/")
	br.waitFor("the room listed as one the inviting user let the colleague in to", `(() => { const l = document.getElementById("roomList");
		return !!l && l.innerText.includes(`+jsString(inviter+" let you in. Open it to bring Claude in.")+`); })()`)
	br.open("https://" + chromePageHost + "/#" + url.Values{"r": {room.RoomName}}.Encode())
	br.waitFor("the inviting user's turn on the hosted page, with no session", `document.getElementById("feed").innerText.includes("FROM THE INVITER")`)
	if letIn, _ := eval[string](br, `(() => { const p = document.getElementById("letIn"); return p ? p.textContent : ""; })()`); letIn != inviter+" let you in to "+room.RoomName+"." {
		t.Errorf("the room's page says %q, want that the inviting user let the colleague in", letIn)
	}
	if feed, _ := eval[string](br, `document.getElementById("feed").innerText`); !strings.Contains(feed, "let you in") {
		t.Errorf("the room's history does not call the colleague let in \"you\":\n%s", feed)
	}
	// The one-time step of adding cogmer to Claude comes before the buttons, in the start page's words,
	// and closes once the user says it is done, for good in this browser.
	step := `(() => { const s = document.getElementById("standing"), d = s.querySelector("details.pluginStep"), b = s.querySelector(".buttons");
		return d && b && (d.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) ? (d.open ? "open " : "closed ") + d.innerText : ""; })()`
	if shown, _ := eval[string](br, step); !strings.HasPrefix(shown, "open ") || !strings.Contains(shown, "Settings, then Customize, then Plugins") || !strings.Contains(shown, "*."+testDomain) {
		t.Errorf("the step before the buttons reads %q", shown)
	}
	// The standing is drawn again at each update of the room, so the button is pressed from the page's
	// own script rather than at a place on the screen.
	if _, err := eval[bool](br, `(() => { const b = [...document.querySelectorAll("details.pluginStep button")].find((x) => x.textContent === "Done, hide this"); b.click(); return true; })()`); err != nil {
		t.Fatal(err)
	}
	if _, err := eval[any](br, `location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	br.waitFor("the room again", `document.getElementById("feed").innerText.includes("FROM THE INVITER") && !!document.querySelector("#standing details.pluginStep")`)
	if shown, _ := eval[string](br, step); !strings.HasPrefix(shown, "closed ") {
		t.Errorf("the step before the buttons, once done, reads %q", shown)
	}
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
	br.waitFor("the invitation opened again saying the colleague is in", `document.getElementById("ask").textContent === `+jsString(inviter+" let you in to "+room.RoomName))
	if offered, _ := eval[bool](br, `!document.getElementById("passkey").hidden`); offered {
		t.Error("the invitation opened again offers to accept it again")
	}
}
