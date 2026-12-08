package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const installScript = "../../packaging/install.sh"

// installStub is a stand-in for a host's command line. It records where it ran and its
// arguments, and whatever reached its standard input, using only the shell's builtins so that
// PATH can hold the stubs alone. Adding a marketplace that is there succeeds, as Claude Code
// 2.1.328 and Codex 0.163.0 both did on 2026-12-07.
const installStub = `#!/bin/sh
printf '%s\t%s\t%s\n' "$STUB_HOST" "$PWD" "$*" >> "$STUB_LOG/calls"
while IFS= read -r line || [ -n "$line" ]; do printf '%s\n' "$line" >> "$STUB_LOG/stdin"; done
case "$*" in
  "plugin marketplace add "*)
    if [ -e "$STUB_LOG/$STUB_HOST-added" ]; then echo "already added"; else : > "$STUB_LOG/$STUB_HOST-added"; fi ;;
  "-p "*) echo "Opened the page in your browser: http://127.0.0.1:4782/identity" ;;
esac
exit 0
`

// installRun is one throwaway machine for the script: a home, a folder to run it from, a
// TMPDIR, and the stubs and their log, which sit outside all three.
type installRun struct {
	home, cwd, tmp, stubs, log string
}

func newInstallRun(t *testing.T, hosts ...string) installRun {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the script runs in Git Bash on Windows, which this test does not start")
	}
	root := t.TempDir()
	r := installRun{filepath.Join(root, "home"), filepath.Join(root, "cwd"), filepath.Join(root, "tmp"),
		filepath.Join(root, "stubs"), filepath.Join(root, "log")}
	for _, d := range []string{r.home, r.cwd, r.tmp, r.stubs, r.log} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range hosts {
		stub := strings.Replace(installStub, "#!/bin/sh\n", "#!/bin/sh\nSTUB_HOST="+h+"\n", 1)
		if err := writeExecutable(filepath.Join(r.stubs, h), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// run runs the script with shell, from a file or, when piped, as the shell's standard input,
// as `curl ... | sh` gives it.
func (r installRun) run(t *testing.T, shell string, piped bool) (stdout, stderr string, err error) {
	t.Helper()
	script, rerr := os.ReadFile(installScript)
	if rerr != nil {
		t.Fatal(rerr)
	}
	var cmd *exec.Cmd
	if piped {
		cmd = exec.Command(shell)
		cmd.Stdin = bytes.NewReader(script)
	} else {
		abs, _ := filepath.Abs(installScript)
		cmd = exec.Command(shell, abs)
	}
	cmd.Dir = r.cwd
	cmd.Env = []string{"PATH=" + r.stubs, "HOME=" + r.home, "TMPDIR=" + r.tmp, "STUB_LOG=" + r.log}
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	return o.String(), e.String(), err
}

// calls is each host command the stubs saw, as "<host> <arguments>", and the folder each ran in.
func (r installRun) calls(t *testing.T) (calls, dirs []string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.log, "calls"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		f := strings.SplitN(line, "\t", 3)
		calls = append(calls, f[0]+" "+f[2])
		dirs = append(dirs, f[1])
	}
	return calls, dirs
}

// leftNothing fails when the script left anything in the home, the folder it ran from or
// TMPDIR. The stubs write only to their log, so anything there was written by the script.
func (r installRun) leftNothing(t *testing.T) {
	t.Helper()
	for _, d := range []string{r.home, r.cwd, r.tmp} {
		entries, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			t.Errorf("the script left %s in %s; it writes nothing of its own (D-425)", e.Name(), d)
		}
	}
}

// installNames reads what the script must name from the files that define each: the
// distribution repository users add, and the plugin and marketplace names in the manifests.
func installNames(t *testing.T) (repo, plugin string) {
	t.Helper()
	b, err := os.ReadFile("../../plugin/distribution.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			repo = line
		}
	}
	var p, m struct{ Name string }
	for path, v := range map[string]*struct{ Name string }{
		"../../plugin/.claude-plugin/plugin.json": &p, "../../.claude-plugin/marketplace.json": &m} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}
	return repo, p.Name + "@" + m.Name
}

func expectedInstallCalls(t *testing.T, hosts ...string) []string {
	repo, plugin := installNames(t)
	var want []string
	for _, h := range hosts {
		switch h {
		case "claude":
			want = append(want, "claude plugin marketplace add "+repo, "claude plugin install "+plugin)
		case "codex":
			want = append(want, "codex plugin marketplace add "+repo, "codex plugin add "+plugin)
		}
	}
	for _, h := range hosts {
		if h == "claude" {
			want = append(want, "claude -p /cogmer:start")
		}
	}
	return want
}

const codexTrustStep = "run /hooks, review cogmer's hooks and trust them"

// The script runs only each host's own commands for adding the marketplace and installing the
// plugin, the ones the README gives, and starts cogmer with one Claude Code session in the home
// folder, where no project's settings or hooks run. It never trusts Codex's hooks: it tells the
// user to, and gives Codex no other command (D-425, the install script runs only the hosts' own
// commands).
func TestTheInstallScriptRunsOnlyEachHostsOwnInstallCommands(t *testing.T) {
	for name, hosts := range map[string][]string{
		"both hosts":       {"claude", "codex"},
		"Claude Code only": {"claude"},
		"Codex only":       {"codex"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newInstallRun(t, hosts...)
			out, errOut, err := r.run(t, "/bin/sh", false)
			if err != nil {
				t.Fatalf("the script failed: %v\n%s%s", err, out, errOut)
			}
			got, dirs := r.calls(t)
			want := expectedInstallCalls(t, hosts...)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("the script ran\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
			}
			for i, c := range got {
				if c == "claude -p /cogmer:start" && dirs[i] != r.home {
					t.Errorf("the session ran in %s, not the home folder %s", dirs[i], r.home)
				}
			}
			hasCodex := hosts[len(hosts)-1] == "codex"
			if strings.Contains(out, codexTrustStep) != hasCodex {
				t.Errorf("with %s, the step to trust Codex's hooks was printed %v, want %v:\n%s",
					name, !hasCodex, hasCodex, out)
			}
			r.leftNothing(t)
		})
	}
}

// Running the script again changes nothing and fails nowhere, since both hosts succeed when the
// marketplace is there and the plugin is installed.
func TestTheInstallScriptCanRunAgain(t *testing.T) {
	r := newInstallRun(t, "claude", "codex")
	for i := 1; i <= 2; i++ {
		if out, errOut, err := r.run(t, "/bin/sh", false); err != nil {
			t.Fatalf("run %d failed: %v\n%s%s", i, err, out, errOut)
		}
	}
	got, _ := r.calls(t)
	once := expectedInstallCalls(t, "claude", "codex")
	if want := append(append([]string{}, once...), once...); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("two runs ran\n  %s\nwant the same commands twice:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	r.leftNothing(t)
}

// Given to a shell on its standard input, as `curl ... | sh` gives it, the script runs to its end,
// because no host command reads that input. bash reads a script from a pipe a line at a time, so a
// command that read its input would swallow the lines after it.
func TestTheInstallScriptRunsWhenPipedToAShell(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	r := newInstallRun(t, "claude", "codex")
	out, errOut, err := r.run(t, bash, true)
	if err != nil {
		t.Fatalf("the script failed: %v\n%s%s", err, out, errOut)
	}
	if got, _ := r.calls(t); strings.Join(got, "\n") != strings.Join(expectedInstallCalls(t, "claude", "codex"), "\n") {
		t.Fatalf("piped to bash, the script ran only\n  %s", strings.Join(got, "\n  "))
	}
	if b, err := os.ReadFile(filepath.Join(r.log, "stdin")); err == nil && len(b) > 0 {
		t.Fatalf("a host command read the script's input:\n%s", b)
	}
	if !strings.Contains(out, codexTrustStep) {
		t.Errorf("the script stopped before its last step:\n%s", out)
	}
}

// With neither host on PATH the script says so, names both, and fails, having run nothing.
func TestTheInstallScriptWithNoHostSaysSoAndFails(t *testing.T) {
	r := newInstallRun(t)
	out, errOut, err := r.run(t, "/bin/sh", false)
	if err == nil {
		t.Fatalf("the script succeeded with no host:\n%s%s", out, errOut)
	}
	if !strings.Contains(errOut, "Claude Code (claude)") || !strings.Contains(errOut, "Codex (codex)") {
		t.Errorf("the script did not name both hosts it looked for:\n%s", errOut)
	}
	if got, _ := r.calls(t); len(got) > 0 {
		t.Errorf("the script ran %v with no host", got)
	}
	r.leftNothing(t)
}
