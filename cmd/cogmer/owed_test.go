package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// owedPeers is a hosted machine and a colleague's machine that polls it, in one room.
func owedPeers(t *testing.T) (hosted, colleague *offlinePeer) {
	t.Helper()
	t.Setenv("COGMER_WAKE_URL", "http://127.0.0.1:1") // nothing here is woken
	op := newTestOperator(t)
	ana, ben := newPasskeyTestUser(t, "ana"), newTestUser(t)
	hosted = newUserPeer(t, trustRoom, trustRoomName, op.hostedMachine(t, ana, "hosted", "0wed."+testDomain), ana)
	hosted.d.home = t.TempDir()
	colleague = newUserPeer(t, trustRoom, trustRoomName, ben.machine(t, "laptop"), ben)
	introduceUsers(t, hosted, colleague, trustRoom)
	if !hosted.d.keepsOwed() {
		t.Fatal("the hosted machine keeps no file, so this test shows nothing")
	}
	return hosted, colleague
}

func owedFileOf(p *offlinePeer) string { return filepath.Join(p.d.home, owedFile) }

// waitOwed waits for the file to say want, as a change written by the daemon's own
// judgment leaves it.
func waitOwed(t *testing.T, p *offlinePeer, want bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for readOwed(owedFileOf(p)) != want {
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(owedFileOf(p))
			t.Fatalf("%s: the file says %q, and should say owing is %v", what, b, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The file says the hosted machine owes something while a colleague's last poll says it
// lacks an event the hosted machine holds, and says it owes nothing once a poll says the
// colleague holds it (D-351, a hosted machine keeps a file that says whether any machine
// lacks what it holds).
func TestTheOwedFileFlipsAsAColleagueCatchesUp(t *testing.T) {
	hosted, colleague := owedPeers(t)
	hosted.d.writeOwed(true)
	waitOwed(t, hosted, false, "with no poll and no event")

	// The colleague polls and holds everything there is; then a session on the hosted
	// machine writes a turn, which the colleague's last poll did not hold.
	if _, err := colleague.d.pullFrom(hosted.addr); err != nil {
		t.Fatal(err)
	}
	// Written without the nudge a session's write sends, whose poll would fetch it at
	// once, as a nudge to a colleague who is away does not.
	id := hosted.d.id
	seq, err := hosted.d.members.ReserveSequence(trustRoom, id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hosted.store.AppendAs(seq, id, nil, trustRoom, "s", EventUserPrompt, "written while the colleague was away", nil); err != nil {
		t.Fatal(err)
	}
	hosted.d.roomStored(trustRoom, false)
	waitOwed(t, hosted, true, "after a turn the colleague's last poll did not hold")

	// The colleague comes back and polls until it holds the turn, and its last poll
	// says so.
	for i := 0; i < 2; i++ {
		if _, err := colleague.d.pullFrom(hosted.addr); err != nil {
			t.Fatal(err)
		}
	}
	waitOwed(t, hosted, false, "after a poll that says the colleague holds the turn")
}

// A removal or a new shared key that a target has not acknowledged is owed until it is,
// or until the attempts end (D-225, a machine sends each removal and new shared key to
// every colleague it knows until each acknowledges).
func TestARecordNotYetAcknowledgedIsOwed(t *testing.T) {
	hosted, _ := owedPeers(t)
	db := hosted.d.members.db
	if _, err := db.Exec(`INSERT INTO identity_push (hash, kind, target, target_kind) VALUES ('ab', ?, 'ed25519:someone', ?)`,
		RecordRemoval, pushToUser); err != nil {
		t.Fatal(err)
	}
	if !hosted.d.owesAnything() {
		t.Error("a record not yet acknowledged was not owed")
	}
	if _, err := db.Exec(`UPDATE identity_push SET attempts = ?`, pushAttemptLimit); err != nil {
		t.Fatal(err)
	}
	if hosted.d.owesAnything() {
		t.Error("a record whose attempts have ended was still owed")
	}
	if _, err := db.Exec(`UPDATE identity_push SET attempts = 0, acked_at = '2026-11-29T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	if hosted.d.owesAnything() {
		t.Error("an acknowledged record was still owed")
	}
}

// A record owed to a target that never answers, such as a cloud session that has ended,
// stops counting a week after it was first owed, however few attempts the machine made
// while it ran (D-351, a hosted machine keeps a file that says whether any machine lacks
// what it holds).
func TestARecordOwedForAWeekStopsCountingWhateverItsAttempts(t *testing.T) {
	hosted, _ := owedPeers(t)
	m := hosted.d.members
	if _, err := m.db.Exec(`INSERT INTO identity_push (hash, kind, target, target_kind) VALUES ('cd', ?, 'ed25519:ended-session', ?)`,
		RecordShared, pushToMachine); err != nil {
		t.Fatal(err)
	}
	queued := time.Now().Add(-8 * 24 * time.Hour)
	if err := m.stampQueued(queued); err != nil {
		t.Fatal(err)
	}
	var at string
	if err := m.db.QueryRow(`SELECT queued_at FROM identity_push WHERE hash = 'cd'`).Scan(&at); err != nil || at == "" {
		t.Fatalf("a row with no time first owed was not given one: %q %v", at, err)
	}
	if hosted.d.owesAnything() {
		t.Error("a record first owed eight days ago, with one attempt made, still counts as owed")
	}
	if err := m.stampQueued(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`UPDATE identity_push SET queued_at = ?`, time.Now().Add(-6*24*time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if !hosted.d.owesAnything() {
		t.Error("a record first owed six days ago does not count as owed")
	}
}

// A membership store made before the time a push was first owed gains the column.
func TestAPushTableMadeBeforeQueuedAtGainsIt(t *testing.T) {
	setHome(t, t.TempDir())
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`ALTER TABLE identity_push DROP COLUMN queued_at`); err != nil {
		t.Fatal(err)
	}
	m.Close()
	m, err = OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.stampQueued(time.Now()); err != nil {
		t.Errorf("the column was not added to a store made before it: %v", err)
	}
}

// A file that is missing, unreadable or holds anything but the answer "no" counts as
// owing, so that a machine that never wrote it, or stopped while writing it, is woken
// by a poll at the cost of one start.
func TestAMissingOrUnreadableOwedFileCountsAsOwing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, owedFile)
	if !readOwed(path) {
		t.Error("a missing file was read as owing nothing")
	}
	for _, body := range []string{"", "0", "0\n0\n", "no\n", "1\n"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if !readOwed(path) {
			t.Errorf("a file holding %q was read as owing nothing", body)
		}
	}
	if err := os.WriteFile(path, owedNo, 0o600); err != nil {
		t.Fatal(err)
	}
	if readOwed(path) {
		t.Error("the answer no was read as owing")
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		if !readOwed(path) {
			t.Error("a file that cannot be read was read as owing nothing")
		}
	}
}

// A store made before the table of what each machine's poll held gains it when it opens.
func TestAStoreMadeBeforeThePolledHeldTableGainsIt(t *testing.T) {
	setHome(t, t.TempDir())
	s, err := OpenStore("room-old")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE polled_held`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore("room-old")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetPolledHeld("room-old", "m", "u", map[string]int64{"k": 3}); err != nil {
		t.Fatalf("the table was not added to a store made before it: %v", err)
	}
	if got, err := s.PolledHeld("room-old"); err != nil || len(got) != 2 {
		t.Errorf("the store holds %v: %v", got, err)
	}
}

// A hosted daemon writes the file as it stops, whatever the file said, and a daemon
// that is not hosted writes none.
func TestAHostedDaemonWritesTheOwedFileAsItStops(t *testing.T) {
	hosted, colleague := owedPeers(t)
	path := owedFileOf(hosted)
	hosted.d.writeOwedAtStop()
	if b, err := os.ReadFile(path); err != nil || string(b) != string(owedNo) {
		t.Fatalf("the daemon wrote %q as it stopped owing nothing: %v", b, err)
	}
	if err := os.WriteFile(path, owedYes, 0o600); err != nil {
		t.Fatal(err)
	}
	hosted.d.writeOwedAtStop()
	if b, _ := os.ReadFile(path); string(b) != string(owedNo) {
		t.Errorf("the daemon left %q as it stopped owing nothing", b)
	}
	colleague.d.home = t.TempDir()
	colleague.d.writeOwedAtStop()
	if _, err := os.Stat(owedFileOf(colleague)); err == nil {
		t.Error("a machine that is not hosted wrote the file")
	}
}
