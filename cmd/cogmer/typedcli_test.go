package main

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

// typeCommand hands the daemon at this process's address the prompt hook's word that session sid's
// user typed prompt, as the host does before the command's shell line runs.
func typeCommand(t *testing.T, sid, prompt string) {
	t.Helper()
	raw, _ := json.Marshal(promptReq{Host: "claude", SessionID: sid, PromptID: "p-" + prompt, Prompt: prompt})
	resp, err := localPost(localClient(0), "http://"+addr()+"/hook/prompt", raw)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

// A command that takes one name, run through the plugin's command script as a command file runs it,
// takes the whole of what the user typed as that name, with or without quotation marks around it, and
// a command that takes more takes a quoted name as one argument (D-511, a typed command's arguments
// reach the program from what its prompt hook heard, and never through a shell).
func TestATypedNameWithASpaceReachesTheCommandWholeThroughThePluginsScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command script runs under bash")
	}
	d, _ := testDaemon(t)
	localTestServer(t, d)
	root, _ := cliHarness(t)
	bin := buildVersion(t, t.TempDir(), testBuildVersion)
	env := []string{"COGMER_BIN=" + bin, "COGMER_ADDR=" + addr(), "COGMER_HOST=claude", "CLAUDE_CODE_SESSION_ID=typed-cli"}
	for _, typed := range []string{"Nora P", `"Nora P"`, "“Nora P”"} {
		typeCommand(t, "typed-cli", "/cogmer:peer-forget "+typed)
		out, _ := runCLIWith(t, root, homeDir(), env, "forget", "--typed")
		// The command names the peer it looked for, which shows the argument it was given.
		if !strings.Contains(out, `no peer you call "Nora P";`) {
			t.Errorf("forget typed as %s said %q", typed, out)
		}
	}
	for _, c := range []struct {
		sub, rest string
		want      []string
	}{
		{"forget", "“Nora P”", []string{"Nora P"}},
		{"rename", `"Nora P" Nora`, []string{"Nora P", "Nora"}},
		{"rename", "‘Nora P’ Nora Pérez", []string{"Nora P", "Nora", "Pérez"}},
		{"join", "https://x.example/i#a;b --show-only", []string{"https://x.example/i#a;b", "--show-only"}},
		{"create", "", []string{}},
	} {
		if got := splitTyped(c.sub, c.rest); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s %s split into %q, want %q", c.sub, c.rest, got, c.want)
		}
	}
}

// A typed command the daemon heard no message beginning with, as one the user wrote inside a longer
// message, which the host hands the prompt hook as ordinary text, does nothing and says so, and never
// that cogmer was not running; one run while no daemon answers, and none starts, says that cogmer was
// not running and names the command that starts it, and never to send the command again (D-511, a
// typed command's arguments reach the program from what its prompt hook heard, and never through a
// shell; D-522, a typed command that finds no daemon starts one and waits for it to hear the command).
func TestATypedCommandTheDaemonDidNotHearSaysWhy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command script runs under bash")
	}
	d, _ := testDaemon(t)
	localTestServer(t, d)
	root, _ := cliHarness(t)
	bin := buildVersion(t, t.TempDir(), testBuildVersion)
	env := []string{"COGMER_BIN=" + bin, "COGMER_ADDR=" + addr(), "COGMER_HOST=claude", "CLAUDE_CODE_SESSION_ID=inside"}
	typeCommand(t, "inside", "Which venue fits best? Also: /cogmer:room-create")
	out, _ := runCLIWith(t, root, homeDir(), env, "create", "--typed")
	if strings.TrimSpace(out) != typedInsideLine {
		t.Errorf("a command inside a longer message said %q", out)
	}
	if rooms, _ := d.members.Rooms(); len(rooms) != 1 {
		t.Errorf("a command the daemon did not hear changed the rooms: %d", len(rooms))
	}
	// The daemon this command starts cannot listen at the first port, which only the system may bind.
	down := []string{"COGMER_BIN=" + bin, "COGMER_ADDR=127.0.0.1:1", "COGMER_PEER_ADDR=127.0.0.1:2", "COGMER_HOST=claude",
		"CLAUDE_CODE_SESSION_ID=inside", typedStartWaitVar + "=1"}
	if out, _ := runCLIWith(t, root, homeDir(), down, "create", "--typed"); !strings.Contains(out, typedNotHeardLine) ||
		strings.Contains(out, "again") || !strings.Contains(out, "/cogmer:self-restart") {
		t.Errorf("a command run while no daemon answers said %q", out)
	}
}
