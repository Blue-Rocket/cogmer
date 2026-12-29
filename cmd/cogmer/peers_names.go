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
// room on this machine that carries one, since an event written while its user's name
// was not chosen carries none (D-097, a pairing string carries a chosen name and never a guessed one). A peer with no event that carries a name has no entry.
// The rooms are opened read-only, and a room that cannot be read is skipped, since
// the list must answer without them.
func reportedNames(peers []string) map[string]string {
	return latestNames(peers, "")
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
// name to type (D-021). A colleague the user has not named, or whose name the user gave
// another key too, leads with the name they are shown by, with the end of their key
// (D-316; D-315), and one with no claim known leads with their key.
func formatPeer(p KnownPeer, reported, shown string) string {
	derived := PeerName(p.PeerID)
	label := p.Name
	if label == derived {
		label = "" // a fingerprint offered as a name would be a lie (D-094)
	}
	state := "verified " + cut10(p.VerifiedAt)
	if p.VerifiedBy == verifiedByLink {
		// Which colleagues a channel verified is known only when it does, so a user who learns
		// that a chat account was taken over can find them (D-404).
		state = "verified by link " + cut10(p.VerifiedAt)
	}
	if p.VerifiedAt == "" {
		state = "not finished"
	}
	// Every name a person chose is written as a quotation the name cannot close (D-475, a name in
	// cogmer's own words to a model is written as a quotation), since this list is given to the model.
	given, claim := quotedName(label), quotedName(reported)+" (their own claim)"
	if label == "" {
		given = "none given yet"
	}
	if reported == "" {
		claim = "not seen yet"
	}
	var b strings.Builder
	lead := p.PeerID
	switch {
	case label != "":
		lead = quotedName(label)
	case shown != "":
		lead = peerNameText(p.PeerID, shown)
	}
	fmt.Fprintf(&b, "  %s  %s\n", lead, state)
	fmt.Fprintf(&b, "      what you call them:         %s\n", given)
	fmt.Fprintf(&b, "      fingerprint from their key: %s\n", derived)
	fmt.Fprintf(&b, "      what they call themselves:  %s\n", claim)
	if p.Origin != "" {
		fmt.Fprintf(&b, "      where they came from:       %s\n", p.Origin)
	}
	fmt.Fprintf(&b, "      key:                        %s\n", p.PeerID)
	return b.String()
}
