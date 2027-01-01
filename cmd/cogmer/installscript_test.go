package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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
// 2.1.328 and Codex 0.163.0 both did on 2026-12-07. Codex lists its feature for asking off, as
// codex-cli 0.179.0 did on 2027-01-01, until the feature is enabled, or lists it on when the log holds
// feature-on, and not at all when it holds feature-absent.
const installStub = `#!/bin/sh
printf '%s\t%s\t%s\n' "$STUB_HOST" "$PWD" "$*" >> "$STUB_LOG/calls"
if [ -n "${COGMER_KEEP_INSTALL_NOTICE:-}" ]; then printf '%s %s\n' "$STUB_HOST" "$*" >> "$STUB_LOG/kept"; fi
while IFS= read -r line || [ -n "$line" ]; do printf '%s\n' "$line" >> "$STUB_LOG/stdin"; done
case "$*" in
  "plugin marketplace add "*)
    if [ -e "$STUB_LOG/$STUB_HOST-added" ]; then echo "already added"; else : > "$STUB_LOG/$STUB_HOST-added"; fi ;;
  "-p "*) echo "Opened the page in your browser: http://127.0.0.1:4782/identity" ;;
  "features list")
    [ -e "$STUB_LOG/feature-absent" ] && exit 0
    state=false; [ -e "$STUB_LOG/feature-on" ] && state=true
    printf 'apps                                     stable             true\n'
    printf 'request_permissions_tool                 under development  %s\n' "$state" ;;
  "features enable request_permissions_tool") : > "$STUB_LOG/feature-on" ;;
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
	// The script keeps a user's no with mkdir and chmod, and forgets it with rm.
	for _, tool := range []string{"mkdir", "chmod", "rm"} {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(r.stubs, tool)); err != nil {
				t.Fatal(err)
			}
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
			t.Errorf("the script left %s in %s; through a host on the PATH it writes nothing of its own", e.Name(), d)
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
		if h == "codex" {
			want = append(want, "codex features list")
		}
	}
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

// codexTrustAgain is what the script says on every Codex route, since Codex drops its trust in a
// plugin's hooks at every update.
const codexTrustAgain = "Codex asks you to trust them again after each update of cogmer"

// The script runs only each host's own commands for adding the marketplace and installing the
// plugin, the ones the README gives, and starts cogmer with one Claude Code session in the home
// folder, where no project's settings or hooks run. It never trusts Codex's hooks: it tells the
// user to, and with nobody at a terminal and no answer given, it leaves Codex's feature for asking
// off (D-425, the install script installs cogmer only through a host's own commands).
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
			// `claude -p` shows no hook's line, so its session leaves the line that says the
			// install finished for the user's next session, and no other command is told to.
			kept, _ := os.ReadFile(filepath.Join(r.log, "kept"))
			wantKept := ""
			if hosts[0] == "claude" {
				wantKept = "claude -p /cogmer:start\n"
			}
			if string(kept) != wantKept {
				t.Errorf("the commands told to keep the install's line were %q, want %q", kept, wantKept)
			}
			hasCodex := hosts[len(hosts)-1] == "codex"
			// The script ends by naming the room command, the first command the start page gives a new
			// user, in each host's form: the Claude Code session it ran opened the page, and a room is
			// made in a session the user works in (D-432).
			// A user a colleague invited is told to make no room and to paste the join command, since a room of their own is not
			// what they came for.
			if hasClaude := hosts[0] == "claude"; strings.Contains(out, "send /cogmer:room-create there") != hasClaude ||
				strings.Contains(out, "If a colleague invited you, make no\nroom: paste the join command") != hasClaude {
				t.Errorf("with %s, the lines naming /cogmer:room-create and what an invited user does were printed %v, want %v:\n%s", name, !hasClaude, hasClaude, out)
			}
			if strings.Contains(out, "run $cogmer room-create") != hasCodex || strings.Contains(out, "$cogmer start") {
				t.Errorf("with %s, the line naming $cogmer room-create was printed %v, want %v:\n%s", name, !hasCodex, hasCodex, out)
			}
			if strings.Contains(out, codexTrustStep) != hasCodex {
				t.Errorf("with %s, the step to trust Codex's hooks was printed %v, want %v:\n%s",
					name, !hasCodex, hasCodex, out)
			}
			if strings.Contains(out, codexTrustAgain) != hasCodex {
				t.Errorf("with %s, the line that Codex asks again after an update was printed %v, want %v:\n%s",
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
	first := expectedInstallCalls(t, "claude", "codex")
	if want := append(append([]string{}, first...), first...); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("two runs ran\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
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

// startPage is the page the script sends a user with neither host to, as the script names it.
func startPage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "start_page="); ok {
			return v
		}
	}
	t.Fatal("the script names no start_page")
	return ""
}

// With neither host on PATH the script says so, names both, prints the address of the page that
// explains the user's choices, and fails, having run nothing. With no opener on PATH the printed
// address is the way there, and nothing else fails.
func TestTheInstallScriptWithNoHostSaysSoAndFails(t *testing.T) {
	r := newInstallRun(t)
	out, errOut, err := r.run(t, "/bin/sh", false)
	if err == nil {
		t.Fatalf("the script succeeded with no host:\n%s%s", out, errOut)
	}
	if !strings.Contains(errOut, "Claude Code (claude)") || !strings.Contains(errOut, "Codex (codex)") {
		t.Errorf("the script did not name both hosts it looked for:\n%s", errOut)
	}
	if !strings.Contains(errOut, startPage(t)) {
		t.Errorf("the script did not print the address of the page that explains the choices:\n%s", errOut)
	}
	if strings.Contains(errOut, "not found") {
		t.Errorf("a missing opener showed an error:\n%s", errOut)
	}
	if got, _ := r.calls(t); len(got) > 0 {
		t.Errorf("the script ran %v with no host", got)
	}
	r.leftNothing(t)
}

// With neither host on PATH, the script opens the page that explains the user's choices with the
// operating system's opener, which reads nothing of a script piped to the shell, and still fails
// (D-425, the install script installs cogmer only through a host's own commands).
func TestTheInstallScriptWithNoHostOpensThePageThatExplainsTheChoices(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	r := newInstallRun(t)
	// The test's PATH holds no uname, so the script takes the opener it uses on Linux.
	opener := strings.Replace(installStub, "#!/bin/sh\n", "#!/bin/sh\nSTUB_HOST=xdg-open\n", 1)
	if err := writeExecutable(filepath.Join(r.stubs, "xdg-open"), []byte(opener), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, piped := range []bool{false, true} {
		out, errOut, err := r.run(t, bash, piped)
		if err == nil {
			t.Fatalf("the script succeeded with no host:\n%s%s", out, errOut)
		}
		if !strings.Contains(errOut, startPage(t)) {
			t.Errorf("the script did not print the page's address beside opening it:\n%s", errOut)
		}
	}
	got, _ := r.calls(t)
	if want := "xdg-open " + startPage(t); strings.Join(got, "\n") != want+"\n"+want {
		t.Errorf("the script ran\n  %s\nwant %s once for each run", strings.Join(got, "\n  "), want)
	}
	if b, err := os.ReadFile(filepath.Join(r.log, "stdin")); err == nil && len(b) > 0 {
		t.Errorf("the opener read the script's input:\n%s", b)
	}
	r.leftNothing(t)
}

// With neither host on PATH, the script looks for the desktop apps in ~/Applications and sends a
// user with Claude's desktop app to the start page's button that installs cogmer from the app's Code
// tab (D-454, Claude's desktop app installs cogmer from a prompt that a start page's button fills in
// a new Code tab session), and a user with the ChatGPT or Codex app, when that app carries no Codex,
// to the start page's steps for Codex, opening that part of the page. It runs no program an app
// carries other than a Codex and still installs nothing (D-425, the install script installs cogmer only through a host's own commands).
func TestTheInstallScriptWithNoHostSendsADesktopAppUserToTheStepsForTheirApp(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	for _, c := range []struct {
		apps   []string
		anchor string
		says   []string
	}{
		{[]string{"Claude"}, "#claude-desktop", []string{"Claude's desktop", "The button at", "opens a session in the app's Code tab that installs cogmer"}},
		{[]string{"Claude", "ChatGPT"}, "#claude-desktop", []string{"Claude's desktop"}},
		{[]string{"ChatGPT"}, "#codex", []string{"the Codex that the\nChatGPT or Codex app carries could not be found"}},
		{[]string{"Codex"}, "#codex", []string{"the Codex that the\nChatGPT or Codex app carries could not be found"}},
	} {
		r := newInstallRun(t)
		opener := strings.Replace(installStub, "#!/bin/sh\n", "#!/bin/sh\nSTUB_HOST=xdg-open\n", 1)
		if err := writeExecutable(filepath.Join(r.stubs, "xdg-open"), []byte(opener), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, app := range c.apps {
			// The app's own program, which the script must never run.
			bundled := filepath.Join(r.home, "Applications", app+".app", "Contents", "MacOS", app)
			if err := os.MkdirAll(filepath.Dir(bundled), 0o755); err != nil {
				t.Fatal(err)
			}
			stub := strings.Replace(installStub, "#!/bin/sh\n", "#!/bin/sh\nSTUB_HOST=bundled-"+app+"\n", 1)
			if err := writeExecutable(bundled, []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		out, errOut, err := r.run(t, bash, true)
		if err == nil {
			t.Fatalf("%v: the script succeeded with no host:\n%s%s", c.apps, out, errOut)
		}
		page := startPage(t) + c.anchor
		if strings.Contains(errOut, "Settings") {
			t.Errorf("%v: the script sends the user to the app's settings:\n%s", c.apps, errOut)
		}
		for _, s := range append(c.says, page) {
			if !strings.Contains(errOut, s) {
				t.Errorf("%v: the script did not say %q:\n%s", c.apps, s, errOut)
			}
		}
		if got, _ := r.calls(t); strings.Join(got, "\n") != "xdg-open "+page {
			t.Errorf("%v: the script ran %v; want only the opener, for %s", c.apps, got, page)
		}
		if entries, _ := os.ReadDir(r.home); len(entries) != 1 || entries[0].Name() != "Applications" {
			t.Errorf("%v: the script left something in the home: %v", c.apps, entries)
		}
	}
}

// The script in the source names the distribution repository plugin/distribution.txt names and the
// start page of the domain plugin/service-domain.txt names, the values scripts/publish.sh writes
// into the released copy, so the released copy is the source's and a reader of either reads the same
// script (D-427, the install script is published at the root of the distribution repository with
// each release).
func TestTheInstallScriptNamesTheDistributionRepositoryAndItsDomainsStartPage(t *testing.T) {
	repo, _ := installNames(t)
	b, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	var marketplace []string
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "marketplace="); ok {
			marketplace = append(marketplace, v)
		}
	}
	if len(marketplace) != 1 || marketplace[0] != repo {
		t.Errorf("the script sets marketplace= to %q; it must set it once, to %s", marketplace, repo)
	}
	domain, err := os.ReadFile("../../plugin/service-domain.txt")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://" + strings.TrimSpace(string(domain)) + "/start"; startPage(t) != want {
		t.Errorf("the script's start_page is %s, not %s", startPage(t), want)
	}
}

// appCodexRun is a machine with the ChatGPT app, and Claude's desktop app when withClaude, and
// neither host on PATH. The ChatGPT app carries a Codex where the app keeps it, the system's
// file commands are on PATH, and curl is a stand-in that serves archive, or fails when archive is
// empty.
func appCodexRun(t *testing.T, withClaude bool, archive []byte) installRun {
	t.Helper()
	r := newInstallRun(t)
	for _, tool := range []string{"mv", "tar", "cat", "gzip"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("no %s", tool)
		}
		if err := os.Symlink(p, filepath.Join(r.stubs, tool)); err != nil {
			t.Fatal(err)
		}
	}
	served := filepath.Join(r.log, "served.tar.gz")
	if err := os.WriteFile(served, archive, 0o644); err != nil {
		t.Fatal(err)
	}
	curl := `#!/bin/sh
printf 'curl\t%s\t%s\n' "$PWD" "$*" >> "$STUB_LOG/calls"
out=
while [ $# -gt 0 ]; do [ "$1" = -o ] && out=$2; shift; done
[ -s "$STUB_LOG/served.tar.gz" ] || exit 22
cat "$STUB_LOG/served.tar.gz" > "$out"
`
	if err := writeExecutable(filepath.Join(r.stubs, "curl"), []byte(curl), 0o755); err != nil {
		t.Fatal(err)
	}
	apps := map[string]string{"ChatGPT": filepath.Join("Contents", "Resources", "codex-cli", "bin", "codex")}
	if withClaude {
		apps["Claude"] = filepath.Join("Contents", "MacOS", "Claude")
	}
	for app, inside := range apps {
		p := filepath.Join(r.home, "Applications", app+".app", inside)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		stub := strings.Replace(installStub, "#!/bin/sh\n", "#!/bin/sh\nSTUB_HOST=app-"+app+"\n", 1)
		if err := writeExecutable(p, []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// pluginArchive is a gzipped tar of a distribution repository as GitHub serves it, under one
// folder named for the repository and branch.
func pluginArchive(t *testing.T, marker string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{
		"cogmer-plugin-main/.claude-plugin/marketplace.json": `{"name":"blue-rocket"}`,
		"cogmer-plugin-main/plugin/marker":                   marker,
	} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// With neither host on PATH and the ChatGPT app on the computer, the script downloads the
// distribution repository into ~/.cogmer-plugin and installs cogmer from that folder with the
// Codex the app carries, which it finds by looking through the app (D-456, a user of the ChatGPT or
// Codex app alone installs cogmer from a terminal with the app's Codex). It never runs Claude's
// desktop app's programs, points a user who has that app too to its button, trusts no hooks, leaves
// in the plugin folder the file naming its route, and a second run gives the same result (D-425, the install script installs cogmer only through a host's own commands).
func TestTheInstallScriptInstallsCogmerInTheCodexTheChatGPTAppCarries(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	repo, plugin := installNames(t)
	for _, withClaude := range []bool{false, true} {
		r := appCodexRun(t, withClaude, pluginArchive(t, "release"))
		codex := filepath.Join(r.home, "Applications", "ChatGPT.app", "Contents", "Resources", "codex-cli", "bin", "codex")
		folder := filepath.Join(r.home, ".cogmer-plugin")
		for _, piped := range []bool{true, false} {
			out, errOut, err := r.run(t, bash, piped)
			if err != nil {
				t.Fatalf("claude app %v: the script failed: %v\n%s%s", withClaude, err, out, errOut)
			}
			for _, s := range []string{codex, "$cogmer room-create", "trust them", codexTrustAgain} {
				if !strings.Contains(out, s) {
					t.Errorf("claude app %v: the script did not say %q:\n%s", withClaude, s, out)
				}
			}
			if hasLink := strings.Contains(out, startPage(t)+"#claude-desktop"); hasLink != withClaude {
				t.Errorf("claude app %v: the script's pointer to Claude's button is %v:\n%s", withClaude, hasLink, out)
			}
		}
		got, _ := r.calls(t)
		once := []string{
			"app-ChatGPT --version",
			"curl -fsSL -o " + folder + ".new.tar.gz https://codeload.github.com/" + repo + "/tar.gz/refs/heads/main",
			"app-ChatGPT plugin marketplace add " + folder,
			"app-ChatGPT plugin add " + plugin,
			"app-ChatGPT features list",
		}
		want := append(append([]string{}, once...), once...)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("claude app %v: the script ran\n  %s\nwant\n  %s", withClaude, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
		if b, err := os.ReadFile(filepath.Join(folder, "plugin", "marker")); err != nil || string(b) != "release" {
			t.Errorf("claude app %v: ~/.cogmer-plugin does not hold the download: %q, %v", withClaude, b, err)
		}
		if _, err := os.Stat(filepath.Join(folder, ".claude-plugin", "marketplace.json")); err != nil {
			t.Errorf("claude app %v: the download's top folder was not stripped: %v", withClaude, err)
		}
		// The plugin folder names its route, so that the copy Codex makes of it updates by this script.
		if b, err := os.ReadFile(filepath.Join(folder, "plugin", routeFile)); err != nil || strings.TrimSpace(string(b)) != routeCodexApp {
			t.Errorf("claude app %v: the plugin folder's route file holds %q, %v", withClaude, b, err)
		}
		entries, _ := os.ReadDir(r.home)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		if strings.Join(names, " ") != ".cogmer-plugin Applications" {
			t.Errorf("claude app %v: the home holds %v; want only the folder and the apps", withClaude, names)
		}
		for _, d := range []string{r.cwd, r.tmp} {
			if entries, _ := os.ReadDir(d); len(entries) > 0 {
				t.Errorf("claude app %v: the script left %v in %s", withClaude, entries, d)
			}
		}
	}
}

// A download that fails leaves the folder an earlier install made as it was, and the script fails
// before Codex is asked to install anything.
func TestTheInstallScriptKeepsTheInstalledFolderWhenTheDownloadFails(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	r := appCodexRun(t, false, nil)
	folder := filepath.Join(r.home, ".cogmer-plugin")
	if err := os.MkdirAll(filepath.Join(folder, "plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "plugin", "marker"), []byte("installed"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := r.run(t, bash, true)
	if err == nil {
		t.Fatalf("the script succeeded with a failed download:\n%s%s", out, errOut)
	}
	if !strings.Contains(errOut, "could not be downloaded") {
		t.Errorf("the script did not say the download failed:\n%s", errOut)
	}
	if b, err := os.ReadFile(filepath.Join(folder, "plugin", "marker")); err != nil || string(b) != "installed" {
		t.Errorf("the installed folder changed: %q, %v", b, err)
	}
	for _, leftover := range []string{".cogmer-plugin.new", ".cogmer-plugin.new.tar.gz"} {
		if _, err := os.Stat(filepath.Join(r.home, leftover)); err == nil {
			t.Errorf("the script left %s", leftover)
		}
	}
	got, _ := r.calls(t)
	for _, c := range got {
		if strings.Contains(c, "plugin ") {
			t.Errorf("the script ran %q after the download failed", c)
		}
	}
}

// With --install-only, as an invitation's page gives it, the script installs cogmer through each
// host's own commands and does nothing more: it starts no session, opens no page and names no room
// command, and says to paste the join command into a new session (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in). Piped to a shell, the flag reaches it after sh -s --.
func TestTheInstallScriptWithInstallOnlyStartsNoSession(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	r := newInstallRun(t, "claude", "codex")
	script, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, "-s", "--", "--install-only")
	cmd.Stdin = bytes.NewReader(script)
	cmd.Dir = r.cwd
	cmd.Env = []string{"PATH=" + r.stubs, "HOME=" + r.home, "TMPDIR=" + r.tmp, "STUB_LOG=" + r.log}
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil {
		t.Fatalf("the script failed: %v\n%s%s", err, o.String(), e.String())
	}
	got, _ := r.calls(t)
	var want []string
	for _, c := range expectedInstallCalls(t, "claude", "codex") {
		if c != "claude -p /cogmer:start" {
			want = append(want, c)
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("with --install-only the script ran\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	out := o.String()
	if strings.Contains(out, "room-create") || !strings.Contains(out, "paste the join command") {
		t.Errorf("with --install-only the script said:\n%s", out)
	}
	r.leftNothing(t)
}

// runWith runs the script from a file with the arguments given, as an agent runs it, with no terminal.
func (r installRun) runWith(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	abs, _ := filepath.Abs(installScript)
	cmd := exec.Command("/bin/sh", append([]string{abs}, args...)...)
	cmd.Dir = r.cwd
	cmd.Env = []string{"PATH=" + r.stubs, "HOME=" + r.home, "TMPDIR=" + r.tmp, "STUB_LOG=" + r.log}
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	return o.String(), e.String(), err
}

const featureEnable = "codex features enable request_permissions_tool"

// featureWarning is how the script states the feature's cost, which it says before any answer.
const featureWarning = "shows a small warning marker, \"1 warning\", at the start of every Codex session"

// The script turns on Codex's feature for asking only on the user's yes, given as
// --codex-feature=yes by whoever asked them, and only once cogmer is installed in Codex. Given no,
// it does not even look. Given no answer with nobody at a terminal, as when an agent runs it, it
// leaves the feature off and says what the feature gives and costs, and the command to turn it on,
// so that the agent asks its user. A Codex that lists the feature on, or not at all, is asked nothing
// (D-457, a Codex command asks Codex each time for the access cogmer needs beyond the sandbox).
func TestTheInstallScriptTurnsOnCodexsFeatureForAskingOnlyOnTheUsersYes(t *testing.T) {
	install := expectedInstallCalls(t, "claude", "codex")
	withEnable := func() []string {
		var w []string
		for _, c := range install {
			w = append(w, c)
			if strings.HasPrefix(c, "codex plugin add ") {
				w = append(w, featureEnable)
			}
		}
		return w
	}()
	withoutList := install[1:]
	for _, c := range []struct {
		name       string
		args       []string
		state      string // the file in the stub's log that sets how Codex lists the feature
		want       []string
		note, done bool
	}{
		{"yes", []string{"--codex-feature=yes"}, "", withEnable, false, true},
		{"no", []string{"--codex-feature=no"}, "", withoutList, false, false},
		{"no answer", nil, "", install, true, false},
		{"yes with the feature on", []string{"--codex-feature=yes"}, "feature-on", install, false, false},
		{"no answer with the feature on", nil, "feature-on", install, false, false},
		{"yes with no such feature", []string{"--codex-feature=yes"}, "feature-absent", install, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newInstallRun(t, "claude", "codex")
			if c.state != "" {
				writeFile(t, filepath.Join(r.log, c.state), nil)
			}
			out, errOut, err := r.runWith(t, c.args...)
			if err != nil {
				t.Fatalf("the script failed: %v\n%s%s", err, out, errOut)
			}
			if got, _ := r.calls(t); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("the script ran\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
			if note := strings.Contains(out, "Nobody was at a terminal to answer"); note != c.note {
				t.Errorf("the note for a run nobody answered was printed %v, want %v:\n%s", note, c.note, out)
			}
			if c.note {
				for _, s := range []string{featureWarning, "network\naccess alone", `"Ask
for approval"`, "ask them whether to turn it on", featureEnable} {
					if !strings.Contains(out, s) {
						t.Errorf("the note lacks %q:\n%s", s, out)
					}
				}
			}
			if done := strings.Contains(out, "Turned on Codex's feature for asking"); done != c.done {
				t.Errorf("the line saying the feature was turned on was printed %v, want %v:\n%s", done, c.done, out)
			}
			if c.name == "no" {
				// The user's no is kept, and is the only thing the script writes.
				if b, err := os.ReadFile(filepath.Join(r.home, ".cogmer", "codex-feature-answer")); err != nil || string(b) != "no\n" {
					t.Fatalf("the user's no was not kept: %q %v", b, err)
				}
				if fi, err := os.Stat(filepath.Join(r.home, ".cogmer")); err != nil || fi.Mode().Perm() != 0o700 {
					t.Errorf("the folder the no is kept in is not private to the account: %v", err)
				}
				_ = os.RemoveAll(filepath.Join(r.home, ".cogmer"))
			}
			r.leftNothing(t)
		})
	}

	// A no given before is not asked again, and the script says how to turn the feature on; a later yes
	// still turns it on and forgets the no (record a choice a user makes as data).
	r0 := newInstallRun(t, "claude", "codex")
	if _, _, err := r0.runWith(t, "--codex-feature=no"); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(r0.log, "calls"))
	out0, _, err := r0.runWith(t)
	if got, _ := r0.calls(t); err != nil || strings.Join(got, "\n") != strings.Join(install, "\n") ||
		strings.Contains(out0, "Nobody was at a terminal") || !strings.Contains(out0, "You answered no") || !strings.Contains(out0, "--codex-feature=yes") ||
		!strings.Contains(out0, "network access alone") || !strings.Contains(out0, "warning marker at the start of every session") || !strings.Contains(out0, "suppress_unstable_features_warning") {
		t.Errorf("a rerun after a no ran %v and said:\n%s", got, out0)
	}
	_ = os.Remove(filepath.Join(r0.log, "calls"))
	out0, _, err = r0.runWith(t, "--codex-feature=yes")
	if got, _ := r0.calls(t); err != nil || strings.Join(got, "\n") != strings.Join(withEnable, "\n") || !strings.Contains(out0, "Turned on") {
		t.Errorf("a yes after a no ran %v and said:\n%s", got, out0)
	}
	if _, err := os.Stat(filepath.Join(r0.home, ".cogmer", "codex-feature-answer")); !os.IsNotExist(err) {
		t.Errorf("a yes after a no left the no kept: %v", err)
	}

	// Without Codex there is nothing to ask, whatever the answer.
	r := newInstallRun(t, "claude")
	out, _, err := r.runWith(t, "--codex-feature=yes")
	if got, _ := r.calls(t); err != nil || strings.Join(got, "\n") != strings.Join(expectedInstallCalls(t, "claude"), "\n") || strings.Contains(out, "feature") {
		t.Errorf("without Codex, a yes ran %v and said:\n%s", got, out)
	}
	if _, errOut, err := r.runWith(t, "--codex-feature=maybe"); err == nil || !strings.Contains(errOut, "usage") {
		t.Errorf("an answer other than yes or no was taken: %v %s", err, errOut)
	}
}

// Run at a terminal, as `curl ... | sh` is by hand, the script asks whether to turn on Codex's
// feature for asking before installing anything, stating in the question the warning Codex then
// shows in every session, reads the answer from the terminal, not from the pipe that holds the
// script, and turns the feature on only for a yes. Pressing Enter leaves it off.
func TestTheInstallScriptAtATerminalAsksBeforeTurningOnCodexsFeature(t *testing.T) {
	scriptCmd, err := exec.LookPath("script")
	if err != nil || runtime.GOOS != "linux" {
		t.Skip("no util-linux script to give the install script a terminal")
	}
	abs, _ := filepath.Abs(installScript)
	for _, c := range []struct {
		answer string
		on     bool
	}{{"y", true}, {"yes", true}, {"", false}, {"n", false}} {
		r := newInstallRun(t, "claude", "codex")
		cmd := exec.Command(scriptCmd, "-qec", "PATH="+r.stubs+" /bin/sh -c '/bin/cat "+abs+" | /bin/sh'", "/dev/null")
		cmd.Dir = r.cwd
		cmd.Env = []string{"PATH=/usr/bin:/bin", "SHELL=/bin/sh", "HOME=" + r.home, "TMPDIR=" + r.tmp, "STUB_LOG=" + r.log}
		cmd.Stdin = strings.NewReader(c.answer + "\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("answer %q: the script failed: %v\n%s", c.answer, err, out)
		}
		text := strings.ReplaceAll(string(out), "\r", "")
		q := strings.Index(text, "Turn on Codex's feature for asking, with that warning marker in every Codex session? [y/N]")
		if q < 0 || !strings.Contains(text[:q], featureWarning) {
			t.Fatalf("answer %q: the script did not ask with the warning stated first:\n%s", c.answer, text)
		}
		if i := strings.Index(text, "Installing cogmer"); i >= 0 && i < q {
			t.Errorf("answer %q: the script installed before asking:\n%s", c.answer, text)
		}
		got, _ := r.calls(t)
		if on := strings.Contains(strings.Join(got, "\n"), featureEnable); on != c.on {
			t.Errorf("answer %q: the feature was turned on %v, want %v; the script ran\n  %s", c.answer, on, c.on, strings.Join(got, "\n  "))
		}
		if strings.Contains(text, "Nobody was at a terminal") {
			t.Errorf("answer %q: the script said nobody was there to answer:\n%s", c.answer, text)
		}
		// After a no, the script says how to turn the feature on later, and keeps the no.
		_, kept := os.Stat(filepath.Join(r.home, ".cogmer", "codex-feature-answer"))
		if !c.on && (!strings.Contains(text, "To turn it on later") || kept != nil) {
			t.Errorf("answer %q: after a no the script kept it %v and said:\n%s", c.answer, kept == nil, text)
		}
		if c.on && kept == nil {
			t.Errorf("answer %q: a yes was kept as a no", c.answer)
		}
	}

	// Its output piped on, as in `curl ... | sh | tee log`, with its errors still at the terminal, it
	// still asks.
	r := newInstallRun(t, "claude", "codex")
	cmd := exec.Command(scriptCmd, "-qec", "PATH="+r.stubs+" /bin/sh -c '/bin/cat "+abs+" | /bin/sh | /bin/cat'", "/dev/null")
	cmd.Dir = r.cwd
	cmd.Env = []string{"PATH=/usr/bin:/bin", "SHELL=/bin/sh", "HOME=" + r.home, "TMPDIR=" + r.tmp, "STUB_LOG=" + r.log}
	cmd.Stdin = strings.NewReader("y\n")
	out, err := cmd.CombinedOutput()
	if got, _ := r.calls(t); err != nil || !strings.Contains(strings.Join(got, "\n"), featureEnable) {
		t.Errorf("with its output piped on, the script did not ask: %v\n%s", err, out)
	}
}
