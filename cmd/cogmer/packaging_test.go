package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const systemdUnit = "../../packaging/systemd/cogmer@.service"

// unitSettings reads the [Service] settings of a unit file, each key to its values in order.
func unitSettings(t *testing.T, path string) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	section := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && section == "[Service]" {
			out[k] = append(out[k], v)
		}
	}
	return out
}

// The unit runs each user's daemon in the sandbox that the isolation of hosted users rests on
// (D-325, a hosted daemon serves its page on a Unix socket), and the directories it lets the
// daemon write are the ones it names to the daemon. The socket's directory is optional to the
// sandbox, which systemd sets up before ExecStartPre makes the directory, and is setgid, so
// that the socket the daemon makes there takes the proxy's group.
func TestTheSystemdUnitSandboxesTheDaemon(t *testing.T) {
	s := unitSettings(t, systemdUnit)
	for key, want := range map[string]string{
		"User":                    "%i",
		"PrivateTmp":              "yes",
		"ProtectSystem":           "strict",
		"ProtectHome":             "yes",
		"ProtectProc":             "invisible",
		"ProcSubset":              "pid",
		"NoNewPrivileges":         "yes",
		"RestrictAddressFamilies": "AF_UNIX AF_INET AF_INET6",
		"SystemCallFilter":        "@system-service",
		"LockPersonality":         "yes",
		"RestrictNamespaces":      "yes",
		"MemoryDenyWriteExecute":  "yes",
		"StateDirectoryMode":      "0700",
		"ReadWritePaths":          "/var/lib/cogmer/%i -/run/cogmer/%i",
	} {
		if got := s[key]; len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	for _, key := range []string{"MemoryMax", "CPUQuota"} {
		if len(s[key]) != 1 {
			t.Errorf("%s is set %d times, want once, for an operator to change", key, len(s[key]))
		}
	}
	env := strings.Join(s["Environment"], "\n")
	for _, want := range []string{"COGMER_HOME=/var/lib/cogmer/%i", "COGMER_SOCKET=/run/cogmer/%i/daemon.sock"} {
		if !strings.Contains(env, want) {
			t.Errorf("the unit does not set %s", want)
		}
	}
	if pre := strings.Join(s["ExecStartPre"], "\n"); !strings.Contains(pre, "-g cogmer-proxy -m 2750 /run/cogmer/%i") {
		t.Errorf("the unit does not make the socket's directory setgid with mode 2750, so the socket would not take the proxy's group: %q", pre)
	}
}

// systemd itself parses the unit. systemd-analyze returns 0 for a key it does not know or a
// value it cannot read, and says so, so any output fails the test, and a misspelled copy shows
// that the check can fail.
func TestTheSystemdUnitParses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd runs only on Linux")
	}
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd-analyze is not installed here")
	}
	src, err := os.ReadFile(systemdUnit)
	if err != nil {
		t.Fatal(err)
	}
	// verify refuses a program that does not exist, and the unit names where an operator
	// installs it, so the copy names one that exists here.
	unit := strings.ReplaceAll(string(src), "/usr/local/bin/cogmer", "/bin/true")
	verify := func(name, body string) string {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(analyze, "verify", path).CombinedOutput()
		if err != nil {
			return strings.TrimSpace(string(out)) + " (" + err.Error() + ")"
		}
		return strings.TrimSpace(string(out))
	}
	if probe, err := exec.Command(analyze, "verify", "--help").CombinedOutput(); err != nil {
		t.Skipf("systemd-analyze verify cannot run here: %v\n%s", err, probe)
	}
	if out := verify("cogmer@alice.service", unit); out != "" {
		t.Errorf("systemd-analyze verify reported:\n%s", out)
	}
	broken := strings.Replace(unit, "LockPersonality=yes", "LockPersonalty=yes", 1)
	if out := verify("cogmer@bob.service", broken); !strings.Contains(out, "LockPersonalty") {
		t.Errorf("a misspelled key passed systemd-analyze verify, so a pass shows nothing: %q", out)
	}
}
