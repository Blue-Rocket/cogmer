package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// A state directory from before this release, which is one holding an identity made from a
// recovery phrase or one a release before user identities wrote, is never run by this release
// (D-372, a state directory from a release before passkey identities is never run by the general
// release), and its user backs it up with a script and installs cogmer fresh (D-434, a user of a release before passkey identities backs up their state directory with a script
// and installs cogmer fresh).
// This program reads the state directory before anything else, and on finding one from before it
// changes nothing in the directory and runs nothing as its user: the daemon records why it did not
// start and ends, a hook ends with no output, and a command says what to do.

// freshStartText is what a command, the daemon's state mark and the session's start say to a user
// whose state directory is from before this release. It is one line, since a session's start shows
// it as the plugin's one line.
const freshStartText = "cogmer is not running on this computer: its data was written by an earlier cogmer, which this release does not run. " +
	"Run the backup script you were sent, which moves that data into a backup folder in your home folder and writes your rooms' turns there as Markdown, then install cogmer again as a new user. " +
	"Your identity and rooms are left as they are until then."

// needsMoveState is the daemon's state mark for a state directory from before this release, which
// the session-start hook reads as it reads a daemon that could not start.
const needsMoveState = "needs-move"

// movingSuffix names the directory beside the state directory in which a build before this release
// stages a new passkey identity's state directory until a move to it finishes.
const movingSuffix = ".moving"

// movedFiles are the files a move by a build before this release leaves in a new identity's state
// directory for that identity to take in when that build's daemon first starts.
var movedFiles = []string{"records.json", "rooms.json", "moved-from.json"}

// isPhraseUser reports whether id speaks for a user made from a recovery phrase.
func isPhraseUser(id *Identity) bool { return id != nil && id.HasUser() && !IsP256ID(id.User) }

// earlierStateHere reports whether the state directory is from before this release: its identity
// was made from a recovery phrase, or it has no user identity and its data carries no version, as
// every release before user identities left it (D-244, the data in the state directory carries
// one version). This release writes the version before it makes identity.json, so a directory it
// made never holds identity.json without one. An unfinished move to a passkey identity, which
// leaves the new state directory staged beside this one or files in it for the new identity to
// take in, is from before too, since only a build before this release writes one (D-372, a state
// directory from a release before passkey identities is never run by the general release). It only
// reads, so that a directory it answers yes for is left as it was.
func earlierStateHere() bool {
	home := homeDir()
	if _, err := os.Stat(home + movingSuffix); err == nil {
		return true
	}
	for _, f := range movedFiles {
		if _, err := os.Stat(filepath.Join(home, f)); err == nil {
			return true
		}
	}
	raw, err := os.ReadFile(filepath.Join(home, "identity.json"))
	if err != nil {
		return false
	}
	var id Identity
	if json.Unmarshal(raw, &id) != nil {
		return false
	}
	if isPhraseUser(&id) {
		return true
	}
	if id.HasUser() {
		return false
	}
	_, err = os.Stat(dataVersionPath())
	return errors.Is(err, os.ErrNotExist)
}

// guardEarlierState runs before every entry point that reads the state directory, and returns
// only when the state directory is not from before this release. Otherwise it ends the process:
// the daemon writes its state mark and logs why, a hook and the notice a hook runs end with no
// output, and every other command prints freshStartText. Each exits 0, so that nothing fails in the session (§3.1).
func guardEarlierState(sub string) {
	if noDataEntryPoints[sub] || !earlierStateHere() {
		return
	}
	switch sub {
	case "daemon":
		// The mark is the one file written, beside the files left as they were, and the
		// directory is not prepared as ensureStateDir would, since it already exists.
		line := fmt.Sprintf("%s\t%d\t%s\n", needsMoveState, time.Now().Unix(), freshStartText)
		_ = os.WriteFile(daemonStateFile(), []byte(line), 0o600)
		log.Print("not starting: " + freshStartText)
	case "hook", "notice":
	default:
		fmt.Println(freshStartText)
	}
	os.Exit(0)
}

// guestChangeRefusal says why a change to a guest list asked of this machine is refused, and is
// empty when it is not. No machine invites an identity made from a recovery phrase, which takes
// part in no room (D-372, a state directory from a release before passkey identities is never run by the general release).
func (d *Daemon) guestChangeRefusal(op, user string) string {
	if op == "invite" && user != "" && !IsP256ID(user) && CheckUserID(user) == nil {
		return "That colleague's identity was made from a recovery phrase, which takes part in no room: they start fresh with a passkey identity, which you invite instead, so nothing was changed.\n"
	}
	return ""
}

// refuseColleagueWithoutPasskey refuses a colleague's identifier that is not a passkey user's,
// for a connection between machines, a sync request, a verification step, a pairing and an
// offer: an identity made from a recovery phrase takes part in nothing the general release
// runs (D-372, a state directory from a release before passkey identities is never run by the general release), and a machine key that speaks for no user carries no stamp, so the general
// release meets only users of a domain whose operator cogmer's root certified (D-370, a passkey
// user counts only with a stamp from cogmer's stamp service).
func refuseColleagueWithoutPasskey(user string) error {
	if IsP256ID(user) {
		return nil
	}
	return errors.New("that colleague is not a passkey user, and only a passkey user takes part; an identity made from a recovery phrase takes part in nothing, and its user starts fresh with a passkey identity")
}
