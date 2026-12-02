package main

import (
	"bytes"
	"os"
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
