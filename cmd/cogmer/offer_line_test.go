package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The daemon serves sessions of Claude Code and of Codex alike, so its line for an offered room
// names the inviting colleague as the user knows them, not by the word pair their key makes, and
// gives the command to join in each host's form.
func TestTheOfferLineNamesTheColleagueAsTheUserKnowsThemAndGivesBothHostsCommands(t *testing.T) {
	useHome(t)
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	host := testUserID(t)
	if err := m.Allow(host, "Colleague Test"); err != nil {
		t.Fatal(err)
	}
	line := offerLogLine(m, "gentle-strait", host)
	if strings.Contains(line, PeerName(host)) {
		t.Errorf("the line names the colleague by their word pair: %q", line)
	}
	if !strings.Contains(line, "Colleague Test") {
		t.Errorf("the line does not name the colleague as the user calls them: %q", line)
	}
	for _, want := range []string{"/cogmer:room-join gentle-strait", "$cogmer room-join gentle-strait"} {
		if !strings.Contains(line, want) {
			t.Errorf("the line lacks %q: %q", want, line)
		}
	}
}

// The daemon answers the identity page and both hosts' commands, so when it refuses a link for a
// colleague the user already has, it gives the command to invite them in each host's form.
func TestARefusedLinkForAKnownColleagueGivesTheInviteCommandInEachHostsForm(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	if err := a.d.members.Allow(testUserID(t), "Ben"); err != nil {
		t.Fatal(err)
	}
	_, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err == nil {
		t.Fatal("a link was made for a name a colleague already holds")
	}
	for _, want := range []string{"/cogmer:room-invite Ben", "$cogmer room-invite Ben"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %q", want, err)
		}
	}
}

// The signing page says itself to confirm only an invitation that reached the user from the
// colleague, before the machine answers, so the notes the machine adds do not say it a second time.
func TestTheInvitationPreviewDoesNotRepeatWhatTheSigningPageSays(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	b := newMachine(t)
	newCloudUser(t, b)
	ask := b.d.previewInvitation(mustParseLink(t, invitation), now)
	for _, n := range ask.Notes {
		if strings.Contains(n, "Confirm only an invitation that reached you") {
			t.Errorf("the machine's note repeats the page's own: %q", n)
		}
	}
	if !strings.Contains(strings.Join(ask.Notes, " "), "gives you a reply to send back") {
		t.Errorf("the notes no longer say what confirming does: %q", ask.Notes)
	}
	if b := string(mustRead(t, filepath.Join("..", "..", "web", "sign", "link.js"))); !strings.Contains(b, "Confirm only an invitation that reached you from") {
		t.Error("the signing page no longer says to confirm only an invitation that reached the user from the colleague")
	}
}

// The signing page says itself to confirm only a reply that reached the user from the colleague
// invited, in the chat or email the invitation went to, before the machine answers, so the notes the
// machine adds say only whom the invitation was for and when, and the warning is shown once.
func TestTheReplyPreviewDoesNotRepeatWhatTheSigningPageSays(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	b := newMachine(t)
	newCloudUser(t, b)
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	ask := a.d.previewReply(mustParseLink(t, res.Reply), now)
	for _, n := range ask.Notes {
		if strings.Contains(n, "Confirm only") || strings.Contains(n, "chat or email") {
			t.Errorf("the machine's note repeats the page's own: %q", n)
		}
	}
	if !strings.Contains(strings.Join(ask.Notes, " "), "You made this invitation for Ben") {
		t.Errorf("the notes no longer say whom the invitation was for: %q", ask.Notes)
	}
	if b := string(mustRead(t, filepath.Join("..", "..", "web", "sign", "link.js"))); !strings.Contains(b, "Confirm only a reply that reached you from the colleague you invited, in the chat or email you sent the invitation to.") {
		t.Error("the signing page no longer says to confirm only a reply that reached the user from the colleague invited")
	}
}
