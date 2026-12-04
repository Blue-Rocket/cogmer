package main

import (
	"net/http"
	"strings"
	"testing"
)

// A cloud session's page reads nothing with the link alone: every route that shows a room is refused
// until the user's passkey signs the page in, and answered once it has (D-422, a cloud session's page
// reads nothing until the user's passkey signs in that browser, which admits a key the page keeps).
func TestACloudSessionsPageReadsNothingUntilTheUsersPasskeySignsItIn(t *testing.T) {
	c, p, room, base := cloudPageServing(t)
	page := openCloudPage(t, c, base)
	for _, path := range []string{"/rooms", "/snapshot?room=" + room.RoomName, "/export?room=" + room.RoomName, "/join?room=" + room.RoomName} {
		if status, body := page.get(path); status != "401" || !strings.Contains(string(body), viewSignInRefusal) {
			t.Errorf("%s with the token alone was answered %s %s", path, status, body)
		}
	}
	// What the link alone reaches says nothing of a room.
	for _, path := range []string{"/healthz", "/release"} {
		if status, body := page.get(path); status != "200" {
			t.Errorf("%s with the token alone was answered %s %s", path, status, body)
		}
	}

	signInCloudPage(t, c, p, newPageKey(t), page)
	if status, body := page.get("/rooms"); status != "200" || !strings.Contains(string(body), room.RoomName) {
		t.Errorf("once the passkey signed the page in, /rooms was answered %s %s", status, body)
	}
	if status, body := page.get("/snapshot?room=" + room.RoomName); status != "200" {
		t.Errorf("once the passkey signed the page in, the room was answered %s %s", status, body)
	}
}

// A token from the link, replayed by another client, reads nothing: the other client's session is not
// signed in, a sign-in it copied names a challenge already spent and a handshake that is not its own,
// and a page key's proof it copied signs the other session's handshake. The browser that holds the
// admitted key signs a later session in with it and no tap.
func TestALinksTokenReplayedByAnotherClientReadsNothing(t *testing.T) {
	c, p, room, base := cloudPageServing(t)
	key := newPageKey(t)
	browser := openCloudPage(t, c, base)
	signIn := cloudSignInLine(t, c, p, key, browser)
	if status, body := browser.postJSON("/signin", signIn); status != "200" {
		t.Fatalf("the user's browser signed in and was answered %s %s", status, body)
	}
	keyLine := viewKeyLine{Key: key.public(), Proof: key.proof(t, browser.hash)}

	other := openCloudPage(t, c, base)
	if status, _ := other.get("/snapshot?room=" + room.RoomName); status != "401" {
		t.Errorf("another client with the token read the room: %s", status)
	}
	if status, body := other.postJSON("/signin", signIn); status != "401" {
		t.Errorf("another client that replayed the user's sign-in was answered %s %s", status, body)
	}
	if status, body := other.postJSON("/signin/key", keyLine); status != "401" {
		t.Errorf("another client that replayed the page key's proof was answered %s %s", status, body)
	}
	stranger := newPageKey(t)
	if status, body := other.postJSON("/signin/key", viewKeyLine{Key: stranger.public(), Proof: stranger.proof(t, other.hash)}); status != "401" {
		t.Errorf("another client with a key of its own was answered %s %s", status, body)
	}
	if status, _ := other.get("/rooms"); status != "401" {
		t.Errorf("another client read the rooms after its sign-ins were refused: %s", status)
	}

	later := openCloudPage(t, c, base)
	if status, body := later.postJSON("/signin/key", viewKeyLine{Key: key.public(), Proof: key.proof(t, later.hash)}); status != "200" {
		t.Fatalf("the user's browser signed a later session in with its key and was answered %s %s", status, body)
	}
	if status, _ := later.get("/snapshot?room=" + room.RoomName); status != "200" {
		t.Errorf("the user's browser read the room in a later session and was answered %s", status)
	}
}

// A sign-in for any page but the cloud session's own, such as a hosted page's address, admits nothing,
// and a connection that arrived without a handshake signs in by no route.
func TestACloudSessionTakesASignInOnlyForItsOwnPage(t *testing.T) {
	c, p, _, base := cloudPageServing(t)
	key := newPageKey(t)
	page := openCloudPage(t, c, base)
	line := cloudSignInLine(t, c, p, key, page)
	line.Record.Page = "https://abc." + c.d.domain()
	h := line.Record.Hash()
	line.Assertion = p.assert(t, h[:])
	if status, body := page.postJSON("/signin", line); status != "401" || !strings.Contains(string(body), "this session's page") {
		t.Errorf("a sign-in for a hosted page's address was answered %s %s", status, body)
	}

	got := viewExchangeAs(t, c.d, &viewSession{}, c.d.viewToken(), "/signin/challenge", "/rooms")
	if len(got) != 2 || got[1].status != http.StatusUnauthorized {
		t.Errorf("a connection without a handshake was answered %+v", got)
	}
}
