package main

import (
	"testing"
)

// The address of the Claude task a command was typed in is made only in a Claude Code on the web
// session, and only from an identifier of the form seen there, cse_ followed by letters and digits
// (B41), so that the task's page links to no other page.
func TestTheTaskAddressIsMadeOnlyForAClaudeCodeWebTaskWithAValidIdentifier(t *testing.T) {
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	web := []string{"CLAUDE_CODE_REMOTE", "true", "CLAUDE_CODE_ENTRYPOINT", "remote"}
	cases := []struct {
		name string
		env  func(string) string
		want string
	}{
		{"a web task", env(append(web, "CLAUDE_CODE_REMOTE_SESSION_ID", "cse_016Ntj2bJW4V6zcN36dYFFMU")...), "https://claude.ai/code/session_016Ntj2bJW4V6zcN36dYFFMU"},
		{"a Cowork task", env("CLAUDE_CODE_REMOTE", "true", "CLAUDE_CODE_ENTRYPOINT", "remote_cowork", "CLAUDE_CODE_REMOTE_SESSION_ID", "cse_016Ntj2bJW4V6zcN36dYFFMU"), ""},
		{"a cloud session that names no entrypoint", env("CLAUDE_CODE_REMOTE", "true", "CLAUDE_CODE_REMOTE_SESSION_ID", "cse_016Ntj2bJW4V6zcN36dYFFMU"), ""},
		{"a session on the user's own computer", env("CLAUDE_CODE_ENTRYPOINT", "cli", "CLAUDE_CODE_REMOTE_SESSION_ID", "cse_016Ntj2bJW4V6zcN36dYFFMU"), ""},
		{"no identifier", env(web...), ""},
		{"another prefix", env(append(web, "CLAUDE_CODE_REMOTE_SESSION_ID", "session_016Ntj2bJW4V6zcN36dYFFMU")...), ""},
		{"an empty rest", env(append(web, "CLAUDE_CODE_REMOTE_SESSION_ID", "cse_")...), ""},
		{"a path in the rest", env(append(web, "CLAUDE_CODE_REMOTE_SESSION_ID", "cse_01/../../evil")...), ""},
		{"a query in the rest", env(append(web, "CLAUDE_CODE_REMOTE_SESSION_ID", "cse_01?x=y")...), ""},
		{"a host in the rest", env(append(web, "CLAUDE_CODE_REMOTE_SESSION_ID", "cse_01@evil.test")...), ""},
	}
	for _, c := range cases {
		if got := claudeTaskAddress(c.env); got != c.want {
			t.Errorf("%s: the address is %q, want %q", c.name, got, c.want)
		}
	}
}

// A task keeps from a command only an address of the Claude task's form, and tells it to the page
// beside the command's outcome, so that the page is never given another page to link to.
func TestATaskKeepsOnlyAClaudeTaskAddressFromItsCommand(t *testing.T) {
	c := pendingTask(t)
	for addr, kept := range map[string]bool{
		"https://claude.ai/code/session_016Ntj2bJW4V6zcN36dYFFMU":  true,
		"https://evil.test/code/session_016Ntj2bJW4V6zcN36dYFFMU":  false,
		"https://claude.ai/code/session_01?next=https://evil.test": false,
		"javascript:alert(1)": false,
	} {
		var res taskIntentResponse
		c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "create", Session: "s", Host: "claude", Back: addr}}, &res)
		if res.Error != "" {
			t.Fatalf("the command was answered %+v", res)
		}
		if got := c.d.loadTask().Intent.Back; (got == addr) != kept || (!kept && got != "") {
			t.Errorf("for %q the task kept %q", addr, got)
		}
		if got := taskAskOf(t, c).Back; (got == addr) != kept {
			t.Errorf("for %q the page was told %q", addr, got)
		}
	}
}

// Once the command a task's user approved completes, the task tells the page the name of the room
// its session is in, which a create learns only once the room is founded.
func TestACompletedTaskCommandNamesTheRoomItsSessionIsIn(t *testing.T) {
	c := pendingTask(t)
	c.use(t)
	if err := c.d.members.RecordRoom("room-blue-fox", "blue-fox", false); err != nil {
		t.Fatal(err)
	}
	if err := c.d.members.BindSession("the-session", "room-blue-fox"); err != nil {
		t.Fatal(err)
	}
	st := c.d.loadTask()
	st.Intent = &taskIntent{Op: "create", Session: "the-session", Host: "claude"}
	if err := c.d.saveTask(st); err != nil {
		t.Fatal(err)
	}
	realRun := runTaskCommand
	t.Cleanup(func() { runTaskCommand = realRun })
	runTaskCommand = func(taskIntent, []string) (string, error) { return "the command's own words", nil }
	c.d.completeIntent()
	in := c.d.loadTask().Intent
	if in.Done != "the command's own words" || in.RoomName != "blue-fox" {
		t.Errorf("the completed command is %+v", in)
	}
}

// B41's check fails in a Claude Code on the web session whose identifier is not of the form the
// task's address is made from, and passes for one that is, and outside such a session.
func TestB41DetectsAnIdentifierOfAnotherForm(t *testing.T) {
	check := behavior(t, "B41").Check
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "remote")
	t.Setenv("CLAUDE_CODE_REMOTE_SESSION_ID", "cse_016Ntj2bJW4V6zcN36dYFFMU")
	if err := check(nil); err != nil {
		t.Errorf("an identifier of the form seen was refused: %v", err)
	}
	t.Setenv("CLAUDE_CODE_REMOTE_SESSION_ID", "sess-0f3a-1b2c")
	if err := check(nil); err == nil {
		t.Error("an identifier of another form passed")
	}
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "remote_cowork")
	if err := check(nil); err != nil {
		t.Errorf("a Cowork task's identifier was checked: %v", err)
	}
}
