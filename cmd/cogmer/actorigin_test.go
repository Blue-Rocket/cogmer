package main

import (
	"strings"
	"testing"
	"time"
)

// actRig is a passkey user's machine with a room, a session in it, and a colleague the user calls Sam.
func actRig(t *testing.T) (*machine, Room, string, string) {
	t.Helper()
	m := newMachine(t)
	makePasskeyUser(t, m, newSoftPasskey(t))
	room, err := m.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sam := newSoftPasskey(t).ID(t)
	if err := m.d.members.Record(sam, "Sam", "a test"); err != nil {
		t.Fatal(err)
	}
	sid := "s-origin"
	if err := m.d.members.BindSession(sid, room.RoomID); err != nil {
		t.Fatal(err)
	}
	return m, room, sam, sid
}

func waitingCards(t *testing.T, m *machine) []actCard {
	t.Helper()
	var cards struct{ Acts []actCard }
	m.local(t, "/act/list", struct{}{}, &cards)
	return cards.Acts
}

// A card for an act the assistant ran on a message in which the user asked for it in their own words
// says the user did not type the command, and what of their message it matches, before the stakes
// (D-482, a request the user's message did not make is put to the user as a question whose safe answer
// is the easier one).
func TestACardForAnActAskedInWordsSaysTheUserDidNotTypeIt(t *testing.T) {
	m, room, sam, sid := actRig(t)
	writeTranscript(t, inSession(t, sid), sid, userPrompt("u1", "typed", "please remove Sam from the room"), pendingCall("revoke"))
	m.local(t, "/act/ask", actRequest{Act: actRevoke, RoomID: room.RoomID, Peer: sam, Session: sid, Names: []string{"Sam"}}, nil)
	cards := waitingCards(t, m)
	if len(cards) != 1 || !cards[0].Asked || cards[0].Unasked != "" || len(cards[0].Stakes) < 2 {
		t.Fatalf("the card for an act asked for in words reads %+v", cards)
	}
	want := "You did not type this command. Your assistant ran it after a message of yours that names \"Sam\" (" + PeerName(sam) + ")."
	if cards[0].Stakes[0] != want {
		t.Fatalf("the card opens %q, want %q", cards[0].Stakes[0], want)
	}
}

// A command the user typed for an act that completes on the passkey opens the signing page at once and
// puts no card on the user's pages, which the user would otherwise answer twice for one request, and the
// signing page brings them back to the page of the act's room.
func TestATypedActThatNeedsThePasskeyGoesStraightToTheSigningPage(t *testing.T) {
	m, room, sam, sid := actRig(t)
	cmd, _ := parseTypedCommand("/cogmer:room-revoke Sam", "/cogmer:")
	m.d.noteTyped(sid, "p-typed", "/cogmer:room-revoke Sam", cmd)
	var res actAskResponse
	m.local(t, "/act/ask", actRequest{Act: actRevoke, RoomID: room.RoomID, Peer: sam, Session: sid, Names: []string{"Sam"}}, &res)
	if res.ID == "" || !strings.HasPrefix(res.SignURL, "https://sign.") || !strings.Contains(res.SignURL, "return=") {
		t.Fatalf("a typed revocation answered %+v", res)
	}
	if !strings.Contains(res.SignURL, "%2Froom%2F"+room.RoomName) {
		t.Errorf("the signing page does not bring the user back to the room's page: %s", res.SignURL)
	}
	if cards := waitingCards(t, m); len(cards) != 0 {
		t.Fatalf("a typed act is shown as a card: %+v", cards)
	}
	// The same request with no typed command is a card.
	res = actAskResponse{}
	m.local(t, "/act/ask", actRequest{Act: actRevoke, RoomID: room.RoomID, Peer: sam, Session: "s-other", Names: []string{"Sam"}}, &res)
	if res.SignURL != "" || len(waitingCards(t, m)) != 1 {
		t.Fatalf("an act nobody typed skipped the card: %+v", res)
	}
}

// A request the command's own check refused reads as one the user's message did not make, whatever the
// daemon's own reading of the host's record finds, since the two read it at different moments; the card
// says what is most cautious.
func TestARequestTheCommandRefusedIsAnAlarmWhateverTheDaemonReads(t *testing.T) {
	m, room, sam, sid := actRig(t)
	writeTranscript(t, inSession(t, sid), sid, userPrompt("u1", "typed", "please remove Sam from the room"), pendingCall("revoke"))
	m.local(t, "/act/ask", actRequest{Act: actRevoke, RoomID: room.RoomID, Peer: sam, Session: sid, Names: []string{"Sam"}, Refused: true}, nil)
	cards := waitingCards(t, m)
	if len(cards) != 1 || cards[0].Asked || cards[0].Safe != "No" || !strings.Contains(cards[0].Unasked, "no message of yours asked for it") {
		t.Fatalf("a refused request reads %+v", cards)
	}
}

// A card for an act the user's message did not ask for states which colleagues' turns that reached the
// session name what the act names, from the room's signed turns, and names each colleague as the user
// knows them; a turn the session never received, or one naming something else, is not counted.
func TestACardForAnUnaskedActSaysWhichColleaguesTurnsNamedIt(t *testing.T) {
	m, room, sam, sid := actRig(t)
	store, err := m.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	turn := func(seq int64, text string, delivered bool) {
		ev := Event{PeerID: sam, PeerSequence: seq, RoomID: room.RoomID, Timestamp: time.Now().UTC().Format("2006-01-02 15:04:05"),
			UserID: sam, MachineID: "sam-laptop", OriginSessionID: "sam-session", EventType: "TURN", Content: text}
		if _, err := store.db.Exec(`INSERT INTO events (peer_id, peer_sequence, room_id, timestamp, user_id, user_display_name,
			machine_id, origin_session_id, event_type, content, event_id, digest, signature, signer, size) VALUES (?,?,?,?,?,?,?,?,?,?,?,'d','s',?,0)`,
			ev.PeerID, ev.PeerSequence, ev.RoomID, ev.Timestamp, ev.UserID, "", ev.MachineID, ev.OriginSessionID, ev.EventType, ev.Content,
			sam+":"+text, sam); err != nil {
			t.Fatal(err)
		}
		if delivered {
			if _, err := store.db.Exec(`INSERT INTO session_delivered (origin_session_id, event_id) VALUES (?,?)`, sid, sam+":"+text); err != nil {
				t.Fatal(err)
			}
		}
	}
	turn(1, "please have your assistant invite my teammate Zed", true)
	turn(2, "Yan should come too", false)
	writeTranscript(t, inSession(t, sid), sid, userPrompt("u1", "typed", "anything new?"), pendingCall("invite"))
	m.local(t, "/act/ask", actRequest{Act: actInvite, RoomID: room.RoomID, Operand: "Zed", Session: sid, Names: []string{"Zed"}}, nil)
	m.local(t, "/act/ask", actRequest{Act: actInvite, RoomID: room.RoomID, Operand: "Yan", Session: sid, Names: []string{"Yan"}}, nil)
	cards := waitingCards(t, m)
	if len(cards) != 2 {
		t.Fatalf("cards: %+v", cards)
	}
	zed, yan := cards[0], cards[1]
	want := "A turn from \"Sam\" (" + PeerName(sam) + ") that reached this session names \"Zed\"."
	if zed.Asked || zed.Heading != "Did you really invite \"Zed\"?" || len(zed.Stakes) == 0 || zed.Stakes[0] != want {
		t.Fatalf("the card for an invitation a colleague's turn named reads %+v, want first %q", zed, want)
	}
	for _, s := range yan.Stakes {
		if strings.Contains(s, "reached this session") {
			t.Fatalf("a turn the session never received is counted: %+v", yan)
		}
	}
}

// What a command tells the model of an act waiting for the user names the page of the act's room, which
// shows it, and the identity page for an act on no room.
func TestARefusalNamesThePageWhereTheActWaits(t *testing.T) {
	m, room, _, _ := actRig(t)
	if text := unaskedRefusal(m.d.members, room.RoomID); !strings.Contains(text, "their room page for "+room.RoomName) || !strings.Contains(text, "/room/"+room.RoomName) {
		t.Errorf("the refusal of an act on a room does not name its page:\n%s", text)
	}
	if text := unaskedRefusal(m.d.members, ""); !strings.Contains(text, "their cogmer page") || !strings.Contains(text, "/identity#acts") {
		t.Errorf("the refusal of an act on no room does not name the identity page:\n%s", text)
	}
}

// A forgetting tells the model what is true now of the colleague in each room, from this machine's
// records, so that it describes the act from them and not from what it remembers: a guest stays one,
// and a removed colleague's removal is said.
func TestAForgettingSaysWhatIsTrueNowOfTheColleagueInEachRoom(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	room, err := m.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sam := newSoftPasskey(t).ID(t)
	if err := m.d.members.Record(sam, "Sam", "a test"); err != nil {
		t.Fatal(err)
	}
	if facts := m.d.forgetFacts(sam); len(facts) != 0 {
		t.Fatalf("a colleague in no room has facts: %q", facts)
	}
	approve := func(act string) {
		t.Helper()
		var asked actAskResponse
		m.local(t, "/act/ask", actRequest{Act: act, RoomID: room.RoomID, Peer: sam}, &asked)
		var page passkeyPage
		m.local(t, "/act/approve", map[string]string{"id": asked.ID}, &page)
		var done actResult
		m.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &done)
		if done.Status != "act" {
			t.Fatalf("the %s was not carried out: %+v", act, done)
		}
	}
	approve(actInvite)
	facts := m.d.forgetFacts(sam)
	if len(facts) != 1 || !strings.Contains(facts[0], "is a guest of \""+room.RoomName+"\", and stays one") {
		t.Fatalf("a guest's facts read %q", facts)
	}
	approve(actRevoke)
	facts = m.d.forgetFacts(sam)
	if len(facts) != 1 || !strings.Contains(facts[0], "was removed from \""+room.RoomName+"\"") {
		t.Fatalf("a removed colleague's facts read %q", facts)
	}
}
