//go:build !windows

package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// The plugin's first hook unpacks the program it carries, checked against the plugin's hashes
// before and after gzip (D-392, the plugin carries the program for each target, compressed, and its
// first hook unpacks the one for the machine), and, as the move release, replaces any program of
// another version (D-391). These run the plugin's own shell function against a plugin made for the test, whose
// program is a stand-in that reports a version.

// versionScript is a program that reports a version, which is all the unpacking asks of one.
func versionScript(v string) []byte {
	return []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo " + v + "; fi\n")
}

func gzipped(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// testPlugin is a plugin root carrying want's program for this machine, compressed, with the hashes
// of both forms, or with the hashes given for each when they are not empty.
func testPlugin(t *testing.T, want, gzSum, rawSum string) (root, name string) {
	t.Helper()
	osName := map[string]string{"darwin": "darwin", "linux": "linux"}[runtime.GOOS]
	arch := map[string]string{"arm64": "arm64", "amd64": "amd64"}[runtime.GOARCH]
	if osName == "" || arch == "" {
		t.Skip("the unpacking has no build for this platform")
	}
	name = fmt.Sprintf("cogmer_%s_%s", osName, arch)
	program := versionScript(want)
	gz := gzipped(t, program)
	if gzSum == "" {
		gzSum = hexSum(gz)
	}
	if rawSum == "" {
		rawSum = hexSum(program)
	}
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "builds"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "VERSION"), []byte(want+"\n"))
	writeFile(t, filepath.Join(root, "builds", name+".gz"), gz)
	writeFile(t, filepath.Join(root, "checksums.txt"), []byte("# hashes\n"+gzSum+"  "+name+".gz\n"+rawSum+"  "+name+"\n"))
	writeFile(t, filepath.Join(root, "distribution.txt"), []byte("# where\nSome/repository\n"))
	return root, name
}

type unpackRun struct {
	home    string
	log     string
	output  string // what the function printed, which must be nothing
	failed  string // the reason it gave, when it failed
	version string // what the program at the install path reports afterwards
}

// unpackInto runs the plugin's unpack_program for the plugin at root, on a machine whose state
// directory is home.
func unpackInto(t *testing.T, root, home string) unpackRun {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	cmd := exec.Command("bash", "-c", `. plugin/hooks-handlers/common.sh; unpack_program; printf '%s' "$ct_unpack_failed" > "$COGMER_HOME/why"`)
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "COGMER_HOME="+home, "CLAUDE_PLUGIN_ROOT="+root, "COGMER_BIN=", "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("unpack_program: %v\n%s", err, out)
	}
	run := unpackRun{home: home, output: string(out)}
	if b, err := os.ReadFile(filepath.Join(home, "install.log")); err == nil {
		run.log = string(b)
	}
	if b, err := os.ReadFile(filepath.Join(home, "why")); err == nil {
		run.failed = string(b)
	}
	if out, err := exec.Command(filepath.Join(home, "bin", "cogmer"), "version").Output(); err == nil {
		run.version = strings.TrimSpace(string(out))
	}
	return run
}

// runInstaller unpacks a plugin that carries want on a machine whose program reports installed, or
// that has none when installed is empty.
func runInstaller(t *testing.T, installed, want string) unpackRun {
	t.Helper()
	root, _ := testPlugin(t, want, "", "")
	home := t.TempDir()
	if installed != "" {
		target := filepath.Join(home, "bin", "cogmer")
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(target, versionScript(installed), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return unpackInto(t, root, home)
}

// The move release puts its own program in place of a newer one, since the general release does
// not run an identity made from a recovery phrase and the user installs the move release in place of
// the general plugin (D-391, the move release is sent to its users as a plugin file that carries its
// builds, and is published nowhere).
func TestTheMoveReleaseReplacesANewerProgram(t *testing.T) {
	for _, c := range []struct{ installed, want string }{
		{"0.11.0", "0.10.9"},
		{"0.11.3", "0.10.9"},
		{"1.0.0", "0.10.9"},
	} {
		run := runInstaller(t, c.installed, c.want)
		if run.version != c.want {
			t.Errorf("the move release, %s, left %q where %s was", c.want, run.version, c.installed)
		}
		if !strings.Contains(run.log, "unpacked "+c.want+" for") || !strings.Contains(run.log, "over "+c.installed) {
			t.Errorf("nothing says %s was unpacked over %s:\n%s", c.want, c.installed, run.log)
		}
	}
}

func TestANewerPluginReplacesAnOlderProgram(t *testing.T) {
	for _, c := range []struct{ installed, want string }{
		{"0.7.4", "0.10.2"},
		{"0.9.1", "0.10.0"}, // the numbers, which a comparison of letters would get backwards
		{"0.7.4", "0.7.4.1"},
		{"dev", "0.10.2"}, // no order to go by, so a difference replaces, as it always has
		{"", "0.10.2"},    // a machine with no program
	} {
		run := runInstaller(t, c.installed, c.want)
		if run.version != c.want {
			t.Errorf("a plugin expecting %s left %q where %q was", c.want, run.version, c.installed)
		}
		if !strings.Contains(run.log, "unpacked "+c.want) {
			t.Errorf("nothing says %s was unpacked:\n%s", c.want, run.log)
		}
		if strings.Contains(run.log, "keeping") {
			t.Errorf("%q was replaced and the log says it was kept:\n%s", c.installed, run.log)
		}
	}
}

func TestThePluginsOwnVersionIsLeftAloneWithoutAnUnpack(t *testing.T) {
	run := runInstaller(t, "0.10.2", "0.10.2")
	if run.version != "0.10.2" || strings.Contains(run.log, "unpacked") || strings.Contains(run.log, "keeping") {
		t.Errorf("version %q, log:\n%s", run.version, run.log)
	}
}

// A version that is not dotted numbers has no order, so it is replaced, and the script says
// nothing while it does: a shell error here would reach the session that started it.
func TestAProgramWithNoOrderToGoByIsReplacedWithoutAShellError(t *testing.T) {
	for _, installed := range []string{"dev", "1x", "0.7.4-rc1", "v0.7.4", "0..1", "9999999999999999999999.1", "0.07.4"} {
		run := runInstaller(t, installed, "0.10.2")
		if run.version != "0.10.2" {
			t.Errorf("%q was not replaced: %q", installed, run.version)
		}
		if strings.TrimSpace(run.output) != "" {
			t.Errorf("%q made the unpacking print %q", installed, run.output)
		}
	}
}

// A first install leaves the mark that makes the first hook after it tell the person (D-282, the
// person is shown one line when the install finishes and when cogmer needs repair), and an
// upgrade leaves none.
func TestAFirstInstallLeavesTheMarkThatAnnouncesItAndAnUpgradeDoesNot(t *testing.T) {
	first := runInstaller(t, "", "0.10.6")
	if first.version != "0.10.6" {
		t.Fatalf("the first install left %q", first.version)
	}
	raw, err := os.ReadFile(filepath.Join(first.home, "install-notice"))
	if err != nil || strings.TrimSpace(string(raw)) != "0.10.6" {
		t.Errorf("a first install left the mark %q, %v", raw, err)
	}
	upgrade := runInstaller(t, "0.10.5", "0.10.6")
	if upgrade.version != "0.10.6" {
		t.Fatalf("the upgrade left %q", upgrade.version)
	}
	if _, err := os.Stat(filepath.Join(upgrade.home, "install-notice")); err == nil {
		t.Error("an upgrade left a mark")
	}
}

// A compressed build that does not match its hash is never given to gzip, and a program that does
// not match its hash after gzip is deleted, not run. Neither leaves anything at the install path,
// and each says why.
func TestABuildOrProgramThatDoesNotMatchItsHashIsNeverRun(t *testing.T) {
	wrong := strings.Repeat("0", 64)
	root, name := testPlugin(t, "0.11.2", wrong, "")
	run := unpackInto(t, root, t.TempDir())
	if run.version != "" || !strings.Contains(run.failed, name+".gz hashed") || !strings.Contains(run.failed, "damaged") {
		t.Errorf("a damaged build left %q and said %q", run.version, run.failed)
	}
	root, _ = testPlugin(t, "0.11.2", "", wrong)
	run = unpackInto(t, root, t.TempDir())
	if run.version != "" || !strings.Contains(run.failed, "deleted and not run") {
		t.Errorf("a program that did not match left %q and said %q", run.version, run.failed)
	}
	if left, _ := filepath.Glob(filepath.Join(run.home, "bin", ".unpack.*")); len(left) != 0 {
		t.Errorf("a refused program left %v", left)
	}
	if strings.TrimSpace(run.output) != "" {
		t.Errorf("a refusal printed %q, which a hook would put in the user's turn", run.output)
	}
}

// A copy of the plugin that carries no builds, such as the source repository's, names the
// repository the released plugin comes from.
func TestAPluginWithNoBuildsNamesTheDistributionRepository(t *testing.T) {
	root, name := testPlugin(t, "0.11.2", "", "")
	if err := os.Remove(filepath.Join(root, "builds", name+".gz")); err != nil {
		t.Fatal(err)
	}
	run := unpackInto(t, root, t.TempDir())
	if run.version != "" || !strings.Contains(run.failed, "carries no program") || !strings.Contains(run.failed, "Some/repository") {
		t.Errorf("a plugin with no builds left %q and said %q", run.version, run.failed)
	}
}

// Sessions that start at once unpack at once, and the machine ends with one whole program and no
// file half written.
func TestSessionsThatUnpackAtOnceLeaveOneWholeProgram(t *testing.T) {
	root, _ := testPlugin(t, "0.11.2", "", "")
	home := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command("bash", "-c", ". plugin/hooks-handlers/common.sh; unpack_program")
			cmd.Dir = "../.."
			cmd.Env = append(os.Environ(), "COGMER_HOME="+home, "CLAUDE_PLUGIN_ROOT="+root, "COGMER_BIN=", "HOME="+home)
			if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
				t.Errorf("an unpack at once with others: %v %q", err, out)
			}
		}()
	}
	wg.Wait()
	got, err := os.ReadFile(filepath.Join(home, "bin", "cogmer"))
	if err != nil || !bytes.Equal(got, versionScript("0.11.2")) {
		t.Errorf("the program after the unpacks is %q: %v", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(home, "bin", ".unpack.*")); len(left) != 0 {
		t.Errorf("the unpacks left %v", left)
	}
}
