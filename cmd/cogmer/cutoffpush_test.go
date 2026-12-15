package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

// A machine that posts a cutoff in a room none of the user's machines keeps the turns of sends it
// to each of the room's colleagues until one machine of theirs acknowledges it, waking a hosted
// one first, and counts it in a hosted machine's owed file for a week at most (D-444, each machine
// of the user that finds no cutoff following from a removal notice in a room whose structure it
// holds posts one; D-225, a machine sends each removal to every colleague it knows until each
// acknowledges; D-350, a sender wakes a hosted machine before a request that must reach it; D-351,
// a hosted machine keeps a file that says whether any machine lacks what it holds).

// cutoffPush is an enclave that the user's machine b founded and wrote in, which the colleague
// ben's machine bp was invited to, and whose structure the user's first machine a holds. b is the
// only machine of the user's that keeps the enclave's turns, since the default joins no enclave
// (D-443, the user's first machine is their default machine, which joins every ordinary room and
// keeps its turns until the user designates another).
type cutoffPush struct {
	a, b *machine
	u    *passkeyUser
	ben  *testUser
	bp   *offlinePeer
	room Room
}

// newCutoffPush makes the fixture with ben's machine bid, which pulls the enclave from b.
func newCutoffPush(t *testing.T, ben *testUser, bid *Identity) *cutoffPush {
	t.Helper()
	a, b, p := twoPasskeyMachines(t)
	b.use(t)
	room, err := b.d.FoundRoom(false, true)
	if err != nil {
		t.Fatal(err)
	}
	bp := newUserPeer(t, room.RoomID, room.RoomName, bid)
	// The colleague's machine keeps the state directory it was made in, so that a hosted one's
	// owed file, written half a second after what it stores, is not written to the home of
	// whichever test runs next.
	bp.d.home = homeDir()
	user := a.d.id.User
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {b.d.members, ben.id}, {bp.d.members, user}} {
		if err := pair.m.Allow(pair.peer, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	b.use(t)
	if err := b.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	// A newcomer to an enclave receives its turns only from their admission on (D-376).
	say1(t, b, room, "DESK ONE")
	say1(t, b, room, "DESK TWO")
	if n, err := bp.d.pullFrom(b.addr); err != nil || n == 0 {
		t.Logf("the colleague pulled %d events: %v", n, err)
	}
	keepAddresses(t, a, b)
	b.d.exchangeSelfLists()
	pullOn(t, a, b.addr)
	if _, ok := a.d.members.StructureRoomByID(room.RoomID); !ok {
		t.Fatal("the first machine does not hold the enclave for its structure, so this test shows nothing")
	}
	if err := a.d.members.SetMachineEndpoint(bid.PeerID, ben.id, bp.addr); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.StoreChain(*bid.Chain); err != nil {
		t.Fatal(err)
	}
	return &cutoffPush{a: a, b: b, u: &passkeyUser{key: p}, ben: ben, bp: bp, room: room}
}

// removeWriter gives a the passkey's notice that removes b, which says that nobody other than the
// user could still use it, and has a post the cutoffs it owes.
func (f *cutoffPush) removeWriter(t *testing.T) {
	t.Helper()
	putNotice(t, f.a, f.u.removeChosen(t, f.b.d.id.PeerID, false, ""))
	f.a.use(t)
	if n := f.a.d.postCutoffs(); n != 1 {
		t.Fatalf("the first machine posted %d cutoffs, not one in the enclave", n)
	}
}

// owedCutoffs is the rows of a cutoff that m owes to colleagues, as kind, target and room, with
// whether each was acknowledged.
func owedCutoffs(t *testing.T, m *machine) []owedPush {
	t.Helper()
	rows, err := m.d.members.db.Query(`SELECT hash, kind, target, target_kind, room_id, acked_at IS NOT NULL FROM identity_push WHERE kind = ?`, pushKindCutoff)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []owedPush
	for rows.Next() {
		var p owedPush
		var acked bool
		if err := rows.Scan(&p.Hash, &p.Kind, &p.Target, &p.TargetKind, &p.RoomID, &acked); err != nil {
			t.Fatal(err)
		}
		if acked {
			p.Attempts = -1
		}
		out = append(out, p)
	}
	return out
}

// cutoffAcked reports whether every cutoff m owes was acknowledged, and false when it owes none.
func cutoffAcked(t *testing.T, m *machine) bool {
	t.Helper()
	owed := owedCutoffs(t, m)
	for _, p := range owed {
		if p.Attempts != -1 {
			return false
		}
	}
	return len(owed) > 0
}

// away has a reach the colleague's machine at an address where nothing answers, or, with back
// set, at its own again.
func (f *cutoffPush) away(t *testing.T, back bool) {
	t.Helper()
	addr := "127.0.0.1:1"
	if back {
		addr = f.bp.addr
	}
	if err := f.a.d.members.SetMachineEndpoint(f.bp.d.id.PeerID, f.ben.id, addr); err != nil {
		t.Fatal(err)
	}
}

func peerCutoffs(t *testing.T, p *offlinePeer, room string) []heldCutoff {
	t.Helper()
	cs, err := p.store.roomCutoffs(room)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// A cutoff a machine posts in an enclave whose turns only the removed machine kept is owed to the
// enclave's colleague, is sent again after the colleague's machine could not be reached, and is
// sent no more once the colleague's machine has acknowledged it.
func TestACutoffInARoomNoMachineOfTheUsersKeepsIsPushedToEachColleagueUntilAcknowledged(t *testing.T) {
	ben := newTestUser(t)
	f := newCutoffPush(t, ben, ben.machine(t, "desktop"))
	if !has(t, f.bp, f.room.RoomID, "DESK TWO") {
		t.Fatal("the colleague does not hold the enclave's turns, so this test shows nothing")
	}
	f.away(t, false)
	f.removeWriter(t)
	owed := owedCutoffs(t, f.a)
	if len(owed) != 1 || owed[0].Target != ben.id || owed[0].TargetKind != pushToUser || owed[0].RoomID != f.room.RoomID {
		t.Fatalf("the first machine owes %+v, not the cutoff to the colleague", owed)
	}
	if cs := heldCutoffs(t, f.a, f.room); len(cs) != 1 || owed[0].Hash == "" {
		t.Fatalf("the first machine holds the cutoffs %+v", cs)
	}

	f.a.use(t)
	f.a.d.pushIdentityRecords(time.Now())
	if cutoffAcked(t, f.a) {
		t.Fatal("the cutoff was acknowledged while the colleague's machine was away")
	}
	if cs := peerCutoffs(t, f.bp, f.room.RoomID); len(cs) != 0 {
		t.Fatalf("the colleague's machine took %+v while it was away", cs)
	}

	f.away(t, true)
	if err := f.a.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	f.a.d.pushIdentityRecords(time.Now())
	if !cutoffAcked(t, f.a) {
		t.Fatal("the cutoff was not acknowledged once the colleague's machine was back")
	}
	if cs := peerCutoffs(t, f.bp, f.room.RoomID); len(cs) != 1 || cs[0].Machine != f.b.d.id.PeerID || cs[0].Poster != f.a.d.id.PeerID {
		t.Fatalf("the colleague's machine holds %+v, not the first machine's cutoff", cs)
	}
	if err := f.a.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	due, err := f.a.d.members.duePushes(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range due {
		if p.Kind == pushKindCutoff {
			t.Errorf("an acknowledged cutoff is due again: %+v", p)
		}
	}
}

// A cutoff posted in an ordinary room that the user's default machine keeps reaches colleagues
// through the default, which they poll, and is sent to none of them.
func TestACutoffInARoomTheDefaultKeepsIsNotPushed(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	ben := newTestUser(t)
	room := foundAndSay(t, b, "DESK ONE")
	bid := ben.machine(t, "desktop")
	bp := newUserPeer(t, room.RoomID, room.RoomName, bid)
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {b.d.members, ben.id}, {bp.d.members, a.d.id.User}} {
		if err := pair.m.Allow(pair.peer, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	b.use(t)
	if err := b.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	keepAddresses(t, a, b)
	b.d.exchangeSelfLists()
	pullOn(t, a, b.addr)
	a.use(t)
	if def := a.d.members.defaultMachine(a.d.id.User); def != a.d.id.PeerID {
		t.Fatalf("the default is %s, not the first machine, so this test shows nothing", PeerName(def))
	}
	if _, ok := a.d.members.StructureRoomByID(room.RoomID); ok {
		// The default keeps every ordinary room; a structure row here would mean it does not yet.
		t.Log("the default holds the room for its structure")
	}

	putNotice(t, a, (&passkeyUser{key: p}).removeChosen(t, b.d.id.PeerID, false, ""))
	a.use(t)
	if n := a.d.postCutoffs(); n != 1 {
		t.Fatalf("the default posted %d cutoffs, not one", n)
	}
	if owed := owedCutoffs(t, a); len(owed) != 0 {
		t.Errorf("a cutoff in a room the default keeps is owed to colleagues: %+v", owed)
	}
}

// A cutoff pushed to a colleague's hosted machine is preceded by a ping to its wake host, since a
// hosted machine stopped while nothing needed it would otherwise refuse the push (D-350).
func TestAPushedCutoffWakesAHostedColleagueFirst(t *testing.T) {
	wake := newWakeHost(t)
	op := newTestOperator(t)
	ben := newPasskeyTestUser(t, "ben")
	f := newCutoffPush(t, ben, op.hostedMachine(t, ben, "hosted", "b3n."+testDomain))
	f.removeWriter(t)
	if owed := owedCutoffs(t, f.a); len(owed) != 1 {
		t.Fatalf("the first machine owes %+v, not the cutoff to the colleague", owed)
	}
	if n := wake.count("b3n." + testDomain); n != 0 {
		t.Fatalf("%d pings were sent before anything was pushed", n)
	}
	// The cutoff alone is sent, since the notice pushed to the same colleague wakes the machine
	// too.
	f.a.use(t)
	due, err := f.a.d.members.duePushes(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sent := 0
	for _, p := range due {
		if p.Kind == pushKindCutoff {
			f.a.d.pushOne(p)
			sent++
		}
	}
	if sent != 1 {
		t.Fatalf("%d cutoffs were due, not one", sent)
	}
	if n := wake.count("b3n." + testDomain); n == 0 {
		t.Error("the cutoff was pushed to the hosted machine with no ping to its wake host")
	}
}

// A cutoff a hosted machine owes a colleague who never acknowledges it keeps the machine's owed
// file saying it owes something, until a week after it was first owed.
func TestAnUnacknowledgedPushedCutoffKeepsAHostedMachineOwingForAWeekAtMost(t *testing.T) {
	ben := newTestUser(t)
	f := newCutoffPush(t, ben, ben.machine(t, "desktop"))
	f.away(t, false)
	// The first machine is hosted from here on, which is what keeps the file.
	op := newTestOperator(t)
	hosted := op.hostedMachine(t, &testUser{id: f.a.d.id.User, t: t}, "hosted", "an4."+testDomain)
	pub, _ := PublicFromPeerID(f.a.d.id.PeerID)
	chain := *f.a.d.id.Chain
	chain.Hosting = &Hosting{Operator: hosted.Chain.Hosting.Operator, Machine: CertifyHosted(op.key.priv, testDomain, f.a.d.id.User, pub, "an4."+testDomain)}
	f.a.d.id.Chain = &chain
	if !f.a.d.keepsOwed() {
		t.Fatal("the first machine keeps no owed file, so this test shows nothing")
	}
	path := f.a.d.homeDirectory()
	f.a.use(t)
	f.a.d.writeOwed(true)
	if readOwed(filepath.Join(path, owedFile)) {
		t.Fatal("the first machine owes something before the removal, so this test shows nothing")
	}

	f.removeWriter(t)
	f.a.d.pushIdentityRecords(time.Now())
	// The notice is owed too, to the colleague, and only the cutoff is judged here.
	if _, err := f.a.d.members.db.Exec(`DELETE FROM identity_push WHERE kind <> ?`, pushKindCutoff); err != nil {
		t.Fatal(err)
	}
	f.a.d.writeOwed(true)
	if !readOwed(filepath.Join(path, owedFile)) {
		t.Fatal("the file says the hosted machine owes nothing while a colleague lacks its cutoff")
	}
	if _, err := f.a.d.members.db.Exec(`UPDATE identity_push SET queued_at = ? WHERE kind = ?`,
		time.Now().Add(-8*24*time.Hour).UTC().Format(time.RFC3339), pushKindCutoff); err != nil {
		t.Fatal(err)
	}
	f.a.d.writeOwed(true)
	if readOwed(filepath.Join(path, owedFile)) {
		t.Error("a cutoff first owed eight days ago still keeps the hosted machine owing")
	}
}

// A colleague's machine that no longer holds the room refuses a pushed cutoff of it, though the
// room's guest list it cached admits the pusher's user, and takes the same cutoff once it holds the
// room again.
func TestAPushedCutoffForARoomTheReceiverDoesNotHoldIsRefused(t *testing.T) {
	ben := newTestUser(t)
	f := newCutoffPush(t, ben, ben.machine(t, "desktop"))
	if !f.bp.d.members.IsGuest(f.room.RoomID, f.a.d.id.User) {
		t.Fatal("the colleague's machine does not admit the user, so this test shows nothing")
	}
	if _, err := f.bp.d.members.db.Exec(`DELETE FROM rooms WHERE room_id = ?`, f.room.RoomID); err != nil {
		t.Fatal(err)
	}
	f.removeWriter(t)
	f.a.use(t)
	f.a.d.pushIdentityRecords(time.Now())
	if cutoffAcked(t, f.a) {
		t.Fatal("a machine that does not hold the room acknowledged the cutoff")
	}
	if cs := peerCutoffs(t, f.bp, f.room.RoomID); len(cs) != 0 {
		t.Fatalf("a machine that does not hold the room took %+v", cs)
	}

	if err := f.bp.d.members.RecordRoom(f.room.RoomID, f.room.RoomName, false); err != nil {
		t.Fatal(err)
	}
	if err := f.a.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	f.a.d.pushIdentityRecords(time.Now())
	if !cutoffAcked(t, f.a) {
		t.Error("a machine that holds the room did not acknowledge the cutoff")
	}
	if cs := peerCutoffs(t, f.bp, f.room.RoomID); len(cs) != 1 {
		t.Errorf("a machine that holds the room holds %+v", cs)
	}
}

// A colleague who holds the removal notice holds the removed machine's turns in the enclave back
// from the assistant until the pushed cutoff arrives, and is then given those up to the cutoff
// (D-221, an event whose removal notices the receiver lacks is withheld from the assistant until
// fetched).
func TestAColleagueReleasesTheRemovedMachinesTurnsOnceAPushedCutoffArrives(t *testing.T) {
	ben := newTestUser(t)
	f := newCutoffPush(t, ben, ben.machine(t, "desktop"))
	evs := heldEvents(t, f.bp, f.room.RoomID)
	var turns []Event
	for _, e := range evs {
		if e.EventType == EventUserPrompt && e.Signer == f.b.d.id.PeerID {
			turns = append(turns, e)
		}
	}
	if len(turns) != 2 {
		t.Fatalf("the colleague holds %d of the removed machine's turns, not two", len(turns))
	}
	f.removeWriter(t)
	var notice Removal
	for _, r := range f.a.d.members.UserState(f.a.d.id.User, nil).Removals {
		notice = r
	}
	putNoticeOn(t, f.bp, notice)
	if got := f.bp.d.onlyIdentityKnown(turns, f.room.RoomID); len(got) != 0 {
		t.Fatalf("with the notice and no cutoff the colleague gives the assistant %d of the removed machine's turns", len(got))
	}
	f.a.use(t)
	f.a.d.pushIdentityRecords(time.Now())
	if !cutoffAcked(t, f.a) {
		t.Fatal("the cutoff was not acknowledged")
	}
	if got := f.bp.d.onlyIdentityKnown(turns, f.room.RoomID); len(got) != 2 {
		t.Errorf("once the cutoff arrived the colleague gives the assistant %d of the removed machine's turns, not both", len(got))
	}
}

// putNoticeOn has p hold notice, as a push of it leaves a colleague's machine.
func putNoticeOn(t *testing.T, p *offlinePeer, notice Removal) {
	t.Helper()
	raw, _ := json.Marshal(notice)
	if _, _, err := p.d.members.PutIdentityRecord(RecordRemoval, notice.User, raw); err != nil {
		t.Fatal(err)
	}
}

// A cutoff owed to a colleague the user has not verified is sent nothing until the user verifies
// them, and is sent then, since no event of a room is served to an unverified colleague (D-054,
// verification gates synchronization and injection).
func TestAPushedCutoffWaitsForTheColleagueToBeVerified(t *testing.T) {
	ben := newTestUser(t)
	f := newCutoffPush(t, ben, ben.machine(t, "desktop"))
	if _, err := f.a.d.members.db.Exec(`UPDATE known_peers SET verified_at = NULL WHERE peer_id = ?`, ben.id); err != nil {
		t.Fatal(err)
	}
	if f.a.d.members.IsVerified(ben.id) {
		t.Fatal("the colleague is still verified, so this test shows nothing")
	}
	f.removeWriter(t)
	owed := owedCutoffs(t, f.a)
	if len(owed) != 1 || owed[0].Target != ben.id {
		t.Fatalf("the first machine owes %+v, not the cutoff to the unverified colleague", owed)
	}
	push := func() bool {
		t.Helper()
		f.a.use(t)
		return f.a.d.pushOne(owed[0])
	}
	if push() {
		t.Fatal("the cutoff was acknowledged by a colleague the user has not verified")
	}
	if cs := peerCutoffs(t, f.bp, f.room.RoomID); len(cs) != 0 {
		t.Fatalf("a colleague the user has not verified was sent %+v", cs)
	}
	if err := f.a.d.members.MarkVerified(ben.id); err != nil {
		t.Fatal(err)
	}
	if !push() {
		t.Fatal("the cutoff was not acknowledged once the user verified the colleague")
	}
	if cs := peerCutoffs(t, f.bp, f.room.RoomID); len(cs) != 1 {
		t.Errorf("the verified colleague holds %+v, not the cutoff", cs)
	}
}
