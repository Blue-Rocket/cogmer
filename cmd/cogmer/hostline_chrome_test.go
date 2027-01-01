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

// Inviting a colleague the user knows shows, on the card over the room's page and on the signing page
// it leads to, the one line of where the colleague's machine runs, before the passkey's tap admits
// them: "Self-hosted" for a colleague whose passkey says their machine runs on a computer they control
// (D-506, a colleague is shown where a newcomer's machine runs before admitting them).
func TestChromeInvitingAKnownColleagueShowsWhereTheirMachineRuns(t *testing.T) {
	r := newPauseRig(t)
	rachel := newPasskeyUser(t, "rachel")
	box := stateKeyFrom("rachel/laptop")
	cust := signedTestCustody(t, rachel.key, NewCustody(rachel.id(t), box.id, "laptop", 1, CustodyControlled), box.priv)
	if err := r.d.members.StoreChain(Chain{Stamp: testStamp(t, rachel.id(t)), Custody: &cust}); err != nil {
		t.Fatal(err)
	}
	if err := r.d.members.Record(rachel.id(t), "Rachel", "a link"); err != nil {
		t.Fatal(err)
	}
	local := httptest.NewServer(r.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(r.room.RoomName))
	b.waitFor("the room's page", `!!document.getElementById('feed')`)

	sid := "s-host"
	if err := r.d.members.BindSession(sid, r.room.RoomID); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, inSession(t, sid), sid, userPrompt("u1", "typed", "please add Rachel to the room"), pendingCall("invite"))
	r.post("/act/ask", actRequest{Act: actInvite, RoomID: r.room.RoomID, Peer: rachel.id(t), Session: sid, Names: []string{"Rachel"}})
	b.waitFor("the card saying where Rachel's machine runs, above its answers",
		`(() => { const h = document.getElementById('actcard-host'), s = document.querySelector('.actcard .safe');
			return !!h && h.textContent === 'Host: Self-hosted' && !!(h.compareDocumentPosition(s) & Node.DOCUMENT_POSITION_FOLLOWING); })()`)
	b.click("the small Add", `//button[@class="go" and normalize-space()="Add"]`)
	b.waitFor("the signing page saying where Rachel's machine runs before the passkey",
		`location.hostname.startsWith('sign.') && document.body.innerText.includes('Letting a colleague in to a room') && document.body.innerText.includes('Host: Self-hosted')`)
}

// A reply whose records of where its sender's machine runs were taken out shows "Host unknown" first on
// its page, above the passkey's button, and never a place nothing confirms (D-506, a colleague is shown
// where a newcomer's machine runs before admitting them).
func TestChromeAReplyWithoutItsRecordsShowsHostUnknown(t *testing.T) {
	a, b, pa, _, room := linkPair(t)
	_, _, base := useTestRelay(t)
	l := listenRelay(base, a.d.id.private, true)
	t.Cleanup(func() { _ = l.Close() })
	go a.d.ServeReads(l.View())
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the inviting machine did not register with the relay")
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
	a.use(t)
	reply := mustParseLink(t, res.Reply)
	reply.Runs = nil
	_, inviterDomain, _ := splitUserID(a.d.id.User)
	altered := linkURL(inviterDomain, reply)

	br := openChrome(t, newCloudPageSite(t, base))
	br.importPasskey(pa.key, a.d.id.Passkey, "inviter")
	br.open(altered)
	known, _ := json.Marshal(map[string]any{"user": a.d.id.User, "credential": a.d.id.Passkey, "machines": []string{a.d.id.PeerID}})
	if _, err := eval[any](br, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	br.waitFor("the inviting machine asking whether to add Ben", `document.body.innerText.includes("You made this invitation for Ben")`)
	if shown, _ := eval[string](br, `(() => { const n = document.getElementById("host"), c = document.getElementById("confirm");
		return n && n === document.querySelector("#notes p") && (n.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING) ? n.textContent : ""; })()`); shown != "Host: "+hostUnknown {
		t.Errorf("the reply's page shows %q first above the passkey's button, want %q", shown, hostUnknown)
	}
}

// A colleague new to cogmer, whose browser knows no machine, is shown on the invitation's page before
// anything can accept it the line the page verified from the invitation's own records: "Self-hosted" for
// the inviting user's machine on a computer they control, and "Host unknown" for an invitation whose
// records were taken out (D-469, an invitation link says when the inviting user's machine is hosted, and
// the colleague is told before accepting; D-506, a colleague is shown where a newcomer's machine runs
// before admitting them).
func TestChromeAnInvitationsPageShowsTheLineItsRecordsVerifyBeforeAnyMachine(t *testing.T) {
	a, _, _, _, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p := mustParseLink(t, invitation)
	p.Runs = nil
	_, domain, _ := splitUserID(a.d.id.User)
	bare := linkURL(domain, p)
	site := newCloudPageSite(t, "ws://127.0.0.1:1")
	for _, c := range []struct{ link, want string }{{invitation, hostSelf}, {bare, hostUnknown}} {
		br := openChrome(t, site)
		br.open(c.link)
		br.waitFor("the invitation's page showing where the inviting user's machine runs",
			`(() => { const n = document.getElementById("host"); return !!n && n === document.querySelector("#notes p") && n.textContent === `+jsString("Host: "+c.want)+`; })()`)
	}
}
