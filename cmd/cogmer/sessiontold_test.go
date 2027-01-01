package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A session is told at its next prompt what its user changed about its room outside it, and what
// it is told never reaches the room (D-467, a session is told at its next prompt what its user
// changed about its room outside it). A paused session is told so at every prompt (D-462, pausing
// makes a session's turns private while the session goes on receiving its room).

// hookPost sends a hook's request to a daemon's local routes and returns the answer.
func hookPost(t *testing.T, d *Daemon, endpoint string, payload any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	req.Header.Set(localGuardHeader, localGuardValue)
	proveTestRequestIn(d.homeDirectory(), req)
	w := httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", endpoint, w.Code, w.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

// transcriptTurn is a session's transcript holding one turn: the prompt as the user typed it, the
// context the prompt hook gave it, as Claude Code records it, and the answer.
func transcriptTurn(t *testing.T, prompt, context, answer string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(userLine(prompt)+attachmentLine(context)+assistantLine(answer)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A paused session's every prompt is told that it is paused, that nothing it does is sent and how
// to resume; a pause or a resume made on the room's page is told once at the next prompt; a session
// that shares and that nobody changed is told nothing; and none of it reaches the room, not even
// in a turn the session shares just after.
func TestASessionIsToldItIsPausedAndOfAChangeOnThePageAndNoneOfItReachesTheRoom(t *testing.T) {
	r := newPauseRig(t)
	handle := r.ownSession().Handle
	const paused = "is paused: nothing it does is being sent to the room"
	const pausedOnPage = "was paused on the room's page since your user's last message"
	const resumedOnPage = "was resumed on the room's page since your user's last message"

	if got := r.prompt("p0", "an ordinary prompt"); strings.Contains(got, "<cogmer-notice>") {
		t.Fatalf("a session that shares, and that nobody changed, was told:\n%s", got)
	}

	if code, body := r.sharingClick("/room/session/pause", r.room.RoomID, handle, true, ""); code != http.StatusOK {
		t.Fatalf("the page's pause was answered %d %s", code, body)
	}
	first := r.prompt("p1", "PRIVATE ONE")
	if !strings.Contains(first, paused) || !strings.Contains(first, pausedOnPage) || !strings.Contains(first, "/cogmer:room-resume") ||
		!strings.Contains(first, "nothing it does is being sent to the room") {
		t.Fatalf("the first prompt after a pause on the page was told:\n%s", first)
	}
	second := r.prompt("p2", "PRIVATE TWO")
	if !strings.Contains(second, paused) || strings.Contains(second, pausedOnPage) {
		t.Fatalf("the second paused prompt was told:\n%s", second)
	}

	// A pause typed in the session is told as a pause, and not as a change on the page.
	if _, err := r.d.members.ResumeSession("mine"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	if got := r.prompt("p3", "PRIVATE THREE"); !strings.Contains(got, paused) || strings.Contains(got, pausedOnPage) {
		t.Fatalf("a prompt after a pause typed in the session was told:\n%s", got)
	}

	r.resumeOnPage(handle)
	resumed := r.prompt("p4", "SHARED AFTER THE PAGE RESUMED")
	if !strings.Contains(resumed, resumedOnPage) || strings.Contains(resumed, paused) {
		t.Fatalf("the first prompt after a resume on the page was told:\n%s", resumed)
	}
	// Its turn is shared, with the transcript holding what the hook gave it, and the room receives
	// the prompt the user typed and the assistant's answer, and none of cogmer's words.
	hookPost(t, r.d, "/hook/stop", stopReq{Host: "claude", SessionID: "mine", PromptID: "p4",
		TranscriptPath:       transcriptTurn(t, "SHARED AFTER THE PAGE RESUMED", resumed, "THE SHARED ANSWER"),
		LastAssistantMessage: "THE SHARED ANSWER"})
	if !r.sent("SHARED AFTER THE PAGE RESUMED") || !r.sent("THE SHARED ANSWER") {
		t.Fatal("the turn after the resume was not shared")
	}
	for _, words := range []string{"cogmer-notice", "on the room's page", paused, "PRIVATE"} {
		if r.sent(words) {
			t.Errorf("the room received %q", words)
		}
	}
	if got := r.prompt("p5", "another ordinary prompt"); strings.Contains(got, "<cogmer-notice>") {
		t.Errorf("a prompt after the change was told was told again:\n%s", got)
	}

	// A pause and a resume on the page before the next prompt change nothing the session knew.
	r.sharingClick("/room/session/pause", r.room.RoomID, handle, true, "")
	r.resumeOnPage(handle)
	if got := r.prompt("p6", "and another"); strings.Contains(got, "<cogmer-notice>") {
		t.Errorf("a pause undone on the page before the next prompt was told:\n%s", got)
	}
}

// A session of the inviting user's in the room is told once, at its next prompt, that the user let a
// colleague in and that no session of theirs has taken part yet, and once more when the first turn
// of the colleague's reaches it; a session of the colleague's is told nothing of the invitation; and
// the notice reaches no room.
func TestASessionIsToldOnceThatItsUserLetAColleagueInAndOnceWhenTheyTakePart(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	introduceUsers(t, a, b, room.RoomID)
	if err := a.d.members.BindSession("mine", room.RoomID); err != nil {
		t.Fatal(err)
	}
	prompt := func(d *Daemon, session, id string) string {
		t.Helper()
		got, _ := hookPost(t, d, "/hook/prompt", promptReq{Host: "claude", SessionID: session, PromptID: id, Prompt: "prompt " + id, CWD: "/tmp"})["context"].(string)
		return got
	}
	stop := func(id, context string) {
		t.Helper()
		hookPost(t, a.d, "/hook/stop", stopReq{Host: "claude", SessionID: "mine", PromptID: id,
			TranscriptPath: transcriptTurn(t, "prompt "+id, context, "answer "+id), LastAssistantMessage: "answer " + id})
	}
	// A name the user gave is a quotation in a notice (D-475, a name in cogmer's own words to a model is
	// written as a quotation).
	name := a.d.members.noticeText(ben.id)
	letIn := "Your user let " + name + " in to this session's room at "
	noneYet := "No session of " + name + "'s has taken part in the room yet"
	// The user's machine cannot tell which way the colleague will join, so the notice names both and
	// never that the colleague must send a command (D-466).
	eitherWay := "joins once they send a message in the session where they pasted the invitation's join command, or once they send the room's join command in a session"
	takesPart := "A session of " + name + "'s now takes part in this session's room"

	if got := prompt(a.d, "mine", "p0"); strings.Contains(got, "<cogmer-notice>") {
		t.Fatalf("a session in a room nobody was let in to was told:\n%s", got)
	}
	stop("p0", "")

	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	told := prompt(a.d, "mine", "p1")
	if !strings.Contains(told, letIn) || !strings.Contains(told, noneYet) || !strings.Contains(told, eitherWay) || strings.Count(told, letIn) != 1 {
		t.Fatalf("the first prompt after the user let a colleague in was told:\n%s", told)
	}
	// Until the transcript shows the notice, it is told again, as a colleague's turn is offered again.
	if again := prompt(a.d, "mine", "p2"); !strings.Contains(again, letIn) {
		t.Fatalf("a notice the transcript has not shown was not told again:\n%s", again)
	} else {
		stop("p2", again)
	}
	if got := prompt(a.d, "mine", "p3"); strings.Contains(got, letIn) {
		t.Fatalf("a notice the transcript showed was told again:\n%s", got)
	} else {
		stop("p3", got)
	}

	// The colleague's machine holds the invitation, and its session is told nothing of it.
	pull(t, b, a)
	if err := b.d.members.BindSession("bens", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if got := prompt(b.d, "bens", "b1"); strings.Contains(got, "let ") {
		t.Errorf("a session of the colleague's was told of the invitation:\n%s", got)
	}

	pull(t, a, b)
	first := prompt(a.d, "mine", "p4")
	if !strings.Contains(first, takesPart) || !strings.Contains(first, "prompt b1") || strings.Contains(first, letIn) {
		t.Fatalf("the prompt given the colleague's first turn was told:\n%s", first)
	}
	stop("p4", first)
	b.say(t, room.RoomID, "bens", EventUserPrompt, "ben's second turn")
	pull(t, a, b)
	if got := prompt(a.d, "mine", "p5"); strings.Contains(got, takesPart) || !strings.Contains(got, "ben's second turn") {
		t.Errorf("the prompt given the colleague's second turn was told:\n%s", got)
	}

	for _, e := range heldEvents(t, a, room.RoomID) {
		if strings.Contains(e.Content, "cogmer-notice") || strings.Contains(e.Content, "let "+name) {
			t.Errorf("the room holds cogmer's words in a %s: %q", e.EventType, e.Content)
		}
	}
}

// A session of the inviting user's is told, of a colleague whose reply said their machine is hosted,
// that a session of theirs joins from their hosted machine's page first, so that the user's assistant
// never gives a hosted colleague a command to paste as their first step (D-465, a reply link says when
// the replier's machine is hosted, and the inviting user is told before admitting them).
func TestASessionIsToldTheHostedWayInForAColleagueWhoseReplySaidTheirMachineIsHosted(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	introduceUsers(t, a, b, room.RoomID)
	if err := a.d.members.BindSession("mine", room.RoomID); err != nil {
		t.Fatal(err)
	}
	_, domain, _ := splitUserID(ben.id)
	if err := a.d.writeLinkFile(linkHostsFile, map[string]linkHost{ben.id: {HostedBy: domain}}); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	got, _ := hookPost(t, a.d, "/hook/prompt", promptReq{Host: "claude", SessionID: "mine", PromptID: "p1", Prompt: "prompt p1", CWD: "/tmp"})["context"].(string)
	name := a.d.members.noticeText(ben.id)
	hosted := name + "'s machine is hosted, so a session of theirs joins once they open the room on their hosted machine's page and press its button"
	if !strings.Contains(got, hosted) || strings.Index(got, hosted) > strings.Index(got, "pasted the invitation's join command") {
		t.Errorf("the prompt after the user let in a hosted colleague was told:\n%s\nwant the hosted machine's page first: %q", got, hosted)
	}
}

// A session that joined the room after the user let a colleague in is not told of it.
func TestASessionThatJoinedAfterTheColleagueWasLetInIsNotToldOfIt(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	introduceUsers(t, a, b, room.RoomID)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	// The session's joining is put a second after the invitation, as joining later than it records.
	evs := heldEvents(t, a, room.RoomID)
	invited, err := time.Parse(time.RFC3339Nano, evs[len(evs)-1].Timestamp)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.BindSession("late", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.members.db.Exec(`UPDATE session_rooms SET joined_at = ? WHERE session_id = 'late'`,
		invited.Add(time.Second).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	got, _ := hookPost(t, a.d, "/hook/prompt", promptReq{Host: "claude", SessionID: "late", PromptID: "l1", Prompt: "hello", CWD: "/tmp"})["context"].(string)
	if strings.Contains(got, "<cogmer-notice>") {
		t.Errorf("a session that joined after the colleague was let in was told:\n%s", got)
	}
}

// A session of the inviting user's in the room is told at its next prompt that the user let in a
// colleague whose reply link the user confirmed on the reply's page, as the user does for a colleague
// they invited by link, and not only for one they invited by command (D-467, a session is told at its
// next prompt what its user changed about its room outside it) (D-404, an invitation link and its
// reply verify two colleagues over a channel they trust, with no call).
func TestASessionIsToldOfAColleagueLetInByConfirmingTheirReply(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	if err := a.d.members.BindSession("mine", room.RoomID); err != nil {
		t.Fatal(err)
	}
	prompt := func(id string) string {
		t.Helper()
		got, _ := hookPost(t, a.d, "/hook/prompt", promptReq{Host: "claude", SessionID: "mine", PromptID: id, Prompt: "prompt " + id, CWD: "/tmp"})["context"].(string)
		return got
	}
	if got := prompt("p0"); strings.Contains(got, "<cogmer-notice>") {
		t.Fatalf("a session in a room nobody was let in to was told:\n%s", got)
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
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	if told := prompt("p1"); !strings.Contains(told, `Your user let "Ben" in to this session's room at `) {
		t.Fatalf("the first prompt after the user confirmed Ben's reply was told:\n%s", told)
	}
}

// A session of the user's in the room is told once, at its next prompt, that the user removed a
// colleague, as a removal made on the room's page reaches it at no moment of its own, so that its
// assistant neither names the colleague as in the room nor says it has seen no sign of the removal; a
// removal undone by letting the colleague back in before the prompt is told with the let-back-in after
// it, so that the assistant can say what happened in between (D-520, a session is told at its next
// prompt who removed a colleague from its room).
func TestASessionIsToldOnceThatItsUserRemovedAColleague(t *testing.T) {
	ana, ben, cy := newTestUser(t), newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	for _, u := range []*testUser{ben, cy} {
		if _, err := a.d.members.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, u.id); err != nil {
			t.Fatal(err)
		}
		if err := a.d.InviteUser(room.RoomID, u.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.d.members.BindSession("mine", room.RoomID); err != nil {
		t.Fatal(err)
	}
	prompt := func(id string) string {
		t.Helper()
		got, _ := hookPost(t, a.d, "/hook/prompt", promptReq{Host: "claude", SessionID: "mine", PromptID: id, Prompt: "prompt " + id, CWD: "/tmp"})["context"].(string)
		return got
	}
	stop := func(id, context string) {
		t.Helper()
		hookPost(t, a.d, "/hook/stop", stopReq{Host: "claude", SessionID: "mine", PromptID: id,
			TranscriptPath: transcriptTurn(t, "prompt "+id, context, "answer "+id), LastAssistantMessage: "answer " + id})
	}
	removed := func(u *testUser) string {
		return "Your user removed " + a.d.members.noticeText(u.id) + " from this session's room at "
	}
	stop("p0", prompt("p0"))

	if err := a.d.RevokeUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.RevokeUser(room.RoomID, cy.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, cy.id); err != nil {
		t.Fatal(err)
	}
	told := prompt("p1")
	backIn := "Your user let " + a.d.members.noticeText(cy.id) + " back in to this session's room at "
	if !strings.Contains(told, removed(ben)) || !strings.Contains(told, a.d.members.noticeText(ben.id)+" is no longer in the room") ||
		!strings.Contains(told, removed(cy)) || strings.Contains(told, a.d.members.noticeText(cy.id)+" is no longer in the room") || !strings.Contains(told, backIn) {
		t.Fatalf("the first prompt after the user removed a colleague, and removed and let back in another, was told:\n%s", told)
	}
	stop("p1", told)
	if got := prompt("p2"); strings.Contains(got, removed(ben)) || strings.Contains(got, backIn) {
		t.Errorf("a removal or a let-back-in the transcript showed was told again:\n%s", got)
	}
	for _, e := range heldEvents(t, a, room.RoomID) {
		if strings.Contains(e.Content, "cogmer-notice") {
			t.Errorf("the room holds cogmer's words in a %s: %q", e.EventType, e.Content)
		}
	}
}

// A session is told once who removed a colleague when a colleague, not its user, removed them, and once
// that a colleague's session left the room, so that its assistant never guesses who did either (D-520,
// a session is told at its next prompt who removed a colleague from its room, and which colleague's session left it;
// D-521, a session leaving its room is recorded in the room for every colleague). The room status lists
// the removal with who made it.
func TestASessionIsToldWhoRemovedAColleagueAndThatAColleaguesSessionLeft(t *testing.T) {
	ana, ben, cal := newTestUser(t), newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	c := newUserPeer(t, room.RoomID, room.RoomName, cal.machine(t, "tablet"))
	introduceUsers(t, a, b, room.RoomID)
	introduceUsers(t, a, c, room.RoomID)
	for _, u := range []string{ben.id, cal.id} {
		if err := a.d.InviteUser(room.RoomID, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.d.members.BindSession("mine", room.RoomID); err != nil {
		t.Fatal(err)
	}
	prompt := func(id string) string {
		t.Helper()
		got, _ := hookPost(t, a.d, "/hook/prompt", promptReq{Host: "claude", SessionID: "mine", PromptID: id, Prompt: "prompt " + id, CWD: "/tmp"})["context"].(string)
		return got
	}
	stop := func(id, context string) {
		t.Helper()
		hookPost(t, a.d, "/hook/stop", stopReq{Host: "claude", SessionID: "mine", PromptID: id,
			TranscriptPath: transcriptTurn(t, "prompt "+id, context, "answer "+id), LastAssistantMessage: "answer " + id})
	}
	stop("p0", prompt("p0"))
	pull(t, b, a)
	pull(t, c, a)

	if err := b.d.RevokeUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.BindSession("theirs", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.d.members.LeaveSession("theirs"); err != nil {
		t.Fatal(err)
	}
	hookPost(t, b.d, "/room/session/left", sessionLeftRequest{Session: "theirs"})
	pull(t, a, b)

	removed := a.d.members.noticeText(ben.id) + " removed " + a.d.members.noticeText(cal.id) + " from this session's room at "
	left := "A session of " + a.d.members.noticeText(ben.id) + "'s left this session's room at "
	told := prompt("p1")
	if !strings.Contains(told, removed) || !strings.Contains(told, left) || strings.Contains(told, "Your user removed") {
		t.Fatalf("the prompt after a colleague removed another and left was told:\n%s", told)
	}
	stop("p1", told)
	if got := prompt("p2"); strings.Contains(got, removed) || strings.Contains(got, left) {
		t.Errorf("what the transcript showed was told again:\n%s", got)
	}

	g, err := a.d.members.Guests(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	rs := removalsIn(a.store, a.d.members, a.d.id.Peer(), room.RoomID, g)
	var out bytes.Buffer
	renderRemovedColleagues(&out, rs)
	if len(rs) != 1 || !strings.Contains(out.String(), "removed by "+a.d.members.shownText(ben.id)) {
		t.Errorf("the room status lists the removals as:\n%s", out.String())
	}
	st, err := a.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, e := range st.Events {
		if e.EventType == EventSessionLeft {
			shown = e.Content == sessionLeftText && !e.NotInSession
		}
	}
	if !shown {
		t.Errorf("the room's page shows no line for the colleague's session leaving")
	}
}

// A session of a user a colleague let back in is told once who let them back in and that what they
// wrote while removed reaches the room, so that its assistant does not say it saw no sign of it (D-520,
// a session is told at its next prompt who removed a colleague from its room).
func TestASessionIsToldWhoLetItsUserBackIn(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	introduceUsers(t, a, b, room.RoomID)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if err := b.d.members.BindSession("theirs", room.RoomID); err != nil {
		t.Fatal(err)
	}
	prompt := func(id string) string {
		t.Helper()
		got, _ := hookPost(t, b.d, "/hook/prompt", promptReq{Host: "claude", SessionID: "theirs", PromptID: id, Prompt: "prompt " + id, CWD: "/tmp"})["context"].(string)
		return got
	}
	stop := func(id, context string) {
		t.Helper()
		hookPost(t, b.d, "/hook/stop", stopReq{Host: "claude", SessionID: "theirs", PromptID: id,
			TranscriptPath: transcriptTurn(t, "prompt "+id, context, "answer "+id), LastAssistantMessage: "answer " + id})
	}
	stop("p0", prompt("p0"))
	if err := a.d.RevokeUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	want := b.d.members.noticeText(ana.id) + " let your user back in to this session's room at "
	told := prompt("p1")
	if !strings.Contains(told, want) {
		t.Fatalf("the prompt after a colleague let the user back in was told:\n%s", told)
	}
	stop("p1", told)
	if got := prompt("p2"); strings.Contains(got, want) {
		t.Errorf("a let-back-in the transcript showed was told again:\n%s", got)
	}
}

// A prompt that is a cogmer command carries the notices of changes to the room's membership still
// pending for the session, in the order the changes were made, and nothing told there is told again at
// the next prompt once the command's transcript shows it (D-520, a session is told at its next prompt
// who removed a colleague from its room or let one back in, and which colleague's session left it;
// D-209, a command in a session is no turn of the room).
func TestACommandsPromptCarriesThePendingMembershipNoticesInTheOrderTheyWereMade(t *testing.T) {
	ana, cy := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	if _, err := a.d.members.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, cy.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, cy.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.BindSession("mine", room.RoomID); err != nil {
		t.Fatal(err)
	}
	prompt := func(id, text string) string {
		t.Helper()
		got, _ := hookPost(t, a.d, "/hook/prompt", promptReq{Host: "claude", SessionID: "mine", PromptID: id, Prompt: text, CWD: "/tmp"})["context"].(string)
		return got
	}
	stop := func(id, text, context string) {
		t.Helper()
		hookPost(t, a.d, "/hook/stop", stopReq{Host: "claude", SessionID: "mine", PromptID: id,
			TranscriptPath: transcriptTurn(t, text, context, "answer "+id), LastAssistantMessage: "answer " + id})
	}
	stop("p0", "prompt p0", prompt("p0", "prompt p0"))

	for _, step := range []func() error{
		func() error { return a.d.RevokeUser(room.RoomID, cy.id) },
		func() error { return a.d.InviteUser(room.RoomID, cy.id) },
		func() error { return a.d.RevokeUser(room.RoomID, cy.id) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	name := a.d.members.noticeText(cy.id)
	removed := "Your user removed " + name + " from this session's room at "
	backIn := "Your user let " + name + " back in to this session's room at "

	const command = "/cogmer:room-people"
	told := prompt("p1", command)
	first, last, back := strings.Index(told, removed), strings.LastIndex(told, removed), strings.Index(told, backIn)
	if first < 0 || back < 0 || first == last || !(first < back && back < last) {
		t.Fatalf("a command's prompt after a removal, a let-back-in and a second removal was told:\n%s", told)
	}
	stop("p1", command, told)
	if got := prompt("p2", "prompt p2"); strings.Contains(got, removed) || strings.Contains(got, backIn) {
		t.Errorf("a change told at the command's prompt, which its transcript showed, was told again:\n%s", got)
	}
	for _, e := range heldEvents(t, a, room.RoomID) {
		if e.Content == command || strings.Contains(e.Content, "cogmer-notice") {
			t.Errorf("the room holds the command or cogmer's words in a %s: %q", e.EventType, e.Content)
		}
	}
}

// A join by name names the colleague whose counted invitation let the user in to that room, the latest
// one after a removal, and nobody when no colleague's invitation let them in.
func TestAJoinByNameNamesTheColleagueWhoLetTheUserInToThatRoom(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	introduceUsers(t, a, b, room.RoomID)
	if got := roomInviterOf(b.d.members, b.d.id, room); got != "" {
		t.Errorf("before any invitation the inviter is %q", got)
	}
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if got := roomInviterOf(b.d.members, b.d.id, room); got != ana.id {
		t.Errorf("the inviter is %q, want the colleague who let the user in", got)
	}
	if err := a.d.RevokeUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if got := roomInviterOf(b.d.members, b.d.id, room); got != ana.id {
		t.Errorf("after a let-back-in the inviter is %q", got)
	}
}

// A user let back in to a room from a colleague's page is told on their own room's page who let them
// back in, and the line goes once a later removal stands.
func TestTheRoomPageSaysWhoLetTheUserBackIn(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	introduceUsers(t, a, b, room.RoomID)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	state := func() uiState {
		t.Helper()
		st, err := b.d.snapshot(room)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := state(); st.LetBackIn != nil {
		t.Fatalf("a user never removed is told they were let back in: %+v", st.LetBackIn)
	}
	if err := a.d.RevokeUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	st := state()
	if st.Removed != nil || st.LetBackIn == nil || st.LetBackIn.By != b.d.members.ShownAs(ana.id) || st.LetBackIn.At == "" {
		t.Fatalf("after a let-back-in the page shows removed %+v, let back in %+v", st.Removed, st.LetBackIn)
	}
	if err := a.d.RevokeUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	if st := state(); st.LetBackIn != nil || st.Removed == nil {
		t.Errorf("after a later removal the page shows removed %+v, let back in %+v", st.Removed, st.LetBackIn)
	}
}
