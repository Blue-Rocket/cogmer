package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Removal and what the user sees: removing a machine from the page with the passkey (D-220, a
// removal is a notice, and each room's cutoff is an event the user's machines post), and what the
// view, the export, injection and the room status say of removed and expelled turns (D-232, a
// user's own turn from another session is injected as a turn of theirs; D-233, every turn carries
// the name of the machine it came from; D-194, a colleague this machine cannot reach is named; D-241,
// an expelled user is told).

// promptOn submits a prompt on a machine as the hook does and returns what the session is given.
func promptOn(t *testing.T, m *machine, session, promptID, text string) string {
	t.Helper()
	m.use(t)
	body, _ := json.Marshal(promptReq{SessionID: session, PromptID: promptID, Prompt: text})
	r := httptest.NewRequest(http.MethodPost, "/hook/prompt", bytes.NewReader(body))
	r.Header.Set(localGuardHeader, localGuardValue)
	proveTestRequest(r)
	w := httptest.NewRecorder()
	m.d.LocalRoutes().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("prompt: %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Context string `json:"context"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Context
}

// pageAndExport is what the room view and the export show of a room on a machine.
func pageAndExport(t *testing.T, m *machine, room Room) (uiState, string) {
	t.Helper()
	m.use(t)
	st, err := m.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	m.d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/export?room="+room.RoomName, nil))
	return st, rec.Body.String()
}

func shownTurn(st uiState, text string) *uiEvent {
	for i := range st.Events {
		if st.Events[i].Content == text {
			return &st.Events[i]
		}
	}
	return nil
}

// sharedWith is a room founded on a and joined by name on b, with b holding the room.
func sharedWith(t *testing.T, a, b *machine, say string) Room {
	t.Helper()
	room := foundAndSay(t, a, say)
	a.d.exchangeSelfLists()
	joinByName(t, b, room.RoomName, "b-session")
	b.use(t)
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	keepAddresses(t, a, b)
	return room
}

func pullOn(t *testing.T, m *machine, from string) {
	t.Helper()
	m.use(t)
	if _, err := m.d.pullFrom(from); err != nil {
		t.Fatal(err)
	}
}

// keepAddresses records each machine's own address on the others. A signed request
// carries the address the process advertises, which every daemon in one test process
// shares, so a pull leaves the machine it reached holding that one for the puller.
func keepAddresses(t *testing.T, ms ...*machine) {
	t.Helper()
	for _, m := range ms {
		for _, o := range ms {
			if o == m || o.d.id.User != m.d.id.User {
				continue
			}
			if err := m.d.members.SetMachineEndpoint(o.d.id.PeerID, o.d.id.User, o.addr); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// removeOn has m's page remove machine with the user's passkey p, answering whether someone
// other than the user could still use it with answer, and gives what the page is told once the
// passkey has signed the notice (D-220, a removal is a notice, and each room's cutoff is an event
// the user's machines post).
func removeOn(t *testing.T, m *machine, p *softPasskey, machine, answer string) identityResult {
	t.Helper()
	var page passkeyPage
	m.local(t, "/machines/remove", removeRequest{Machine: machine, Answer: answer}, &page)
	if page.Status != "sign" || page.Error != "" {
		t.Fatalf("the page was not sent to the signing page to remove the machine: %+v", page)
	}
	var res identityResult
	m.localSign(t, p, page.Credential, page, &res)
	return res
}

// A removal is the passkey's notice, which is pushed to a colleague, who from then on stores the
// removed machine's turns and counts none of them until the room's cutoff arrives, and then refuses
// those past it (D-220; D-221, an event whose removal notices the receiver lacks is withheld from
// the assistant until fetched; D-225, a machine sends each removal to every colleague until each
// acknowledges).
func TestARemovalIsPushedAndAColleagueHoldsTheRemovedMachinesTurnsUntilTheRoomsCutoff(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	room := foundAndSay(t, a, "FROM THE LAPTOP")
	a.d.exchangeSelfLists()
	ben := newTestUser(t)
	bp := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	user := a.d.id.User
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {bp.d.members, user}, {b.d.members, ben.id}} {
		if err := pair.m.Allow(pair.peer, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	a.use(t)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	joinByName(t, b, room.RoomName, "b-session")
	pullOn(t, b, a.addr)
	say1(t, b, room, "B WITHIN")
	say1(t, b, room, "B PAST")
	pullOn(t, a, b.addr)
	// The colleague holds the turn within, and a's own store holds both.
	a.use(t)
	store, _ := a.d.storeFor(room.RoomID)
	evs, _ := store.ListRoom(room.RoomID)
	var past *Event
	for i := range evs {
		if evs[i].Content == "B PAST" {
			past = &evs[i]
		}
	}
	if past == nil {
		t.Fatal("the laptop does not hold the desk's later turn")
	}
	if _, err := bp.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	keepAddresses(t, a, b)
	if !has(t, bp, room.RoomID, "B WITHIN") {
		t.Fatal("the colleague did not receive the desk's turn")
	}
	judge := func() error {
		ev := *past
		bp.d.mu.Lock()
		defer bp.d.mu.Unlock()
		return bp.d.judgeEvent(&ev)
	}
	if err := judge(); err != nil {
		t.Fatalf("before the removal the colleague does not count the later turn: %v", err)
	}

	// The page refuses a removal of another machine that does not say whether someone else could
	// use it, and signs nothing until the passkey does.
	var refused passkeyPage
	a.local(t, "/machines/remove", removeRequest{Machine: b.d.id.PeerID}, &refused)
	if refused.Error == "" {
		t.Fatalf("a removal with no answer was sent to the signing page: %+v", refused)
	}
	if st := a.d.members.UserState(user, nil); st.Machines[b.d.id.PeerID].Removed {
		t.Fatal("the machine was removed before the passkey signed")
	}
	if res := removeOn(t, a, p, b.d.id.PeerID, removeOthersCanUse); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	var notice Removal
	for _, r := range a.d.members.UserState(user, nil).Removals {
		notice = r
	}
	if notice.Machine != b.d.id.PeerID || !notice.OthersCanUse || notice.Retires() {
		t.Fatalf("the notice kept says %+v", notice)
	}
	if err := a.d.members.SetMachineEndpoint(bp.d.id.PeerID, ben.id, bp.addr); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.StoreChain(*bp.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	// The removal's own push runs in the background and may reach the colleague or fail before its
	// address is known, so the test waits for it, makes anything unacknowledged due, pushes again,
	// and asks the colleague whether it holds the removal.
	a.d.background.Wait()
	if err := a.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	a.d.pushIdentityRecords(time.Now())
	if !bp.d.members.UserState(user, nil).Machines[b.d.id.PeerID].Removed {
		t.Fatal("the colleague does not hold the removal")
	}
	if err := judge(); err != nil {
		t.Errorf("before the room's cutoff arrived the colleague does not store the later turn: %v", err)
	}
	st := bp.d.members.UserState(user, nil)
	if st.Counts(b.d.id.PeerID, b.d.id.PeerID, room.RoomID, 1) {
		t.Error("the colleague counts a removed machine's turn with no cutoff in the room")
	}
	// The removing machine posted the room's cutoff, none of the machine's turns, since someone
	// else could still use it, and the colleague takes it with the room's events.
	if _, err := bp.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if err := judge(); !errors.Is(err, errNotCounting) {
		t.Errorf("after the room's cutoff arrived the colleague judges the later turn %v", err)
	}
}

// removedWithChangesToTheList is a room founded on a, with the colleague ben's machine bp let in
// by a and the user's other machine b joined, where b, before a removes it from its page with the
// answer given, lets eve in and revokes ben, as whoever held b's key could. Every machine holds the
// changes before the removal, and a's notice and cutoff then reach the colleague.
func removedWithChangesToTheList(t *testing.T, answer string) (a, b *machine, bp *offlinePeer, room Room, ben, eve string) {
	t.Helper()
	a, b, p := twoPasskeyMachines(t)
	room = foundAndSay(t, a, "FROM THE LAPTOP")
	a.d.exchangeSelfLists()
	benUser, eveUser := newTestUser(t), newTestUser(t)
	ben, eve = benUser.id, eveUser.id
	bp = newUserPeer(t, room.RoomID, room.RoomName, benUser.machine(t, "desktop"))
	user := a.d.id.User
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben}, {bp.d.members, user}, {b.d.members, ben}, {b.d.members, eve}} {
		if err := pair.m.Allow(pair.peer, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	a.use(t)
	if err := a.d.InviteUser(room.RoomID, ben); err != nil {
		t.Fatal(err)
	}
	joinByName(t, b, room.RoomName, "b-session")
	pullOn(t, b, a.addr)
	say1(t, b, room, "FROM THE DESK")
	b.use(t)
	if err := b.d.InviteUser(room.RoomID, eve); err != nil {
		t.Fatal(err)
	}
	pullOn(t, a, b.addr)
	if _, err := bp.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	b.use(t)
	if err := b.d.RevokeUser(room.RoomID, ben); err != nil {
		t.Fatal(err)
	}
	pullOn(t, a, b.addr)
	keepAddresses(t, a, b)
	if g := a.d.guestList(room.RoomID); g == nil || !g.Admitted[eve] || g.Admitted[ben] {
		t.Fatalf("before the removal the user's machine does not hold the desk's changes: %+v", g)
	}
	if g := bp.d.guestList(room.RoomID); g == nil || !g.Admitted[eve] {
		t.Fatalf("before the removal the colleague does not let eve in: %+v", g)
	}

	if res := removeOn(t, a, p, b.d.id.PeerID, answer); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	if err := a.d.members.SetMachineEndpoint(bp.d.id.PeerID, ben, bp.addr); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.StoreChain(*bp.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	if err := a.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	a.d.pushIdentityRecords(time.Now())
	a.use(t)
	a.d.postCutoffs()
	if _, err := bp.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	return a, b, bp, room, ben, eve
}

// A change to a room's guest list that a removed machine signed past its cutoff in the room counts
// for nobody once the cutoff is held, as its turns do not, on the user's machines and the
// colleague's alike, though every machine stored the change before the removal: the stranger it let
// in is out, and the colleague it revoked is back (D-220, a removal is a notice, and each room's
// cutoff is an event the user's machines post).
func TestAGuestListChangeARemovedMachineSignedPastItsCutoffCountsForNobody(t *testing.T) {
	a, _, bp, room, ben, eve := removedWithChangesToTheList(t, removeOthersCanUse)
	for name, g := range map[string]*GuestList{"the user's machine": a.d.guestList(room.RoomID), "the colleague": bp.d.guestList(room.RoomID)} {
		if g == nil {
			t.Fatalf("%s holds no guest list", name)
		}
		if g.Admitted[eve] {
			t.Errorf("%s lets in the stranger the removed machine invited past its cutoff", name)
		}
		if !g.Admitted[ben] {
			t.Errorf("%s keeps out the colleague the removed machine revoked past its cutoff", name)
		}
		if !g.Admitted[a.d.id.User] {
			t.Errorf("%s keeps out the user whose machine founded the room", name)
		}
	}
	// A restart computes the list again from the room's events and the cutoffs they hold.
	a.use(t)
	if err := a.d.members.CacheGuestList(&GuestList{Room: room.RoomID, Admitted: map[string]bool{eve: true}}); err != nil {
		t.Fatal(err)
	}
	delete(a.d.stores, room.RoomID)
	if _, err := a.d.storeFor(room.RoomID); err != nil {
		t.Fatal(err)
	}
	if g := a.d.guestList(room.RoomID); g == nil || g.Admitted[eve] || !g.Admitted[ben] {
		t.Errorf("a store opened again computes the list from the changes past the cutoff: %+v", g)
	}
}

// A change to a room's guest list that a removed machine signed at or before its cutoff keeps
// counting: a machine the user says is in their hands keeps every change the user's machines held
// (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
func TestAGuestListChangeARemovedMachineSignedWithinItsCutoffKeepsCounting(t *testing.T) {
	a, _, bp, room, ben, eve := removedWithChangesToTheList(t, removeHeld)
	for name, g := range map[string]*GuestList{"the user's machine": a.d.guestList(room.RoomID), "the colleague": bp.d.guestList(room.RoomID)} {
		if g == nil || !g.Admitted[eve] {
			t.Errorf("%s drops the invitation the removed machine made within its cutoff: %+v", name, g)
		}
		if g != nil && name == "the user's machine" && g.Admitted[ben] {
			t.Errorf("%s drops the revocation the removed machine made within its cutoff", name)
		}
	}
}

// withoutCustody has m sign from now on with a chain that carries no custody record, as a machine
// given a new key does while it waits for its user's passkey (D-419, a machine given a new key after
// a restore waits for its user's passkey to sign where it runs), and gives its chain with the record.
func withoutCustody(t *testing.T, m *machine) Chain {
	t.Helper()
	full := *m.d.id.Chain
	bare := full
	bare.Custody = nil
	m.d.id.Chain = &bare
	return full
}

// forgetCustody deletes every custody record of key that m holds, as losing membership.db does.
func forgetCustody(t *testing.T, m *machine, key string) {
	t.Helper()
	if _, err := m.d.members.db.Exec(`DELETE FROM identity_records WHERE kind = ? AND body LIKE ?`, RecordCustody, "%"+key+"%"); err != nil {
		t.Fatal(err)
	}
}

// A turn of a machine no custody record held here certifies is in no view, export or hook output,
// and returns once the record arrives (D-445, a machine's certificate is the custody record its
// user's passkey signs, and a user has no shared key).
func TestATurnOfAMachineNoRecordCertifiesAppearsNowhereAndReturnsWithTheRecord(t *testing.T) {
	a, b, _ := twoPasskeyMachines(t)
	room := sharedWith(t, a, b, "FROM THE LAPTOP")
	full := withoutCustody(t, b)
	say1(t, b, room, "FROM THE DESK")
	pullOn(t, a, b.addr)
	if err := a.d.members.BindSession("a-session", room.RoomID); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	forgetCustody(t, a, b.d.id.PeerID)
	st, export := pageAndExport(t, a, room)
	if shownTurn(st, "FROM THE DESK") != nil || strings.Contains(export, "FROM THE DESK") {
		t.Error("the turn of a machine no record certifies is in the view or the export")
	}
	if !strings.Contains(export, "FROM THE LAPTOP") {
		t.Fatalf("the export lost the laptop's turn: %s", export)
	}
	if got := promptOn(t, a, "a-session", "p1", "hello"); strings.Contains(got, "FROM THE DESK") {
		t.Errorf("the turn of a machine no record certifies was given to a session: %s", got)
	}

	a.use(t)
	if err := a.d.members.StoreChain(full); err != nil {
		t.Fatal(err)
	}
	st, export = pageAndExport(t, a, room)
	if shownTurn(st, "FROM THE DESK") == nil || !strings.Contains(export, "FROM THE DESK") {
		t.Error("the turn did not return once the machine's custody record arrived")
	}
	if got := promptOn(t, a, "a-session", "p2", "again"); !strings.Contains(got, "FROM THE DESK") {
		t.Errorf("the returned turn was not given to the session: %s", got)
	}
}

// A removed machine's turn stored before the removal of a machine someone else could still use is
// past the room's cutoff, which marks none of its turns as counting, so it is shown marked, left out
// of the export's count, and never given to a session (D-220).
func TestARemovedMachinesTurnNeverReachesAHookAndIsMarkedInTheView(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	room := sharedWith(t, a, b, "FROM THE LAPTOP")
	say1(t, b, room, "DESK WITHIN")
	say1(t, b, room, "DESK PAST")
	pullOn(t, a, b.addr)
	if err := a.d.members.BindSession("a-session", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if res := removeOn(t, a, p, b.d.id.PeerID, removeOthersCanUse); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}

	got := promptOn(t, a, "a-session", "p1", "hello")
	if strings.Contains(got, "DESK PAST") || strings.Contains(got, "DESK WITHIN") {
		t.Errorf("the session was given: %s", got)
	}
	st, export := pageAndExport(t, a, room)
	for _, text := range []string{"DESK WITHIN", "DESK PAST"} {
		if turn := shownTurn(st, text); turn == nil || turn.Marked != "from a removed machine" || turn.NotInSession {
			t.Errorf("the removed machine's turn %q is shown as %+v", text, turn)
		}
	}
	// Four count: the founding, the laptop's turn, the cutoff and the prompt.
	if !strings.Contains(export, "from a removed machine; it does not count") || !strings.Contains(export, "4 turns.") {
		t.Errorf("the export does not mark the turn or counts it:\n%s", export)
	}
}

// The injected block carries the machine's name as a field of its own marked as the
// user's claim, and this user's own turn from another machine under the label "you",
// with the field this machine sets (D-233, D-232, D-149).
func TestTheInjectedBlockCarriesTheMachineNameAsItsOwnFieldAndAnOwnTurnUnderYou(t *testing.T) {
	a, b, _ := twoPasskeyMachines(t)
	room := sharedWith(t, a, b, "FROM THE LAPTOP")
	say1(t, b, room, "MY OWN FROM THE DESK")
	pullOn(t, a, b.addr)
	if err := a.d.members.BindSession("a-session", room.RoomID); err != nil {
		t.Fatal(err)
	}
	got := promptOn(t, a, "a-session", "p1", "hello")
	for _, want := range []string{"your own user's words from another session", "not addressed to this session", `"machine" names the machine`} {
		if !strings.Contains(got, want) {
			t.Errorf("the framing lacks %q", want)
		}
	}
	start, end := strings.Index(got, `{"turns"`), strings.LastIndex(got, "}\n</team-conversation")
	if start < 0 || end < start {
		t.Fatalf("no turns in %s", got)
	}
	var block struct {
		Turns []map[string]any `json:"turns"`
	}
	if err := json.Unmarshal([]byte(got[start:end+1]), &block); err != nil {
		t.Fatal(err)
	}
	var own map[string]any
	for _, tu := range block.Turns {
		if tu["text"] == "MY OWN FROM THE DESK" {
			own = tu
		}
	}
	if own == nil {
		t.Fatalf("the own turn from the desk was not given: %s", got)
	}
	m, _ := own["machine"].(map[string]any)
	if own["label"] != "you" || own["yourUser"] != true || m["name"] != "desk" || m["assertedByUser"] != true {
		t.Errorf("the own turn is %v", own)
	}
	if s, _ := own["speaker"].(string); strings.Contains(s, "desk") {
		t.Errorf("the machine's name is joined to the speaker: %q", s)
	}
	// A colleague's turn is not the user's own.
	block2 := FormatTeamContext([]Event{{PeerID: testUserID(t), EventType: EventUserPrompt, Content: "theirs", MachineID: "studio"}},
		receivingFacts{m: a.d.members, self: a.d.id.Peer()})
	if strings.Contains(block2, `"yourUser":true`) || !strings.Contains(block2, `"machine":{"name":"studio","assertedByUser":true}`) {
		t.Errorf("a colleague's turn is injected as %s", block2)
	}
	// In the view the turn is the user's own, carries its machine, and is marked as not yet
	// given to a session while none here holds it (D-198, D-204).
	st, _ := pageAndExport(t, a, room)
	if e := shownTurn(st, "MY OWN FROM THE DESK"); e == nil || !e.Mine || e.Machine != "desk" {
		t.Errorf("the view shows the own turn as %+v", e)
	}
	if e := shownTurn(st, "FROM THE LAPTOP"); e == nil || !e.Mine || e.NotInSession {
		t.Errorf("the view shows this machine's own turn as %+v", e)
	}
}

// One colleague with two machines in the room is one line, reachable while either can
// be reached, and unreachable only when neither can; the user's own machine that joined
// the room is listed by name, unreachable as it is. A second room without the colleague
// shows no line for them (D-194).
func TestAColleagueWithOneReachableMachineOfTwoIsOneReachableLine(t *testing.T) {
	a, b := twoMachines(t)
	room := sharedWith(t, a, b, "FIRST")
	other := foundAndSay(t, a, "SECOND")
	ben := newTestUser(t)
	k1, k2 := ben.machine(t, "desktop").PeerID, ben.machine(t, "laptop").PeerID
	m := a.d.members
	if err := m.Allow(ben.id, "ben"); err != nil {
		t.Fatal(err)
	}
	for k, addr := range map[string]string{k1: "tc://ben-one", k2: "tc://ben-two"} {
		if err := m.SetMachineEndpoint(k, ben.id, addr); err != nil {
			t.Fatal(err)
		}
		if err := m.RecordRoomMachine(room.RoomID, k, ben.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.RecordRoomMachine(room.RoomID, b.d.id.PeerID, a.d.id.User); err != nil {
		t.Fatal(err)
	}
	if err := m.CacheGuestList(&GuestList{Room: room.RoomID, Admitted: map[string]bool{a.d.id.User: true, ben.id: true}}); err != nil {
		t.Fatal(err)
	}
	set := func(addr string, online bool) {
		a.d.peerMu.Lock()
		defer a.d.peerMu.Unlock()
		st := a.d.peerStateLocked(addr)
		if online {
			st.lastSeen, st.downSince = time.Now(), time.Time{}
		} else {
			st.lastSeen, st.downSince, st.lastErr = time.Time{}, time.Now().Add(-time.Hour), "context deadline exceeded"
		}
	}
	set("tc://ben-one", true)
	set("tc://ben-two", false)
	set(b.addr, false)
	keepAddresses(t, a, b)

	lines := func(roomID string) (ben []uiPeer, own []uiPeer) {
		rec := httptest.NewRecorder()
		a.d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/peers?room="+roomID, nil))
		var body struct {
			Peers []uiPeer `json:"peers"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for _, p := range body.Peers {
			switch {
			case p.Own:
				own = append(own, p)
			case p.PeerID != "":
				ben = append(ben, p)
			}
		}
		return ben, own
	}
	colleague, own := lines(room.RoomID)
	if len(colleague) != 1 || !colleague[0].Online || colleague[0].Machines != 2 || colleague[0].Name != "ben" {
		t.Fatalf("the colleague's lines are %+v", colleague)
	}
	if len(own) != 1 || own[0].Name != "desk" || own[0].Online || own[0].Trying == "" {
		t.Fatalf("the user's own machines are %+v", own)
	}
	rows := []guestRow{{Name: "you", ID: a.d.id.User, Self: true}, {Name: "ben", ID: ben.id}}
	var out bytes.Buffer
	renderGuests(&out, room.RoomName, rows, append(colleague, own...), nil, true)
	text := out.String()
	if strings.Count(text, "reachable") < 1 || strings.Contains(text, "    NOT REACHABLE") || !strings.Contains(text, "your machine desk: NOT REACHABLE") {
		t.Errorf("the room status reads:\n%s", text)
	}

	set("tc://ben-one", false)
	colleague, _ = lines(room.RoomID)
	if len(colleague) != 1 || colleague[0].Online || colleague[0].Trying == "" {
		t.Errorf("with neither machine reachable the colleague is %+v", colleague)
	}
	if colleague, own := lines(other.RoomID); len(colleague) != 0 || len(own) != 0 {
		t.Errorf("the second room shows %+v and %+v", colleague, own)
	}
	// self-status lists every machine of the user, the unreachable one among them.
	views := a.d.machineViews()
	if len(views) != 2 || views[1].Name != "desk" || views[1].Reach != "not reachable" {
		t.Errorf("self-status's machines are %+v", views)
	}
}

// expelledSetup is a user on a page-made machine invited to two rooms by a colleague,
// with a session in each, and revoked from the first.
func expelledSetup(t *testing.T) (a *machine, ben *offlinePeer, first, second Room) {
	t.Helper()
	bu := newTestUser(t)
	ben, rooms := newFounder(t, bu.machine(t, "desktop"), bu, 2)
	first, second = rooms[0], rooms[1]
	a = newMachine(t)
	user := makePasskeyUser(t, a, newSoftPasskey(t))
	if err := ben.d.members.Allow(user, ""); err != nil {
		t.Fatal(err)
	}
	if err := ben.d.members.MarkVerified(user); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.Allow(bu.id, "ben"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.MarkVerified(bu.id); err != nil {
		t.Fatal(err)
	}
	for i, r := range rooms {
		if err := ben.d.InviteUser(r.RoomID, user); err != nil {
			t.Fatal(err)
		}
		if err := a.d.members.RecordRoom(r.RoomID, r.RoomName, false); err != nil {
			t.Fatal(err)
		}
		if err := a.d.members.BindSession([]string{"in-first", "in-second"}[i], r.RoomID); err != nil {
			t.Fatal(err)
		}
	}
	pullOn(t, a, ben.addr)
	if err := ben.d.RevokeUser(first.RoomID, user); err != nil {
		t.Fatal(err)
	}
	pullOn(t, a, ben.addr)
	return a, ben, first, second
}

// A session in a room its user was removed from is told so at its next prompt, once,
// with who removed the user and that a new session can join another room; its turns go
// on being captured, the page and the room status mark the room, and a session in the
// user's other room is told nothing (D-241).
func TestAnExpelledSessionsNextPromptCarriesTheNoticeOnceAndItsTurnsAreStillCaptured(t *testing.T) {
	a, _, first, second := expelledSetup(t)

	got := promptOn(t, a, "in-first", "p1", "STILL HERE ONE")
	for _, want := range []string{`You were removed from this room by "ben"`, "This session cannot join another room; a new session can",
		"What you write in this room from now on is held on this machine until a colleague in it lets you back in, and then reaches the room without being sent again"} {
		if !strings.Contains(got, want) {
			t.Errorf("the first prompt lacks %q: %s", want, got)
		}
	}
	// The removal is said in plain words: which of the user's turns stay, by when they were written,
	// and never by a machine's sequence.
	if !strings.Contains(got, "stays in the room.") && !strings.Contains(got, "None of what you wrote counts in the room.") &&
		!strings.Contains(got, "You wrote nothing in the room before you were removed.") || strings.Contains(got, "after its turn") {
		t.Errorf("the notice does not say in plain words which turns stay: %s", got)
	}
	if again := promptOn(t, a, "in-first", "p2", "STILL HERE TWO"); strings.Contains(again, "removed from this room") {
		t.Errorf("the notice was given twice: %s", again)
	}
	if other := promptOn(t, a, "in-second", "q1", "IN THE OTHER ROOM"); strings.Contains(other, "removed") {
		t.Errorf("a session in the other room was told: %s", other)
	}
	st, _ := pageAndExport(t, a, first)
	for _, say := range []string{"STILL HERE ONE", "STILL HERE TWO"} {
		if shownTurn(st, say) == nil {
			t.Errorf("the expelled session's turn %q was not captured", say)
		}
	}
	if st.Removed == nil || !st.Removed.Expelled || len(st.Removed.By) != 1 || st.Removed.By[0] != "ben" || st.Removed.Resuming {
		t.Errorf("the page marks the room as %+v", st.Removed)
	}
	// The removed user's sessions share nothing with the room, so the page offers none a way to pause.
	if len(st.OwnSessions) != 0 {
		t.Errorf("the page offers the removed user's sessions a way to pause sharing: %+v", st.OwnSessions)
	}
	if st2, _ := pageAndExport(t, a, second); st2.Removed != nil {
		t.Errorf("the page marks the other room as %+v", st2.Removed)
	}
	// The guest list shows who revoked whom.
	var me *uiGuest
	for i := range st.Guests {
		if st.Guests[i].Self {
			me = &st.Guests[i]
		}
	}
	if me == nil || me.State != "removed" || len(me.RevokedBy) != 1 || me.RevokedBy[0] != "ben" {
		t.Errorf("the guest list shows the user as %+v", me)
	}

	// The room status says it too, and while a guest's offer is pending, that the room is
	// coming back.
	s, ok := localRemoval(a.d.members, a.d.id, first)
	var out bytes.Buffer
	renderRemoval(&out, s, ok, false)
	if !strings.Contains(out.String(), "YOU WERE REMOVED FROM THIS ROOM") || !strings.Contains(out.String(), "ben") {
		t.Errorf("the room status says:\n%s", out.String())
	}
	// Wherever the user learns of the removal, they are told that what they write in the room from
	// now on is held on this machine until they are let back in, and then reaches the room.
	if !strings.Contains(got, stayOnMachine) || !strings.Contains(out.String(), stayOnMachine) {
		t.Errorf("the prompt or the room status does not say what happens to what the user writes now:\n%s\n%s", got, out.String())
	}
	// The two turns written after the removal are counted, and an invitation back says that
	// accepting shares them, with their number.
	if st.Removed.Held.Messages != 2 {
		t.Errorf("the page counts %+v written while removed, not 2 messages", st.Removed.Held)
	}
	stand := a.d.standingIn(first.RoomID, "")
	if !stand.Removed || stand.Held.Messages != 2 {
		t.Fatalf("the user's standing in the room reads %+v", stand)
	}
	if notes := strings.Join(removedNotes(stand, first.RoomName, "ben"), " "); !strings.Contains(notes, "Accepting also shares with "+first.RoomName+" the "+stand.Held.words()+" you wrote there while removed") {
		t.Errorf("an invitation back says: %s", notes)
	}
	if notes := strings.Join(removedNotes(roomStanding{Removed: true}, first.RoomName, "ben"), " "); strings.Contains(notes, "shares") {
		t.Errorf("an invitation back to a user who wrote nothing while removed says: %s", notes)
	}
	// The sessions still in the room share again once the user is let back in, with no join, and the
	// invitation back says so rather than leaving the user to bring a session in (D-241).
	if in := len(a.d.members.SessionIDsInRoom(first.RoomID)); in == 0 || stand.Sessions != in {
		t.Errorf("the standing counts %d sessions still in the room, where %d are", stand.Sessions, in)
	}
	if notes := strings.Join(removedNotes(roomStanding{Removed: true, Sessions: 1}, first.RoomName, "ben"), " "); !strings.Contains(notes, "Your session still in "+first.RoomName+" shares with it again once ben lets you back in, with no need to join.") {
		t.Errorf("an invitation back to a user whose session stayed in the room says: %s", notes)
	}
	if err := a.d.members.RecordResumption(first.RoomID, "x", nil); err != nil {
		t.Fatal(err)
	}
	if st, _ := pageAndExport(t, a, first); st.Removed == nil || !st.Removed.Resuming || st.Removed.Held.Messages != 2 {
		t.Errorf("with an offer pending the page says %+v", st.Removed)
	}
	s, ok = localRemoval(a.d.members, a.d.id, first)
	out.Reset()
	renderRemoval(&out, s, ok, false)
	if !strings.Contains(out.String(), "The "+s.Held.words()+" you wrote here while removed then reach the room.") || !strings.HasPrefix(s.Held.words(), "2 messages") {
		t.Errorf("with an offer pending the room status says:\n%s", out.String())
	}
	out.Reset()
	renderRemoval(&out, removalSummary{}, false, true)
	if !strings.Contains(out.String(), "refusing this machine, which usually means you were removed") {
		t.Errorf("a refused machine's room status says:\n%s", out.String())
	}
}

// A revoked guest's turn stored before a revocation with an earlier cutoff reached this
// machine is shown marked as from a colleague who was removed, marked in the export and never given
// to a session (D-236).
func TestARevokedGuestsTurnPastTheCutoffIsMarkedAndNeverGiven(t *testing.T) {
	a := newMachine(t)
	makePasskeyUser(t, a, newSoftPasskey(t))
	room := foundAndSay(t, a, "FROM THE LAPTOP")
	ben := newTestUser(t)
	bp := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {bp.d.members, a.d.id.User}} {
		if err := pair.m.Allow(pair.peer, "ben"); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	a.use(t)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	if _, err := bp.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	bp.say(t, room.RoomID, "b-session", EventUserPrompt, "BEN WITHIN")
	bp.say(t, room.RoomID, "b-session", EventUserPrompt, "BEN PAST")
	pullOn(t, a, bp.addr)
	if err := a.d.members.BindSession("a-session", room.RoomID); err != nil {
		t.Fatal(err)
	}
	// A revocation as a guest makes it whose machine had received only the first turn.
	store, _ := a.d.storeFor(room.RoomID)
	a.d.mu.Lock()
	_, _, err := a.d.appendGuestEvent(store, room, GuestRevoke, approvedContent(t, a.d.id.User, room.RoomID, GuestRevoke, ben.id,
		nil, map[string]int64{bp.d.id.PeerID: 1}))
	a.d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	got := promptOn(t, a, "a-session", "p1", "hello")
	if strings.Contains(got, "BEN PAST") || !strings.Contains(got, "BEN WITHIN") {
		t.Errorf("the session was given: %s", got)
	}
	st, export := pageAndExport(t, a, room)
	if e := shownTurn(st, "BEN PAST"); e == nil || e.Marked != "from a colleague who was removed" || e.NotInSession {
		t.Errorf("the turn past the revocation's cutoff is shown as %+v", e)
	}
	if e := shownTurn(st, "BEN WITHIN"); e == nil || e.Marked != "" {
		t.Errorf("the turn within the cutoff is shown as %+v", e)
	}
	if !strings.Contains(export, "from a colleague who was removed; it does not count") {
		t.Errorf("the export does not mark the turn:\n%s", export)
	}
}

// served is the texts of the events a sync request by id for a room is answered with.
func served(t *testing.T, a *machine, id *Identity, roomID string) string {
	t.Helper()
	a.use(t)
	w := syncAs(t, a.d, id, roomID)
	if w.Code != http.StatusOK {
		t.Fatalf("sync for %s: %d %s", roomID, w.Code, w.Body.String())
	}
	var out syncResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, e := range out.Events {
		texts = append(texts, e.Content)
	}
	return strings.Join(texts, "|")
}

// blobFor asks a for an image of a room, signed by id as a machine of its user.
func blobFor(t *testing.T, a *machine, id *Identity, roomID, sha string) int {
	t.Helper()
	c, err := signRequestAs(id, roomID, "")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(blobRequest{Protocol: wireVersion, RoomID: roomID, SHA256: sha, PeerID: c.PeerID,
		Timestamp: c.Timestamp, Nonce: c.Nonce, Signature: c.Signature, Signer: c.Signer, Chain: c.Chain})
	w := httptest.NewRecorder()
	a.d.PeerRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/blob", bytes.NewReader(body)))
	return w.Code
}

// A machine serves none of the events of a machine no custody record held here certifies, nor an
// image only they name, to a third machine that asks, in either of two rooms, and serves them again
// once the record arrives.
func TestTheEventsOfAMachineNoRecordCertifiesAreServedToNobodyUntilTheRecordArrives(t *testing.T) {
	a, b := twoMachines(t)
	first := sharedWith(t, a, b, "LAPTOP FIRST")
	second := foundAndSay(t, a, "LAPTOP SECOND")
	a.d.exchangeSelfLists()
	joinByName(t, b, second.RoomName, "b-second")
	pullOn(t, b, a.addr)
	keepAddresses(t, a, b)
	full := withoutCustody(t, b)
	img := pngBytes(t, 23)
	sha := hashOf(img)
	b.use(t)
	bstore, _ := b.d.storeFor(first.RoomID)
	if err := bstore.SaveImage(sha, "image/png", img); err != nil {
		t.Fatal(err)
	}
	b.d.mu.Lock()
	_, err := b.d.appendLocal(bstore, first, "b-session", EventUserPrompt, "DESK FIRST [Image #1]",
		map[string]any{"images": []imageRef{{N: 1, SHA256: sha, Type: "image/png", Size: int64(len(img))}}})
	b.d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	say1(t, b, second, "DESK SECOND")
	pullOn(t, a, b.addr)
	astore, _ := a.d.storeFor(first.RoomID)
	if err := astore.SaveImage(sha, "image/png", img); err != nil {
		t.Fatal(err)
	}

	ben := newTestUser(t)
	third := ben.machine(t, "desktop")
	a.use(t)
	if err := a.d.members.Allow(ben.id, "ben"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.MarkVerified(ben.id); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Room{first, second} {
		if err := a.d.InviteUser(r.RoomID, ben.id); err != nil {
			t.Fatal(err)
		}
	}
	if got := served(t, a, third, first.RoomID); !strings.Contains(got, "DESK FIRST") || blobFor(t, a, third, first.RoomID, sha) != http.StatusOK {
		t.Fatalf("while its record is held the desk's turn and image are not served: %s", got)
	}

	forgetCustody(t, a, b.d.id.PeerID)
	for _, c := range []struct {
		room        Room
		have, avoid string
	}{{first, "LAPTOP FIRST", "DESK FIRST"}, {second, "LAPTOP SECOND", "DESK SECOND"}} {
		got := served(t, a, third, c.room.RoomID)
		if !strings.Contains(got, c.have) || strings.Contains(got, c.avoid) || strings.Contains(got, "DESK") {
			t.Errorf("while no record of the desk is held %s is served as %s", c.room.RoomName, got)
		}
	}
	if code := blobFor(t, a, third, first.RoomID, sha); code != http.StatusNotFound {
		t.Errorf("the image of a machine no record certifies is served: %d", code)
	}

	a.use(t)
	if err := a.d.members.StoreChain(full); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		room Room
		have string
	}{{first, "DESK FIRST"}, {second, "DESK SECOND"}} {
		if got := served(t, a, third, c.room.RoomID); !strings.Contains(got, c.have) {
			t.Errorf("once the record arrived %s is served as %s", c.room.RoomName, got)
		}
	}
	if code := blobFor(t, a, third, first.RoomID, sha); code != http.StatusOK {
		t.Errorf("once the record arrived the image is served %d", code)
	}
}

// The static page holds turns the newest page does not carry, so the newest page names the turns that
// appear nowhere and says why a turn does not count, and a turn the page holds follows (D-308).
func TestTheStaticPageIsToldWhichTurnsAppearNowhere(t *testing.T) {
	a, b := twoMachines(t)
	room := sharedWith(t, a, b, "FROM THE LAPTOP")
	withoutCustody(t, b)
	say1(t, b, room, "FROM THE DESK")
	pullOn(t, a, b.addr)
	st, _ := pageAndExport(t, a, room)
	desk := shownTurn(st, "FROM THE DESK")
	if desk == nil {
		t.Fatal("the desk's turn is not shown while its record is held")
	}
	a.use(t)
	forgetCustody(t, a, b.d.id.PeerID)
	a.d.cloud = &cloudSession{setup: &cloudSetup{}}
	got := viewExchange(t, a.d, a.d.viewToken(), "/snapshot?room="+room.RoomName)
	var page struct {
		Hidden []string `json:"hidden"`
	}
	if len(got) != 1 || json.Unmarshal([]byte(got[0].body), &page) != nil || len(page.Hidden) != 1 || page.Hidden[0] != desk.EventID {
		t.Errorf("the page was told %+v of the turn %s of a machine no record certifies: %.200s", page.Hidden, desk.EventID, got[0].body)
	}
	if strings.Contains(got[0].body, "FROM THE DESK") {
		t.Error("the turn of a machine no record certifies is in the page")
	}
}

func TestTheStaticPageIsToldWhyATurnDoesNotCount(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	room := sharedWith(t, a, b, "FROM THE LAPTOP")
	say1(t, b, room, "DESK WITHIN")
	say1(t, b, room, "DESK PAST")
	pullOn(t, a, b.addr)
	if res := removeOn(t, a, p, b.d.id.PeerID, removeOthersCanUse); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	a.d.cloud = &cloudSession{setup: &cloudSetup{}}
	st, _ := pageAndExport(t, a, room)
	past := shownTurn(st, "DESK PAST")
	got := viewExchange(t, a.d, a.d.viewToken(), "/snapshot?room="+room.RoomName)
	var page struct {
		Marks map[string]string `json:"marks"`
	}
	if past == nil || len(got) != 1 || json.Unmarshal([]byte(got[0].body), &page) != nil || page.Marks[past.EventID] != "from a removed machine" {
		t.Errorf("the page was told %+v of the removed machine's turn", page.Marks)
	}
}

// A machine removes itself from its own page with the user's passkey, and its notice says that
// nobody other than the user could still use it. It keeps its key until the notice is delivered
// to each of the user's other machines it knows, and then erases its key and identity.json
// (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post) (D-252, a removed machine the user holds is asked to erase its key when it next answers).
func TestAMachineRemovesItselfFromItsOwnPageAndErasesItsKeyOnceTheNoticeIsDelivered(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	ended := false
	b.d.afterRetire = func() { ended = true }
	holdKeys(t, b)
	// The user's other machine does not answer at first.
	if err := b.d.members.SetMachineEndpoint(a.d.id.PeerID, a.d.id.User, "127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	if res := removeOn(t, b, p, b.d.id.PeerID, removeOthersCanUse); res.Status != "removed" {
		t.Fatalf("removing itself: %+v", res)
	}
	b.d.background.Wait()
	st := b.d.members.UserState(b.d.id.User, nil)
	var notice Removal
	for _, r := range st.Removals {
		notice = r
	}
	if notice.Machine != b.d.id.PeerID || notice.OthersCanUse {
		t.Fatalf("a machine's removal of itself says %+v", notice)
	}
	// Until the user's other machine acknowledges the notice, the key stays, since each delivery
	// needs it.
	if b.d.pushIdentityRecords(time.Now()); b.d.eraseOnceDelivered() || !keysAt(b.d.home)["identity.key"] {
		t.Fatal("the machine erased its key before its notice was delivered")
	}
	keepAddresses(t, a, b)
	if err := b.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	if n := b.d.pushIdentityRecords(time.Now()); n == 0 {
		t.Fatal("the user's other machine did not acknowledge the notice")
	}
	if !a.d.members.UserState(a.d.id.User, nil).Machines[b.d.id.PeerID].Removed {
		t.Fatal("the user's other machine does not hold the machine removed")
	}
	if !b.d.eraseOnceDelivered() || !ended {
		t.Fatal("the machine kept its key once its notice was delivered")
	}
	if held := keysAt(b.d.home); held["identity.key"] || held["identity.json"] {
		t.Errorf("after erasing, the state directory still holds %v", held)
	}
}

// What a removed user is told stays in the room is named by the time of their last turn that counts,
// which they can find in the room, even when the removal's cutoff names a later event of another kind
// on their machine, such as a change to the room's list (D-236, a revocation names the last turn that
// counts; D-241).
func TestTheTurnsThatStayAreNamedByTheRemovedUsersLastTurnThatCounts(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	if _, err := a.d.members.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, ben.id); err != nil {
		t.Fatal(err)
	}
	if got := lastCountingTurn(a.store, room.RoomID, a.d.id.Peer(), map[string]int64{a.d.id.PeerID: 1 << 40}); !got.IsZero() {
		t.Fatalf("with no turn written, the last turn that counts is %v", got)
	}
	a.say(t, room.RoomID, "s", EventUserPrompt, "the last turn")
	time.Sleep(5 * time.Millisecond)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	var turnAt string
	var cutoff int64
	if err := a.store.db.QueryRow(`SELECT timestamp FROM events WHERE room_id = ? AND content = 'the last turn'`, room.RoomID).Scan(&turnAt); err != nil {
		t.Fatal(err)
	}
	if err := a.store.db.QueryRow(`SELECT MAX(peer_sequence) FROM events WHERE room_id = ? AND COALESCE(signer, peer_id) = ?`, room.RoomID, a.d.id.PeerID).Scan(&cutoff); err != nil {
		t.Fatal(err)
	}
	var kind string
	if err := a.store.db.QueryRow(`SELECT event_type FROM events WHERE room_id = ? AND COALESCE(signer, peer_id) = ? AND peer_sequence = ?`, room.RoomID, a.d.id.PeerID, cutoff).Scan(&kind); err != nil || kind == EventUserPrompt {
		t.Fatalf("the cutoff names a %q event (%v), want a change to the room's list", kind, err)
	}
	want, _ := time.Parse(time.RFC3339Nano, turnAt)
	if got := lastCountingTurn(a.store, room.RoomID, a.d.id.Peer(), map[string]int64{a.d.id.PeerID: cutoff}); !got.Equal(want) {
		t.Errorf("with the cutoff at the later change to the room's list, the last turn that counts is %v, want the turn's %v", got, want)
	}
}
