package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A command typed on a computer before the identity exists runs once the identity is made, for the
// session that typed it (D-394, a command typed on a computer before the identity exists runs once
// the identity is made).

func stubTaskCommand(t *testing.T, out string) chan taskIntentRun {
	t.Helper()
	ran := make(chan taskIntentRun, 4)
	real := runTaskCommand
	runTaskCommand = func(in taskIntent, env []string) (string, error) {
		ran <- taskIntentRun{in: in, env: env}
		return out, nil
	}
	t.Cleanup(func() { runTaskCommand = real })
	return ran
}

type taskIntentRun struct {
	in  taskIntent
	env []string
}

func TestACommandTypedBeforeTheIdentityRunsOnceItIsMade(t *testing.T) {
	m := newMachine(t)
	ran := stubTaskCommand(t, "created blue-fox")
	var res taskIntentResponse
	m.local(t, "/identity/pending", taskIntentRequest{Intent: taskIntent{Op: "create", Args: []string{"--show-only"}, Session: "s1", Host: "claude"}}, &res)
	if res.Error != "" || res.URL == "" {
		t.Fatalf("the command was not kept: %+v", res)
	}
	if p := m.d.identityState().Pending; p == nil || !strings.Contains(p.Command, "room-create") || p.Done != "" {
		t.Fatalf("the page shows %+v before the identity exists", p)
	}

	makePasskeyUser(t, m, newSoftPasskey(t))
	var got taskIntentRun
	select {
	case got = <-ran:
	case <-time.After(10 * time.Second):
		t.Fatal("the command did not run once the identity was made")
	}
	env := strings.Join(got.env, " ")
	if got.in.Op != "create" || strings.Join(got.in.Args, " ") != "--show-only" || !strings.Contains(env, "COGMER_HOST=claude") || !strings.Contains(env, "CLAUDE_CODE_SESSION_ID=s1") {
		t.Errorf("the command ran as %+v with %q, not for the session that typed it", got.in, env)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if p := m.d.identityState().Pending; p != nil && p.Done == "created blue-fox" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the page does not show what the command printed: %+v", m.d.identityState().Pending)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// It runs once: a later identity event, such as a renewed chain, runs nothing again.
	m.d.completePendingCommand()
	select {
	case again := <-ran:
		t.Errorf("the command ran a second time: %+v", again.in)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestOnlyACreateOrAJoinIsKeptAndOnlyOnAMachineWithNoIdentity(t *testing.T) {
	m := newMachine(t)
	var res taskIntentResponse
	m.local(t, "/identity/pending", taskIntentRequest{Intent: taskIntent{Op: "start", Session: "s1", Host: "claude"}}, &res)
	if res.Error == "" {
		t.Error("a command other than a create or a join was kept")
	}
	makePasskeyUser(t, m, newSoftPasskey(t))
	res = taskIntentResponse{}
	m.local(t, "/identity/pending", taskIntentRequest{Intent: taskIntent{Op: "create", Session: "s1", Host: "claude"}}, &res)
	if res.Error == "" {
		t.Error("a machine with an identity kept a command for an identity it has")
	}
}

// A command that waited longer than an hour is dropped unrun, since the user who makes the identity
// later may no longer want it.
func TestACommandThatWaitedTooLongIsNotRun(t *testing.T) {
	m := newMachine(t)
	ran := stubTaskCommand(t, "created blue-fox")
	if err := m.d.savePendingCommand(pendingCommand{Intent: taskIntent{Op: "create", Session: "s1", Host: "claude"}, Asked: time.Now().Add(-2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	m.d.completePendingCommand()
	select {
	case got := <-ran:
		t.Errorf("a command kept two hours ago ran: %+v", got.in)
	default:
	}
	if _, err := os.Stat(m.d.pendingCommandPath()); err == nil {
		t.Error("the stale command was kept")
	}
}

// Without a daemon to keep the command, the words say to run it again, and promise nothing.
func TestTheGateSaysToRunTheCommandAgainWhenNothingKeepsIt(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())
	t.Setenv("COGMER_ADDR", "127.0.0.1:1")
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	var w bytes.Buffer
	writeIdentityNeededFor(&w, taskIntent{Op: "create"})
	out := strings.Join(strings.Fields(w.String()), " ")
	if !strings.Contains(out, "run this command again") || strings.Contains(out, "runs by itself") {
		t.Errorf("the gate said %q", out)
	}
}

// /cogmer:start sets up without a room, and the page it opens shows each step after the identity, so
// the gate never tells a user who ran it to run it again (D-432, every way in to cogmer on a computer
// names the room command first).
func TestStartWithNoIdentitySaysThePageShowsEachNextStep(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())
	t.Setenv("COGMER_ADDR", "127.0.0.1:1")
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	var w bytes.Buffer
	writeIdentityNeededFor(&w, taskIntent{Op: "start"})
	out := strings.Join(strings.Fields(w.String()), " ")
	// The page's first step is sending the command that makes a room in a session, and this session
	// can, so start says so rather than that nothing more is typed here.
	// A user a colleague invited is told to make no room before the room command is named for a user
	// nobody invited.
	if !strings.Contains(out, "It then shows each next step. If a colleague invited you, make no room here: paste the join command from their invitation's page into the session you want in the room. Otherwise the first step is making a room, which you can do in this session: once your identity is made, send /cogmer:room-create here.") ||
		strings.Contains(out, "nothing more") || strings.Contains(out, "run this command again") {
		t.Errorf("start with no identity said %q", out)
	}
	// start leaves nothing it was asked for undone, so it says where setup goes next, and never that
	// nothing was done, which read as a failure beside the page it opened.
	if !strings.HasPrefix(out, "Setup goes on in a page in your browser") || strings.Contains(out, "Nothing was done") {
		t.Errorf("start with no identity began %q", out)
	}
}

// /cogmer:start on a computer where a session sent the join command with an invitation names that
// invitation and never the room command, since that user makes no room of their own (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in).
func TestStartWithAnInvitationWaitingNeverNamesTheRoomCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)
	t.Setenv("COGMER_ADDR", "127.0.0.1:1")
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s2")
	p := linkPayload{Kind: linkKindInvitation, Peer: "mira#Mira", Room: "room-eastern-badlands", RoomName: "eastern-badlands", Invitation: "0123456789abcdef0123", Made: time.Now().Unix()}
	if err := recordWaitingJoin(home, p, "s1", time.Now()); err != nil {
		t.Fatal(err)
	}
	var w bytes.Buffer
	writeIdentityNeededFor(&w, taskIntent{Op: "start"})
	out := strings.Join(strings.Fields(w.String()), " ")
	if strings.Contains(out, "room-create") || !strings.Contains(out, "invitation to eastern-badlands") || !strings.Contains(out, "Make no room here") {
		t.Errorf("start with an invitation waiting said %q", out)
	}
}

// On a computer whose identity exists, /cogmer:start opens the identity page, which shows the step the
// user is on, and a cloud container, which has no page of its own for the steps, names the commands
// (D-432).
func TestStartWithAnIdentityOpensTheIdentityPageOnAComputer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)
	setHome(t, home)
	t.Setenv("COGMER_ADDR", "127.0.0.1:1")
	t.Setenv("CLAUDE_PLUGIN_ROOT", "")
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	t.Setenv("CLAUDE_CODE_REMOTE", "")
	f := newIdentityFixture(t)
	id, err := LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	id.User = f.user
	id.Chain = f.chainFor(t, id.private)
	buf, _ := json.Marshal(id)
	if err := os.WriteFile(filepath.Join(home, "identity.json"), buf, 0o600); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(strings.Fields(string(captureStdout(t, runStart))), " ")
	// No daemon answers at the test's address, so the page says it needs one rather than opening.
	if !strings.Contains(out, "Your identity page shows your next step, and your machines once a colleague has joined you.") ||
		!strings.Contains(out, "the page needs it") || strings.Contains(out, "/cogmer:room-create makes a room") {
		t.Errorf("start on a computer with an identity said %q", out)
	}
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	out = strings.Join(strings.Fields(string(captureStdout(t, runStart))), " ")
	if !strings.Contains(out, "/cogmer:room-create makes a room") || strings.Contains(out, "identity page") {
		t.Errorf("start in a cloud container with an identity said %q", out)
	}
}

// makeUserAccepting makes m's user with p's passkey in a first run that also accepts an invitation,
// as the signing page does for a user who opened an invitation link before they had an identity.
func makeUserAccepting(t *testing.T, m *machine, p *softPasskey) {
	t.Helper()
	makeUserAcceptingHash(t, m, p, HashString([32]byte{1, 2, 3}))
}

// makeUserAcceptingHash is makeUserAccepting with the hash of the acceptance the first run signs.
func makeUserAcceptingHash(t *testing.T, m *machine, p *softPasskey, accepts string) {
	t.Helper()
	var start passkeyPage
	m.local(t, "/identity/passkey/create", createRequest{DisplayName: "Ann", MachineName: "laptop"}, &start)
	out, fr := createdWith(t, p, "Y3JlZA", start, "")
	out.Accepts, fr.Accepts = accepts, accepts
	h := fr.Hash()
	a := p.assert(t, h[:])
	out.Signed = []passkeySigned{{Credential: "Y3JlZA", AuthenticatorData: a.AuthenticatorData, ClientDataJSON: a.ClientDataJSON, Signature: a.Signature}}
	var done identityResult
	m.local(t, "/identity/passkey/created", out, &done)
	if done.Status != "created" {
		t.Fatalf("the identity was not made: %+v", done)
	}
}

// A create kept for the identity is not run when the first run that makes the identity also accepts
// a colleague's invitation, since the user came to join that colleague's room: nothing kept is left
// for the identity page, which then shows the steps, and so the invitation accepted and the wait to
// be let in. A kept join runs as it would (D-394, a command typed on a computer before the identity
// exists runs once the identity is made; D-464, accepting an invitation by link is a pending join).
func TestAKeptCreateIsNotRunWhenTheFirstRunAcceptsAnInvitation(t *testing.T) {
	for _, op := range []string{"create", "join"} {
		t.Run(op, func(t *testing.T) {
			m := newMachine(t)
			ran := stubTaskCommand(t, "done")
			var res taskIntentResponse
			m.local(t, "/identity/pending", taskIntentRequest{Intent: taskIntent{Op: op, Args: []string{"x"}, Session: "s1", Host: "claude"}}, &res)
			if res.Error != "" {
				t.Fatalf("the %s was not kept: %+v", op, res)
			}
			makeUserAccepting(t, m, newSoftPasskey(t))
			select {
			case got := <-ran:
				if op == "create" {
					t.Errorf("the kept create ran though the first run accepted an invitation: %+v", got.in)
				}
			case <-time.After(2 * time.Second):
				if op == "join" {
					t.Error("the kept join did not run once the identity was made")
				}
			}
			if op == "create" {
				if p := m.d.identityState().Pending; p != nil {
					t.Errorf("the identity page is still given the dropped create: %+v", p)
				}
				if rooms, _ := m.d.members.SessionRooms(); len(rooms) != 0 {
					t.Errorf("a room was made: %+v", rooms)
				}
			}
		})
	}
}

// The gate's words for a kept create send a user a colleague invited to the invitation's join command,
// whose session joins by itself once they are let in, as the start page does (D-466, a session whose
// user sent the join with an invitation before being let in joins the room once let in), and say that
// no room is made when the passkey accepts a colleague's invitation as it makes the identity; they never
// tell the user to send the room's name once let in. A kept join's words speak of no room.
func TestTheKeptCreatesWordsSendAnInvitedUserToTheInvitationsJoin(t *testing.T) {
	t.Setenv("COGMER_HOST", "claude")
	create := strings.Join(strings.Fields(keptWords("create")), " ")
	for _, want := range []string{"runs by itself for this session", "If a colleague invited you, you are joining their room rather than making one",
		"paste the join command from their invitation's page, /cogmer:room-join with the invitation link, into the session you want in the room",
		"That session joins once they let you in", "If your passkey accepts a colleague's invitation while it makes your identity, this command makes no room"} {
		if !strings.Contains(create, want) {
			t.Errorf("a kept create's words are %q, want %q", create, want)
		}
	}
	if strings.Contains(create, "their room's name") {
		t.Errorf("a kept create's words still send an invited user to the room's name: %q", create)
	}
	if strings.Contains(keptWords("join"), "no room is") {
		t.Errorf("a kept join's words speak of no room: %q", keptWords("join"))
	}
}

// A kept create is dropped only once the identity is made: a first run that accepts an invitation
// and then fails to make the identity, here because identity.json cannot be written, keeps the create
// for the identity a later try makes.
func TestAKeptCreateStaysWhenMakingTheIdentityFails(t *testing.T) {
	m := newMachine(t)
	stubTaskCommand(t, "done")
	var res taskIntentResponse
	m.local(t, "/identity/pending", taskIntentRequest{Intent: taskIntent{Op: "create", Session: "s1", Host: "claude"}}, &res)
	if res.Error != "" {
		t.Fatalf("the create was not kept: %+v", res)
	}
	p := newSoftPasskey(t)
	var start passkeyPage
	m.local(t, "/identity/passkey/create", createRequest{DisplayName: "Ann", MachineName: "laptop"}, &start)
	out, fr := createdWith(t, p, "Y3JlZA", start, "")
	accepts := HashString([32]byte{1, 2, 3})
	out.Accepts, fr.Accepts = accepts, accepts
	h := fr.Hash()
	a := p.assert(t, h[:])
	out.Signed = []passkeySigned{{Credential: "Y3JlZA", AuthenticatorData: a.AuthenticatorData, ClientDataJSON: a.ClientDataJSON, Signature: a.Signature}}
	path := filepath.Join(m.d.homeDirectory(), "identity.json")
	_ = os.Remove(path)
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	var done passkeyPage
	m.local(t, "/identity/passkey/created", out, &done)
	if done.Error == "" || m.d.id.HasUser() {
		t.Fatalf("the identity was made though identity.json could not be written: %+v", done)
	}
	time.Sleep(200 * time.Millisecond)
	if kept := m.d.loadPendingCommand(); kept == nil || kept.Intent.Op != "create" {
		t.Errorf("the kept create is gone after the identity failed to be made: %+v", kept)
	}
}

// The identity page names a kept command in the form of the host whose session sent it, whatever host
// started the daemon, so a Codex user is never told a Claude Code command.
func TestAKeptCommandIsNamedInTheFormOfTheHostThatSentIt(t *testing.T) {
	t.Setenv("COGMER_HOST", "claude")
	m := newMachine(t)
	for host, want := range map[string]string{"codex": "$cogmer room-join", "claude": "/cogmer:room-join"} {
		if err := m.d.savePendingCommand(pendingCommand{Intent: taskIntent{Op: "join", Session: "s1", Host: host, Args: []string{"dusty-basin"}}, Asked: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if v := m.d.pendingView(); v == nil || v.Command != want {
			t.Errorf("a join sent from %s is named %+v, want %q", host, v, want)
		}
	}
}

// What a command kept for the identity did is shown on the identity page just after it ran, and not on a
// visit long after, where its card would read as news of a command the user ran long ago.
func TestAFinishedCommandsCardLeavesTheIdentityPage(t *testing.T) {
	d, _ := testDaemon(t)
	if err := os.MkdirAll(d.homeDirectory(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ago   time.Duration
		shown bool
	}{{time.Minute, true}, {pendingShownAfter + time.Minute, false}} {
		p := pendingCommand{Intent: taskIntent{Op: "create", Done: "created quiet-room"}, Asked: time.Now().Add(-c.ago - time.Minute), Finished: time.Now().Add(-c.ago)}
		if err := d.savePendingCommand(p); err != nil {
			t.Fatal(err)
		}
		if got := d.pendingView() != nil; got != c.shown {
			t.Errorf("a command that finished %s ago is shown: %v, want %v", c.ago, got, c.shown)
		}
	}
}
