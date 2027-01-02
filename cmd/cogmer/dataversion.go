package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The state directory carries one data version, in a file of its own, which every
// entry point reads before it reads or writes anything else there (D-244, the data in
// the state directory carries one version, and a program that finds a newer one
// touches nothing). A program that finds a version it does not know leaves the
// directory as it found it: an older program would otherwise drop the fields it does
// not know when it rewrites a file, and misread every store it opens.

// dataVersionFile holds the version as a decimal number. A directory without it holds
// version 0, the data of every program before the version existed.
const dataVersionFile = "data-version"

// upgradeLockFile is the file an upgrade of the state directory holds a lock on while it runs. It
// holds nothing; only the lock on it means anything.
const upgradeLockFile = ".upgrade-lock"

func dataVersionPath() string { return filepath.Join(homeDir(), dataVersionFile) }

// NewerDataError is a state directory this program must not touch: its version is
// higher than this program knows, or its version cannot be read, which a program
// cannot tell from a higher one.
type NewerDataError struct {
	Found int   // the version found, when it could be read
	Cause error // why it could not be read, or nil
}

func (e *NewerDataError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("the data version in %s cannot be read (%v)", homeDir(), e.Cause)
	}
	return fmt.Sprintf("the data in %s is version %d, and this cogmer (%s) knows versions up to %d",
		homeDir(), e.Found, version, dataVersion)
}

// storedDataVersion is the state directory's data version, 0 when it has none. It
// returns a *NewerDataError when the version is one this program must not touch.
func storedDataVersion() (int, error) {
	raw, err := os.ReadFile(dataVersionPath())
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, &NewerDataError{Cause: err}
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || n < 0 {
		return 0, &NewerDataError{Cause: fmt.Errorf("%s holds %q, which is not a version", dataVersionFile, strings.TrimSpace(string(raw)))}
	}
	if n > dataVersion {
		return n, &NewerDataError{Found: n}
	}
	return n, nil
}

// upgradeStateDirectory copies the databases (D-256, the databases are copied before
// the state directory is migrated, and a program that cannot migrate it stops), runs
// every migration this program has on the state directory below its version, and then
// records the version. Room stores are otherwise
// migrated only when something opens them, so every store under rooms/ is opened
// here, and a store nothing would open for months is not left in an older format
// behind a version that says otherwise. A store whose events are in a format this
// program does not read is refused wherever it is opened and is never migrated, so it
// is left as it is here too. A migration that fails leaves the version as
// it was, and the next program to start tries again.
//
// One upgrade runs at a time. A command that starts the daemon itself, in a session whose hooks
// have not run, otherwise upgrades a new directory while the daemon upgrades it too, and SQLite
// refuses one of them as locked. So each takes the directory's upgrade lock and reads the
// version again once it holds it, and finds the work done when another program did it first.
func upgradeStateDirectory(stored int) error {
	if stored >= dataVersion {
		return nil
	}
	if err := ensureStateDir(); err != nil {
		return err
	}
	unlock, err := lockStateUpgrade(filepath.Join(homeDir(), upgradeLockFile))
	if err != nil {
		return fmt.Errorf("taking the upgrade lock: %w", err)
	}
	defer unlock()
	if stored, err = storedDataVersion(); err != nil || stored >= dataVersion {
		return err
	}
	if _, err := backupStateDirectory(stored); err != nil {
		return &backupError{err}
	}
	m, err := OpenMembership()
	if err != nil {
		return fmt.Errorf("membership: %w", err)
	}
	m.Close()
	files, err := filepath.Glob(filepath.Join(homeDir(), "rooms", "*.db"))
	if err != nil {
		return err
	}
	for _, f := range files {
		room := strings.TrimSuffix(filepath.Base(f), ".db")
		s, err := OpenStore(room)
		if errors.Is(err, ErrEarlierRoomStore) {
			continue
		}
		if err != nil {
			return fmt.Errorf("room %s: %w", room, err)
		}
		s.Close()
	}
	return writeDataVersion(dataVersion)
}

// writeDataVersion records v through a file renamed into place, so a reader finds the
// old version or the new one and never a partial file. It never lowers the version a
// program that started at the same moment recorded.
func writeDataVersion(v int) error {
	if err := ensureStateDir(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(homeDir(), "."+dataVersionFile+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := fmt.Fprintf(tmp, "%d\n", v); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if now, err := storedDataVersion(); err != nil || now >= v {
		return err
	}
	return os.Rename(tmp.Name(), dataVersionPath())
}

// noDataEntryPoints are the subcommands that never touch the state directory: they
// print what is built in, write only to the directory a behavior check gives them, serve
// cogmer's relay on a server or certify its key, which read and write only the files their flags
// name, or say that the Cowork bridge is gone.
var noDataEntryPoints = map[string]bool{
	"version": true, "behaviors": true, "relay": true, "relay-certify": true,
	"probe-hook": true, "codex-probe-hook": true, "codex-probe-mcp": true, "probe-bighook": true,
	"bridge": true, "cowork-setup": true,
	// Codex's MCP server writes nothing itself: each command it runs is a process of its own, which
	// makes these checks (D-525, a Codex command runs as the tool of an MCP server the plugin declares).
	"mcp": true,
}

// guardStateDirectory is what every entry point does before anything else, and it
// returns only when the entry point may go on. On data newer than this program, a
// hook and the notice a hook runs end at once with no output, the daemon logs
// why and does not start, and a command says what to do. Otherwise the daemon and the
// commands bring the directory up to this program's version first, and a hook and
// `cogmer notice` leave that to them, so that a hook never waits on a migration.
func guardStateDirectory(sub string) {
	if noDataEntryPoints[sub] {
		return
	}
	stored, err := storedDataVersion()
	var newer *NewerDataError
	if errors.As(err, &newer) {
		refuseNewerData(sub, newer)
		return
	}
	switch sub {
	case "hook", "notice":
		return
	}
	if err := upgradeStateDirectory(stored); err != nil {
		refuseFailedUpgrade(sub, stored, err)
		return
	}
	clearUpgradeFailedMark()
}

// refuseFailedUpgrade ends the entry point after an upgrade that stopped partway, so
// that nothing is written on top of databases that are partly new (D-256). It says
// where the copy is and when it is safe to put it back. The stop command goes on,
// since a user is told to stop cogmer before restoring the copy.
func refuseFailedUpgrade(sub string, stored int, err error) {
	if sub == "stop" {
		return
	}
	recordUpgradeFailed(err)
	text := failedUpgradeText(stored, err)
	if sub == "daemon" {
		log.Print("not starting: " + strings.TrimSpace(text))
	} else {
		fmt.Fprint(os.Stderr, text)
	}
	os.Exit(1)
}

// upgradeFailedState is the daemon-state mark a failed upgrade writes. The
// session-start hook reads it to tell the model, which is the only way a user who
// runs no command learns why nothing is captured or shared.
const upgradeFailedState = "upgrade-failed"

// recordUpgradeFailed writes the mark for an upgrade or a copy that failed. The
// detail is one of two fixed sentences, so it never quotes a database, the error, a
// path or the phrase, and holds no character the hook's JSON string would have to
// escape.
func recordUpgradeFailed(err error) {
	var noCopy *backupError
	what := "an upgrade of its data stopped partway"
	if errors.As(err, &noCopy) {
		what = "a copy of its databases, made before an upgrade, could not be made"
	}
	recordDaemonState(upgradeFailedState, what+", so it did not start; any cogmer command says what to do")
}

// clearUpgradeFailedMark removes the mark once an entry point has brought the data
// to this program's version, so that a fault fixed by hand is not repeated. It
// leaves a mark of any other state, which belongs to a failed bind.
func clearUpgradeFailedMark() {
	raw, err := os.ReadFile(daemonStateFile())
	if err == nil && strings.HasPrefix(string(raw), upgradeFailedState+"\t") {
		clearDaemonState()
	}
}

// refuseNewerData ends the entry point.
func refuseNewerData(sub string, e *NewerDataError) {
	switch sub {
	case "hook":
		// Drained, as the hook does when it runs, so the host never finds its write
		// refused. Nothing is written and the exit is 0 (§3.1, first do no harm).
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "notice":
		// A hook shows the person whatever the notice prints, so it prints nothing here.
		os.Exit(0)
	case "daemon":
		log.Printf("not starting: %v. This daemon reads and writes nothing there; a newer cogmer wrote it, and updating the cogmer plugin brings one.", e)
		os.Exit(0)
	}
	fmt.Println(newerDataText(e))
	os.Exit(1)
}

// newerDataText is what a command says on data it must not touch, for the model to
// relay.
func newerDataText(e *NewerDataError) string {
	if e.Cause != nil {
		return fmt.Sprintf("cogmer did nothing: %v, so it cannot tell whether this cogmer can read the data there, and has left it untouched.\n\n"+
			"A newer cogmer writes that file. Updating the cogmer plugin brings the newest one, and its README says how under Updating.", e)
	}
	return fmt.Sprintf("cogmer did nothing: the data on this machine was written by a newer cogmer than this one. %s.\n\n"+
		"This cogmer has left the data untouched, since reading or changing it could damage the user's rooms and identity. "+
		"Updating the cogmer plugin brings a cogmer that reads it, and the plugin's README says how under Updating. "+
		"Until then nothing is captured or shared on this machine.", capitalize(e.Error()))
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
