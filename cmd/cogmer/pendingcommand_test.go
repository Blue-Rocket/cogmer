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

// /cogmer:start is the way in, and the page it opens shows each step after the identity, so the gate
// never tells a user who ran it to run it again (D-432, every way in to cogmer leads to /cogmer:start,
// which opens the identity page).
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
	if !strings.Contains(out, "It then shows each next step. The first is making a room, which you can do in this session: once your identity is made, send /cogmer:room-create here.") ||
		strings.Contains(out, "nothing more") || strings.Contains(out, "run this command again") {
		t.Errorf("start with no identity said %q", out)
	}
	// start leaves nothing it was asked for undone, so it says where setup goes next, and never that
	// nothing was done, which read as a failure beside the page it opened.
	if !strings.HasPrefix(out, "Setup goes on in a page in your browser") || strings.Contains(out, "Nothing was done") {
		t.Errorf("start with no identity began %q", out)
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
