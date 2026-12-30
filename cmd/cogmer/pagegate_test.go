package main

import (
	"encoding/json"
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
// computer can make the page's request: the name waits as a card, and the user's passkey gives it
// (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes
// only when their own message in its turn names it).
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
	if res["card"] == "" || m.d.members.Label(rachel) != "" {
		t.Fatalf("the click named the colleague, or made no card: %+v, label %q", res, m.d.members.Label(rachel))
	}
	c := onlyCard(t, m)
	if c.Heading != "Call "+PeerName(rachel)+" "+quotedName("Bob")+"?" || c.Safe != "Not now" || !strings.Contains(c.Unasked, "a program running on it") {
		t.Fatalf("the card reads %+v", c)
	}
	done := approveCard(t, m, p, res["card"])
	if done.Status != "act" || m.d.members.Label(rachel) != "Bob" {
		t.Fatalf("the passkey's approval did not name the colleague: %+v, label %q", done, m.d.members.Label(rachel))
	}
}

// A click on the computer's own page that makes an invitation link makes none until the user's
// passkey approves it, and then gives the link (D-479). A command's request makes one only when the
// user's message in the command's turn asks for it, or the user's passkey approved it and the command
// took that approval, once.
func TestAnInvitationLinkFromTheComputersOwnAddressNeedsTheMessageOrThePasskey(t *testing.T) {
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
	if res.Card == "" || res.URL != "" || waiting() != 0 {
		t.Fatalf("the page's click made a link, or no card: %+v, %d waiting", res, waiting())
	}
	done := approveCard(t, m, p, res.Card)
	if !isLinkArg(done.Link, linkKindInvitation) || waiting() != 1 {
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
	if out := ask(); out.URL != "" || out.Error == "" {
		t.Fatalf("a command whose turn's message did not ask got %+v", out)
	}
	writeTranscript(t, config, sid, userPrompt("u2", "typed", "please invite Cal to the room"), pendingCall("invite"))
	if out := ask(); out.URL != "" {
		t.Fatalf("a request the command's own check had not spent the message for got %+v", out)
	}
	// The command's own check spends the message before it asks, and the message makes one link.
	if _, err := m.d.members.spendMessage(sid, userMessage{ID: "claude:u2"}, actInvite); err != nil {
		t.Fatal(err)
	}
	if out := ask(); !isLinkArg(out.URL, linkKindInvitation) {
		t.Fatalf("a command whose turn's message asked got %+v", out)
	}
	if out := ask(); out.URL != "" {
		t.Fatalf("one message made a second link: %+v", out)
	}

	// An approval the passkey gave and the command took makes one link, once.
	writeTranscript(t, config, sid, userPrompt("u3", "typed", "what is the weather"), pendingCall("invite"))
	var card struct{ ID string }
	m.local(t, "/act/ask", actRequest{Act: actInvite, Session: sid, RoomID: room.RoomID, Operand: "Cal", Names: []string{"Cal"}}, &card)
	if done := approveCard(t, m, p, card.ID); done.Status != "act" {
		t.Fatalf("approving the refused act: %+v", done)
	}
	var took struct{ Approved bool }
	m.local(t, "/act/take", actRequest{Act: actInvite, Session: sid, RoomID: room.RoomID, Operand: "Cal"}, &took)
	if !took.Approved {
		t.Fatal("the command could not take the approval")
	}
	if out := ask(); !isLinkArg(out.URL, linkKindInvitation) {
		t.Fatalf("a command that took the passkey's approval got %+v", out)
	}
	if out := ask(); out.URL != "" {
		t.Fatalf("one approval made a second link: %+v", out)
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
// it waits as a card, and only the user's passkey releases the turns held from them (D-478, an act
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
	// The click is not a message the user typed, so the card and the signing page say that the page,
	// or a program that can make its requests, asked.
	card := onlyCard(t, bm)
	if !strings.HasPrefix(card.Heading, "Share your turns in "+room.RoomName+" with ") || card.Safe != "Not now" ||
		!strings.Contains(card.Unasked, "a program running on it") {
		t.Fatalf("the card reads %+v", card)
	}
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
		if !regexp.MustCompile(`(?m)^\s+` + regexp.QuoteMeta(act) + `: "`).Match(b) {
			t.Errorf("the signing page's acts do not include %q, so its card could never be approved", act)
		}
	}
}

// Removing a guest from the room's page removes nobody until the user's passkey approves the removal,
// and the card and the signing page say that a click, not a message the user typed, asked for it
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
	card := onlyCard(t, am)
	if card.Act != actRevoke || !strings.Contains(card.Unasked, "a program running on it") {
		t.Fatalf("the card reads %+v", card)
	}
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
	var page passkeyPage
	m.local(t, "/act/approve", map[string]string{"id": res["card"]}, &page)
	if page.Status != "sign" {
		t.Fatalf("approving the card did not lead to the passkey: %+v", page)
	}
	time.Sleep(1100 * time.Millisecond)
	var done actResult
	m.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &done)
	if done.Status != "act" || m.d.members.Label(rachel) != "Bob" {
		t.Fatalf("a passkey answering after a second did not complete the act: %+v", done)
	}
}
