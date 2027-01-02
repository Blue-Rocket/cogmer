package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// serveLater stands in for starting a daemon: it serves d's local routes at address a once delay has
// passed, as a daemon that was just started listens a moment later.
func serveLater(t *testing.T, d *Daemon, a string, delay time.Duration) func() error {
	return func() error {
		go func() {
			time.Sleep(delay)
			l, err := net.Listen("tcp", a)
			if err != nil {
				return
			}
			srv := &http.Server{Handler: d.LocalRoutes()}
			t.Cleanup(func() { srv.Close() })
			_ = srv.Serve(l)
		}()
		return nil
	}
}

// A command the user typed while no daemon listens starts one, and is handed to it once it listens,
// so that the command's line, which runs after the prompt hook, finds what the user typed, and the
// first time the user sends a command is the time it is carried out (D-522, a typed command that finds
// no daemon starts one and waits for it to hear the command).
func TestATypedCommandThatFindsNoDaemonStartsOneAndIsHeardByIt(t *testing.T) {
	d, _ := testDaemon(t)
	a := freeAddr(t)
	t.Setenv("COGMER_ADDR", a)
	started := 0
	old := startTypedDaemon
	t.Cleanup(func() { startTypedDaemon = old })
	serve := serveLater(t, d, a, 500*time.Millisecond)
	startTypedDaemon = func() error { started++; return serve() }
	body, _ := json.Marshal(promptReq{Host: "claude", SessionID: "cowork-1", PromptID: "p1", Prompt: "/cogmer:room-join https://x.example/i#a"})
	client := localClient(3 * time.Second)
	_, err := localPost(client, "http://"+a+"/hook/prompt", body)
	if !isDialError(err) {
		t.Fatalf("with no daemon the hook's request gave %v, want a refused connection", err)
	}
	resp, err := postOnceStarted(client, "http://"+a+"/hook/prompt", body, 5*time.Second, time.Now)
	if err != nil {
		t.Fatalf("the command was not handed to the daemon it started: %v", err)
	}
	resp.Body.Close()
	if started != 1 {
		t.Errorf("started %d daemons, want one", started)
	}
	got := d.typedArgs(typedArgsRequest{Session: "cowork-1"})
	if got["typed"] != true || strings.Join(got["args"].([]string), " ") != "https://x.example/i#a" {
		t.Errorf("the daemon heard %v", got)
	}
}

// A daemon another hook has just started is waited for and not started again.
func TestATypedCommandWaitsForADaemonBeingStartedWithoutStartingAnother(t *testing.T) {
	d, _ := testDaemon(t)
	a := freeAddr(t)
	t.Setenv("COGMER_ADDR", a)
	markDaemonStarting()
	old := startTypedDaemon
	t.Cleanup(func() { startTypedDaemon = old })
	startTypedDaemon = func() error { t.Error("a second daemon was started"); return nil }
	_ = serveLater(t, d, a, 300*time.Millisecond)()
	body, _ := json.Marshal(promptReq{Host: "claude", SessionID: "s2", PromptID: "p1", Prompt: "/cogmer:room-create"})
	resp, err := postOnceStarted(localClient(3*time.Second), "http://"+a+"/hook/prompt", body, 5*time.Second, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

// A typed command the daemon did not hear tells the user to send it again only once a daemon
// answers, since a command sent again to no daemon fails the same way, and otherwise names the
// command that starts cogmer and says why it could not (D-522).
func TestATypedCommandNotHeardSaysToSendItAgainOnlyOnceCogmerRuns(t *testing.T) {
	d, _ := testDaemon(t)
	t.Setenv(typedStartWaitVar, "5")
	t.Setenv("COGMER_PEER_ADDR", freeAddr(t))
	a := freeAddr(t)
	t.Setenv("COGMER_ADDR", a)
	t.Setenv("COGMER_HOST", "claude")
	old := startTypedDaemon
	t.Cleanup(func() { startTypedDaemon = old })
	startTypedDaemon = serveLater(t, d, a, 300*time.Millisecond)
	if got := typedNotHeard(); got != typedNotHeardLine+" "+typedRunningNowLine {
		t.Errorf("with a daemon that started it said %q", got)
	}

	t.Setenv("COGMER_ADDR", freeAddr(t))
	t.Setenv(typedStartWaitVar, "1")
	_ = os.Remove(startingMarker())
	startTypedDaemon = func() error { return nil }
	got := typedNotHeard()
	if strings.Contains(got, "again") || !strings.Contains(got, "/cogmer:self-restart") {
		t.Errorf("with no daemon that started it said %q", got)
	}
}

// A session in a room whose prompt is kept for a daemon that is starting is told that colleagues'
// turns may not have arrived, and a session in no room is told nothing (D-523, a prompt answered
// before the daemon has caught up with the room says so).
func TestOnlyASessionInARoomIsToldItsDaemonIsCatchingUp(t *testing.T) {
	setHome(t, t.TempDir())
	payload := map[string]any{"session_id": "s-1"}
	if hookSessionInRoom(payload, claudeHost{}) {
		t.Error("a session with no file counts as in a room")
	}
	if err := os.MkdirAll(boundDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(boundDir(), "s-1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(boundDir(), "codex_t-1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !hookSessionInRoom(payload, claudeHost{}) || !hookSessionInRoom(map[string]any{"session_id": "t-1"}, codexHost{}) {
		t.Error("a session with its file does not count as in a room")
	}
}

// A daemon whose poll loops started moments ago tells a session in a room, at its prompt, that it is
// catching up while an address of the room has not answered it, and says nothing once every address
// has, or once it has been running long enough that a silent address is unreachable rather than late
// (D-523, a prompt answered before the daemon has caught up with the room says so).
func TestAPromptAnsweredBeforeTheDaemonHasCaughtUpSaysSo(t *testing.T) {
	d, room, _ := promptRoom(t, false)
	t.Setenv("COGMER_PEERS", "colleague.example:4783")
	var askWith func(id, prompt string) string
	ask := func(id string) string { return askWith(id, "Did Kit say anything new?") }
	askWith = func(id, prompt string) string {
		t.Helper()
		b, _ := json.Marshal(promptReq{Host: "claude", SessionID: "s", PromptID: id, Prompt: prompt})
		r := httptest.NewRequest(http.MethodPost, "/hook/prompt", bytes.NewReader(b))
		r.Header.Set(localGuardHeader, localGuardValue)
		proveTestRequest(r)
		w := httptest.NewRecorder()
		d.LocalRoutes().ServeHTTP(w, r)
		var out struct {
			Context string `json:"context"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out.Context
	}
	if strings.Contains(ask("p0"), catchingUpNotice) {
		t.Error("a daemon whose poll loops never started said it was catching up")
	}
	d.markSyncStarted(time.Now())
	if !d.catchingUp(room.RoomID, time.Now()) || !strings.Contains(ask("p1"), catchingUpNotice) {
		t.Error("a daemon that has heard from no address of the room did not say it was catching up")
	}
	// A command is no turn of the room and is offered no colleague's turn, so it is not told (D-209, a
	// command in a session is no turn of the room).
	if strings.Contains(askWith("p1c", "/cogmer:room-status"), catchingUpNotice) {
		t.Error("a typed command was told the daemon is catching up")
	}
	if d.catchingUp(room.RoomID, time.Now().Add(catchUpWindow+time.Second)) {
		t.Error("a daemon running past the window still counts as catching up")
	}
	d.pollAnswered("colleague.example:4783")
	if strings.Contains(ask("p2"), catchingUpNotice) {
		t.Error("a daemon that has heard from every address of the room said it was catching up")
	}
}

// A cloud session given an invitation link prints the invitation's address, and says that a user new to
// cogmer takes a hosted machine on that page, since a cloud session cannot keep their rooms, and how
// this session joins once they are let in, so that a Cowork user is not sent round the same page
// (D-390, the cloud task's page offers a user with no passkey a hosted machine or a computer of their
// own; D-396, every Cowork task takes the cloud task's path).
func TestACloudSessionGivenAnInvitationSaysToTakeAHostedMachineAndHowItJoins(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Mo", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b.use(t)
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	t.Setenv("COGMER_HOST", "claude")
	out := string(captureStdout(t, func() { runJoinByLink(invitation) }))
	for _, want := range []string{"/i#", "Get a hosted machine", "/cogmer:room-join " + room.RoomName + " in this session"} {
		if !strings.Contains(out, want) {
			t.Errorf("the cloud session said %q, without %q", out, want)
		}
	}
}

// Usability run 34 (Cowork, staging 0.11.55): a Cowork cloud session in a room idled until its sandbox
// stopped the daemon, and the user's next message, "did Kit say anything new?", found no daemon
// listening and none being started. The hook kept nothing and said nothing, so the assistant said
// nothing new had come, the prompt never reached the room though the answer did, and Kit's turn came
// one message late. Such a prompt now starts a daemon, is kept for it and recorded once it starts, and
// tells the session that cogmer is catching up; a session in no room starts nothing (D-523, a prompt
// answered before the daemon has caught up with the room says so).
func TestAPromptAfterASandboxSleptStartsTheDaemonIsKeptAndSaysItIsCatchingUp(t *testing.T) {
	d, room, _ := promptRoom(t, false)
	if err := os.MkdirAll(boundDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(boundDir(), "s"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(startingMarker())
	started := 0
	old := startTypedDaemon
	t.Cleanup(func() { startTypedDaemon = old })
	startTypedDaemon = func() error { started++; markDaemonStarting(); return nil }

	nobody := keptPromptContext(map[string]any{"session_id": "elsewhere"}, promptBody(t, "elsewhere", "hello", "p0"), claudeHost{}, time.Now)
	if nobody != "" || started != 0 || len(spoolFiles(t)) != 0 {
		t.Fatalf("a session in no room was told %q, started %d daemons and kept %v", nobody, started, spoolFiles(t))
	}

	const back = "I'm back. Did Kit say anything new?"
	got := keptPromptContext(map[string]any{"session_id": "s"}, promptBody(t, "s", back, "p1"), claudeHost{}, time.Now)
	if got != catchingUpNotice {
		t.Errorf("the prompt after the sandbox slept was told %q, want the catching-up notice", got)
	}
	if started != 1 {
		t.Errorf("the prompt started %d daemons, want one", started)
	}
	// A second prompt while that daemon starts starts no other.
	_ = keptPromptContext(map[string]any{"session_id": "s"}, promptBody(t, "s", "and again", "p2"), claudeHost{}, time.Now)
	if started != 1 {
		t.Errorf("a prompt while a daemon was starting started another (%d in all)", started)
	}

	d.replaySpool()
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := store.ListRoom(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var prompts []string
	for _, e := range evs {
		if e.EventType == EventUserPrompt {
			prompts = append(prompts, e.Content)
		}
	}
	if len(prompts) != 2 || prompts[0] != back {
		t.Errorf("the room holds the prompts %q, want the kept prompt first", prompts)
	}
}
