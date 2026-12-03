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

// A recovery-phrase identity runs only in the move release, which is sent to its users as a plugin
// file (D-372, an identity made from a recovery phrase runs only in the move release, which moves
// it to a passkey identity). This program reads the state directory's identity before anything
// else, and on finding one made from a phrase it changes nothing in the directory and runs nothing
// as that identity: the daemon records why it did not start and ends, a hook ends with no output,
// and a command says what to install.

// needsMoveText is what a command, the daemon's state mark and the session's start say to a user
// whose identity was made from a recovery phrase. It is one line, since a session's start shows it
// as the plugin's one line.
const needsMoveText = "cogmer is not running on this computer: its identity was made from a recovery phrase, which needs the cogmer move release to move it to a passkey. " +
	"Install the move release from the file cogmer-move-0.10.9.zip you were sent, as the README in it says. Your identity and rooms are left as they are."

// needsMoveState is the daemon's state mark for an identity made from a recovery phrase, which the
// session-start hook reads as it reads a daemon that could not start.
const needsMoveState = "needs-move"

// isPhraseUser reports whether id speaks for a user made from a recovery phrase.
func isPhraseUser(id *Identity) bool { return id != nil && id.HasUser() && !IsP256ID(id.User) }

// phraseIdentityHere reports whether the state directory holds an identity made from a recovery
// phrase. It only reads identity.json, so that a directory it answers yes for is left as it was.
func phraseIdentityHere() bool {
	raw, err := os.ReadFile(filepath.Join(homeDir(), "identity.json"))
	if err != nil {
		return false
	}
	var id Identity
	if json.Unmarshal(raw, &id) != nil {
		return false
	}
	return isPhraseUser(&id)
}

// guardPhraseIdentity runs before every entry point that reads the state directory, and returns
// only when the state directory holds no identity made from a recovery phrase. Otherwise it ends
// the process: the daemon writes its state mark and logs why, a hook ends with no
// output, and every other command prints needsMoveText. Each exits 0, so that nothing fails in the
// session (§3.1).
func guardPhraseIdentity(sub string) {
	if noDataEntryPoints[sub] || !phraseIdentityHere() {
		return
	}
	switch sub {
	case "daemon":
		// The mark is the one file written, beside the files left as they were, and the
		// directory is not prepared as ensureStateDir would, since it already exists.
		line := fmt.Sprintf("%s\t%d\t%s\n", needsMoveState, time.Now().Unix(), needsMoveText)
		_ = os.WriteFile(daemonStateFile(), []byte(line), 0o600)
		log.Print("not starting: " + needsMoveText)
	case "hook":
	default:
		fmt.Println(needsMoveText)
	}
	os.Exit(0)
}

// guestChangeRefusal says why a change to a guest list asked of this machine is refused, and is
// empty when it is not. No machine invites an identity made from a recovery phrase, which takes
// part in no room (D-372).
func (d *Daemon) guestChangeRefusal(op, user string) string {
	if op == "invite" && user != "" && !IsP256ID(user) && CheckUserID(user) == nil {
		return "That colleague's identity was made from a recovery phrase, which takes part in no room until they move to a passkey identity, so nothing was changed.\n"
	}
	return ""
}

// refusePhraseColleague refuses a colleague's user whose identity was made from a recovery
// phrase, for a verification step, a pairing and an offer: the general release meets only users of
// a domain whose operator cogmer's root certified (D-370, a passkey user counts only with a stamp
// from cogmer's stamp service), and a phrase identity takes part in no room (D-372, an identity
// made from a recovery phrase runs only in the move release). A sync request from a phrase
// identity's machine verified earlier is not refused, so that its rooms' history goes on reaching
// the guests its passkey guests invite.
func refusePhraseColleague(user string) error {
	if IsP256ID(user) {
		return nil
	}
	return errors.New("that colleague's identity was made from a recovery phrase, which takes part in no room until they move to a passkey identity")
}
