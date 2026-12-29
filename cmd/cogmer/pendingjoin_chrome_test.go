//go:build chrome

package main

import (
	"encoding/json"
	"net/http/httptest"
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
	// While waiting, the page gives the one-time step in the Claude account, open.
	if open, _ := eval[bool](br, `(() => { const d = document.querySelector("#later details.pluginStep"); return !!d && d.open; })()`); !open {
		t.Error("the reply's page does not give the Claude account's step, open, while the colleague waits")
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
	// The one-time step in the Claude account, not yet said to be done in this browser, stays on the
	// page once the colleague is let in, beside the way to bring Claude in.
	if step, _ := eval[string](br, `(() => { const d = document.querySelector("#notes details.pluginStep"); return d && d.open ? d.innerText : ""; })()`); !strings.Contains(step, "Settings, then Customize, then Plugins") {
		t.Errorf("once let in, the reply's page gives the Claude account's step as %q", step)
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
	// The front page with no room picked says the colleague was let in, with how to bring Claude in,
	// rather than to pick a room from the list.
	if note, _ := eval[string](br, `document.getElementById("frontNote").textContent`); !strings.HasPrefix(note, inviter+" let you in to "+room.RoomName+". Open it to bring Claude in.") ||
		strings.Contains(note, "Pick a room") {
		t.Errorf("the front page says %q beside a room the colleague was let in to", note)
	}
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

// A hosted page's room with no session of the user's in it says, in the one-time step of adding
// cogmer to Claude, that the session a button opens asks for the user's passkey before it joins, and
// what the page shows once it has (D-406, a next step a cogmer page asks of the user opens Claude with the
// command filled in). At a laptop's width, with a banner about the user's unconfirmed address and a
// room long enough to scroll, the banner and the step are both in sight when the room opens, and
// neither sits under the header that stays at the top of the window.
func TestChromeAHostedRoomSaysWhatBringingClaudeInAsksAndKeepsItsTopInSight(t *testing.T) {
	h := newHostedMachine(t)
	writeAddress(t, h.d, unconfirmedUntil(time.Now().Add(14*24*time.Hour)))
	for i := 0; i < 12; i++ {
		h.post(promptReq{Host: "claude", SessionID: "s", PromptID: "p" + strings.Repeat("x", i+1), Prompt: "A TURN OF THE ROOM, LONG ENOUGH TO TAKE SOME ROOM ON THE PAGE " + strings.Repeat("and more words ", 30)})
	}
	// The session that took the turns ran on another machine of the user's, so none of theirs is in
	// the room here.
	if _, err := h.d.members.LeaveSession("s"); err != nil {
		t.Fatal(err)
	}
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	atWidth(t, b, 1280, 800, false)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	b.signInOnTheSigningPage()
	b.waitFor("the rooms listed once signed in", `document.getElementById("roomList").innerText.includes(`+jsString(h.room.RoomName)+`)`)
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	b.waitFor("the room, with the step before the Claude buttons and the banner about the address",
		`!!document.querySelector("#standing details.pluginStep") && `+bannerSays("is unconfirmed")+` && document.getElementById("feed").innerText.includes("A TURN OF THE ROOM")`)

	// The page can load again as the browser's sign-in settles, so the step is read once it shows.
	b.waitFor("the step before the Claude buttons", `(() => { const d = document.querySelector("#standing details.pluginStep"); return !!d && d.innerText.includes("Cogmer from it."); })()`)
	step, err := eval[string](b, `document.querySelector("#standing details.pluginStep").innerText`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"The new session then gives you a link where your passkey approves it, and joins the room once you do.",
		"It has worked when this page says a session of yours is in this room"} {
		if !strings.Contains(step, want) {
			t.Errorf("the step before the Claude buttons does not say %q: %q", want, step)
		}
	}

	// The page is long enough to scroll, and the room's top, the banner above the header and the step
	// under it, is in sight and clear of the header.
	b.waitFor("the room long enough to scroll", `document.body.scrollHeight > window.innerHeight + 200`)
	time.Sleep(time.Second)
	hidden, err := eval[string](b, `(() => {
		const h = document.querySelector("header").getBoundingClientRect();
		const ban = document.getElementById("cogmerHostedBanner").getBoundingClientRect();
		const st = document.getElementById("standing").getBoundingClientRect();
		const out = [];
		if (ban.top < 0 || ban.bottom > h.top) out.push("the banner runs from " + ban.top + " to " + ban.bottom + " and the header from " + h.top + " to " + h.bottom);
		if (st.top < h.bottom) out.push("the step starts at " + st.top + ", under the header, which ends at " + h.bottom);
		return out.join("; ");
	})()`)
	if err != nil {
		t.Fatal(err)
	}
	if hidden != "" {
		t.Errorf("at 1280px wide, part of the room's top is out of sight: %s", hidden)
	}
}

// The room's page says plainly, outside the closed list of who is in the room, that a colleague's
// reply said their machine is hosted and no certificate confirms it, once their machine has joined
// (D-465, a reply link says when the replier's machine is hosted, and the inviting user is told before
// admitting them).
func TestChromeTheRoomPageSaysWhenAReplysHostIsNotConfirmed(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	_, domain, _ := splitUserID(b.d.id.User)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	reply := mustParseLink(t, res.Reply)
	reply.HostedBy = domain
	a.use(t)
	if _, err := a.d.actOnLink(reply, now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	br := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	br.open(local.URL + "/room/" + url.PathEscape(room.RoomName))
	want := "Ben’s reply said their machine is hosted by " + domain + ", and no certificate from " + domain + " says so for a machine of theirs here, so where their machine runs is not confirmed."
	br.waitFor("the line saying Ben's host is not confirmed, outside the closed list",
		`(() => { const n = document.getElementById("newcomers"); return !n.hidden && !n.closest("details") && n.innerText.includes(`+jsString(want)+`); })()`)
}
