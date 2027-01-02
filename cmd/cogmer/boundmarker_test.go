package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A session in no room reaches nothing of cogmer's but the commands its user types
// (D-284). These tests run plugin/hooks-handlers/run.sh against bindings made through
// Membership, so the file a binding writes and the file the script looks for cannot
// drift apart without one of them failing.

// hookHarness is a plugin root holding run.sh and common.sh, and a state directory
// whose program only records that it ran and what it was given.
func hookHarness(t *testing.T) (root, home string) {
	t.Helper()
	root, home = t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "hooks-handlers"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"hooks-handlers/run.sh", "hooks-handlers/common.sh"} {
		src, err := os.ReadFile(filepath.Join("../../plugin", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(filepath.Join(root, f), src, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	stub := "#!/usr/bin/env bash\ncat > \"$COGMER_HOME/ran\"\n"
	if err := writeExecutable(filepath.Join(home, "bin", "cogmer"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COGMER_HOME", home)
	return root, home
}

// hookEnv is added to the script's environment by a test that needs more than the
// harness gives it.
var hookEnv []string

// runHookScript runs the script as a host would, and reports whether the program ran
// and, if it did, what it read.
func runHookScript(t *testing.T, root, home, payload string, args ...string) (ran bool, got string) {
	t.Helper()
	_ = os.Remove(filepath.Join(home, "ran"))
	cmd := exec.Command("bash", append([]string{filepath.Join(root, "hooks-handlers", "run.sh")}, args...)...)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root}, hookEnv...)
	cmd.Stdin = strings.NewReader(payload)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run.sh %v failed: %v", args, err)
	}
	if len(out) != 0 {
		t.Fatalf("run.sh %v wrote %q to stdout, which the host would inject", args, out)
	}
	b, err := os.ReadFile(filepath.Join(home, "ran"))
	if err != nil {
		return false, ""
	}
	return true, string(b)
}

func openHookMembership(t *testing.T) (*Membership, Room) {
	t.Helper()
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	room, err := createTestRoom(m, testUserID(t), false)
	if err != nil {
		t.Fatal(err)
	}
	return m, room
}

func TestAHookForASessionInNoRoomNeverStartsTheProgram(t *testing.T) {
	root, home := hookHarness(t)
	openHookMembership(t)

	for _, args := range [][]string{{"hook", "prompt"}, {"hook", "stop"}} {
		if ran, _ := runHookScript(t, root, home, `{"session_id":"sess-1","prompt":"hello"}`, args...); ran {
			t.Errorf("%v for a session in no room started the program", args)
		}
	}
	if ran, _ := runHookScript(t, root, home, `{"session_id":"thread-1","turn_id":"t","prompt":"hello"}`,
		"hook", "--host", "codex", "prompt"); ran {
		t.Error("a Codex prompt from a thread in no room started the program")
	}
}

func TestAHookForABoundSessionHandsTheProgramItsPayloadUnchanged(t *testing.T) {
	root, home := hookHarness(t)
	m, room := openHookMembership(t)
	if err := m.BindSession("sess-1", room.RoomID); err != nil {
		t.Fatal(err)
	}
	payload := `{"session_id":"sess-1","prompt":"hello"}`
	for _, kind := range []string{"prompt", "stop"} {
		ran, got := runHookScript(t, root, home, payload, "hook", kind)
		if !ran {
			t.Errorf("hook %s for a session in a room did not start the program", kind)
		}
		if got != payload {
			t.Errorf("hook %s handed the program %q, want %q", kind, got, payload)
		}
	}

	// A Codex thread is stored under the host's own form of its identifier, and the
	// script finds it from the bare thread its hook carries.
	if err := m.BindSession(codexHost{}.SessionID("thread-1"), room.RoomID); err != nil {
		t.Fatal(err)
	}
	if ran, _ := runHookScript(t, root, home, `{"session_id":"thread-1","turn_id":"t"}`,
		"hook", "--host", "codex", "stop"); !ran {
		t.Error("a Codex stop from a thread in a room did not start the program")
	}
}

func TestACommandFromASessionInNoRoomReachesTheProgram(t *testing.T) {
	root, home := hookHarness(t)
	openHookMembership(t)
	if ran, _ := runHookScript(t, root, home, `{"session_id":"sess-1","prompt":"/cogmer:room-join amber-fox"}`,
		"hook", "prompt"); !ran {
		t.Error("a typed command from a session in no room never reached the program, so the reply to it would be captured once it binds the session (D-209)")
	}
	if ran, _ := runHookScript(t, root, home, `{"session_id":"thread-1","turn_id":"t","prompt":"$cogmer room-join amber-fox"}`,
		"hook", "--host", "codex", "prompt"); !ran {
		t.Error("a typed Codex command from a thread in no room never reached the program")
	}
}

func TestEveryDoubtAboutASessionCallsTheProgram(t *testing.T) {
	root, home := hookHarness(t)
	cases := map[string]struct {
		payload string
		args    []string
	}{
		"no session identifier":      {`{"prompt":"hello"}`, []string{"hook", "prompt"}},
		"an identifier with a dot":   {`{"session_id":"../membership.db","prompt":"hello"}`, []string{"hook", "prompt"}},
		"an escaped identifier":      {`{"session_id":"a\"b","prompt":"hello"}`, []string{"hook", "prompt"}},
		"a host it does not know":    {`{"session_id":"sess-1"}`, []string{"hook", "--host", "elsewhere", "prompt"}},
		"arguments that are no hook": {`{"session_id":"sess-1"}`, []string{"version"}},
	}

	// With no directory of bound sessions, nothing can be known, so every hook calls.
	if ran, _ := runHookScript(t, root, home, `{"session_id":"sess-1","prompt":"hello"}`, "hook", "prompt"); !ran {
		t.Error("with no directory of bound sessions, a hook did not call the program")
	}

	openHookMembership(t)
	for name, c := range cases {
		if ran, _ := runHookScript(t, root, home, c.payload, c.args...); !ran {
			t.Errorf("%s: the hook ended without calling the program", name)
		}
	}
}

func TestLeavingARoomEndsTheHooksCalls(t *testing.T) {
	root, home := hookHarness(t)
	m, room := openHookMembership(t)
	if err := m.BindSession("sess-1", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LeaveSession("sess-1"); err != nil {
		t.Fatal(err)
	}
	if ran, _ := runHookScript(t, root, home, `{"session_id":"sess-1","prompt":"hello"}`, "hook", "prompt"); ran {
		t.Error("a session that left its room still started the program")
	}
	// Rejoining is a binding like any other.
	if err := m.BindSession("sess-1", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if ran, _ := runHookScript(t, root, home, `{"session_id":"sess-1","prompt":"hello"}`, "hook", "prompt"); !ran {
		t.Error("a session that rejoined its room did not start the program")
	}
}

// A store written before these files existed has bound sessions and no directory.
// Opening it must give every one of them a file before the directory appears.
func TestAStoreFromBeforeTheFilesGetsOneForEveryBoundSession(t *testing.T) {
	root, home := hookHarness(t)
	m, room := openHookMembership(t)
	for _, s := range []string{"sess-1", codexHost{}.SessionID("thread-1")} {
		if err := m.BindSession(s, room.RoomID); err != nil {
			t.Fatal(err)
		}
	}
	m.Close()
	if err := os.RemoveAll(filepath.Join(home, boundDirName)); err != nil {
		t.Fatal(err)
	}

	m2, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if ran, _ := runHookScript(t, root, home, `{"session_id":"sess-1"}`, "hook", "stop"); !ran {
		t.Error("a session bound before the files existed lost its calls when the store was opened")
	}
	if ran, _ := runHookScript(t, root, home, `{"session_id":"thread-1","turn_id":"t"}`, "hook", "--host", "codex", "stop"); !ran {
		t.Error("a Codex thread bound before the files existed lost its calls when the store was opened")
	}
}

// A cloud session in no room is ended in the script like any other, so a prompt there starts
// nothing; a command the user types starts its daemon (D-388, a command in a cloud task with no
// identity runs once the user approves the task on the link it prints).
func TestACloudSessionInNoRoomNeverStartsTheProgram(t *testing.T) {
	root, home := hookHarness(t)
	openHookMembership(t)
	hookEnv = []string{"CLAUDE_CODE_REMOTE=true"}
	t.Cleanup(func() { hookEnv = nil })
	if ran, _ := runHookScript(t, root, home, `{"session_id":"sess-1","prompt":"hello"}`, "hook", "prompt"); ran {
		t.Error("a prompt from a cloud session in no room started the program")
	}
}

// A first install is announced at the first prompt after it finishes (D-282, the person is
// shown one line when the install finishes and when cogmer needs repair), and the session that
// started the install is in no room. The line is taken by the real program, while the prompt
// still reaches nothing, and is shown once.
func TestTheFirstPromptAfterAFirstInstallShowsTheNoticeFromASessionInNoRoom(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	root, home := hookHarness(t)
	openHookMembership(t)
	bin := buildVersion(t, t.TempDir(), testBuildVersion)
	if err := os.Rename(bin, filepath.Join(home, "bin", "cogmer")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "install-notice"), []byte("0.10.6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prompt := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("bash", append([]string{filepath.Join(root, "hooks-handlers", "run.sh")}, args...)...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root}
		cmd.Stdin = strings.NewReader(`{"session_id":"sess-1","prompt":"hello"}`)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("run.sh %v failed: %v", args, err)
		}
		return string(out)
	}

	// Codex shows no hook line, so its prompt leaves the mark for a host that does.
	if out := prompt("hook", "--host", "codex", "prompt"); out != "" {
		t.Errorf("a Codex prompt in no room wrote %q", out)
	}
	if out := prompt("hook", "stop"); out != "" {
		t.Errorf("a stop in no room wrote %q", out)
	}
	out := prompt("hook", "prompt")
	var got struct {
		SystemMessage string `json:"systemMessage"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || !strings.Contains(got.SystemMessage, "cogmer 0.10.6 is installed") {
		t.Errorf("the first prompt in no room after the install wrote %q, want the notice", out)
	}
	if out := prompt("hook", "prompt"); out != "" {
		t.Errorf("the notice was shown again: %q", out)
	}
}

// A command typed in a session whose session start unpacked nothing, as a Cowork cloud session in no
// room's does (D-286, a Cowork cloud session in no room starts nothing unless its user's approval is under way), has its prompt
// hook unpack the program and hand it the command, so that the program can start the daemon and the
// command's line finds what the user typed (D-522, a typed command that finds no daemon starts one and
// waits for it to hear the command). A prompt that names no command unpacks nothing.
func TestACommandTypedWhereNothingWasUnpackedUnpacksTheProgramAndReachesIt(t *testing.T) {
	root, _ := testPlugin(t, "9.9.9", "", "")
	osName, arch := runtime.GOOS, runtime.GOARCH
	program := []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo 9.9.9; exit 0; fi\ncat > \"$COGMER_HOME/ran\"\n")
	gz := gzipped(t, program)
	name := "cogmer_" + osName + "_" + arch
	writeFile(t, filepath.Join(root, "builds", name+".gz"), gz)
	writeFile(t, filepath.Join(root, "checksums.txt"), []byte(hexSum(gz)+"  "+name+".gz\n"+hexSum(program)+"  "+name+"\n"))
	if err := os.MkdirAll(filepath.Join(root, "hooks-handlers"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"hooks-handlers/run.sh", "hooks-handlers/common.sh"} {
		src, err := os.ReadFile(filepath.Join("../../plugin", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(filepath.Join(root, f), src, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "bound-sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := hookEnv
	hookEnv = []string{"CLAUDE_CODE_ENTRYPOINT=remote_cowork", "CLAUDE_CODE_REMOTE=true"}
	defer func() { hookEnv = old }()
	if ran, _ := runHookScript(t, root, home, `{"session_id":"s1","prompt":"hello"}`, "hook", "prompt"); ran {
		t.Error("a prompt that names no command reached the program in a session in no room")
	}
	if _, err := os.Stat(filepath.Join(home, "bin", "cogmer")); err == nil {
		t.Error("a prompt that names no command unpacked the program")
	}
	payload := `{"session_id":"s1","prompt":"/cogmer:room-join https://x.example/i#a"}`
	ran, got := runHookScript(t, root, home, payload, "hook", "prompt")
	if !ran || got != payload {
		t.Errorf("the typed command reached the program %v, with %q", ran, got)
	}
}
