package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
)

// A peer has three names (§6): the label its user gave it, the derived name computed
// from its key, and the display name it asserts for itself. The peer record holds the
// first, or the derived name when no label was given. The display name travels on
// every event, so the latest one seen in any room is what the list can say it calls
// itself.

// reportedNames returns, for each peer, the display name on its latest event in any
// room on this machine. A peer with no event, or with no name on it, has no entry.
// The rooms are opened read-only, and a room that cannot be read is skipped, since
// the list must answer without them.
func reportedNames(peers []string) map[string]string {
	return latestNames(peers, "")
}

// chosenNames is reportedNames from the events signed for a user identity alone. A
// user identity is made with the name its user chose (D-230, a user identity is made in
// the daemon's page the first time the user needs one), while a key from before user
// identities may carry a name guessed from the operating system's username, which is
// never adopted as a colleague's name (D-313, every colleague has a name from the
// moment they are recorded, or is asked about once when none is known).
func chosenNames(peers []string) map[string]string {
	return latestNames(peers, ` AND COALESCE(chain, '') <> ''`)
}

func latestNames(peers []string, only string) map[string]string {
	out := map[string]string{}
	at := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(homeDir(), "rooms", "*.db"))
	for _, file := range files {
		db, err := sql.Open("sqlite", "file:"+file+"?mode=ro&_pragma=busy_timeout(2000)")
		if err != nil {
			continue
		}
		for _, peer := range peers {
			var ts, name string
			err := db.QueryRow(`SELECT timestamp, user_display_name FROM events
				WHERE peer_id = ? AND COALESCE(user_display_name, '') <> ''`+only+`
				ORDER BY peer_sequence DESC LIMIT 1`, peer).Scan(&ts, &name)
			if err != nil {
				continue
			}
			if name = sanitizeName(name); name != "" && ts > at[peer] {
				out[peer], at[peer] = name, ts
			}
		}
		db.Close()
	}
	return out
}

// formatPeer is a peer's entry in the list: the name the user gives them and how they
// stand, then each of their names in words that say what it is, where they came from,
// and their key. The fingerprint computed from the key is shown here, and is never a
// name to type (D-021). A colleague whose name another key holds leads with the name
// they are shown by, with the end of their key (D-315), and a colleague recorded before
// every colleague had a name leads with their key, which is how they are reached until
// named (D-316).
func formatPeer(p KnownPeer, reported, shown string) string {
	derived := PeerName(p.PeerID)
	label := p.Name
	if label == derived {
		label = "" // a fingerprint offered as a name would be a lie (D-094)
	}
	state := "verified " + cut10(p.VerifiedAt)
	if p.VerifiedAt == "" {
		state = "not finished"
	}
	given, claim := label, "\""+reported+"\" (their own claim)"
	if given == "" {
		given = "none given yet"
	}
	if reported == "" {
		claim = "not seen yet"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  %s  %s\n", firstNonEmpty(label, firstNonEmpty(shown, p.PeerID)), state)
	fmt.Fprintf(&b, "      what you call them:         %s\n", given)
	fmt.Fprintf(&b, "      fingerprint from their key: %s\n", derived)
	fmt.Fprintf(&b, "      what they call themselves:  %s\n", claim)
	if p.Origin != "" {
		fmt.Fprintf(&b, "      where they came from:       %s\n", p.Origin)
	}
	fmt.Fprintf(&b, "      key:                        %s\n", p.PeerID)
	return b.String()
}
