//go:build chrome

package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// An invitation link and its reply are each confirmed with one tap of a passkey on their pages in
// Chrome: the colleague's page asks the colleague's machine through the relay what to ask, the
// passkey signs the link and the machine's challenge, and the page shows the reply to send back;
// the inviting user's page does the same with the reply, and the colleague is on the room's guest
// list (D-404, an invitation link and its reply verify two colleagues over a channel they trust,
// with no call). The reply's page says before the tap where the colleague's machine runs, in one line
// (D-506, a colleague is shown where a newcomer's machine runs before admitting them), and once the
// colleague is added names the one way they bring Claude in (D-465, a reply link says when the
// replier's machine is hosted, and the inviting user is told before admitting them).
func TestChromeConfirmsAnInvitationLinkAndItsReplyWithOneTapEach(t *testing.T) {
	confirmLinksInChrome(t, false, false)
}

// A colleague on a machine their passkey says is hosted, which no operator's certificate marks,
// confirms an invitation as one on a computer does, and the inviting user is told before the tap that
// the host is unknown, since every colleague's daemon refuses that machine (D-412, a hosted machine with
// no operator's certificate is refused), and after it that a session of the colleague's joins from
// their hosted machine's page first (D-465). An inviting user whose machine is the same has the
// colleague told the same on the invitation's page, before the tap that accepts it (D-469, an
// invitation link says when the inviting user's machine is hosted, and the colleague is told before
// accepting).
func TestChromeTellsTheInvitingUserBeforeTheTapWhereAColleaguesUncertifiedHostedMachineRuns(t *testing.T) {
	confirmLinksInChrome(t, true, false)
}

// The inviting user told that the colleague's machine is hosted can decline the reply with a button
// beside the passkey's, which is not the page's main button: the passkey signs nothing, the page sends
// nothing, the inviting machine records nothing and the invitation still waits, and the page says that
// cancelling the invitation on the room's page stops the link working, with a link to that page (D-465,
// a reply link says when the replier's machine is hosted, and the inviting user is told before admitting
// them).
func TestChromeTheInvitingUserCanDeclineAReplyAndNothingIsSignedOrSent(t *testing.T) {
	confirmLinksInChrome(t, true, true)
}

func confirmLinksInChrome(t *testing.T, hosted, decline bool) {
	a, b, pa, pb, room := linkPair(t)
	if hosted {
		c := signedTestCustody(t, pb, NewCustody(b.d.id.User, b.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted), b.d.id.private)
		b.d.id.Chain.Custody = &c
		ca := signedTestCustody(t, pa, NewCustody(a.d.id.User, a.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted), a.d.id.private)
		a.d.id.Chain.Custody = &ca
	}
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
	// The invitation says in a line what cogmer does, and links the domain's front page, which says
	// more, before anything asks for a passkey.
	what, _ := eval[string](colleague, `(() => { const w = document.getElementById("what"); return w && !w.hidden ? w.innerText + " " + w.querySelector("a").href : ""; })()`)
	if !strings.Contains(what, "cogmer puts you and your colleagues in one conversation") || !strings.HasSuffix(what, " https://"+testDomain+"/") {
		t.Errorf("the invitation's page says %q of what cogmer is", what)
	}
	// Where the inviting user's machine runs is the first line above the passkey's button, which the page
	// verified from the invitation's records itself (D-469, an invitation link says when the inviting
	// user's machine is hosted, and the colleague is told before accepting).
	inviterLine := "Host: " + map[bool]string{true: hostUnknown, false: hostSelf}[hosted]
	if shown, _ := eval[string](colleague, `(() => { const n = document.getElementById("host"), c = document.getElementById("confirm");
		return n && n === document.querySelector("#notes p") && (n.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING) ? n.textContent : ""; })()`); shown != inviterLine {
		t.Errorf("the invitation's page shows %q first above the passkey's button, want %q", shown, inviterLine)
	}
	// The invitation is a question whose safe answer is the easy one: a large, focused No before a small
	// passkey button, under the cogmer header the other signing pages carry.
	if ok, _ := eval[bool](colleague, `(() => { const d = document.getElementById("decline"), c = document.getElementById("confirm");
		return !!document.querySelector("header.top .logo") && d.offsetParent !== null && d.innerText.trim() === "No" && d.classList.contains("main") &&
			!c.classList.contains("main") && !!(d.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING) && document.activeElement === d; })()`); !ok {
		t.Error("the invitation's page does not put a large, focused No before a small passkey button under the cogmer header")
	}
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
		`document.body.innerText.includes("” to `+room.RoomName+`?") && document.body.innerText.includes("You made this invitation for Ben")`)
	// Where Ben's machine runs is the first line above the passkey's button, verified by the inviting
	// machine from the reply's records (D-506, a colleague is shown where a newcomer's machine runs
	// before admitting them).
	hostLine := "Host: " + map[bool]string{true: hostUnknown, false: hostSelf}[hosted]
	if shown, _ := eval[string](inviter, `(() => { const n = document.getElementById("host"), c = document.getElementById("confirm");
		return n && n === document.querySelector("#notes p") && (n.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING) ? n.textContent : ""; })()`); shown != hostLine {
		t.Errorf("the reply's page shows %q first above the passkey's button, want %q", shown, hostLine)
	}
	if decline {
		secondary, _ := eval[bool](inviter, `(() => { const d = document.getElementById("decline"), c = document.getElementById("confirm");
			return d.offsetParent !== null && d.innerText.trim() === "No" && d.classList.contains("main") && !c.classList.contains("main") &&
				!!(d.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING) && document.activeElement === d; })()`)
		if !secondary {
			parts, _ := eval[string](inviter, `(() => { const d = document.getElementById("decline"), c = document.getElementById("confirm");
				return JSON.stringify({shown: d.offsetParent !== null, text: d.innerText, dmain: d.className, cmain: c.className, dw: d.offsetWidth, cw: c.offsetWidth, focus: document.activeElement && document.activeElement.id, cs: getComputedStyle(d).width + "/" + getComputedStyle(d).display + "/" + getComputedStyle(d).padding, pw: d.parentElement.offsetWidth, pid: d.parentElement.id}); })()`)
			t.Errorf("the reply's page does not put a large, focused No before a small passkey button: %s", parts)
		}
		// Every request the page could send from here on is counted, through its connection to the
		// machine and through fetch.
		if _, err := eval[bool](inviter, `(() => { window.sentAfterDecline = 0; const V = window.cogmerPoll.ViewConn.prototype;
			for (const m of ["get", "ask"]) { const f = V[m]; if (f) V[m] = function (...x) { window.sentAfterDecline++; return f.apply(this, x); }; }
			const ff = window.fetch; window.fetch = function (...x) { window.sentAfterDecline++; return ff.apply(this, x); }; return true; })()`); err != nil {
			t.Fatal(err)
		}
		inviter.click("declining", `//button[@id="decline" and normalize-space()="No"]`)
		inviter.waitFor("the page saying Ben was not added", `document.getElementById("ask").innerText === "Not added"`)
		if shown, _ := eval[string](inviter, `document.getElementById("declined").innerText`); shown != "To stop the link working, cancel the invitation on your room page." {
			t.Errorf("once declined the page says %q", shown)
		}
		page, err := eval[string](inviter, `(() => { const a = document.querySelector("#declined a"); return a && a.innerText === "your room page" ? a.href : ""; })()`)
		if want := "http://" + addr() + "/room/" + room.RoomName; err != nil || page != want {
			t.Errorf("once declined the page links %q (%v) as the room page, want %q", page, err, want)
		}
		if visible, _ := eval[bool](inviter, `document.getElementById("passkey").offsetParent !== null`); visible {
			t.Error("once declined the page still offers the passkey's button")
		}
		if held, err := webauthnUses(inviter); err != nil || held != 0 {
			t.Errorf("Chrome's authenticator gave %d assertions after declining, want none (%v)", held, err)
		}
		time.Sleep(500 * time.Millisecond)
		if sent, err := eval[int](inviter, `window.sentAfterDecline`); err != nil || sent != 0 {
			t.Errorf("the page sent %d requests after declining, want none (%v)", sent, err)
		}
		if a.d.members.IsVerified(b.d.id.User) || a.d.members.IsGuest(room.RoomID, b.d.id.User) {
			t.Error("the inviting machine recorded the colleague after the reply was declined")
		}
		if made, _ := a.d.linksWaiting(time.Now()); len(made) != 1 {
			t.Errorf("the room's page shows %+v as waiting once the reply was declined, want the invitation still waiting", made)
		}
		return
	}
	if visible, _ := eval[bool](inviter, `document.getElementById("decline").offsetParent !== null`); !visible {
		t.Error("the reply's page offers no way to decline it")
	}
	inviter.click("the confirmation", `//button[normalize-space()="Yes, add them, with my passkey"]`)
	inviter.waitFor("the page saying Ben is added", `document.body.innerText.includes("Ben is added to `+room.RoomName+`")`)
	// The inviting machine cannot tell whether Ben sent the invitation's join command in a session,
	// which joins by itself, so the page says what is true either way, with the hosted machine's page
	// first when the reply named a host, and never that a command is the one step left.
	added, _ := eval[string](inviter, `document.getElementById("notes").innerText`)
	for _, want := range []string{"once they send a message in the session where they pasted the invitation’s join command", "send /cogmer:room-join " + room.RoomName + " in a Claude Code session or $cogmer room-join " + room.RoomName + " in Codex"} {
		if !strings.Contains(added, want) {
			t.Errorf("once Ben is added the page says %q, want %q", added, want)
		}
	}
	if way := "once they open " + room.RoomName + " on their hosted machine’s page"; strings.Contains(added, way) != hosted || strings.Contains(added, "one step left") {
		t.Errorf("once Ben is added the page says %q, want the hosted machine's page named only when the reply named a host", added)
	}
	// The page leads back to the room's page on the inviting computer, and no longer shows what to
	// check before the tap.
	back, err := eval[string](inviter, `(() => { const a = [...document.querySelectorAll("a.button")].find((x) => x.innerText.trim() === `+jsString("Open "+room.RoomName)+`); return a ? a.href : ""; })()`)
	if want := "http://" + addr() + "/room/" + room.RoomName; err != nil || back != want {
		t.Errorf("the page leads back to %q (%v), want %q", back, err, want)
	}
	if shown, _ := eval[string](inviter, `document.body.innerText`); strings.Contains(shown, "Confirm only") {
		t.Errorf("the page still says what to check before the tap: %q", shown)
	}
	if a.d.members.VerifiedBy(b.d.id.User) != verifiedByLink {
		t.Error("the inviting machine did not record the colleague as verified by link")
	}
	for _, br := range []*chromeBrowser{colleague, inviter} {
		if held, err := webauthnUses(br); err != nil || held != 1 {
			t.Errorf("Chrome's authenticator gave %d assertions, want the one tap (%v)", held, err)
		}
	}
}

// The invitation's page that the join command opens asks first the machine that opened it, when the
// browser remembers it, rather than the machine the browser remembered last, so that the invitation is
// accepted where the session that asked to join waits; opened with no machine named, it asks the
// machine remembered last (D-466, a session whose user sent the join with an invitation before being
// let in joins the room once let in). Here the machine remembered last is the inviting user's, whose
// answer to its own invitation tells the two apart.
func TestChromeTheInvitationsPageAsksTheMachineThatOpenedItFirst(t *testing.T) {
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
	site := newCloudPageSite(t, base)
	br := openChrome(t, site)
	br.importPasskey(pb.key, b.d.id.Passkey, "colleague")
	br.open(invitation)
	known, _ := json.Marshal(map[string]any{"user": b.d.id.User, "credential": b.d.id.Passkey, "machines": []string{b.d.id.PeerID, a.d.id.PeerID}})
	if _, err := eval[any](br, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	br.waitFor("the machine remembered last answering", `document.body.innerText.includes("This invitation is your own")`)

	page, err := linkPageOpenedBy("example.test", invitation, b.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	br.open(strings.Replace(page, "https://sign.example.test", strings.SplitN(invitation, "/i#", 2)[0], 1))
	br.waitFor("the machine that opened the page answering", `document.body.innerText.includes("Yes, it is from them, with my passkey")`)
	if shown, _ := eval[string](br, `document.body.innerText`); strings.Contains(shown, "your own") {
		t.Errorf("the page opened by a machine asked another first: %q", shown)
	}
	br.click("the confirmation", `//button[normalize-space()="Yes, it is from them, with my passkey"]`)
	br.waitFor("the reply to send back", `document.body.innerText.includes("Send this reply back")`)
	if _, ok := b.d.acceptedInvitation(room.RoomID, a.d.id.User, time.Now()); !ok {
		t.Error("the invitation was not accepted on the machine that opened the page")
	}
}

// A colleague new to cogmer opens an invitation link, takes a computer of their own, and makes their
// identity on that computer's page, where the signing page's one tap approves the machine and the
// invitation together, which every screen before the tap and the tap's own name by who sent it and
// its room. Back on the computer's page, the page opens the invitation's page again, which
// has the new machine take the acceptance and shows the reply to send back, with no second
// confirmation: the passkey is made once and signs once (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call) (D-397, a first run's records are signed by one passkey assertion over a record that names each of their hashes).
func TestChromeANewColleagueOnAComputerOfTheirOwnIsShownTheReplyAfterTheFirstRunsOneTap(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	// A name in lower case keeps its case where a sentence opens with it.
	a.d.id.UserDisplayName, a.d.id.NameChosen = "john.smith", true
	room := foundAndSay(t, a, "FROM THE INVITER")
	b := newMachine(t)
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
	// The domain publishes the distribution its users install from, which the page names (D-468,
	// each domain publishes the distribution its users install from beside the newest release's
	// version).
	serveReleaseDocument(t, testReleaseDocument)
	// The colleague's computer serves its own page on loopback, as its daemon does.
	local := httptest.NewServer(b.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))

	br := openChrome(t, site)
	br.open(invitation)
	br.waitFor("the choices for someone new to cogmer", `!document.getElementById("new").hidden`)
	// The page says that one tap makes the passkey and the second, which signs for the identity, accepts the invitation.
	if shown, _ := eval[string](br, `document.getElementById("new").innerText`); !strings.Contains(shown, "One tap makes your passkey, and the second, which signs for your new identity, also accepts this invitation.") {
		t.Errorf("the choices for someone new say %q", shown)
	}
	// A Cowork user is sent to a hosted machine, since a Cowork session keeps none of their rooms
	// (D-390, the cloud task's page offers a user with no passkey a hosted machine or a computer of
	// their own; D-396, every Cowork task takes the cloud task's path).
	if shown, _ := eval[string](br, `document.getElementById("cowork").offsetParent ? document.getElementById("cowork").innerText : ""`); !strings.Contains(shown, "Using Claude Cowork? Choose Get a hosted machine") {
		t.Errorf("the choices for someone new show a Cowork user %q", shown)
	}
	// A computer of their own is set up from the session they want in the room: the page shows, in
	// place, the line that installs cogmer and does nothing more, and the join command with this
	// invitation for Claude Code and for Codex, each with a button that copies it (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in).
	br.click("a computer of their own", `//a[@id="ownComputer"]`)
	br.waitFor("the two lines for a computer of their own, in place", `!document.getElementById("computer").hidden && !document.getElementById("installPart").hidden`)
	if here, _ := eval[string](br, `location.href`); here != invitation {
		t.Errorf("choosing a computer of their own left the invitation's page for %q", here)
	}
	lines := map[string]string{
		"installLine": "curl -fsSL https://raw.githubusercontent.com/" + testMarketplace + "/main/install.sh | sh -s -- --install-only",
		"joinLine":    "/cogmer:room-join " + invitation,
		"codexLine":   "$cogmer room-join " + invitation,
	}
	for id, want := range lines {
		if got, _ := eval[string](br, `document.getElementById(`+jsString(id)+`).textContent`); got != want {
			t.Errorf("the page shows %s as %q, want %q", id, got, want)
		}
	}
	if next, _ := eval[string](br, `document.getElementById("computerNext").textContent`); !strings.Contains(next, "one tap makes your passkey and the second, which signs for your new identity, also accepts this invitation.") {
		t.Errorf("the page says of the session's page %q", next)
	}
	if _, err := eval[bool](br, `navigator.clipboard.writeText = (t) => { window.copied = t; return Promise.resolve(); }; true`); err != nil {
		t.Fatal(err)
	}
	for button, id := range map[string]string{"copyInstall": "installLine", "copyJoin": "joinLine", "copyCodex": "codexLine"} {
		br.click("the button that copies "+id, `//button[@id=`+jsString(button)+`]`)
		br.waitFor("the button saying it copied "+id, `document.getElementById(`+jsString(button)+`).textContent === "Copied"`)
		if got, _ := eval[string](br, `window.copied`); got != lines[id] {
			t.Errorf("%s copied %q, want %q", button, got, lines[id])
		}
	}
	// The browser's own copy of the invitation is cleared, so that only the join command's page can
	// carry it into the first run, as on a computer whose browser never opened the invitation.
	if _, err := eval[bool](br, `localStorage.removeItem("cogmer.pendingAccept"); localStorage.removeItem("cogmer.pendingLink"); true`); err != nil {
		t.Fatal(err)
	}
	// The join command pasted into a session on the computer keeps the join for that session and opens
	// the computer's page, as the command does on a machine with no identity.
	b.use(t)
	var kept taskIntentResponse
	b.local(t, "/identity/pending", taskIntentRequest{Intent: taskIntent{Op: "join", Args: []string{invitation}, Room: room.RoomID, RoomName: room.RoomName, Session: "pasted", Host: "claude"}}, &kept)
	if kept.Error != "" {
		t.Fatalf("the join was not kept: %+v", kept)
	}
	if err := recordWaitingJoin(b.d.homeDirectory(), mustParseLink(t, invitation), "pasted", time.Now()); err != nil {
		t.Fatal(err)
	}
	// The invitation is named by the name its sender gave themselves, when it carries one, and its room.
	_, _, claimed := parsePairing(mustParseLink(t, invitation).Peer)
	whose := "the invitation to " + room.RoomName
	carried := "The invitation to " + room.RoomName + " comes with you"
	if claimed != "" {
		whose = claimed + "\u2019s invitation to " + room.RoomName
		carried = whose + " comes with you"
	}
	if claimed != "john.smith" {
		t.Errorf("the invitation carries the name %q, want john.smith", claimed)
	}
	br.open(local.URL + "/identity")
	// The computer's own first screen names the invitation it carries, before anything is pressed.
	br.waitFor("the computer's first screen naming the invitation", `!!document.getElementById("carried") && !!document.getElementById("make")`)
	if first, _ := eval[string](br, `document.getElementById("carried").innerText`); !strings.Contains(first, "invitation to "+room.RoomName+" comes with you") ||
		!strings.Contains(first, "joins "+room.RoomName+" at your next message there") ||
		!strings.Contains(first, "One tap makes your passkey, and the second, which signs for your new identity, also accepts it.") {
		t.Errorf("the computer's first screen says %q", first)
	}
	br.click("the computer's page's button", `//button[@id="make"]`)
	br.waitFor("the first screen naming the invitation it carries", `document.body.innerText.includes(`+jsString(carried)+`)`)
	br.click("the signing page's first choice", `//button[@id="go" and starts-with(normalize-space(), "I am new to cogmer")]`)
	br.waitFor("the name screen naming the invitation it carries", `!!document.getElementById("name") && document.body.innerText.includes(`+jsString(carried)+`)`)
	br.do("naming the colleague", chromedp.SendKeys(chromedp.CSS(`#name`), "Ben"))
	br.click("the signing page's button", `//button[@id="go" and normalize-space()="Make my passkey"]`)
	br.waitFor("the one tap that approves the machine and the invitation, and says where the user goes next",
		`document.body.innerText.includes(`+jsString("One tap approves your machine and "+whose+". Then you come back to the invitation")+`)`)
	br.click("the signing page's button", `//button[@id="go" and normalize-space()="Sign with my passkey"]`)
	br.waitFor("the reply to send back, with no second confirmation", `document.body.innerText.includes("Send this reply back")`)
	reply, err := eval[string](br, `document.getElementById("replyLink").textContent`)
	if err != nil || !isLinkArg(reply, linkKindReply) {
		t.Fatalf("the page shows the reply %q (%v)", reply, err)
	}
	// The heading over the reply says the invitation was accepted, not that it is being accepted, and
	// the page links to the computer's page, which lists the room as joining (D-464, accepting an
	// invitation by link is a pending join).
	if heading, _ := eval[string](br, `document.getElementById("ask").textContent`); !strings.HasPrefix(heading, "You accepted") {
		t.Errorf("the heading over the reply is %q", heading)
	}
	page, _ := eval[string](br, `(() => { const a = document.querySelector("#later a#machinePage"); return a && a.target === "_blank" ? a.href : ""; })()`)
	if page != local.URL+"/" {
		t.Errorf("the reply's page links to %q, want the computer's page %q in a tab of its own, after the step for later", page, local.URL+"/")
	}
	// The session that sent the join command joins by itself once the inviting user lets the colleague
	// in, which the section for after says, in place of a command to send.
	if later, _ := eval[string](br, `document.getElementById("later").innerText`); !strings.HasPrefix(later, "Later, once") ||
		!strings.Contains(later, "The session where you sent the join command joins "+room.RoomName+" once") {
		t.Errorf("the step for later reads %q", later)
	}
	// A computer needs no step in the Claude account, so the page gives none.
	if step, _ := eval[bool](br, `!!document.querySelector("details.pluginStep")`); step {
		t.Error("the page gives a colleague on a computer the step that adds cogmer to their Claude account")
	}
	if b.d.members.VerifiedBy(a.d.id.User) != verifiedByLink {
		t.Error("the colleague's new machine did not record the inviting user as verified by link")
	}
	br.mu.Lock()
	made, used := br.made, br.used
	br.mu.Unlock()
	if made != 1 || used != 1 {
		t.Errorf("Chrome's authenticator made %d passkeys and gave %d assertions, want 1 and 1: the passkey and the first run's one tap", made, used)
	}
	// The kept join did not run: the session waits for the let-in.
	if _, _, bound := b.d.members.SessionBinding("pasted"); bound {
		t.Fatal("the session joined before the inviting user let the colleague in")
	}
	// Once the inviting user confirms the reply, the page says the session joins at its next message,
	// and once it has, that it is in the room.
	a.use(t)
	if _, err := a.d.actOnLink(mustParseLink(t, reply), time.Now()); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	b.use(t)
	br.waitFor("the page saying the session joins at its next message", `document.body.innerText.includes("let you in to `+room.RoomName+`") &&
		document.body.innerText.includes("The session where you sent the join command joins `+room.RoomName+` at your next message there")`)
	b.local(t, "/hook/prompt", promptReq{SessionID: "pasted", PromptID: "p1", Prompt: "hello"}, nil)
	if r, _, bound := b.d.members.SessionBinding("pasted"); !bound || r.RoomID != room.RoomID {
		t.Fatalf("the session is in %+v (bound %v) after its next prompt", r, bound)
	}
	br.waitFor("the page saying the session is in the room", `document.body.innerText.includes("The session where you sent the join command is in `+room.RoomName+`.")`)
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
	// The name field has a label, which names it to a screen reader.
	if labelled, err := eval[string](inviter, `(() => { const f = document.getElementById("inviteName"); return f && f.labels && f.labels.length ? f.labels[0].innerText : ""; })()`); err != nil || !strings.Contains(labelled, "What do you call the colleague") {
		t.Errorf("the name field is labelled %q (%v)", labelled, err)
	}
	inviter.do("typing the colleague's name", chromedp.SendKeys(chromedp.CSS(`#inviteName`), "Ben"))
	inviter.click("Invite", `//div[@id="invite"]//button[normalize-space()="Invite"]`)
	// The click takes the user to the signing page, where one tap of the passkey approves inviting
	// someone to the room, said to come from a page's click, and the signing page brings the user back to
	// the room, which shows the link (D-499, making an invitation link takes the user's passkey, which
	// signs the room the link invites to).
	inviter.waitFor("the signing page asking to invite someone to the room", `location.hostname.startsWith('sign.') && document.body.innerText.includes('Invite someone to ') && document.body.innerText.includes('`+h.room.RoomName+`') && document.body.innerText.includes('For: Ben')`)
	if warned, _ := eval[bool](inviter, `document.body.innerText.includes("Asked from your hosted machine's page. If you didn't just click Invite, choose No")`); !warned {
		t.Error("the signing page does not say a page's click asked for the link")
	}
	if first, _ := eval[string](inviter, `document.querySelector("#stop:not([hidden]) + #go") ? document.getElementById("stop").textContent : ""`); first != "No" {
		t.Errorf("the signing page does not put a No first, before the passkey's button: %q", first)
	}
	if made, _ := h.d.linksWaiting(time.Now()); len(made) != 0 {
		t.Fatalf("the click made a link before the passkey approved it: %+v", made)
	}
	inviter.click("the signing page's button", `//button[@id="go" and normalize-space()="Yes, sign with my passkey"]`)
	inviter.waitFor("the link and the invitation awaiting a reply", `(() => { const i = document.getElementById("invite");
		return !!i.querySelector(".link") && i.innerText.includes("Invited Ben by link. No reply to it is confirmed"); })()`)
	invitation, err := eval[string](inviter, `document.querySelector("#invite .link").textContent`)
	if err != nil || !isLinkArg(invitation, linkKindInvitation) {
		t.Fatalf("the hosted page shows the link %q (%v)", invitation, err)
	}
	if p := mustParseLink(t, invitation); p.Machine != h.d.id.PeerID || p.Room != h.room.RoomID || p.approvedBy(h.d.id.User) != nil {
		t.Fatalf("the link names machine %s and room %s, want the hosted machine and its room, approved by the passkey", p.Machine, p.Room)
	}
	// The card says how a session of the colleague's then joins, either way they take, and its button
	// beside the link says what pressing it means.
	card, _ := eval[string](inviter, `document.getElementById("invite").innerText`)
	for _, want := range []string{"they are let in. A session of theirs then joins once they send a message in the session where they pasted the invitation’s join command, or once they send /cogmer:room-join " + h.room.RoomName + " in a Claude Code session or $cogmer room-join " + h.room.RoomName + " in Codex",
		"I’ve sent it"} {
		if !strings.Contains(card, want) {
			t.Errorf("the room's invitation card reads %q, want %q", card, want)
		}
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
	inviter.waitFor("the hosted machine asking whether to add Ben", `document.body.innerText.includes("” to `+h.room.RoomName+`?") && document.body.innerText.includes("You made this invitation for Ben")`)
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
		return !!p && p.textContent.includes("Ben") && !!i && !i.hidden && !i.innerText.includes("Invited Ben by link"); })()`)
	if used, err := webauthnUses(inviter); err != nil || used != 3 {
		t.Errorf("the inviting user's authenticator gave %d assertions, want 3: the sign-in, the invitation and the reply (%v)", used, err)
	}
}

// A colleague new to cogmer who chooses a hosted machine from an invitation's page, and whose first
// run's one tap accepts the invitation, comes back to the invitation's page while the new machine
// waits for its operator's certificates. The page already says how to bring Claude in on a hosted
// machine once let in, from the hosted machine's page and its Claude buttons, and links that page,
// since a closed tab would otherwise lose its address (D-464, accepting an invitation by link is a
// pending join). It gives the one-time step in the colleague's Claude account then too, while nothing
// else can happen, which the hosted machine's page also gives beside its Claude buttons.
func TestChromeANewHostedColleagueIsToldTheHostedStepAndGivenTheMachinesPageWhileWaiting(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	h := newMachine(t)
	// A machine that serves its user's page on its operator's socket is a hosted machine, whose
	// passkey signs that it is hosted.
	h.d.pageStatic = x25519FromEd25519(h.d.id.private)
	_, _, base := useTestRelay(t)
	for _, m := range []*machine{a, h} {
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
	serveReleaseDocument(t, testReleaseDocument)
	br := openChrome(t, site)
	br.open(invitation)
	br.waitFor("the choices for someone new to cogmer", `!document.getElementById("new").hidden`)
	br.click("the hosted machine's button", `//button[@id="hosted"]`)
	br.waitFor("the account service's sign-up", `location.origin === `+jsString("https://account."+testDomain))

	// The new machine's page asks the machine for the passkey's records and sends the user to the
	// signing page with them, as the hosted page does.
	call := func(handler func(http.ResponseWriter, *http.Request), body any, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)))
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("the machine answered %q: %v", w.Body.String(), err)
		}
	}
	var page passkeyPage
	call(h.d.handlePasskeyCreate, createRequest{DisplayName: "Ben", MachineName: hostedMachineName(testDomain)}, &page)
	if page.Error != "" || page.Create == "" {
		t.Fatalf("the machine answered %+v", page)
	}
	templates, _ := json.Marshal(page.Templates)
	machinePage := "https://abc." + testDomain + "/"
	br.open(signBase(testDomain) + "/sign/#" + url.Values{"mode": {"create"}, "name": {page.Create}, "return": {machinePage},
		"templates": {base64.RawURLEncoding.EncodeToString(templates)}}.Encode())
	br.click("the signing page's button", `//button[@id="go" and normalize-space()="Make my passkey"]`)
	br.waitFor("the one tap that approves the machine and the invitation", `document.body.innerText.includes("Then you come back to the invitation")`)
	br.click("the signing page's button", `//button[@id="go" and normalize-space()="Sign with my passkey"]`)
	br.waitFor("the new machine's page", `location.origin === `+jsString(strings.TrimSuffix(machinePage, "/")))
	frag, err := eval[string](br, `location.hash.slice(1)`)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := url.ParseQuery(frag)
	created := passkeyCreated{Credential: f.Get("id"), PublicKey: f.Get("publicKey"), Accepts: f.Get("accepts")}
	for i := 0; f.Get(fmt.Sprintf("s%dsignature", i)) != ""; i++ {
		created.Signed = append(created.Signed, passkeySigned{Credential: f.Get("id"), AuthenticatorData: f.Get(fmt.Sprintf("s%dauthenticatorData", i)),
			ClientDataJSON: f.Get(fmt.Sprintf("s%dclientDataJSON", i)), Signature: f.Get(fmt.Sprintf("s%dsignature", i))})
	}
	var made identityResult
	call(h.d.handlePasskeyCreated, created, &made)
	if !h.d.id.HasUser() || h.d.id.Chain.Hosting != nil {
		t.Fatalf("the new machine is %+v (%+v), want an identity with no operator's certificates yet", h.d.id, made)
	}

	br.open(signBase(testDomain) + "/i#resume")
	br.waitFor("the reply to send back", `document.body.innerText.includes("Send this reply back")`)
	later, _ := eval[string](br, `document.getElementById("later").innerText`)
	if !strings.Contains(later, "on your hosted machine’s page, linked below") || !strings.Contains(later, "Open in Claude Code on the web") || strings.Contains(later, "in a session on this computer") {
		t.Errorf("the step for later reads %q, want the hosted machine's page and its Claude buttons", later)
	}
	link, _ := eval[string](br, `(() => { const a = document.querySelector("#later a#machinePage"); return a && a.target === "_blank" ? a.href : ""; })()`)
	if link != machinePage {
		t.Errorf("the reply's page links to %q while waiting, want the hosted machine's page %q", link, machinePage)
	}

	// While the colleague waits, the page gives the one-time step that adds cogmer to their Claude
	// account from the marketplace the domain publishes, with a button that copies it, and allows the
	// domain in a Claude Code environment's network access, open, in the words of the hosted machine's
	// page, and "Done, hide this" closes it and keeps it closed in this browser (D-468, each domain
	// publishes the distribution its users install from beside the newest release's version).
	br.waitFor("the step naming the domain's marketplace", `!!document.querySelector("#later details.pluginStep code.marketplace")`)
	step, _ := eval[string](br, `(() => { const d = document.querySelector("#later details.pluginStep"); return d && d.open ? d.innerText : ""; })()`)
	for _, want := range []string{"While you wait: add cogmer to Claude", "In Claude, open Settings, then Customize, then Plugins.", "Add cogmer’s marketplace, " + testMarketplace, "*." + testDomain,
		"In Claude Code on the web, allow it in the network access of the environment the session uses.", "In Cowork, add it to your account’s allowed domains in Cowork’s network settings", "Done, hide this"} {
		if !strings.Contains(step, want) {
			t.Errorf("the step while waiting reads %q, want it open and saying %q", step, want)
		}
	}
	if _, err := eval[bool](br, `navigator.clipboard.writeText = (t) => { window.copied = t; return Promise.resolve(); }; true`); err != nil {
		t.Fatal(err)
	}
	br.click("the button that copies the marketplace", `//details[contains(@class,"pluginStep")]//button[normalize-space()="Copy"]`)
	if got, _ := eval[string](br, `window.copied`); got != testMarketplace {
		t.Errorf("the step's Copy button copied %q, want %q", got, testMarketplace)
	}
	if _, err := eval[bool](br, `(() => { [...document.querySelectorAll("#later details.pluginStep button")].find((b) => b.textContent === "Done, hide this").click(); return true; })()`); err != nil {
		t.Fatal(err)
	}
	if open, _ := eval[bool](br, `document.querySelector("#later details.pluginStep").open`); open {
		t.Error("the step is still open after Done, hide this")
	}
	if kept, _ := eval[string](br, `localStorage.getItem("cogmer.pluginAdded")`); kept != "1" {
		t.Errorf("the browser keeps %q for the step, want that it is done", kept)
	}

	// The address names the invitation once it is accepted, so that the page reloaded while the user
	// waits reads the invitation again and says where it stands, rather than calling its link unreadable.
	if hash, _ := eval[string](br, `location.hash.slice(1)`); hash != linkFragment(invitation) {
		t.Errorf("the accepted invitation's page is at #%s, want the invitation's own fragment", hash)
	}
	if _, err := eval[bool](br, `window.beforeReload = true; location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	br.waitFor("the reloaded page showing where the invitation stands", `!window.beforeReload && (document.body.innerText.includes("cancels the invitation instead") || document.body.innerText.includes("not a cogmer"))`)
	if shown, _ := eval[string](br, `document.body.innerText`); strings.Contains(shown, "not a cogmer") || !strings.Contains(shown, "cancels the invitation instead, nothing more happens here") {
		t.Errorf("the reloaded page says %q", shown)
	}
	// A page opened at #resume once nothing is kept says to open the invitation again, and never calls
	// its link unreadable.
	br.open("about:blank")
	br.open(signBase(testDomain) + "/i#resume")
	br.waitFor("the page with nothing kept", `document.getElementById("ask").innerText !== "Reading the link…"`)
	if shown, _ := eval[string](br, `document.body.innerText`); strings.Contains(shown, "not a cogmer") || !strings.Contains(shown, "Open your invitation link again") {
		t.Errorf("a page at #resume with nothing kept says %q", shown)
	}
	br.open(signBase(testDomain) + "/i#" + linkFragment(invitation))
	br.waitFor("the reply to send back again", `document.body.innerText.includes("Send this reply back")`)
}

// A reply that names one of the inviting user's rooms under the name of the room the invitation was
// for is refused on the reply's page before anything is asked of the passkey. The page says nobody was
// added and that the reply doesn't match the invitation the user made, naming the room the user approved,
// which the inviting machine gives and the page checks against the approval the reply carries. The same
// reply opened in a browser that remembers another user is for no invitation of that user's, and the
// page says so (D-499, making an invitation link takes the user's passkey, which signs the room the link
// invites to).
func TestChromeAReplyNamingAnotherOfTheUsersRoomsUnderASwappedNameIsRefusedBeforeTheTap(t *testing.T) {
	a, b, pa, pb, room := linkPair(t)
	other := foundAndSay(t, a, "ANOTHER ROOM")
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(other.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	b.use(t)
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	a.use(t)
	_, inviterDomain, _ := splitUserID(a.d.id.User)
	forged := mustParseLink(t, res.Reply)
	forged.Room = room.RoomID
	_, _, base := useTestRelay(t)
	l := listenRelay(base, a.d.id.private, true)
	t.Cleanup(func() { _ = l.Close() })
	go a.d.ServeReads(l.View())
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the inviting machine did not register with the relay")
	}
	site := newCloudPageSite(t, base)
	open := func(key *softPasskey, credential, user string, machines []string) *chromeBrowser {
		br := openChrome(t, site)
		br.importPasskey(key.key, credential, "inviter")
		br.open(linkURL(inviterDomain, forged))
		known, _ := json.Marshal(map[string]any{"user": user, "credential": credential, "machines": machines})
		if _, err := eval[any](br, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
			t.Fatal(err)
		}
		return br
	}
	refused := func(br *chromeBrowser, body string) {
		t.Helper()
		br.waitFor("the reply's page refusing the reply", `document.getElementById("ask").innerText === "Nobody was added" && [...document.querySelectorAll("#notes p")].some((p) => p.textContent === `+jsString(body)+`)`)
		if visible, _ := eval[bool](br, `document.getElementById("passkey").offsetParent !== null`); visible {
			t.Error("the refused reply's page offers the passkey's button")
		}
		if used, err := webauthnUses(br); err != nil || used != 0 {
			t.Errorf("the authenticator gave %d assertions for a refused reply, want none (%v)", used, err)
		}
	}
	fromLine := ""
	if n := chosenName(b.d.id); n != "" {
		fromLine = "It is from “" + n + "”. "
	}
	refused(open(pa, a.d.id.Passkey, a.d.id.User, []string{a.d.id.PeerID}),
		"This reply doesn’t match the invitation you made for “"+other.RoomName+"”. Make a new invitation from that room’s page and send it again. If this happens again, one of your machines may be in someone else’s hands: check your machines on your cogmer page.")
	refused(open(pb, b.d.id.Passkey, b.d.id.User, []string{b.d.id.PeerID}),
		"This reply answers an invitation to “"+other.RoomName+"” that your passkey did not make, so it adds nobody. "+fromLine+"Only whoever made that invitation can add them with it. If you meant to invite them yourself, make a new invitation from your room’s page and send it to them.")
	if a.d.members.IsGuest(room.RoomID, b.d.id.User) || a.d.members.IsGuest(other.RoomID, b.d.id.User) {
		t.Error("the forged reply put the colleague on a guest list")
	}
}
