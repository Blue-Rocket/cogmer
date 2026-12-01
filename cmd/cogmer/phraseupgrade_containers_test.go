//go:build docker

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// putState copies dir into the machine's state directory on its volume while the machine is
// stopped, through a container that is created and never started, as stateFiles reads it.
func (m *box) putState(dir string) {
	t := m.c.t
	t.Helper()
	id, err := exec.Command("docker", "create", "--label", "cogmer-harness="+m.c.id, "-v", m.volume+":/h", harnessImage(t, imageWork)).Output()
	if err != nil {
		t.Fatalf("creating a container to write %s's state: %v", m.name, err)
	}
	ctr := strings.TrimSpace(string(id))
	defer exec.Command("docker", "rm", "-f", ctr).Run()
	if out, err := exec.Command("docker", "cp", dir+"/.", ctr+":/h/.cogmer").CombinedOutput(); err != nil {
		t.Fatalf("writing %s's state: %v\n%s", m.name, err, out)
	}
}

// TestContainerAPhraseIdentityOffersOnlyTheMove starts this tree's daemon on a state
// directory whose user was made from a recovery phrase, as a staging candidate of 0.11.0
// left one; main, at 0.10.5, makes no such identity, so the directory is made by this
// tree's code. The daemon starts on it, refuses to create a room with the message that
// offers the move, and its identity page offers the move (D-372, an identity made from a
// recovery phrase only upgrades and moves to a passkey identity).
func TestContainerAPhraseIdentityOffersOnlyTheMove(t *testing.T) {
	// The image is built before newMachine points HOME at a directory made for the test, or
	// the build fills that directory with a module cache its cleanup cannot remove.
	c := newCluster(t)
	work := harnessImage(t, imageWork)
	src := newMachine(t)
	createUser(t, src, fixedPhrase(), "Dana", "dana-laptop")
	user := src.d.id.User
	src.d.closeStores()
	if err := src.d.members.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(src.home, stateDirName)
	if _, err := os.Stat(filepath.Join(dir, "identity.json")); err != nil {
		t.Fatalf("the phrase identity's state directory has no identity: %v", err)
	}

	m := c.start("dana", work)
	m.stop()
	m.putState(dir)
	m.run(work)

	out, _ := m.cli("session-dana-1", "create")
	if !strings.Contains(out, "can now only move to a passkey identity") {
		t.Errorf("creating a room was not refused with the move:\n%s", out)
	}
	var st identityState
	m.mustPost("/identity/state", struct{}{}, &st)
	if st.User != user {
		t.Fatalf("the daemon speaks for %q, not the phrase identity %q", st.User, user)
	}
	if st.Move == nil || !strings.Contains(st.Move.Advice, "Move to a passkey") {
		t.Errorf("the page does not offer the move: %+v", st.Move)
	}
}
