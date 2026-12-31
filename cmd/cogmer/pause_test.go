package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A paused session sends nothing it captures to its room and still receives its colleagues'
// turns (D-462, pausing makes a session's turns private while the session goes on receiving its
// room).

// pauseRig is a daemon with one room, a verified colleague who has said something in it, and a
// session of this user's bound to it.
type pauseRig struct {
	t     *testing.T
	d     *Daemon
	room  Room
	store *Store
	alice *Identity
	seq   int64
}

func newPauseRig(t *testing.T) *pauseRig {
	t.Helper()
	d, room := testDaemon(t)
	alice := testMachine(t)
	if err := d.members.Allow(alice.Peer(), "alice"); err != nil {
		t.Fatal(err)
	}
	if err := d.members.MarkVerified(alice.Peer()); err != nil {
		t.Fatal(err)
	}
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.members.BindSession("mine", room.RoomID); err != nil {
		t.Fatal(err)
	}
	return &pauseRig{t: t, d: d, room: room, store: store, alice: alice}
}

// colleagueSays stores a turn of the colleague's, as synchronization would.
func (r *pauseRig) colleagueSays(text string) {
	r.t.Helper()
	r.seq++
	if _, err := r.store.Append(r.seq, r.alice, r.room.RoomID, "alice-session", EventUserPrompt, text, nil); err != nil {
		r.t.Fatal(err)
	}
}

func (r *pauseRig) post(endpoint string, payload any) map[string]any {
	r.t.Helper()
	b, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	req.Header.Set(localGuardHeader, localGuardValue)
	proveTestRequest(req)
	w := httptest.NewRecorder()
	r.d.LocalRoutes().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		r.t.Fatalf("%s: %d %s", endpoint, w.Code, w.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

// prompt sends the session's prompt and returns what it was given.
func (r *pauseRig) prompt(id, text string) string {
	r.t.Helper()
	got, _ := r.post("/hook/prompt", promptReq{Host: "claude", SessionID: "mine", PromptID: id, Prompt: text, CWD: "/tmp"})["context"].(string)
	return got
}

// answer sends the stop of the session's turn, with no transcript path, so the last message is
// the whole answer and what the prompt was offered counts as delivered (D-296).
func (r *pauseRig) answer(id, text string) {
	r.t.Helper()
	r.post("/hook/stop", stopReq{Host: "claude", SessionID: "mine", PromptID: id, LastAssistantMessage: text})
}

// sent reports whether the room holds an event of this session's with the text, which is what
// the room's other machines fetch.
func (r *pauseRig) sent(text string) bool {
	r.t.Helper()
	evs, err := r.store.ListRoom(r.room.RoomID)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, e := range evs {
		if strings.Contains(e.Content, text) {
			return true
		}
	}
	return false
}

func TestATurnTakenWhilePausedIsNeverSentBeforeOrAfterResume(t *testing.T) {
	r := newPauseRig(t)
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	r.prompt("p1", "PRIVATE PROMPT")
	r.answer("p1", "PRIVATE ANSWER")
	if r.sent("PRIVATE PROMPT") || r.sent("PRIVATE ANSWER") {
		t.Fatal("a turn taken while paused was sent to the room")
	}

	// A second prompt while paused, and a resume before its answer is captured: the turn began
	// paused, so its answer stays with the session too.
	r.prompt("p2", "PRIVATE TOO")
	if _, err := r.d.members.ResumeSession("mine"); err != nil {
		t.Fatal(err)
	}
	r.answer("p2", "ANSWER AFTER RESUME")
	if r.sent("PRIVATE TOO") || r.sent("ANSWER AFTER RESUME") {
		t.Fatal("the turn whose prompt was taken while paused was sent once the session resumed")
	}

	// From the next turn, the session sends again, and nothing withheld goes with it.
	r.prompt("p3", "SHARED PROMPT")
	r.answer("p3", "SHARED ANSWER")
	if !r.sent("SHARED PROMPT") || !r.sent("SHARED ANSWER") {
		t.Fatal("the turn after resuming was not sent")
	}
	for _, private := range []string{"PRIVATE PROMPT", "PRIVATE ANSWER", "PRIVATE TOO", "ANSWER AFTER RESUME"} {
		if r.sent(private) {
			t.Errorf("%q reached the room after the session resumed", private)
		}
	}
}

func TestColleagueTurnsStillArriveWhilePaused(t *testing.T) {
	r := newPauseRig(t)
	r.colleagueSays("WHAT ALICE SAID")
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	if got := r.prompt("p1", "mine, kept"); !strings.Contains(got, "WHAT ALICE SAID") {
		t.Fatalf("a paused session was not given its colleague's turn: %q", got)
	}
	r.answer("p1", "an answer")
	// What it was given counts as delivered, so it is not given again, and a new turn of the
	// colleague's still arrives.
	r.colleagueSays("ALICE AGAIN")
	got := r.prompt("p2", "still kept")
	if strings.Contains(got, "WHAT ALICE SAID") {
		t.Errorf("a turn a paused session was given was given again: %q", got)
	}
	if !strings.Contains(got, "ALICE AGAIN") {
		t.Errorf("a paused session was not given its colleague's newer turn: %q", got)
	}
}

// An answer captured once the session is paused is not sent, though its prompt was: the pause is
// what the user asked for at that moment, and a sent answer cannot be taken back.
func TestAnAnswerCapturedAfterThePauseIsNotSent(t *testing.T) {
	r := newPauseRig(t)
	r.prompt("p1", "ASKED BEFORE THE PAUSE")
	if !r.sent("ASKED BEFORE THE PAUSE") {
		t.Fatal("the prompt of a session that was not paused was not sent")
	}
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	r.answer("p1", "ANSWERED AFTER THE PAUSE")
	if r.sent("ANSWERED AFTER THE PAUSE") {
		t.Error("an answer captured while the session was paused was sent")
	}
}

// The commands that pause and resume are commands, so neither their prompts nor what the model
// says about them reaches the room (D-209, a command in a session is no turn of the room).
func TestThePauseAndResumeCommandsOwnTurnsAreNeverSent(t *testing.T) {
	r := newPauseRig(t)
	r.prompt("c1", "/cogmer:room-pause")
	r.answer("c1", "PAUSED, SAYS THE MODEL")
	r.prompt("c2", "/cogmer:room-resume")
	r.answer("c2", "RESUMED, SAYS THE MODEL")
	for _, text := range []string{"/cogmer:room-pause", "/cogmer:room-resume", "PAUSED, SAYS THE MODEL", "RESUMED, SAYS THE MODEL"} {
		if r.sent(text) {
			t.Errorf("%q reached the room", text)
		}
	}
}

// A prompt kept for a daemon that was starting is withheld as the prompt hook withholds it.
func TestAPromptKeptWhileTheDaemonStartedIsNotSentWhenPaused(t *testing.T) {
	r := newPauseRig(t)
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	if r.d.capturePrompt(promptReq{Host: "claude", SessionID: "mine", PromptID: "s1", Prompt: "KEPT WHILE STARTING"}) {
		t.Error("capturePrompt reported a paused session's prompt as recorded")
	}
	if r.sent("KEPT WHILE STARTING") {
		t.Error("a paused session's prompt kept while the daemon started was sent")
	}
	if !r.d.members.PromptWithheld("mine", "s1") {
		t.Error("the kept prompt was not recorded as withheld, so its answer would be sent")
	}
}

// An image a host shows after its prompt, once the session is paused, is captured while paused.
func TestALateImageOfAPausedSessionIsNotSent(t *testing.T) {
	r := newPauseRig(t)
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	before, _ := r.store.ListRoom(r.room.RoomID)
	r.d.publishLateImages(r.room, r.store, "mine", "an-event", []lateImage{{N: 1, Data: pngBytes(t, 7)}})
	after, _ := r.store.ListRoom(r.room.RoomID)
	if len(after) != len(before) {
		t.Errorf("a paused session's late image was published: %d events, was %d", len(after), len(before))
	}
}

func TestPausingAndResumingSayWhatTheSessionIsAlready(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, _ := createTestRoom(m, self.Peer(), false)

	if _, err := m.PauseSession("nowhere"); err == nil || !strings.Contains(err.Error(), "not in a room") {
		t.Errorf("pausing a session in no room said %v", err)
	}
	if _, err := m.ResumeSession("nowhere"); err == nil || !strings.Contains(err.Error(), "not in a room") {
		t.Errorf("resuming a session in no room said %v", err)
	}
	if err := m.BindSession("s1", room.RoomID); err != nil {
		t.Fatal(err)
	}
	var sharing *NotPausedError
	if _, err := m.ResumeSession("s1"); !errors.As(err, &sharing) || !strings.Contains(err.Error(), room.RoomName) {
		t.Errorf("resuming a session that was sending said %v", err)
	}
	if _, err := m.PauseSession("s1"); err != nil {
		t.Fatal(err)
	}
	var already *AlreadyPausedError
	if _, err := m.PauseSession("s1"); !errors.As(err, &already) || !strings.Contains(err.Error(), "already paused in "+room.RoomName) {
		t.Errorf("pausing a paused session said %v", err)
	}
	if _, err := m.LeaveSession("s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PauseSession("s1"); err == nil || !strings.Contains(err.Error(), "left "+room.RoomName) {
		t.Errorf("pausing a session that left said %v", err)
	}
}

// Leaving ends a pause, so a session that rejoins sends its turns as any session that joins does.
func TestLeavingEndsAPause(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, _ := createTestRoom(m, self.Peer(), false)
	if err := m.BindSession("s1", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PauseSession("s1"); err != nil {
		t.Fatal(err)
	}
	if !m.SessionPaused("s1") || m.PausedInRoom(room.RoomID) != 1 {
		t.Fatal("a paused session does not read as paused")
	}
	if _, err := m.LeaveSession("s1"); err != nil {
		t.Fatal(err)
	}
	if err := m.BindSession("s1", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if m.SessionPaused("s1") || m.PausedInRoom(room.RoomID) != 0 {
		t.Error("a session that left while paused and rejoined is still paused")
	}
}

// Every membership database that exists is migrated, and its sessions read as sending.
func TestAMembershipDatabaseFromBeforePausingOpensWithItsSessionsSending(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	if err := os.MkdirAll(filepath.Join(home, ".cogmer"), 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(home, ".cogmer", "membership.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE session_rooms (session_id TEXT PRIMARY KEY, room_id TEXT NOT NULL,
		joined_at TEXT NOT NULL, left_at TEXT);
		INSERT INTO session_rooms VALUES ('s1', 'r1', '2026-01-01T00:00:00Z', NULL)`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	m, err := OpenMembership()
	if err != nil {
		t.Fatalf("an older membership database could not be opened: %v", err)
	}
	defer m.Close()
	if m.SessionPaused("s1") {
		t.Error("a session from before pausing reads as paused")
	}
	if err := m.WithholdPrompt("s1", "p"); err != nil || !m.PromptWithheld("s1", "p") {
		t.Errorf("the migrated database does not keep a withheld prompt: %v", err)
	}
}

// The block tells the model that the session is in a room, whether its turns are shared, and the
// commands that pause, resume and leave, in its host's form, in the framing and never among the
// turns.
func TestTheBlockTellsTheModelHowToPauseResumeAndLeave(t *testing.T) {
	m := testMembership(t)
	evs := []Event{{PeerID: "ed25519:x", UserDisplayName: "Alice", EventType: EventUserPrompt, Content: "hello", Timestamp: "2026-12-28T00:00:00Z"}}
	sharing := FormatTeamContext(evs, receivingFacts{m: m, self: "me", session: &sessionStanding{prefix: "/cogmer:"}})
	framing, _, _ := strings.Cut(sharing, `{"turns"`)
	for _, want := range []string{"its own turns are shared", "/cogmer:room-pause", "/cogmer:room-resume", "/cogmer:room-leave"} {
		if !strings.Contains(framing, want) {
			t.Errorf("the framing of a sharing session's block lacks %q:\n%s", want, framing)
		}
	}
	paused := FormatTeamContext(evs, receivingFacts{m: m, self: "me", session: &sessionStanding{paused: true, prefix: "$cogmer "}})
	framing, _, _ = strings.Cut(paused, `{"turns"`)
	for _, want := range []string{"is paused", "$cogmer room-resume", "$cogmer room-leave"} {
		if !strings.Contains(framing, want) {
			t.Errorf("the framing of a paused session's block lacks %q:\n%s", want, framing)
		}
	}
	if strings.Contains(framing, "/cogmer:") {
		t.Errorf("a Codex session's block names Claude Code's commands:\n%s", framing)
	}
	// Facts that know no session, as a probe's, say nothing of one.
	if probe := FormatTeamContext(evs, fixedFacts{verified: true}); strings.Contains(probe, "pause") {
		t.Errorf("a block with no session's standing speaks of pausing:\n%s", probe)
	}
}

// The room's page carries how many of this machine's sessions in the room are paused.
func TestTheRoomPageCountsThePausedSessions(t *testing.T) {
	r := newPauseRig(t)
	if err := r.d.members.BindSession("other", r.room.RoomID); err != nil {
		t.Fatal(err)
	}
	st, err := r.d.snapshot(r.room)
	if err != nil {
		t.Fatal(err)
	}
	if st.PausedSessions != 0 {
		t.Fatalf("%d sessions read as paused before any paused", st.PausedSessions)
	}
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	if st, _ = r.d.snapshot(r.room); st.PausedSessions != 1 || st.SessionsInRoom != 2 {
		t.Errorf("the page reads %d of %d sessions paused, want 1 of 2", st.PausedSessions, st.SessionsInRoom)
	}
}

// The replies of create, join and leave say how to pause before how to leave, so that a session is
// told from the moment it is in a room, an empty one included, and pause and resume say what they did.
func TestTheRepliesOfCreateJoinAndLeaveOfferPauseBeforeLeave(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	bin := buildVersion(t, dir, testBuildVersion)
	env := userDaemonProcess(t, bin, dir, filepath.Join(dir, "home"))
	run := func(sid string, args ...string) string {
		typedFor(t, env, sid, args...)
		cmd := exec.Command(bin, args...)
		cmd.Env = append(append([]string{}, env...), "COGMER_HOST=claude", "CLAUDE_CODE_SESSION_ID="+sid)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	first := run("one", "create")
	name := strings.Fields(strings.TrimPrefix(first, "created "))[0]

	pauseFirst := func(what, out string) {
		t.Helper()
		p, l := strings.Index(out, "/cogmer:room-pause"), strings.LastIndex(out, "/cogmer:room-leave")
		if p < 0 || l < 0 || p > l {
			t.Errorf("%s does not offer pausing before leaving:\n%s", what, out)
		}
	}
	pauseFirst("create's reply", first)
	if !strings.Contains(first, "/cogmer:room-resume") {
		t.Errorf("create's reply does not say how to resume:\n%s", first)
	}
	joined := run("two", "join", name)
	if !strings.Contains(joined, "joined "+name) {
		t.Fatalf("join: %s", joined)
	}
	pauseFirst("join's reply", joined)

	if out := run("two", "guests"); !strings.Contains(out, "This session is sharing its turns") {
		t.Errorf("the room's status does not say the session is sharing:\n%s", out)
	}
	if out := run("two", "pause"); !strings.Contains(out, "paused in "+name) || !strings.Contains(out, "never sent") ||
		!strings.Contains(out, "Colleagues see this session as paused") {
		t.Errorf("pause said: %s", out)
	}
	if out := run("two", "guests"); !strings.Contains(out, "This session is paused") {
		t.Errorf("the room's status does not say the session is paused:\n%s", out)
	}
	if out := run("two", "pause"); !strings.Contains(out, "already paused in "+name) {
		t.Errorf("a second pause said: %s", out)
	}
	if out := run("two", "resume"); !strings.Contains(out, "shares its turns with "+name+" again") {
		t.Errorf("resume said: %s", out)
	}
	if out := run("two", "resume"); !strings.Contains(out, "not paused") {
		t.Errorf("a second resume said: %s", out)
	}
	if out := run("nobody", "pause"); !strings.Contains(out, "not in a room") {
		t.Errorf("pausing a session in no room said: %s", out)
	}

	left := run("two", "leave")
	if !strings.Contains(left, "has left "+name) || !strings.Contains(left, "/cogmer:room-pause") {
		t.Errorf("leave's reply does not say how to pause instead:\n%s", left)
	}
}

// A colleague's machine learns of a pause from the answer of the machine the session runs on, holds
// it only while that machine can be reached, and an answer from another machine of the same user
// neither sets nor clears it (D-462; D-133, presence is not membership).
func TestAColleagueSeesAPauseWhileTheSessionsMachineAnswers(t *testing.T) {
	const roomID, roomName = "room-paused", "still-lagoon"
	user := newTestUser(t)
	a := newOfflinePeerOf(t, roomID, roomName, user)
	a2 := newOfflinePeerOf(t, roomID, roomName, user)
	b := newOfflinePeer(t, roomID, roomName)
	introduce(t, a, b, roomID)
	for _, pair := range []struct{ from, to *offlinePeer }{{a2, b}, {b, a2}} {
		peer := pair.to.d.id.Peer()
		if err := pair.from.d.members.Allow(peer, testLabel(peer)); err != nil {
			t.Fatal(err)
		}
		if err := pair.from.d.members.MarkVerified(peer); err != nil {
			t.Fatal(err)
		}
		if err := pair.from.d.members.Invite(roomID, peer); err != nil {
			t.Fatal(err)
		}
	}
	// b knows each of the user's machines at its own address, as the page reads it.
	for _, m := range []*offlinePeer{a, a2} {
		if err := b.d.members.SetMachineEndpoint(m.d.id.PeerID, m.d.id.Peer(), m.addr); err != nil {
			t.Fatal(err)
		}
	}
	shown := func() (paused, sessions int) {
		t.Helper()
		for _, p := range b.d.withPausedSessions(roomID, b.d.statusOf([]string{a.addr})) {
			paused += p.Paused
			sessions += p.Sessions
		}
		return
	}
	pull := func(from *offlinePeer) {
		t.Helper()
		_, _ = b.d.pullFrom(from.addr)
	}

	if err := a.d.members.BindSession("s", roomID); err != nil {
		t.Fatal(err)
	}
	pull(a)
	if p, n := shown(); p != 0 || n != 1 {
		t.Fatalf("before any pause the colleague's machine shows %d of %d sessions paused, want 0 of 1", p, n)
	}
	if _, err := a.d.members.PauseSession("s"); err != nil {
		t.Fatal(err)
	}
	pull(a)
	if p, _ := shown(); p != 1 {
		t.Fatalf("the colleague's machine does not show the session paused: %d", p)
	}

	// Another machine of the same user, which runs no session in the room, answers too. Its answer
	// is its own, and leaves what the session's machine said in place.
	pull(a2)
	if p, _ := shown(); p != 1 {
		t.Errorf("an answer from another of the user's machines cleared the pause: %d", p)
	}
	// Its report of no session is kept as a count of none, so that a page tells it from a report that
	// lapsed (presenceOf).
	if r, ok := b.d.reportedSessions(roomID, a2.d.id.PeerID); !ok || r.InRoom != 0 || r.Paused != 0 {
		t.Errorf("a machine with no session in the room was recorded as reporting %+v (%v), want a count of none", r, ok)
	}
	// And one whose own session is paused is held under its own key, never the first machine's.
	if err := a2.d.members.BindSession("s2", roomID); err != nil {
		t.Fatal(err)
	}
	pull(a2)
	if r, ok := b.d.reportedSessions(roomID, a2.d.id.PeerID); !ok || r.InRoom != 1 || r.Paused != 0 {
		t.Fatalf("the other machine's answer was not held under its own key: %+v %v", r, ok)
	}
	if r, _ := b.d.reportedSessions(roomID, a.d.id.PeerID); r.InRoom != 1 || r.Paused != 1 {
		t.Errorf("an answer from another of the user's machines changed what the session's machine reported: %+v", r)
	}

	if _, err := a.d.members.ResumeSession("s"); err != nil {
		t.Fatal(err)
	}
	pull(a)
	if p, n := shown(); p != 0 || n != 1 {
		t.Errorf("after the resume the colleague's machine shows %d of %d sessions paused, want 0 of 1", p, n)
	}

	// The machine stops answering: what it said lapses with its reachability.
	if _, err := a.d.members.PauseSession("s"); err != nil {
		t.Fatal(err)
	}
	pull(a)
	a.up.Store(false)
	b.d.peerMu.Lock()
	st := b.d.peerStateLocked(a.addr)
	st.lastSeen = time.Now().Add(-10 * time.Minute)
	st.downSince = time.Now().Add(-10 * time.Minute)
	b.d.peerMu.Unlock()
	pull(a)
	if p, n := shown(); p != 0 || n != 0 {
		t.Errorf("a machine that cannot be reached still shows %d of %d sessions paused", p, n)
	}
	// Nothing about it was written to the room.
	evs, _ := b.store.ListRoom(roomID)
	for _, e := range evs {
		if strings.Contains(strings.ToLower(e.EventType), "pause") {
			t.Errorf("a pause left a record in the room: %+v", e)
		}
	}
}

// An answer that names no machine through its connection sets and clears nothing.
func TestAnAnswerFromNoPinnedMachineSetsNoPause(t *testing.T) {
	d, room := testDaemon(t)
	d.noteSessions(room.RoomID, "", &sessionsReport{InRoom: 1, Paused: 1})
	if len(d.sessionReports) != 0 {
		t.Errorf("an answer with no machine was kept: %+v", d.sessionReports)
	}
}

// The replies of create and join say that stopping for the day loses nothing and where colleagues'
// turns wait, and leave out what asks nothing of the user: the addresses of the room's machines and
// how a session comes to be in a room. Join run for a room whose invitation the user accepted, before
// the inviting user lets them in, says to wait for that user and gives the reply again, and never that
// the machine has no such room (D-464, accepting an invitation by link is a pending join).
func TestCreateAndJoinSayHowToStopForTheDayAndAnEarlyJoinSaysToWait(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	bin := buildVersion(t, dir, testBuildVersion)
	home := filepath.Join(dir, "home")
	env := userDaemonProcess(t, bin, dir, home)
	run := func(sid string, args ...string) string {
		typedFor(t, env, sid, args...)
		cmd := exec.Command(bin, args...)
		cmd.Env = append(append([]string{}, env...), "COGMER_HOST=claude", "CLAUDE_CODE_SESSION_ID="+sid)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	created := run("one", "create")
	name := strings.Fields(strings.TrimPrefix(created, "created "))[0]
	joined := run("two", "join", name)
	for what, out := range map[string]string{"create's reply": created, "join's reply": joined} {
		if !strings.Contains(out, "To stop for the day, close this session or shut the computer down: nothing is lost") ||
			!strings.Contains(out, "wait on their machines") {
			t.Errorf("%s does not say how to stop for the day:\n%s", what, out)
		}
		for _, jargon := range []string{"cr://", "reaching its members", "because someone put", "behavior check", "unverified Claude Code"} {
			if strings.Contains(out, jargon) {
				t.Errorf("%s says %q:\n%s", what, jargon, out)
			}
		}
	}

	const waiting, reply = "lucid-harbor", "https://sign.example/r#reply"
	inviter := newTestUser(t)
	awaits := map[string]linkAwaiting{"inv": {ID: "inv", Room: "room-lucid", RoomName: waiting, Inviter: inviter.id, Reply: reply, Made: time.Now().UTC()}}
	raw, _ := json.Marshal(awaits)
	if err := os.WriteFile(filepath.Join(home, linkAwaitingFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	early := run("three", "join", waiting)
	if !strings.Contains(early, "You are waiting for") || !strings.Contains(early, "to let you in to "+waiting) ||
		!strings.Contains(early, "send /cogmer:room-join "+waiting+" again") || !strings.Contains(early, reply) {
		t.Errorf("join before being let in said:\n%s", early)
	}
	if strings.Contains(early, "no room named") || strings.Contains(early, "Ask its host") {
		t.Errorf("join before being let in says the machine has no such room:\n%s", early)
	}
}

// The line that says where colleagues' turns wait while the user stops for the day names this computer
// when it is the machine that keeps the user's rooms, and the user's default machine otherwise, so
// that a reader on that computer is not sent looking for another machine (D-443, the user's first
// machine is their default machine, which joins every ordinary room and keeps its turns).
func TestTheLineForStoppingForTheDayNamesTheReadersOwnCase(t *testing.T) {
	if here := stopForTheDay("calm-bay", true); !strings.Contains(here, "wait on their machines, and on this computer, which keeps your rooms, while it is on, and reach your assistant") {
		t.Errorf("on the default machine the line reads %q", here)
	}
	if other := stopForTheDay("calm-bay", false); !strings.Contains(other, "wait on their machines, and on your default machine, which keeps your rooms, while it is on, as a hosted machine always is, and reach") {
		t.Errorf("on another machine the line reads %q", other)
	}
}
