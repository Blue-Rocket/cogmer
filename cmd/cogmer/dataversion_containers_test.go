//go:build docker

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// stateFiles is every file in the machine's state directory, by path, with a hash of
// its bytes. It reads the volume through a container that is created and never
// started, so nothing runs against the state while it is read.
func (m *box) stateFiles() map[string]string {
	t := m.c.t
	t.Helper()
	id, err := exec.Command("docker", "create", "--label", "cogmer-harness="+m.c.id, "-v", m.volume+":/h", harnessImage(t, imageWork)).Output()
	if err != nil {
		t.Fatalf("creating a container to read %s's state: %v", m.name, err)
	}
	ctr := strings.TrimSpace(string(id))
	defer exec.Command("docker", "rm", "-f", ctr).Run()
	raw, err := exec.Command("docker", "cp", ctr+":/h/.cogmer", "-").Output()
	if err != nil {
		t.Fatalf("reading %s's state: %v", m.name, err)
	}
	files := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(raw))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("reading %s's state: %v", m.name, err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		files[h.Name] = hex.EncodeToString(sum[:])
		if strings.HasSuffix(h.Name, "/"+dataVersionFile) {
			files[dataVersionFile+" holds"] = strings.TrimSpace(string(b))
		}
	}
	return files
}

// once runs one cogmer process on img against the machine's state, while no daemon of
// the machine runs, and returns what it wrote to stdout and stderr. It fails the test
// when the process has not exited within 30s.
func (m *box) once(img string, env []string, stdin []byte, args ...string) (stdout, stderr string) {
	t := m.c.t
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	argv := []string{"run", "--rm", "-i", "--label", "cogmer-harness=" + m.c.id, "--network", m.c.network, "-v", m.volume + ":/h"}
	for _, e := range append(m.env(), env...) {
		argv = append(argv, "-e", e)
	}
	argv = append(append(argv, img), args...)
	cmd := exec.CommandContext(ctx, "docker", argv...)
	cmd.Stdin = bytes.NewReader(stdin)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	_ = cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("%s: cogmer %s on %s did not exit within 30s\n%s%s", m.name, strings.Join(args, " "), img, o.String(), e.String())
	}
	return o.String(), e.String()
}

// TestContainerAnOlderProgramLeavesUpgradedStateUntouched runs this tree on a machine
// until its state is upgraded, with a user identity, a room and a turn, and then runs a
// program that knows only an older data version on the same state: its daemon does not
// start, its hooks say nothing, its command says to update the plugin, and every file
// in the state directory is byte for byte as it was (D-244, a program that finds a
// newer data version touches nothing). The machine then runs this tree again on the
// same state and still has the turn.
func TestContainerAnOlderProgramLeavesUpgradedStateUntouched(t *testing.T) {
	c := newCluster(t)
	work := harnessImage(t, imageWork)
	m := c.start("alice", work)
	m.createUser("Alice", "alice-laptop")
	session := "session-alice-1"
	room := m.createRoom(session)
	m.turn(session, "said before the older program ran", "noted")
	eventually(t, 30*time.Second, "the turn in alice's view", func() (bool, string) {
		return m.viewHas(room, "said before the older program ran"), "not in the view"
	})
	m.stop()

	before := m.stateFiles()
	if got := before[dataVersionFile+" holds"]; got != strconv.Itoa(dataVersion) {
		t.Fatalf("the upgraded state holds data version %q, want %d", got, dataVersion)
	}

	older := harnessImage(t, imageOlderData)
	out, errOut := m.once(older, nil, nil, "daemon")
	if !strings.Contains(out+errOut, "not starting") {
		t.Errorf("the older daemon did not say why it did not start:\n%s%s", out, errOut)
	}
	payload := []byte(`{"session_id":"session-alice-1","prompt":"said to the older program","prompt_id":"p-older","cwd":"/h","transcript_path":"/h/transcripts/session-alice-1.jsonl","hook_event_name":"UserPromptSubmit"}`)
	for _, kind := range []string{"prompt", "stop"} {
		if out, errOut := m.once(older, nil, payload, "hook", kind); out != "" || errOut != "" {
			t.Errorf("the older %s hook was not silent: stdout %q, stderr %q", kind, out, errOut)
		}
	}
	out, errOut = m.once(older, []string{"CLAUDE_CODE_SESSION_ID=" + session}, nil, "whoami")
	if !strings.Contains(out, "written by a newer cogmer") || !strings.Contains(out, "Updating the cogmer plugin") {
		t.Errorf("the older command did not say the plugin needs updating:\n%s%s", out, errOut)
	}

	after := m.stateFiles()
	for p, h := range before {
		if after[p] != h {
			t.Errorf("the older program changed %s", p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("the older program wrote %s", p)
		}
	}

	m.run(work)
	if !m.viewHas(room, "said before the older program ran") {
		t.Errorf("after the older program ran, this tree's view of %s lost the turn", room)
	}
}

// putStateFiles writes files into the machine's state directory, by their paths under it, through
// a container that is created and never started, as a release of another program would have left
// them.
func (m *box) putStateFiles(files map[string][]byte) {
	t := m.c.t
	t.Helper()
	id, err := exec.Command("docker", "create", "--label", "cogmer-harness="+m.c.id, "-v", m.volume+":/h", harnessImage(t, imageWork)).Output()
	if err != nil {
		t.Fatalf("creating a container to write %s's state: %v", m.name, err)
	}
	ctr := strings.TrimSpace(string(id))
	defer exec.Command("docker", "rm", "-f", ctr).Run()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	cp := exec.Command("docker", "cp", "-", ctr+":/h/.cogmer")
	cp.Stdin = &buf
	if out, err := cp.CombinedOutput(); err != nil {
		t.Fatalf("writing %s's state: %v\n%s", m.name, err, out)
	}
}

// TestContainerAnEarlierStateIsLeftUntouchedAndToldToInstallTheMoveRelease runs release 0.10.5,
// main's binary, on a machine until it has a room and a turn, and then runs this tree on the same
// state: its daemon does not start, its hooks say nothing, its command says the state needs the
// move release, and every file in the state directory is byte for byte as it was, but for the
// daemon's state mark. The same holds once the state holds an identity made from a recovery phrase
// with the data version that identity's release wrote (D-372, a state directory from a release
// before passkey identities runs only in the move release, which moves it to a passkey identity).
func TestContainerAnEarlierStateIsLeftUntouchedAndToldToInstallTheMoveRelease(t *testing.T) {
	c := newCluster(t)
	work := harnessImage(t, imageWork)
	m := c.start("alice", harnessImage(t, imageMain))
	session := "session-alice-1"
	room := m.createRoom(session)
	m.turn(session, "said on release 0.10.5", "noted")
	eventually(t, 30*time.Second, "the turn in alice's view", func() (bool, string) {
		return m.viewHas(room, "said on release 0.10.5"), "not in the view"
	})
	m.stop()

	untouched := func(what string) {
		t.Helper()
		before := m.stateFiles()
		if _, ok := before[".cogmer/identity.json"]; !ok {
			t.Fatalf("%s: the state holds no identity.json, so the test shows nothing", what)
		}
		out, errOut := m.once(work, nil, nil, "daemon")
		if !strings.Contains(out+errOut, "not starting") || !strings.Contains(out+errOut, "needs the cogmer move release") {
			t.Errorf("%s: this tree's daemon did not say it needs the move release:\n%s%s", what, out, errOut)
		}
		payload := []byte(`{"session_id":"session-alice-1","prompt":"said to this tree","prompt_id":"p-work","cwd":"/h","transcript_path":"/h/transcripts/session-alice-1.jsonl","hook_event_name":"UserPromptSubmit"}`)
		for _, kind := range []string{"prompt", "stop"} {
			if out, errOut := m.once(work, nil, payload, "hook", kind); out != "" || errOut != "" {
				t.Errorf("%s: this tree's %s hook was not silent: stdout %q, stderr %q", what, kind, out, errOut)
			}
		}
		out, errOut = m.once(work, []string{"CLAUDE_CODE_SESSION_ID=" + session}, nil, "whoami")
		if strings.TrimSpace(out) != needsMoveText {
			t.Errorf("%s: this tree's command did not say the state needs the move release:\n%s%s", what, out, errOut)
		}
		after := m.stateFiles()
		for p, h := range before {
			if after[p] != h && !strings.HasSuffix(p, "daemon-state") {
				t.Errorf("%s: this tree changed %s", what, p)
			}
		}
		for p := range after {
			if _, ok := before[p]; !ok && !strings.HasSuffix(p, "daemon-state") {
				t.Errorf("%s: this tree wrote %s", what, p)
			}
		}
	}
	untouched("a state directory of release 0.10.5")

	id, err := json.MarshalIndent(newPhraseTestUser(t).machine(t, "alice-laptop"), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	m.putStateFiles(map[string][]byte{"identity.json": id, dataVersionFile: []byte("1\n")})
	untouched("a state directory of an identity made from a recovery phrase")
}
