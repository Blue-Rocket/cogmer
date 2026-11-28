package main

import (
	"errors"
	"testing"
)

// twoKeysDerivingOneName finds two keys whose derived names are the same, which
// among 8,280 names takes about a hundred keys.
func twoKeysDerivingOneName(t *testing.T) (string, string) {
	t.Helper()
	seen := map[string]string{}
	for i := 0; i < 20000; i++ {
		p := testIdentity(t).PeerID
		if q, ok := seen[PeerName(p)]; ok {
			return q, p
		}
		seen[PeerName(p)] = p
	}
	t.Fatal("no two of 20,000 keys derived one name")
	return "", ""
}

// Two colleagues whose keys derive one name are both recorded, one under the name the
// user gave them and one with none, shown by their claim, since a derived name is a
// fingerprint and no name a user types (D-021, D-074).
func TestColleaguesWhoseKeysDeriveOneNameAreBothRecorded(t *testing.T) {
	m := testMembership(t)
	a, b := twoKeysDerivingOneName(t)
	if err := m.Allow(a, "alice"); err != nil {
		t.Fatalf("a colleague given a name was refused: %v", err)
	}
	// The second is recorded with nobody present, with no name.
	s, err := OpenStore("room-a")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	insertNamedEvent(t, s, b, 1, "2026-11-01T10:00:00Z", "Bea")
	if name, err := m.RecordUnattended(nil, b, "", "a test"); err != nil || name != "" {
		t.Fatalf("the second colleague was recorded as %q (%v), want no name", name, err)
	}
	if m.Label(a) != "alice" || m.Called(b) != "Bea\u00b7"+keyEnd(b, 4) {
		t.Errorf("the two are called %q and %q", m.Label(a), m.Called(b))
	}
	known, err := m.KnownPeers()
	if err != nil || len(known) != 2 {
		t.Fatalf("want two colleagues, got %d (%v)", len(known), err)
	}
}

// A derived name is never something a user types: it resolves nobody, whether one
// key derives it or two, and is never given as a name (D-021).
func TestADerivedNameTypedIntoACommandResolvesNothing(t *testing.T) {
	m := testMembership(t)
	a, b := twoKeysDerivingOneName(t)
	c := testIdentity(t).PeerID
	for p, name := range map[string]string{a: "alice", b: "bob", c: "carol"} {
		if err := m.Allow(p, name); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{a, c} {
		if got, err := resolvePeer(m, PeerName(p)); err == nil {
			t.Errorf("the derived name %q resolved to %s", PeerName(p), got)
		}
	}
	for p, name := range map[string]string{a: "alice", c: "carol"} {
		if got, err := resolvePeer(m, name); err != nil || got != p {
			t.Errorf("the name %q resolved to %q (%v)", name, got, err)
		}
		if got, err := resolvePeer(m, p); err != nil || got != p {
			t.Errorf("the key resolved to %q (%v)", got, err)
		}
	}
	var derived *DerivedNameError
	if err := m.Allow(c, PeerName(c)); !errors.As(err, &derived) || m.Label(c) != "carol" {
		t.Errorf("a colleague was given their own derived name: %v, now %q", err, m.Label(c))
	}
	// Another key's derived name is a name like any other, since it is never typed.
	if err := m.Allow(c, PeerName(a)); err != nil {
		t.Errorf("a name that is another key's derived name was refused: %v", err)
	}
}

// A store that recorded a colleague under their derived name has it cleared, and the
// colleague is then named as any colleague with no name is (D-316).
func TestADerivedNameStoredBeforeIsCleared(t *testing.T) {
	m := testMembership(t)
	a, _ := twoKeysDerivingOneName(t)
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?,?,?), (?,?,?)`,
		a, PeerName(a), "2026-11-01T00:00:00Z", "ed25519:not-a-real-key-but-chosen", "chosen", "2026-11-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := clearDerivedLabels(m.db); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := m.db.QueryRow(`SELECT name FROM known_peers WHERE peer_id = ?`, a).Scan(&name); err != nil || name != "" {
		t.Fatalf("the stored derived name is %q after the migration (%v)", name, err)
	}
	if err := m.db.QueryRow(`SELECT name FROM known_peers WHERE peer_id = ?`, "ed25519:not-a-real-key-but-chosen").Scan(&name); err != nil || name != "chosen" {
		t.Fatalf("a chosen name became %q (%v)", name, err)
	}
}

// A label copied from another of the user's machines that is empty, from a machine
// that cleared it, leaves the name this machine has, since every colleague keeps a
// name (D-313).
func TestAnEmptyCopiedLabelLeavesTheName(t *testing.T) {
	m := testMembership(t)
	a := testIdentity(t).PeerID
	if err := m.Allow(a, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyColleague(nil, userLists{}, a, colleagueEntry{Label: ""}); err != nil {
		t.Fatal(err)
	}
	if m.Label(a) != "alice" {
		t.Errorf("an empty copied label changed the name to %q", m.Label(a))
	}
}
