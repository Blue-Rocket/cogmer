package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// userWhoseKeyEndsAfter is a passkey user whose key's last four characters begin with lead, such
// as a hyphen, which a person reads as part of the name before it.
func userWhoseKeyEndsAfter(t *testing.T, lead byte) string {
	t.Helper()
	for i := 0; i < 5000; i++ {
		if u := testUserID(t); keyEnd(u, 4)[0] == lead {
			return u
		}
	}
	t.Fatalf("no key ending after %q was made", lead)
	return ""
}

// typedForms is every way a person may type a name shown with the end of a key: as shown, with a
// full stop for the mark, with a space or nothing in its place, and, when the end begins with a
// hyphen or an underscore, with that left out too.
func typedForms(shown string) []string {
	name, end, ok := strings.Cut(shown, standInMark)
	if !ok {
		return []string{shown}
	}
	forms := []string{shown, name + "." + end, name + end, name + " " + end}
	if end[0] == '-' || end[0] == '_' {
		forms = append(forms, name+" "+end[1:])
	}
	return forms
}

// Every name a page shows a colleague by reaches that colleague when typed, whichever way a person
// types the mark, including the end of a key that begins with a hyphen or an underscore (D-316, a
// colleague the user has not named is shown by their claim, with the end of their key only where it
// tells two colleagues apart).
func TestEveryShownNameReachesItsColleagueWhenTyped(t *testing.T) {
	for _, lead := range []byte{'-', '_'} {
		m := testMembership(t)
		sam := testUserID(t)
		if err := m.Allow(sam, "Sam"); err != nil {
			t.Fatal(err)
		}
		other := userWhoseKeyEndsAfter(t, lead)
		recordClaiming(t, m, other, "Sam", 1)
		felix := testUserID(t)
		recordClaiming(t, m, felix, "Felix", 2)
		shown := m.ShownNames()
		if !strings.HasPrefix(shown[other], "Sam"+standInMark+string(lead)) {
			t.Fatalf("the claimant is shown as %q", shown[other])
		}
		for peer, name := range shown {
			for _, typed := range typedForms(name) {
				if got, err := resolvePeer(m, typed); err != nil || got != peer {
					t.Errorf("%q, typed for %q, reached %q (%v)", typed, name, got, err)
				}
			}
		}
	}
}

// A guest of the room whom this machine does not know, because a colleague let them in, is reached
// by a command that acts on the room by the name the room's status shows them by, typed any way a
// person types it, and a name two such guests are shown by reaches neither.
func TestAGuestAColleagueLetInIsReachedByTheNameShown(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, err := createTestRoom(m, self.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	sam := testUserID(t)
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	stranger := userWhoseKeyEndsAfter(t, '-')
	chooseName(t, stranger, "Sam", 1)
	for _, g := range []string{sam, stranger} {
		if err := m.Invite(room.RoomID, g); err != nil {
			t.Fatal(err)
		}
	}
	guests, err := m.Guests(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	shown := m.shownAs(guests)[stranger]
	if !strings.Contains(shown, standInMark) {
		t.Fatalf("the guest this machine does not know is shown as %q", shown)
	}
	for _, typed := range typedForms(shown) {
		if got, err := resolveInRoom(m, room.RoomID, self.Peer(), typed); err != nil || got != stranger {
			t.Errorf("%q, typed for %q, reached %q (%v)", typed, shown, got, err)
		}
	}
	if got, err := resolveInRoom(m, room.RoomID, self.Peer(), "Sam"); err != nil || got != sam {
		t.Errorf("the name the user gave reached %q (%v)", got, err)
	}
	twin := testUserID(t)
	chooseName(t, twin, "Ann", 2)
	lone := testUserID(t)
	chooseName(t, lone, "Ann", 3)
	for _, g := range []string{twin, lone} {
		if err := m.Invite(room.RoomID, g); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := resolveInRoom(m, room.RoomID, self.Peer(), "Ann"); err == nil {
		t.Errorf("a claim two guests hold reached %q", got)
	}
}

// The colleague list names every guest of the user's rooms, those a colleague let in whom this
// machine does not know included, by the name the room's status shows them by and their key.
func TestTheColleagueListNamesAGuestAColleagueLetIn(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, err := createTestRoom(m, self.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	stranger := testUserID(t)
	chooseName(t, stranger, "Sam", 1)
	if err := m.Invite(room.RoomID, stranger); err != nil {
		t.Fatal(err)
	}
	text := unknownGuestsText(m, self.Peer())
	if !strings.Contains(text, room.RoomName) || !strings.Contains(text, stranger) || !strings.Contains(text, `"Sam"`) {
		t.Errorf("the list leaves out the guest a colleague let in:\n%s", text)
	}
	// The name derived from their key is labelled as that, beside the name their turns carry, so that it
	// is not relayed as the name they are shown by.
	if !strings.Contains(text, `"Sam", as their turns and the room's page name them; name derived from their key: `+PeerName(stranger)) {
		t.Errorf("the list does not tell the name shown from the name derived from the key:\n%s", text)
	}
	if strings.Contains(text, self.Peer()) {
		t.Errorf("the list names the user among the guests this machine does not know:\n%s", text)
	}
}

// writeOwnName gives this machine's identity the user key self and the chosen name name.
func writeOwnName(t *testing.T, self, name string) {
	t.Helper()
	data := `{"userDisplayName":` + strconv.Quote(name) + `,"nameChosen":true,"user":` + strconv.Quote(self) + `,"chain":{}}`
	if err := os.WriteFile(filepath.Join(homeDir(), "identity.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A colleague claiming the user's own name is shown with the end of their key, so that a sentence
// naming them is never read as one about the user, and the user is shown by the name they chose
// wherever a list names them among the room's guests (D-316, a colleague the user has not named is
// shown by their claim, with the end of their key only where it tells two colleagues apart).
func TestAColleagueClaimingTheUsersOwnNameIsToldApartFromTheUser(t *testing.T) {
	m := testMembership(t)
	self := testUserID(t)
	writeOwnName(t, self, "Sam")
	chooseName(t, self, "Sam", 1)
	known := testUserID(t)
	recordClaiming(t, m, known, "Sam", 2)
	stranger := testUserID(t)
	chooseName(t, stranger, "sam", 3)
	if got := m.Called(known); got != "Sam"+standInMark+keyEnd(known, 4) {
		t.Errorf("a colleague claiming the user's own name is shown as %q", got)
	}
	shown := m.shownAs([]string{self, stranger})
	if shown[self] != "Sam" {
		t.Errorf("the user is shown among the guests as %q, want the name they chose", shown[self])
	}
	if shown[stranger] != "sam"+standInMark+keyEnd(stranger, 4) {
		t.Errorf("a guest claiming the user's own name is shown as %q", shown[stranger])
	}
}

// A name typed exactly as the view shows one colleague reaches that colleague, even where it also
// reads as another colleague's name followed by the end of their key, so that every name a page
// shows can be typed (D-316, a colleague the user has not named is shown by their claim).
func TestANameTypedAsShownReachesThatColleagueBeforeAnyKeyEnding(t *testing.T) {
	m := testMembership(t)
	sam := testUserID(t)
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	claimant := testUserID(t)
	claim := "Sam " + keyEnd(sam, 4)
	recordClaiming(t, m, claimant, claim, 1)
	if got := m.Called(claimant); got != claim {
		t.Fatalf("the claimant is shown as %q, want %q", got, claim)
	}
	if got, err := resolvePeer(m, claim); err != nil || got != claimant {
		t.Errorf("%q, typed as shown, reached %q (%v)", claim, got, err)
	}
	if got, err := resolvePeer(m, "Sam"+standInMark+keyEnd(sam, 4)); err != nil || got != sam {
		t.Errorf("the named colleague's name with the mark reached %q (%v)", got, err)
	}
}

// userWhoseKeyEndsIn is a passkey user whose key ends in end, made by writing end over the end of a
// new user's key until the result is still a point on the curve.
func userWhoseKeyEndsIn(t *testing.T, end string) string {
	t.Helper()
	for i := 0; i < 200; i++ {
		key, domain, _ := strings.Cut(strings.TrimPrefix(testUserID(t), p256Prefix), "@")
		u := p256Prefix + key[:len(key)-len(end)] + end + "@" + domain
		if CheckUserID(u) == nil {
			return u
		}
	}
	t.Fatalf("no key ending in %q was made", end)
	return ""
}

// A name typed exactly as the view shows one colleague, with a hyphen in it, reaches that colleague,
// even where the hyphen could stand for the mark between another colleague's name and the end of
// their key (D-174, a typed name that could mean more than one colleague is refused unless a page
// shows one by it).
func TestAHyphenatedNameTypedAsShownReachesThatColleagueBeforeAnyKeyEnding(t *testing.T) {
	for _, claimed := range []bool{false, true} {
		m := testMembership(t)
		jean := userWhoseKeyEndsIn(t, "Paul")
		if err := m.Allow(jean, "Jean"); err != nil {
			t.Fatal(err)
		}
		jeanPaul := testUserID(t)
		if claimed {
			recordClaiming(t, m, jeanPaul, "Jean-Paul", 1)
		} else if err := m.Allow(jeanPaul, "Jean-Paul"); err != nil {
			t.Fatal(err)
		}
		if got := m.Called(jeanPaul); got != "Jean-Paul" {
			t.Fatalf("the colleague is shown as %q, want Jean-Paul", got)
		}
		if got, err := resolvePeer(m, "Jean-Paul"); err != nil || got != jeanPaul {
			t.Errorf("Jean-Paul, typed as shown (claimed %v), reached %q (%v)", claimed, got, err)
		}
		if got, err := resolvePeer(m, "Jean"+standInMark+"Paul"); err != nil || got != jean {
			t.Errorf("Jean with the mark and the end of the key (claimed %v) reached %q (%v)", claimed, got, err)
		}
	}
}
