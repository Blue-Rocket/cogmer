package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// plugin/cli.sh is what every slash command runs. Claude Code abandons a command
// whose `!` line exits non-zero, so no model turn runs and the explanation never
// reaches anybody, and these tests hold the script to exiting 0 with everything on
// stdout, and to unpacking the plugin's program and then running the command when the
// machine has none (D-191; D-392, the plugin carries the program for each target,
// compressed, and its first hook unpacks the one for the machine).

// cliHarness copies cli.sh and its shared functions into a plugin root of its own,
// which carries no builds, and a state directory holding nothing.
func cliHarness(t *testing.T) (root, home string) {
	t.Helper()
	root, home = t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "hooks-handlers"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"cli.sh", "hooks-handlers/common.sh"} {
		src, err := os.ReadFile(filepath.Join("../../plugin", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(filepath.Join(root, f), src, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root, home
}

// runCLI runs the script with a path that holds no cogmer, and returns what it
// printed and its exit status.
func runCLI(t *testing.T, root, home string, args ...string) (string, int) {
	t.Helper()
	return runCLIWith(t, root, home, nil, args...)
}

// runCLIWith is runCLI with more variables in the script's environment.
func runCLIWith(t *testing.T, root, home string, env []string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(root, "cli.sh")}, args...)...)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root}, env...)
	out, err := cmd.Output()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return string(out), code
}

// flat joins an explanation's lines, so a phrase can be asserted wherever the
// script happens to wrap it.
func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

// waitFor polls for a file, so a test does not end while a detached start is still
// writing into the directory the test is about to remove.
func waitFor(t *testing.T, path string) bool {
	t.Helper()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func TestACommandWithABinaryPrintsEverythingAndExitsZero(t *testing.T) {
	root, home := cliHarness(t)
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := "#!/usr/bin/env bash\necho \"said on stdout\"\necho \"said on stderr\" >&2\nexit 3\n"
	if err := writeExecutable(filepath.Join(home, "bin", "cogmer"), []byte(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	out, code := runCLI(t, root, home, "guests")
	if code != 0 {
		t.Errorf("exit status %d; Claude Code abandons a command whose line exits non-zero, so the explanation is never read", code)
	}
	for _, want := range []string{"said on stdout", "said on stderr"} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("output lacks %q; a failure the binary reports on stderr must reach the model: %q", want, out)
		}
	}
}

// withBuilds gives the harness's plugin root the program want, compressed, for this machine, as a
// released plugin carries it. The program prints its arguments.
func withBuilds(t *testing.T, root, want string) {
	t.Helper()
	_, name := testPlugin(t, want, "", "")
	program := []byte("#!/usr/bin/env bash\nif [ \"$1\" = version ]; then echo " + want + "; else echo \"the binary ran: $*\"; fi\n")
	gz := gzipped(t, program)
	if err := os.MkdirAll(filepath.Join(root, "builds"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "builds", name+".gz"), gz)
	writeFile(t, filepath.Join(root, "checksums.txt"), []byte(hexSum(gz)+"  "+name+".gz\n"+hexSum(program)+"  "+name+"\n"))
	writeFile(t, filepath.Join(root, "VERSION"), []byte(want+"\n"))
}

// A command on a machine with no program unpacks the one the plugin carries and runs, so the
// command is typed once, in a cloud task's new sandbox as on a computer whose plugin was installed
// inside a running session.
func TestACommandWithNoProgramUnpacksItAndRuns(t *testing.T) {
	root, home := cliHarness(t)
	withBuilds(t, root, "0.11.4")
	start := time.Now()
	out, code := runCLIWith(t, root, home, []string{"COGMER_ADDR=127.0.0.1:1"}, "whoami")
	if code != 0 {
		t.Errorf("exit status %d", code)
	}
	if !strings.Contains(out, "the binary ran: whoami") {
		t.Errorf("the command did not run once the program was unpacked: %q", out)
	}
	if strings.Contains(flat(out), "again") {
		t.Errorf("a command that ran told the user to run something again: %q", out)
	}
	t.Logf("unpacked and ran in %s", time.Since(start))
	if raw, err := os.ReadFile(filepath.Join(home, "install-notice")); err != nil || strings.TrimSpace(string(raw)) != "0.11.4" {
		t.Errorf("a first unpack left the mark %q, %v", raw, err)
	}
}

// A command whose program cannot be unpacked says why at once, with the reason the unpacking
// recorded, and exits 0 so that the model is given the reason.
func TestACommandWhoseProgramCannotBeUnpackedSaysWhy(t *testing.T) {
	root, home := cliHarness(t)
	writeFile(t, filepath.Join(root, "VERSION"), []byte("0.11.4\n"))
	writeFile(t, filepath.Join(root, "distribution.txt"), []byte("Some/repository\n"))
	out, code := runCLIWith(t, root, home, []string{"COGMER_ADDR=127.0.0.1:1"}, "whoami")
	if code != 0 {
		t.Errorf("exit status %d", code)
	}
	for _, want := range []string{"could not be unpacked", "carries no program", "Some/repository", "install.log"} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
}

// A restart stops the daemon and starts one, and says whether it is answering. The
// first test uses a stand-in that records how it was called, so the order and the
// flags are checked without a daemon. The second runs real builds.

func TestARestartStopsThenStartsAndSaysWhenNothingAnswers(t *testing.T) {
	root, home := cliHarness(t)
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(home, "calls")
	bin := "#!/usr/bin/env bash\necho \"$@\" >> \"" + log + "\"\n"
	if err := writeExecutable(filepath.Join(home, "bin", "cogmer"), []byte(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	// What the daemon would have recorded when it could not bind.
	state := "blocked\t1\tpeer sync cannot be served: 127.0.0.1:4783 is held by nginx, pid 7, which is not a cogmer daemon\n"
	if err := os.WriteFile(filepath.Join(home, "daemon-state"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", filepath.Join(root, "cli.sh"), "restart")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root,
		"COGMER_ADDR=127.0.0.1:1", "COGMER_RESTART_WAIT=1"}
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("restart exited non-zero, so Claude Code abandons the command and nothing is explained: %v", err)
	}
	out := flat(string(raw))

	var calls []string
	for i := 0; i < 100; i++ {
		b, _ := os.ReadFile(log)
		calls = strings.Fields(strings.ReplaceAll(string(b), "\n", " ; "))
		if strings.Contains(string(b), "daemon") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// The command first asks the program its version, to see whether the plugin carries a newer one.
	joined := strings.TrimSpace(strings.ReplaceAll(strings.Join(calls, " "), "version ;", ""))
	if !strings.HasPrefix(joined, "stop --for-restart") {
		t.Errorf("the daemon was not stopped first, with the flag that keeps stop from saying nothing runs: %q", joined)
	}
	if !strings.Contains(joined, "daemon") {
		t.Errorf("no daemon was started after the stop: %q", joined)
	}
	for _, want := range []string{"was started and is not answering", "It recorded why", "held by nginx", "daemon.log"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
}

func TestARestartReplacesARunningDaemonWithOneThatAnswers(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	needsToFindADaemon(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl on this machine")
	}
	dir := t.TempDir()
	bin := buildVersion(t, dir, "0.0.1")
	hooks, peer := freeAddr(t), freeAddr(t)
	env := append(os.Environ(), "COGMER_HOME="+filepath.Join(dir, "home"), "COGMER_ADDR="+hooks,
		"COGMER_PEER_ADDR="+peer, "COGMER_PREFLIGHT=off", "COGMER_PEERS=",
		"COGMER_BIN="+bin, "CLAUDE_PLUGIN_ROOT="+filepath.Join("..", "..", "plugin"))

	first := exec.Command(bin, "daemon")
	first.Env = env
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- first.Wait() }()
	defer func() { _ = first.Process.Kill() }()
	waitForVersion(t, hooks, "0.0.1")
	// Whatever the restart leaves running is stopped afterwards.
	t.Cleanup(func() {
		stop := exec.Command(bin, "stop")
		stop.Env = env
		_ = stop.Run()
	})

	cmd := exec.Command("bash", filepath.Join("..", "..", "plugin", "cli.sh"), "restart")
	cmd.Env = env
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("restart: %v\n%s", err, raw)
	}
	out := string(raw)
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the old daemon was still running after the restart")
	}
	if !strings.Contains(flat(out), "was restarted and is answering") {
		t.Errorf("the restart does not say the daemon answers:\n%s", out)
	}
	if strings.Contains(flat(out), "A new Claude Code session starts one") {
		t.Errorf("the restart says no daemon runs, which stop says and a restart contradicts:\n%s", out)
	}
	if _, ok := daemonVersionAt(hooks); !ok {
		t.Error("no daemon answers on the hooks address after the restart")
	}
}

// A command the installed program does not know is answered with its usage and status 2. Right after
// the plugin updates, a command the new plugin has is that, until the newer program is unpacked
// (D-191).
func olderProgramHarness(t *testing.T, installed, plugin, subcommandStatus string) (root, home string) {
	t.Helper()
	root, home = cliHarness(t)
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := "#!/usr/bin/env bash\n[ \"$1\" = version ] && { echo " + installed + "; exit 0; }\necho \"cogmer -- the usage\" >&2\nexit " + subcommandStatus + "\n"
	if err := writeExecutable(filepath.Join(home, "bin", "cogmer"), []byte(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(plugin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, home
}

// A program older than the plugin is replaced by the one the plugin carries before the command
// runs, so the command reaches the program that knows it.
func TestACommandUnpacksTheNewerProgramBeforeItRuns(t *testing.T) {
	root, home := olderProgramHarness(t, "0.11.1", "0.11.4", "2")
	withBuilds(t, root, "0.11.4")
	out, code := runCLIWith(t, root, home, []string{"COGMER_ADDR=127.0.0.1:1"}, "health")
	if code != 0 {
		t.Errorf("exit status %d", code)
	}
	if !strings.Contains(out, "the binary ran: health") || strings.Contains(out, "the usage") {
		t.Errorf("the command did not reach the newer program: %q", out)
	}
	if _, err := os.Stat(filepath.Join(home, "install-notice")); err == nil {
		t.Error("an upgrade left the mark of a first install")
	}
}

// When the newer program cannot be unpacked, the older program's usage is not passed on as the
// answer, which the model would read as a fault; the command says why the newer one is missing.
func TestACommandTheOlderProgramDoesNotKnowSaysWhyTheNewerIsMissing(t *testing.T) {
	root, home := olderProgramHarness(t, "0.11.1", "0.11.4", "2")
	out, code := runCLI(t, root, home, "health")
	if code != 0 {
		t.Errorf("exit status %d", code)
	}
	for _, want := range []string{"needs a newer cogmer than the 0.11.1", "could not be unpacked", "carries no program"} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, "the usage") {
		t.Errorf("the older program's usage was passed on as the answer: %q", out)
	}
}

func TestAProgramAtThePluginsVersionOrNewerKeepsItsUsage(t *testing.T) {
	for _, installed := range []string{"0.11.4", "0.11.9"} {
		root, home := olderProgramHarness(t, installed, "0.11.4", "2")
		out, code := runCLI(t, root, home, "nosuchcommand")
		if code != 0 || !strings.Contains(out, "the usage") || strings.Contains(out, "updating") {
			t.Errorf("with %s installed and the plugin at 0.11.4 the command answered %q, status %d", installed, out, code)
		}
	}
}

func TestAnOlderProgramsOtherFailuresAreNotCalledAnUpdate(t *testing.T) {
	root, home := olderProgramHarness(t, "0.11.1", "0.11.4", "1")
	out, _ := runCLI(t, root, home, "guests")
	if strings.Contains(out, "updating") || !strings.Contains(out, "the usage") {
		t.Errorf("a failure other than an unknown command was called an update: %q", out)
	}
}
