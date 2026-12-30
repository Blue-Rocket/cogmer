package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A hosted page asks for an invitation link for a room in its signed-in session, is given the signing
// page's address with the invitation's record, which says the request came from a page, and the
// passkey's signature handed back in the session makes the link; the page sees it among the invitations
// that await a reply, and cancels it, as the room's page on a computer does, so that a user whose only
// machine is hosted invites a colleague (D-404, an invitation link and its reply verify two colleagues
// over a channel they trust, with no call) (D-452, the hosted machine's page offers what a computer's
// pages offer) (D-499, making an invitation link takes the user's passkey, which signs the room the
// link invites to).
func TestAHostedPageMakesAndCancelsAnInvitationLinkInItsSession(t *testing.T) {
	h := newHostedMachine(t)
	// The link carries the address the machine advertises, its relay address, as a running daemon
	// records it.
	h.d.advertise = relayEndpoint(h.d.id.private.Public().(ed25519.PublicKey), testDomain)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch := h.challenge(t, ctx)
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, ch, h.passkey, newPageKey(t), s.hash)); status != "200" {
		t.Fatalf("a page signed in with the user's passkey was answered %s %s", status, body)
	}

	status, body := s.postJSON("/link/invite", linkInviteRequest{Room: h.room.RoomID, Name: "Ben"})
	var asked linkInviteResponse
	if status != "200" || json.Unmarshal(body, &asked) != nil || asked.Error != "" || !strings.HasPrefix(asked.SignURL, "https://sign."+testDomain+"/sign/#") {
		t.Fatalf("a signed-in page that asked for an invitation link was answered %s %s", status, body)
	}
	var rec LinkInvite
	if err := json.Unmarshal(recordOfSignURL(t, asked.SignURL), &rec); err != nil || rec.Scheme != linkInviteScheme || rec.Room != h.room.RoomID ||
		rec.RoomName != h.room.RoomName || rec.Label != "Ben" || !rec.FromPage || rec.Unasked {
		t.Fatalf("the signing page is asked to sign %+v (%v), want the invitation of Ben to the page's room, asked from a page", rec, err)
	}
	if made, _ := h.d.linksWaiting(time.Now()); len(made) != 0 {
		t.Fatalf("an invitation waits before the passkey signed it: %+v", made)
	}
	status, body = s.postJSON("/identity/passkey/signed", signedFromURL(t, h.passkey, asked.SignURL))
	var made actResult
	if status != "200" || json.Unmarshal(body, &made) != nil || !isLinkArg(made.Link, linkKindInvitation) {
		t.Fatalf("the passkey's signature handed back in the session was answered %s %s", status, body)
	}
	if p := mustParseLink(t, made.Link); p.Room != h.room.RoomID || p.Machine != h.d.id.PeerID || p.approvedBy(h.d.id.User) != nil {
		t.Errorf("the link names room %s and machine %s, want the page's room and its machine, approved by the passkey", p.Room, p.Machine)
	}
	if status, _ := s.get("/link/invite"); status != "405" {
		t.Errorf("an invitation asked for as a read was answered %s", status)
	}

	var waiting struct {
		Made []linkWaiting `json:"made"`
	}
	status, body = s.get("/link/waiting")
	if status != "200" || json.Unmarshal(body, &waiting) != nil || len(waiting.Made) != 1 || waiting.Made[0].For != "Ben" || waiting.Made[0].Room != h.room.RoomID {
		t.Fatalf("the invitations awaiting a reply are %s %s, want the one for Ben", status, body)
	}
	if status, body := s.postJSON("/link/cancel", map[string]string{"invitation": waiting.Made[0].Invitation}); status != "200" || !bytes.Contains(body, []byte("cancelled")) {
		t.Fatalf("cancelling the invitation was answered %s %s", status, body)
	}
	status, body = s.get("/link/waiting")
	if status != "200" || json.Unmarshal(body, &waiting) != nil || len(waiting.Made) != 0 {
		t.Errorf("after the cancel the invitations awaiting a reply are %s %s", status, body)
	}
}

// A page's request for an invitation link is refused while a connection from outside does not reach
// the machine through its relay, since the link tells the colleague's machine where to reach it, and
// answered once one does (D-089, the reachability warning asks about the advertised address, and
// travels with the pairing string).
func TestAnInvitationLinkIsMadeOnlyWhileTheMachineCanBeReached(t *testing.T) {
	a, _, pa, _, room := linkPair(t)
	reached := false
	a.d.selfCheck = func(context.Context) SelfCheck {
		return SelfCheck{Overlay: true, Relay: "wss://relay." + testDomain, Reached: reached, Error: "context deadline exceeded"}
	}
	ask := func() linkInviteResponse {
		body, _ := json.Marshal(linkInviteRequest{Room: room.RoomID, Name: "Ben"})
		w := httptest.NewRecorder()
		a.d.handleLinkInvite(w, httptest.NewRequest(http.MethodPost, "/link/invite", bytes.NewReader(body)))
		var res linkInviteResponse
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("the answer %q does not read: %v", w.Body.String(), err)
		}
		return res
	}
	if res := ask(); res.SignURL != "" || !strings.Contains(res.Error, "colleagues cannot reach it") {
		t.Errorf("an unreachable machine was answered %+v", res)
	}
	if made, _ := a.d.linksWaiting(time.Now()); len(made) != 0 {
		t.Errorf("an unreachable machine kept %d invitations", len(made))
	}
	reached = true
	res := ask()
	if res.Error != "" || res.SignURL == "" {
		t.Fatalf("a reachable machine was answered %+v", res)
	}
	var done actResult
	a.local(t, "/identity/passkey/signed", signedFromURL(t, pa, res.SignURL), &done)
	if !isLinkArg(done.Link, linkKindInvitation) {
		t.Errorf("the tap on a reachable machine gave %+v", done)
	}
}

// /cogmer:room-invite in a cloud session, for a colleague who needs a link, gives the room's address
// on the user's hosted machine's page, where the link is made, and says where else to make one when
// the user has no hosted machine (D-453, a cloud session sends the user to their hosted machine's
// page to invite by link).
func TestACloudSessionsInvitationByLinkNamesTheHostedMachinesPage(t *testing.T) {
	op := newTestOperator(t)
	ben := newPasskeyTestUser(t, "ben")
	session := newUserPeer(t, trustRoom, trustRoomName, ben.machine(t, "laptop"))
	r := Room{RoomID: trustRoom, RoomName: "misty canyon"}

	var out bytes.Buffer
	writeCloudLinkAdvice(&out, session.d.members, ben.id, r, "Ana")
	if strings.Contains(out.String(), "https://") || !strings.Contains(out.String(), "/cogmer:room-invite Ana") {
		t.Errorf("with no hosted machine the session said:\n%s", out.String())
	}

	hostedID := op.hostedMachine(t, ben, "hosted", "b3n."+testDomain)
	keepRecords(t, session, hostedID, "cr://hosted")
	out.Reset()
	writeCloudLinkAdvice(&out, session.d.members, ben.id, r, "Ana")
	if want := "https://b3n." + testDomain + "/#r=misty+canyon"; !strings.Contains(out.String(), want) {
		t.Errorf("the session said:\n%s\nwant the room on the hosted page, %s", out.String(), want)
	}
}
