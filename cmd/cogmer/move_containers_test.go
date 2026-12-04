//go:build docker

package main

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"
)

// phraseText is the phrase p as the identity-domain build reads it: sixteen words for its bytes and
// two for the first two bytes of their SHA-256, alternating between the two word lists of the
// two-word comparison.
func phraseText(p Phrase) string {
	sum := sha256.Sum256(p[:])
	b := append(append([]byte{}, p[:]...), sum[0], sum[1])
	words := make([]string, len(b))
	for i, x := range b {
		if i%2 == 0 {
			words[i] = sasEven[x]
		} else {
			words[i] = sasOdd[x]
		}
	}
	return strings.Join(words, " ")
}

// moveBox moves the identity on m, made from a recovery phrase, to a passkey identity with p (D-331,
// an identity made from a recovery phrase moves to a new passkey identity, which its rooms invite):
// the page makes the passkey, the old identity invites the new one into its rooms, and once a guest
// of each room holds the invitation the move finishes and the daemon ends, and m starts again on img
// as the new identity. It returns the new identity.
func moveBox(t *testing.T, m *box, p *softPasskey, img, former string) string {
	t.Helper()
	var st identityState
	m.mustPost("/identity/state", struct{}{}, &st)
	if st.Move == nil || st.Move.Started {
		t.Fatalf("%s: the page offers no move: %+v", m.name, st.Move)
	}
	var start passkeyPage
	m.mustPost("/identity/move/start", map[string]string{"formerName": former}, &start)
	if start.Status != "create" {
		t.Fatalf("%s: the move made no passkey: %+v", m.name, start)
	}
	var made identityResult
	m.mustPost("/identity/passkey/created", createdBy(t, p, "Y3JlZA", start), &made)
	if made.Status != "moving" || !IsP256ID(made.User) {
		t.Fatalf("%s: the move did not make the passkey identity: %+v", m.name, made)
	}
	eventually(t, 120*time.Second, m.name+"'s rooms holding the invitation of its passkey identity", func() (bool, string) {
		st = identityState{}
		if err := m.post("/identity/state", struct{}{}, &st); err != nil {
			return false, err.Error()
		}
		return st.Move != nil && st.Move.Ready, toJSON(st.Move)
	})
	var fin identityResult
	m.mustPost("/identity/move/finish", struct{}{}, &fin)
	if fin.Status != "moved" {
		t.Fatalf("%s: the move did not finish: %+v", m.name, fin)
	}
	// The daemon ends a second after it answers, and its container with it.
	time.Sleep(2 * time.Second)
	m.restart(img)
	m.passkey = p
	st = identityState{}
	m.mustPost("/identity/state", struct{}{}, &st)
	if st.User != made.User || st.Move != nil {
		t.Fatalf("%s starts as %s, not the passkey identity %s, or still offers a move: %+v", m.name, st.User, made.User, st.Move)
	}
	return made.User
}

// TestContainerMoveReleaseBringsEveryEarlierStateToTheGeneralRelease is the move release's purpose:
// alice's machine ran release 0.10.5 and holds no user identity, and bob's machine ran an
// identity-domain build, which made his identity from a recovery phrase, and the two share a room
// from 0.10.5. Both install the move release. Alice makes her passkey identity in place, which
// keeps her machine key and its verification (D-242, a machine key from before the user identity
// carries its verification to its user), and bob moves to a passkey identity, which his room
// invites. Alice's machine reaches bob's at the TCP address 0.10.5 recorded and then at the
// relay address a sync carries. They pair again, bob's new identity receives the room's history,
// and turns pass each way. Then each installs the general release, which accepts both identities
// and syncs the room between them.
func TestContainerMoveReleaseBringsEveryEarlierStateToTheGeneralRelease(t *testing.T) {
	c := newCluster(t)
	work, general, phrase := harnessImage(t, imageWork), harnessImage(t, imageGeneral), harnessImage(t, imagePhrase)
	r := pairedRoom(t, c, harnessImage(t, imageMain), false)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "0.10.5: alice")
	handOver(t, r.name, r.bob, r.bobS, r.alice, r.aliceS, "0.10.5: bob")

	// Bob's machine runs the identity-domain build, which makes his identity from his phrase on
	// the machine's own key.
	r.bob.restart(phrase)
	var rec identityResult
	r.bob.mustPost("/identity/recover", map[string]string{"phrase": phraseText(fixedPhrase()),
		"displayName": "Bob", "machineName": "bob-desktop"}, &rec)
	if rec.Status != "recovered" || IsP256ID(rec.User) {
		t.Fatalf("the identity-domain build made no identity from the phrase: %+v", rec)
	}
	phraseUser := rec.User

	// Both install the move release.
	r.alice.restart(work)
	r.bob.restart(work)
	alice := r.alice.createUser("Alice", "alice-laptop")
	out := r.bob.mustCLI(r.bobS, "create")
	if !strings.Contains(out, "can now only move to a passkey identity") {
		t.Fatalf("the move release let a phrase identity found a room:\n%s", out)
	}
	bob := moveBox(t, r.bob, newSoftPasskey(t), work, "Bob (before the passkey)")
	if bob == phraseUser || bob == alice {
		t.Fatalf("bob moved to %s", bob)
	}

	// The two pair again, and bob's new identity joins the room and receives its history from
	// alice's machine, the earlier turns under the name bob gave his phrase identity. Alice calls
	// bob's phrase identity by another name first, since a name means one key (D-074).
	if out := r.alice.mustCLI("", "rename", "bob", "bob before the passkey"); !strings.Contains(out, "bob before the passkey") {
		t.Fatalf("alice did not rename bob's phrase identity:\n%s", out)
	}
	pairBoxes(t, r.alice, r.bob, "bob", "alice")
	if out := r.bob.mustCLI(r.bobS, "join", r.name); !strings.Contains(out, "joined "+r.name) {
		t.Fatalf("bob's passkey identity did not join %s:\n%s", r.name, out)
	}
	eventually(t, 90*time.Second, "the room's history reaching bob's passkey identity", func() (bool, string) {
		return r.bob.viewHas(r.name, "0.10.5: alice") && r.bob.viewHas(r.name, "0.10.5: bob"), "not in bob's view"
	})
	got := handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "move release: alice")
	if tr := mustSee(t, "bob", got, "move release: alice"); !tr.Verified {
		t.Fatalf("bob was given alice's turn as unverified")
	}
	got = handOver(t, r.name, r.bob, r.bobS, r.alice, r.aliceS, "move release: bob")
	if tr := mustSee(t, "alice", got, "move release: bob"); tr.Label != "bob" || !tr.Verified {
		t.Fatalf("alice was given bob's turn labeled %q, verified %v", tr.Label, tr.Verified)
	}

	// Every user has moved, so each installs the general release.
	r.alice.restart(general)
	r.bob.restart(general)
	for _, m := range []*box{r.alice, r.bob} {
		var st identityState
		m.mustPost("/identity/state", struct{}{}, &st)
		if !st.Passkey || !st.HasUser {
			t.Fatalf("the general release does not run %s's identity: %+v", m.name, st)
		}
	}
	got = handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "general release: alice")
	if tr := mustSee(t, "bob", got, "general release: alice"); !tr.Verified {
		t.Fatalf("bob was given alice's turn as unverified on the general release")
	}
	got = handOver(t, r.name, r.bob, r.bobS, r.alice, r.aliceS, "general release: bob")
	if tr := mustSee(t, "alice", got, "general release: bob"); tr.Label != "bob" || !tr.Verified {
		t.Fatalf("alice was given bob's turn labeled %q, verified %v, on the general release", tr.Label, tr.Verified)
	}
}
