package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// approveCard approves the card id with the user's passkey p, as the user does on their page, and
// gives what the page then shows.
func approveCard(t *testing.T, m *machine, p *softPasskey, id string) actResult {
	t.Helper()
	var page passkeyPage
	m.local(t, "/act/approve", map[string]string{"id": id}, &page)
	if page.Status != "sign" {
		t.Fatalf("approving the card did not lead to the passkey: %+v", page)
	}
	var done actResult
	m.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &done)
	return done
}

// noCards fails the test when any card waits on the machine's page.
func noCards(t *testing.T, m *machine) {
	t.Helper()
	var cards struct{ Acts []actCard }
	m.local(t, "/act/list", struct{}{}, &cards)
	if len(cards.Acts) != 0 {
		t.Fatalf("a click put a card on the page: %+v", cards.Acts)
	}
}

// onlyCard is the one card waiting on the machine's page.
func onlyCard(t *testing.T, m *machine) actCard {
	t.Helper()
	var cards struct{ Acts []actCard }
	m.local(t, "/act/list", struct{}{}, &cards)
	if len(cards.Acts) != 1 {
		t.Fatalf("the page holds %d cards, want 1: %+v", len(cards.Acts), cards.Acts)
	}
	return cards.Acts[0]
}

// A click on the computer's own page that names a colleague names nobody, since any program on the
// computer can make the page's request: it goes straight to the signing page, puts no card on the page,
// and the user's passkey gives the name (D-479, an act that starts or widens the user's own sharing, or
// changes a name they give, completes only when their own message in its turn names it).
func TestNamingAColleagueFromTheComputersPageWaitsForThePasskey(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	rachel := newSoftPasskey(t).ID(t)
	if err := m.d.members.RecordGiven(m.d.id, rachel, "", "a link"); err != nil {
		t.Fatal(err)
	}
	var res map[string]string
	m.local(t, "/names/name", namesRequest{Peer: rachel, Name: "Bob"}, &res)
	if res["signUrl"] == "" || m.d.members.Label(rachel) != "" {
		t.Fatalf("the click named the colleague, or gave no signing page: %+v, label %q", res, m.d.members.Label(rachel))
	}
	var cards struct{ Acts []actCard }
	m.local(t, "/act/list", struct{}{}, &cards)
	if len(cards.Acts) != 0 {
		t.Fatalf("the click put a card on the page: %+v", cards.Acts)
	}
	var rec ActApproval
	if err := json.Unmarshal(recordOfSignURL(t, res["signUrl"]), &rec); err != nil || !rec.FromPage || rec.Act != actRename {
		t.Fatalf("the signing page would be asked to approve %+v (%v), want the naming marked as a page's click", rec, err)
	}
	var done actResult
	m.local(t, "/identity/passkey/signed", signedFromURL(t, p, res["signUrl"]), &done)
	if done.Status != "act" || m.d.members.Label(rachel) != "Bob" {
		t.Fatalf("the passkey's approval did not name the colleague: %+v, label %q", done, m.d.members.Label(rachel))
	}
}

// Every invitation link is made by the user's passkey (D-499, making an invitation link takes the
// user's passkey, which signs the room the link invites to). A click on the computer's own page makes
// none until the user's passkey approves the card it puts there, and that tap gives the link. A
// command's request whose turn's message asked for it is given the signing page's address, with the
// invitation's record and no warning, and the tap there makes the link, once for each message (D-479,
// an act that starts or widens the user's own sharing, or changes a name they give, completes only when
// their own message in its turn names it). A command no message asked for makes nothing, and the card
// it puts on the page makes the link with the same tap that approves it, with nothing for the command
// to take.
func TestAnInvitationLinkFromTheComputersOwnAddressNeedsThePasskey(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	room, err := m.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	waiting := func() int { made, _ := m.d.linksWaiting(time.Now()); return len(made) }

	var res linkInviteResponse
	m.local(t, "/link/invite", linkInviteRequest{Room: room.RoomID, Name: "Ben"}, &res)
	if res.SignURL == "" || waiting() != 0 {
		t.Fatalf("the page's click made a link, or gave no signing page: %+v, %d waiting", res, waiting())
	}
	var done actResult
	m.local(t, "/identity/passkey/signed", signedFromURL(t, p, res.SignURL), &done)
	if !isLinkArg(done.Link, linkKindInvitation) || waiting() != 1 || mustParseLink(t, done.Link).approvedBy(m.d.id.User) != nil {
		t.Fatalf("the passkey's approval did not make the link: %+v, %d waiting", done, waiting())
	}

	sid := "s-link"
	config := inSession(t, sid)
	if err := m.d.members.BindSession(sid, room.RoomID); err != nil {
		t.Fatal(err)
	}
	ask := func() linkInviteResponse {
		var out linkInviteResponse
		m.local(t, "/link/invite", linkInviteRequest{Room: room.RoomID, Name: "Cal", Session: sid, Names: []string{"Cal"}}, &out)
		return out
	}
	writeTranscript(t, config, sid, userPrompt("u1", "typed", "what is the weather"), pendingCall("invite"))
	if out := ask(); out.SignURL != "" || out.Error == "" {
		t.Fatalf("a command whose turn's message did not ask got %+v", out)
	}
	writeTranscript(t, config, sid, userPrompt("u2", "typed", "please invite Cal to the room"), pendingCall("invite"))
	if out := ask(); out.SignURL != "" {
		t.Fatalf("a request the command's own check had not spent the message for got %+v", out)
	}
	// The command's own check spends the message before it asks, and the message asks the passkey for
	// one link.
	if _, err := m.d.members.spendMessage(sid, userMessage{ID: "claude:u2"}, actInvite); err != nil {
		t.Fatal(err)
	}
	// The invitation is listed on the room's page as soon as its record goes to the signing page, so that
	// one made from a session can be cancelled there whether or not the user comes back.
	out := ask()
	if out.SignURL == "" || waiting() != 2 {
		t.Fatalf("a command whose turn's message asked got %+v, %d waiting", out, waiting())
	}
	var rec LinkInvite
	if err := json.Unmarshal(recordOfSignURL(t, out.SignURL), &rec); err != nil || rec.Unasked || rec.FromPage || !rec.ByWords || rec.Label != "Cal" || rec.Room != room.RoomID {
		t.Fatalf("the request's record is %+v (%v), want Cal's invitation to the room, asked in the user's words", rec, err)
	}
	if again := ask(); again.SignURL != "" {
		t.Fatalf("one message asked for a second link: %+v", again)
	}
	var typed actResult
	m.local(t, "/identity/passkey/signed", signedFromURL(t, p, out.SignURL), &typed)
	if !isLinkArg(typed.Link, linkKindInvitation) || waiting() != 2 {
		t.Fatalf("the passkey's tap on the typed request gave %+v, %d waiting", typed, waiting())
	}
	if got := m.local(t, "/identity/passkey/signed", signedFromURL(t, p, out.SignURL), nil); !strings.Contains(got, "Nothing here was waiting") || waiting() != 2 {
		t.Fatalf("the same tap handed back again was answered %s, %d waiting", got, waiting())
	}

	// A command no message asked for puts a card, whose approval makes the link at the tap, with the
	// warning on the record, and leaves nothing for the command to take.
	writeTranscript(t, config, sid, userPrompt("u3", "typed", "what is the weather"), pendingCall("invite"))
	var card struct{ ID string }
	m.local(t, "/act/ask", actRequest{Act: actInvite, Session: sid, RoomID: room.RoomID, Operand: "Dee", Names: []string{"Dee"}}, &card)
	var page passkeyPage
	m.local(t, "/act/approve", map[string]string{"id": card.ID}, &page)
	raw, _ := json.Marshal(page.Record)
	var unasked LinkInvite
	if err := json.Unmarshal(raw, &unasked); err != nil || unasked.Scheme != linkInviteScheme || !unasked.Unasked || unasked.Label != "Dee" {
		t.Fatalf("the card leads the passkey to %s (%v), want Dee's invitation marked as not asked for", raw, err)
	}
	var unaskedDone actResult
	m.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &unaskedDone)
	if !isLinkArg(unaskedDone.Link, linkKindInvitation) || waiting() != 3 {
		t.Fatalf("approving the card gave %+v, %d waiting", unaskedDone, waiting())
	}
	var took struct{ Approved bool }
	m.local(t, "/act/take", actRequest{Act: actInvite, Session: sid, RoomID: room.RoomID, Operand: "Dee"}, &took)
	if took.Approved {
		t.Fatal("the command took an approval the card's tap had carried out already")
	}
}

// A card is put calmly only when the daemon itself reads, in the host's record of the command's turn,
// a message of the user's that asks for the act and names what it names. A request that says the user
// asked is put as the alarm, so that a request the user never made cannot borrow the calm wording
// (D-482, a request the user's message did not make is put to the user as a question whose safe
// answer is the easier one).
func TestACardIsCalmOnlyWhenTheDaemonReadsTheUsersMessageAskingForTheAct(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	room, err := m.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sam, bob := newSoftPasskey(t).ID(t), newSoftPasskey(t).ID(t)
	for who, name := range map[string]string{sam: "Sam", bob: "Bob"} {
		if err := m.d.members.Record(who, name, "a test"); err != nil {
			t.Fatal(err)
		}
	}
	sid := "s-card"
	config := inSession(t, sid)
	if err := m.d.members.BindSession(sid, room.RoomID); err != nil {
		t.Fatal(err)
	}
	other, err := m.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(req actRequest) actCard {
		t.Helper()
		m.local(t, "/act/ask", req, nil)
		c := onlyCard(t, m)
		m.local(t, "/act/dismiss", map[string]string{"id": c.ID}, nil)
		return c
	}

	if c := ask(actRequest{Act: actInvite, RoomID: room.RoomID, Peer: sam, Asked: true}); c.Asked || c.Safe != "No" {
		t.Errorf("a request that only said the user asked was put calmly: %+v", c)
	}
	writeTranscript(t, config, sid, userPrompt("u1", "typed", "please add Bob"), pendingCall("invite"))
	if c := ask(actRequest{Act: actInvite, RoomID: room.RoomID, Peer: sam, Session: sid, Names: []string{"Bob"}}); c.Asked {
		t.Errorf("a name that is not the colleague's had the card put calmly: %+v", c)
	}
	writeTranscript(t, config, sid, userPrompt("u2", "typed", "please add Sam"), endOfTurn(), pendingCall("invite"))
	if c := ask(actRequest{Act: actInvite, RoomID: room.RoomID, Peer: sam, Session: sid, Names: []string{"Sam"}}); c.Asked {
		t.Errorf("a message from a turn that ended had the card put calmly: %+v", c)
	}
	writeTranscript(t, config, sid, userPrompt("u3", "typed", "please add Sam"), pendingCall("invite"))
	if c := ask(actRequest{Act: actInvite, RoomID: room.RoomID, Peer: sam, Session: sid, Names: []string{"Sam"}}); !c.Asked || c.Safe != "Not now" {
		t.Errorf("a card the user's message asked for was not put calmly: %+v", c)
	}
	if c := ask(actRequest{Act: actInvite, RoomID: other.RoomID, Peer: sam, Session: sid, Names: []string{"Sam"}}); c.Asked {
		t.Errorf("a room other than the session's had the card put calmly: %+v", c)
	}
	// A message that completed another act asks for no further one.
	if _, err := m.d.members.spendMessage(sid, userMessage{ID: "claude:u3"}, actRename); err != nil {
		t.Fatal(err)
	}
	if c := ask(actRequest{Act: actInvite, RoomID: room.RoomID, Peer: sam, Session: sid, Names: []string{"Sam"}}); c.Asked {
		t.Errorf("a message already used for another act had the card put calmly: %+v", c)
	}
}

// A click on the computer's own page that acknowledges a newcomer to an enclave sends them nothing:
// it goes straight to the signing page, and only the user's passkey releases the turns held from them (D-478, an act
// that changes who may read a room or whom the user knows completes only on the user's passkey or a
// colleague's own act).
func TestAcknowledgingANewcomerFromTheComputersPageWaitsForThePasskey(t *testing.T) {
	ana, ben, cal := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben"), newPasskeyTestUser(t, "cal")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desk"))
	c := newUserPeer(t, room.RoomID, room.RoomName, cal.machine(t, "desk"))
	introduceUsers(t, a, b, room.RoomID)
	introduceUsers(t, a, c, room.RoomID)
	introduceUsers(t, b, c, room.RoomID)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if err := a.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if got := b.d.members.Pending(room.RoomID); len(got) != 1 || got[0] != cal.id {
		t.Fatalf("ben's machine holds %v to acknowledge", got)
	}
	bm := &machine{d: b.d}
	var page passkeyPage
	bm.local(t, "/room/ack", map[string]string{"roomId": room.RoomID, "user": cal.id}, &page)
	if page.Status != "sign" || len(b.d.members.Pending(room.RoomID)) != 1 {
		t.Fatalf("the click acknowledged the newcomer, or did not go to the passkey: %+v", page)
	}
	// The click goes straight to the signing page, which is told a click asked, and puts no card here.
	noCards(t, bm)
	raw, _ := json.Marshal(page.Record)
	var rec ActApproval
	if json.Unmarshal(raw, &rec) != nil || !rec.FromPage || rec.Act != actAck {
		t.Fatalf("the signing page is not told that a click asked: %s", raw)
	}
	var none passkeyPage
	bm.local(t, "/room/ack", map[string]string{"roomId": room.RoomID, "user": ana.id}, &none)
	if none.Error == "" || none.Status == "sign" {
		t.Fatalf("a guest who is no newcomer got %+v", none)
	}
	var done actResult
	bm.local(t, "/identity/passkey/signed", signedBy(t, ben.passkey.key, "Y3JlZA", page), &done)
	if done.Status != "act" {
		t.Fatalf("the passkey's approval was answered %+v", done)
	}
	if got := b.d.members.Pending(room.RoomID); len(got) != 0 {
		t.Fatalf("the approved acknowledgment left %v to acknowledge", got)
	}
}

// A command a Claude Code user typed counts for the daemon's reading of the user's message only in
// the turn that command began: the next prompt or the turn's end forgets it, taken or not (D-479).
func TestATypedCommandCountsOnlyInTheTurnItBegan(t *testing.T) {
	m := newMachine(t)
	d := m.d
	sid := "s-typed"
	d.noteTyped(sid, "p1", "/cogmer:room-invite Bob", typedCommand{name: "room-invite", args: []string{"Bob"}})
	if res := d.takeTyped(typedRequest{Session: sid, Act: actInvite, Names: []string{"Bob"}}); res["typed"] != true {
		t.Fatalf("the command could not take what the user typed: %v", res)
	}
	if _, err := d.typedFor(sid, actInvite, []string{"Bob"}); err != nil {
		t.Fatalf("the daemon lost the typed command within its turn: %v", err)
	}
	d.forgetTyped(sid)
	if _, err := d.typedFor(sid, actInvite, []string{"Bob"}); err == nil {
		t.Fatal("a typed command counted after its turn was over")
	}
}

// The signing page signs an act's approval only for an act it knows, so every act a card can put to
// the passkey is one it knows: a card it does not know could never be approved (D-478).
func TestTheSigningPageKnowsEveryActACardPutsToThePasskey(t *testing.T) {
	b, err := os.ReadFile("../../web/sign/record.js")
	if err != nil {
		t.Fatal(err)
	}
	acts := []string{actAck}
	for act := range actCommands {
		if act != actLink {
			acts = append(acts, act)
		}
	}
	for _, act := range acts {
		if !regexp.MustCompile(`(?m)^\s+"?` + regexp.QuoteMeta(act) + `"?: "`).Match(b) {
			t.Errorf("the signing page's acts do not include %q, so its card could never be approved", act)
		}
	}
}

// Removing a guest from the room's page removes nobody until the user's passkey approves the removal,
// and the signing page is told that a click, not a message the user typed, asked for it
// (D-478, an act that changes who may read a room or whom the user knows completes only on the user's
// passkey or a colleague's own act).
func TestRemovingAGuestFromTheRoomsPageWaitsForThePasskey(t *testing.T) {
	ana, ben := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben")
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	am := &machine{d: a.d}
	admitted := func() bool {
		g := a.d.guestList(room.RoomID)
		return g != nil && g.Admitted[ben.id]
	}
	var guests guestChangeResponse
	am.local(t, "/room/guests", guestChangeRequest{Op: "revoke", RoomID: room.RoomID, User: ben.id}, &guests)
	if guests.Error == "" || !admitted() {
		t.Fatal("the local guest route removed a guest with no passkey")
	}
	for _, who := range []string{ana.id, newPasskeyTestUser(t, "cal").id} {
		var refused passkeyPage
		am.local(t, "/room/revoke", map[string]string{"roomId": room.RoomID, "user": who}, &refused)
		if refused.Error == "" || refused.Status == "sign" {
			t.Fatalf("removing someone who is not another guest was answered %+v", refused)
		}
	}
	var page passkeyPage
	am.local(t, "/room/revoke", map[string]string{"roomId": room.RoomID, "user": ben.id}, &page)
	if page.Status != "sign" || page.SignURL == "" || !admitted() {
		t.Fatalf("the click removed the guest, or did not go to the passkey: %+v", page)
	}
	noCards(t, am)
	raw, _ := json.Marshal(page.Record)
	var rec ActApproval
	if json.Unmarshal(raw, &rec) != nil || !rec.FromPage || rec.Act != actRevoke || rec.Subject != ben.id {
		t.Fatalf("the signing page would be asked to approve %s", raw)
	}
	var done actResult
	am.local(t, "/identity/passkey/signed", signedBy(t, ana.passkey.key, "Y3JlZA", page), &done)
	if done.Status != "act" || admitted() {
		t.Fatalf("the passkey's approval did not remove the guest: %+v", done)
	}
}

// The approval the passkey signs carries when the user approved, and the act waiting checks the
// record it made then, so a passkey that answers seconds after the approval was asked for completes
// the act (D-498, a colleague is verified on the user's lists while a verification the passkey
// confirmed stands that no forgetting undoes).
func TestAnApprovalSignedSecondsAfterItWasAskedForCompletesTheAct(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	rachel := newSoftPasskey(t).ID(t)
	if err := m.d.members.RecordGiven(m.d.id, rachel, "", "a link"); err != nil {
		t.Fatal(err)
	}
	var res map[string]string
	m.local(t, "/names/name", namesRequest{Peer: rachel, Name: "Bob"}, &res)
	if res["signUrl"] == "" {
		t.Fatalf("the click did not lead to the passkey: %+v", res)
	}
	time.Sleep(1100 * time.Millisecond)
	var done actResult
	m.local(t, "/identity/passkey/signed", signedFromURL(t, p, res["signUrl"]), &done)
	if done.Status != "act" || m.d.members.Label(rachel) != "Bob" {
		t.Fatalf("a passkey answering after a second did not complete the act: %+v", done)
	}
}

// A name the room's page is asked to make a link for that the user already calls a colleague by, who is
// not in the room, makes no link: the page is given the colleague's key, and inviting them from the page
// admits nobody until the user's passkey approves it, on a computer's page as on a hosted page, so that a
// user whose only machine is hosted can let in a colleague they already know (D-478, an act that changes
// who may read a room or whom the user knows completes only on the user's passkey or a colleague's own
// act; D-452, the hosted machine's page offers what the pages of a user's own computer offer).
func TestInvitingAKnownColleagueFromTheRoomsPageWaitsForThePasskey(t *testing.T) {
	ana, ben := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben")
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	if err := a.d.members.Allow(ben.id, "Ben"); err != nil {
		t.Fatal(err)
	}
	am := &machine{d: a.d}
	admitted := func() bool {
		g := a.d.guestList(room.RoomID)
		return g != nil && g.Admitted[ben.id]
	}
	var link linkInviteResponse
	am.local(t, "/link/invite", linkInviteRequest{Room: room.RoomID, Name: "Ben"}, &link)
	if link.Known != ben.id || link.SignURL != "" {
		t.Fatalf("a link asked for a known colleague's name was answered %+v", link)
	}
	for _, who := range []string{ana.id, newPasskeyTestUser(t, "cal").id} {
		var refused passkeyPage
		am.local(t, "/room/invite", map[string]string{"roomId": room.RoomID, "user": who}, &refused)
		if refused.Error == "" || refused.Status == "sign" {
			t.Fatalf("inviting someone who is not a known colleague was answered %+v", refused)
		}
	}
	var page passkeyPage
	am.local(t, "/room/invite", map[string]string{"roomId": room.RoomID, "user": ben.id}, &page)
	if page.Status != "sign" || page.SignURL == "" || admitted() {
		t.Fatalf("the click admitted the colleague, or did not go to the passkey: %+v", page)
	}
	noCards(t, am)
	raw, _ := json.Marshal(page.Record)
	var rec ActApproval
	if json.Unmarshal(raw, &rec) != nil || !rec.FromPage || rec.Act != actInvite || rec.Subject != ben.id {
		t.Fatalf("the signing page would be asked to approve %s", raw)
	}
	var done actResult
	am.local(t, "/identity/passkey/signed", signedBy(t, ana.passkey.key, "Y3JlZA", page), &done)
	if done.Status != "act" || !admitted() {
		t.Fatalf("the passkey's approval did not admit the colleague: %+v", done)
	}
	var again passkeyPage
	am.local(t, "/room/invite", map[string]string{"roomId": room.RoomID, "user": ben.id}, &again)
	if !strings.Contains(again.Error, "already") {
		t.Errorf("inviting a colleague in the room again was answered %+v", again)
	}
	// The hosted page reaches the same route over its session.
	if _, pattern := a.d.hostedMux().(*http.ServeMux).Handler(httptest.NewRequest(http.MethodPost, "/room/invite", nil)); pattern != "/room/invite" {
		t.Errorf("the hosted page's routes give /room/invite to %q", pattern)
	}
}
