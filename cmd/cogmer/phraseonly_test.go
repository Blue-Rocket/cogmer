package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// promptInRoom sends one prompt hook from a session bound to the peer's room, as Claude
// Code sends it, and reports how many events the room then holds.
func promptInRoom(t *testing.T, p *offlinePeer, roomID string) (context string, events int) {
	t.Helper()
	const session = "0b4c5d6e-7f80-4192-a3b4-c5d6e7f80912"
	if err := p.d.members.BindSession(session, roomID); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(promptReq{Host: "claude", SessionID: session, PromptID: "p1", Prompt: "say something to the room"})
	rec := httptest.NewRecorder()
	p.d.handlePrompt(rec, httptest.NewRequest(http.MethodPost, "/hook/prompt", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("the prompt hook answered %d: %s", rec.Code, rec.Body)
	}
	var out struct {
		Context string `json:"context"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Context, len(eventIDs(t, p.store, roomID))
}

// An identity made from a recovery phrase takes part in no room: a prompt from a session
// in one of its rooms is recorded nowhere, and it founds no room and changes no guest list,
// while a passkey user's prompt from the same kind of session is recorded (D-372, an
// identity made from a recovery phrase only upgrades and moves to a passkey identity).
func TestAnIdentityMadeFromAPhraseTakesPartInNoRoom(t *testing.T) {
	const roomID, roomName = "room-phrase", "quiet-harbor"
	u := newTestUser(t)
	phrase := newUserPeer(t, roomID, roomName, u.machine(t, "laptop"), u)
	if _, n := promptInRoom(t, phrase, roomID); n != 0 {
		t.Errorf("a prompt from a phrase identity's session was recorded as %d events", n)
	}
	k := newPasskeyTestUser(t, "kim")
	passkey := newUserPeer(t, roomID, roomName, k.machine(t, "laptop"), k)
	if _, n := promptInRoom(t, passkey, roomID); n == 0 {
		t.Error("a prompt from a passkey user's session was not recorded, so the check above proves nothing")
	}

	for _, op := range []guestChangeRequest{{Op: "found"}, {Op: "invite", RoomID: roomID, User: k.id}, {Op: "revoke", RoomID: roomID, User: k.id}} {
		body, _ := json.Marshal(op)
		rec := httptest.NewRecorder()
		phrase.d.handleGuestChange(rec, httptest.NewRequest(http.MethodPost, "/room/guests", bytes.NewReader(body)))
		var out guestChangeResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if !strings.Contains(out.Error, "recovery phrase") {
			t.Errorf("a phrase identity's %q was not refused for its phrase: %q", op.Op, out.Error)
		}
	}
	if !phraseOnlyMoves(phrase.d.id) || phraseOnlyMoves(passkey.d.id) {
		t.Error("the commands' gate does not stop exactly the phrase identity")
	}

	rec := httptest.NewRecorder()
	phrase.d.handleOffer(rec, httptest.NewRequest(http.MethodPost, "/offer", strings.NewReader(fmt.Sprintf(`{"protocol":%d}`, wireVersion))))
	if rec.Code != http.StatusForbidden {
		t.Errorf("a phrase identity took an offer of a room: %d", rec.Code)
	}
}

// No machine invites an identity made from a recovery phrase, and such an identity pairs
// only with a passkey identity, which is how a move's new identity is verified to receive
// a room's history (D-372).
func TestAPhraseIdentityPairsOnlyWithAPasskeyIdentityAndIsInvitedByNobody(t *testing.T) {
	u, other := newTestUser(t), newTestUser(t)
	k := newPasskeyTestUser(t, "kim")
	phraseID, passkeyID := u.machine(t, "laptop"), k.machine(t, "laptop")
	if phrasePairingRefusal(phraseID, other.id) == "" {
		t.Error("a phrase identity may pair with another phrase identity")
	}
	if phrasePairingRefusal(phraseID, k.id) != "" {
		t.Error("a phrase identity may not pair with a passkey identity, so a move's new identity is never verified")
	}
	if phrasePairingRefusal(passkeyID, u.id) != "" {
		t.Error("a passkey identity may not pair with a phrase identity, so a move's new identity cannot verify its colleagues")
	}
	d := userDaemon(t, passkeyID)
	if d.guestChangeRefusal("invite", u.id) == "" {
		t.Error("a passkey user may invite an identity made from a phrase")
	}
	if d.guestChangeRefusal("invite", newPasskeyTestUser(t, "lee").id) != "" {
		t.Error("a passkey user may not invite another passkey user")
	}
}

// An identity made from a recovery phrase adds no cloud environment, which would speak for
// it in rooms, and is told to move (D-372, an identity made from a recovery phrase only
// upgrades and moves to a passkey identity; D-246, a cloud environment is added from the
// machines page).
func TestAnIdentityMadeFromAPhraseAddsNoCloudEnvironment(t *testing.T) {
	u := newTestUser(t)
	phrase := newUserPeer(t, "room-phrase-cloud", "still-harbor", u.machine(t, "laptop"), u)
	if _, _, err := phrase.d.addCloud("phone"); err == nil || !strings.Contains(err.Error(), "recovery phrase") {
		t.Errorf("a phrase identity's cloud environment was not refused for its phrase: %v", err)
	}
	body, _ := json.Marshal(cloudAddRequest{Name: "phone"})
	rec := httptest.NewRecorder()
	phrase.d.handleCloudAdd(rec, httptest.NewRequest(http.MethodPost, "/identity/cloud", bytes.NewReader(body)))
	var out cloudAddResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !strings.Contains(out.Error, "recovery phrase") || out.Value != "" {
		t.Errorf("the machines page gave a phrase identity a cloud value, or refused it for another reason: %+v", out)
	}
}

// A passkey identity of the move release takes a verification step from an identity made from a
// recovery phrase, so that a user who moved verifies a colleague who has not moved yet and receives
// their rooms' history from them (D-372, an identity made from a recovery phrase runs only in the
// move release, which moves it to a passkey identity).
func TestAPasskeyIdentityOfTheMoveReleaseVerifiesAPhraseIdentity(t *testing.T) {
	phrase, passkey := newTestUser(t), newPasskeyTestUser(t, "moved")
	a := userDaemon(t, phrase.machine(t, "laptop"))
	b := userDaemon(t, passkey.machine(t, "desktop"))
	msg := a.signedVerifyMessage("commit", []byte("payload"))
	payload, _ := b64url(msg.Payload)
	sig, _ := b64url(msg.Signature)
	if err := b.checkVerifyMessage(msg, payload, sig); err != nil {
		t.Fatalf("a passkey identity refused a verification step from a phrase identity: %v", err)
	}
}
