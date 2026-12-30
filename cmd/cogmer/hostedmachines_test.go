package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The user's machines on a hosted page: the page renames, removes and chooses the default among the
// user's machines in its signed-in session, through the handlers a computer's page uses, and the
// passkey's signature comes back to it from the signing page (D-231, a user's machines are managed
// from one command that opens the view; D-220, a removal is a notice, and each room's cutoff is an
// event the user's machines post; D-443, the user's first machine is their default machine until the user
// designates another).

// pipeSession is a page's side of a session with m's daemon, served as a hosted machine serves one,
// over a pipe and with a handshake hash of the test's own, since the routes are what is tested.
type pipeSession struct {
	t    *testing.T
	c    net.Conn
	r    *bufio.Reader
	hash [32]byte
}

func openPipeSession(t *testing.T, m *machine) *pipeSession {
	t.Helper()
	page, served := net.Pipe()
	var hash [32]byte
	if _, err := rand.Read(hash[:]); err != nil {
		t.Fatal(err)
	}
	go m.d.serveHostedConn(served, hash)
	t.Cleanup(func() { page.Close() })
	return &pipeSession{t: t, c: page, r: bufio.NewReader(page), hash: hash}
}

// send writes raw bytes and reads one answer, or "closed" once the machine ended the session.
func (s *pipeSession) send(raw []byte) (string, []byte) {
	s.t.Helper()
	_ = s.c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := s.c.Write(raw); err != nil {
		return "closed", nil
	}
	head, err := s.r.ReadString('\n')
	if err != nil {
		return "closed", nil
	}
	f := strings.Fields(head)
	if len(f) != 3 {
		s.t.Fatalf("a status line %q", head)
	}
	n, _ := strconv.Atoi(f[2])
	body := make([]byte, n)
	if _, err := io.ReadFull(s.r, body); err != nil {
		s.t.Fatal(err)
	}
	return f[0], body
}

func (s *pipeSession) get(line string) (string, []byte) { return s.send([]byte(line + "\n")) }

func (s *pipeSession) post(path string, v any) (string, []byte) {
	body, _ := json.Marshal(v)
	return s.send(append([]byte(fmt.Sprintf("POST %s %d\n", path, len(body))), body...))
}

// postOK posts in the session, fails the test on any status but 200, and decodes the answer into out.
func (s *pipeSession) postOK(path string, v, out any) {
	s.t.Helper()
	status, body := s.post(path, v)
	if status != "200" {
		s.t.Fatalf("%s was answered %s %s", path, status, body)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			s.t.Fatalf("%s: %v in %s", path, err, body)
		}
	}
}

// signedInPage is a session of m's hosted page that signed in with the user's passkey p, as the page
// does once it is back from the signing page (D-345, a hosted page gets its authority from its
// session with the machine and a passkey sign-in that admits a key the page keeps).
func signedInPage(t *testing.T, m *machine, p *softPasskey) *pipeSession {
	t.Helper()
	ask := openPipeSession(t, m)
	status, body := ask.get("challenge")
	if status != "200" {
		t.Fatalf("a page that asked for a challenge was answered %s %s", status, body)
	}
	var ch pageChallengeReply
	if err := json.Unmarshal(body, &ch); err != nil {
		t.Fatal(err)
	}
	s := openPipeSession(t, m)
	if status, body := s.get(signInLineFor(t, "https://abc."+m.d.domain(), ch, p, newPageKey(t), s.hash)); status != "200" {
		t.Fatalf("a page signed in with the user's passkey was answered %s %s", status, body)
	}
	return s
}

// signOnPage has p sign page's record and each record the daemon sends after it, posting each
// signature in the page's session as the hosted page does when the signing page sends the user back.
func (s *pipeSession) signOnPage(p *softPasskey, page passkeyPage, out any) {
	s.t.Helper()
	if page.Status != "sign" || page.Error != "" {
		s.t.Fatalf("the page was not sent to the signing page: %+v", page)
	}
	signThrough(s.t, p, page.Credential, page, func(signed passkeySigned) []byte {
		status, body := s.post("/identity/passkey/signed", signed)
		if status != "200" {
			s.t.Fatalf("the passkey's signature was answered %s %s", status, body)
		}
		return body
	}, out)
}

// A hosted page lists the user's machines and removes another of them with the passkey: the machine
// builds the notice, the page sends the user to the signing page with it, and the signature it brings
// back in its session makes the removal (D-220).
func TestAHostedPageRemovesAnotherMachineWithThePasskey(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	s := signedInPage(t, a, p)

	status, body := s.get("/identity/state")
	var st hostedMachinesState
	if status != "200" || json.Unmarshal(body, &st) != nil {
		t.Fatalf("the page asked for the user's machines and got %s %s", status, body)
	}
	listed := map[string]machineView{}
	for _, m := range st.Machines {
		listed[m.Machine] = m
	}
	if !listed[a.d.id.PeerID].Self || !listed[a.d.id.PeerID].Default || listed[b.d.id.PeerID].Name != "desk" || st.User != a.d.id.User {
		t.Fatalf("the page lists the user's machines as %+v", st)
	}

	var prop removeProposeResponse
	s.postOK("/machines/remove/propose", removeRequest{Machine: b.d.id.PeerID, Answer: removeWiped}, &prop)
	if prop.Error != "" || prop.Name != "desk" || prop.AsksNextDefault {
		t.Fatalf("the page's proposal for removing the other machine is %+v", prop)
	}
	var page passkeyPage
	s.postOK("/machines/remove", removeRequest{Machine: b.d.id.PeerID, Answer: removeWiped}, &page)
	if rec, _ := page.Record.(map[string]any); rec["machine"] != b.d.id.PeerID || page.Credential != a.d.id.Passkey {
		t.Fatalf("the page was sent to sign %+v", page)
	}
	var done identityResult
	s.signOnPage(p, page, &done)
	if done.Status != "removed" {
		t.Fatalf("the removal ended with %+v", done)
	}
	if !a.d.members.UserState(a.d.id.User, nil).Machines[b.d.id.PeerID].Removed {
		t.Fatal("the hosted page's machine does not hold the other machine removed")
	}
	status, body = s.get("/identity/state")
	if status != "200" || strings.Contains(string(body), b.d.id.PeerID) {
		t.Errorf("after the removal the page lists %s %s", status, body)
	}
}

// A hosted page that removes its own machine offers no choice of where that machine's turns stop
// counting, though the machine wrote in a room, and its notice says nobody other than the user
// could still use it and names, in that room, the last of the machine's own turns, whatever cutoff
// the page was sent, as on the page that removes the machine serving it (D-220; D-444, each machine
// of the user that finds no cutoff following from a removal notice in a room whose structure it
// holds posts one).
func TestAHostedPageRemovingItsOwnMachineOffersNoChoiceOfCutoffs(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	room := foundAndSay(t, a, "a turn the hosted machine wrote")
	a.use(t)
	if store, err := a.d.storeFor(room.RoomID); err != nil {
		t.Fatal(err)
	} else if signed, err := store.signedIn(room.RoomID, a.d.id.PeerID); err != nil || !signed {
		t.Fatalf("the machine wrote nothing in its room: %v", err)
	}
	own := lastHeld(t, a, room, a.d.id.PeerID)
	s := signedInPage(t, a, p)

	var prop removeProposeResponse
	s.postOK("/machines/remove/propose", removeRequest{Machine: a.d.id.PeerID, Answer: removeOthersCanUse}, &prop)
	if prop.Error != "" || len(prop.Rooms) != 0 {
		t.Fatalf("removing the page's own machine proposed %+v", prop)
	}
	// The page's machine is the default, so the page asks for the next one first (D-443).
	if !prop.AsksNextDefault || len(prop.NextDefaults) != 1 || prop.NextDefaults[0].Machine != b.d.id.PeerID {
		t.Fatalf("removing the default proposed no next default: %+v", prop)
	}
	var page passkeyPage
	s.postOK("/machines/remove", removeRequest{Machine: a.d.id.PeerID, Answer: removeOthersCanUse,
		Cutoffs: map[string]int64{room.RoomID: 0}, NextDefault: b.d.id.PeerID}, &page)
	var done identityResult
	s.signOnPage(p, page, &done)
	if done.Status != "removed" {
		t.Fatalf("the removal ended with %+v", done)
	}
	var notice Removal
	for _, r := range a.d.members.UserState(a.d.id.User, nil).Removals {
		notice = r
	}
	if notice.Machine != a.d.id.PeerID || notice.OthersCanUse {
		t.Errorf("the page's removal of its own machine says %+v", notice)
	}
	if named, ok := notice.NamedCutoff(room.RoomID); !ok || named != own {
		t.Errorf("the notice names %d, %v in the room, not the machine's own last turn %d", named, ok, own)
	}
}

// A session that has not signed in reaches none of the machines routes: one that opens with a
// request, one whose page key the machine never admitted, and one that only asked for a challenge
// or for the custody record are refused or ended, and no machine is removed (D-345).
func TestAHostedPageThatIsNotSignedInCannotRemoveAMachine(t *testing.T) {
	a, b, _ := twoPasskeyMachines(t)
	body, _ := json.Marshal(removeRequest{Machine: b.d.id.PeerID, Answer: removeWiped})
	request := fmt.Sprintf("POST /machines/remove %d\n%s", len(body), body)
	for _, first := range []string{"request", "key", "challenge", "custody"} {
		s := openPipeSession(t, a)
		var status string
		switch first {
		case "request":
			status, _ = s.send([]byte(request))
		case "key":
			k := newPageKey(t)
			status, _ = s.get("key " + k.public() + " " + k.proof(t, s.hash))
		default:
			s.get(first)
			status, _ = s.send([]byte(request))
		}
		if first == "request" || first == "key" {
			if status != "401" {
				t.Errorf("a session that opened with %s was answered %s", first, status)
			}
			status, _ = s.send([]byte(request))
		}
		if status != "closed" {
			t.Errorf("after opening with %s, a removal was answered %s", first, status)
		}
	}
	if a.d.members.UserState(a.d.id.User, nil).Machines[b.d.id.PeerID].Removed {
		t.Fatal("a session that never signed in removed a machine")
	}
	a.d.flows.mu.Lock()
	waiting := len(a.d.flows.passkey)
	a.d.flows.mu.Unlock()
	if waiting != 0 {
		t.Errorf("a session that never signed in left %d records waiting for the passkey", waiting)
	}
}

// A hosted page renames another of the user's machines: the passkey signs the new custody record on
// the signing page, the renamed machine signs and takes it, and the page lists the new name (D-231;
// D-447, a machine renamed from another machine's page signs its new custody record at that machine's
// signed request).
func TestAHostedPageRenamesAMachine(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	a.d.exchangeSelfLists()
	s := signedInPage(t, a, p)

	var page passkeyPage
	s.postOK("/machines/rename", renameRequest{Machine: b.d.id.PeerID, Name: "studio"}, &page)
	var done identityResult
	s.signOnPage(p, page, &done)
	if done.Status != "renamed" {
		t.Fatalf("the rename ended with %+v", done)
	}
	if c := b.d.id.Chain.Custody; c == nil || c.Name != "studio" || b.d.id.MachineID != "studio" {
		t.Fatalf("the renamed machine carries %+v", b.d.id.Chain.Custody)
	}
	var st hostedMachinesState
	status, body := s.get("/identity/state")
	if status != "200" || json.Unmarshal(body, &st) != nil {
		t.Fatalf("the page asked for the user's machines and got %s %s", status, body)
	}
	for _, m := range st.Machines {
		if m.Machine == b.d.id.PeerID && m.Name != "studio" {
			t.Errorf("the page lists the renamed machine as %q", m.Name)
		}
	}
}

// A hosted page makes another of the user's machines the default, which the page's machine records
// as a designation in the user's lists (D-443).
func TestAHostedPageMakesAnotherMachineTheDefault(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	s := signedInPage(t, a, p)
	if got := a.d.members.defaultMachine(a.d.id.User); got != a.d.id.PeerID {
		t.Fatalf("the first machine is not the default: %s", got)
	}
	var res identityResult
	s.postOK("/machines/default", designateRequest{Machine: b.d.id.PeerID}, &res)
	if res.Status != "designated" || res.Error != "" {
		t.Fatalf("making the other machine the default was answered %+v", res)
	}
	if got := a.d.members.defaultMachine(a.d.id.User); got != b.d.id.PeerID {
		t.Fatalf("the default is %s, not the machine the page chose", got)
	}
	var st hostedMachinesState
	status, body := s.get("/identity/state")
	if status != "200" || json.Unmarshal(body, &st) != nil {
		t.Fatalf("the page asked for the user's machines and got %s %s", status, body)
	}
	for _, m := range st.Machines {
		if m.Default != (m.Machine == b.d.id.PeerID) {
			t.Errorf("the page lists %s with the default mark %v", m.Name, m.Default)
		}
	}
}
