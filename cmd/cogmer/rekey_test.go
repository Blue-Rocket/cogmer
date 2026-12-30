package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// closedAddrs points the daemon's addresses at ports nothing listens on, so that a
// re-key's check for a running daemon reaches no daemon of the account running the test.
func closedAddrs(t *testing.T) {
	t.Helper()
	for _, v := range []string{"COGMER_ADDR", "COGMER_PEER_ADDR"} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		a := l.Addr().String()
		l.Close()
		t.Setenv(v, a)
	}
	t.Setenv(socketVar, "")
}

// copyTree copies the state directory src to dst, as a restore writes it from a copy,
// leaving out the machine's private key, which a restore keeps only from a copy taken
// after the machine's last run.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if fi.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		if rel == "identity.key" || !fi.Mode().IsRegular() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}

// startFrom starts a daemon on the state directory in home's .cogmer, as the machine's
// first start after a restore does.
func startFrom(t *testing.T, home string) *machine {
	t.Helper()
	setHome(t, home)
	id, err := LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	d := &Daemon{id: id, members: m, stores: map[string]*Store{}, home: filepath.Join(home, stateDirName)}
	d.askRooms = func(_ string, rooms []Room) []Room { return rooms }
	t.Cleanup(d.closeStores)
	t.Cleanup(d.background.Wait)
	d.storeOwnChain()
	addr := servePeerTLSHandler(t, d, d.PeerRoutes())
	d.advertise = addr
	return &machine{d: d, home: home, addr: addr}
}

// restoredMachine is a machine restored from a copy taken while it ran, which then signed past the
// copy, and given a new key by `cogmer rekey`: a is the machine before it was lost, b the restored
// machine under its new key, which has said one turn, and bp a colleague who holds the old key's
// turns past the copy and whom b knows.
type restoredMachine struct {
	a, b *machine
	bp   *offlinePeer
	pk   *softPasskey
	room Room
	user string
	old  string
	r    rekeyResult
}

func restoreAfterLoss(t *testing.T) restoredMachine {
	t.Helper()
	closedAddrs(t)
	a := newMachine(t)
	pk := newSoftPasskey(t)
	makePasskeyUser(t, a, pk)
	room := foundAndSay(t, a, "BEFORE THE COPY")
	ben := newTestUser(t)
	bp := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	user := a.d.id.User
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {bp.d.members, user}} {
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

	copied := t.TempDir()
	copyTree(t, a.d.home, filepath.Join(copied, stateDirName))
	say1(t, a, room, "PAST THE COPY")
	if _, err := bp.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"BEFORE THE COPY", "PAST THE COPY"} {
		if !has(t, bp, room.RoomID, text) {
			t.Fatalf("the colleague does not hold %q from the machine before it was lost", text)
		}
	}
	old := a.d.id.PeerID

	setHome(t, copied)
	r, err := rekeyStateDirectory(filepath.Join(copied, stateDirName))
	if err != nil {
		t.Fatal(err)
	}
	if r.Old != old || r.New == old {
		t.Fatalf("the re-key retired %s for %s; the machine's key was %s", r.Old, r.New, old)
	}
	b := startFrom(t, copied)
	if b.d.id.PeerID != r.New {
		t.Fatalf("the restored daemon runs as %s, not the new key %s", b.d.id.PeerID, r.New)
	}
	// Nothing certifies the new key until the user's passkey signs where it runs, and the machine
	// keeps its name meanwhile (D-419, a machine given a new key after a restore waits for its user's passkey to sign where it runs).
	if _, err := b.d.id.Chain.Verify(user, r.New); err == nil || !awaitsCustody(b.d.id) || b.d.id.ownName() != "laptop" {
		t.Fatalf("the new key's chain verifies, or the machine forgot its name: %+v %v", b.d.id, err)
	}
	b.use(t)
	if n := b.d.members.IssuedSequenceFor(room.RoomID, r.New); n != 0 {
		t.Fatalf("the new key has issued %d in the room before its first turn", n)
	}
	say1(t, b, room, "UNDER THE NEW KEY")
	// The turn's nudge reads the identity that signing where the new key runs replaces.
	b.d.background.Wait()
	if err := b.d.members.SetMachineEndpoint(bp.d.id.PeerID, ben.id, bp.addr); err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.StoreChain(*bp.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	return restoredMachine{a: a, b: b, bp: bp, pk: pk, room: room, user: user, old: old, r: r}
}

// holds reports whether the restored machine holds text in the room.
func (rm restoredMachine) holds(t *testing.T, text string) bool {
	rm.b.use(t)
	s, _ := rm.b.d.storeFor(rm.room.RoomID)
	evs, _ := s.ListRoom(rm.room.RoomID)
	for _, e := range evs {
		if e.Content == text {
			return true
		}
	}
	return false
}

// A machine restored from a copy taken while it ran, which then signed past the copy, is
// given a new key by `cogmer rekey`, and its user's passkey signs where the new key runs on
// its page. Its new turns reach a colleague who holds the old key's turns past the copy,
// with no sequence conflict and no turn lost; the old key's turns, before and past the copy,
// go on counting on both machines; and the old key may no longer connect (D-373, the user's
// passkey attests where each of their machines runs; D-367, a machine restored from a copy taken
// while it ran is given a new key, and its old key is retired).
func TestARestoredMachineTakesANewKeyAndNoTurnOfItsOldKeyIsLost(t *testing.T) {
	rm := restoreAfterLoss(t)
	a, b, bp, room, user, old := rm.a, rm.b, rm.bp, rm.room, rm.user, rm.old

	var page passkeyPage
	b.local(t, "/identity/custody", struct{}{}, &page)
	var done identityResult
	b.localSign(t, rm.pk, page.Credential, page, &done)
	if done.Status != "attested" {
		t.Fatalf("the passkey's signature over where the new key runs was not taken: %+v", done)
	}
	if n := b.d.pushIdentityRecords(time.Now()); n == 0 {
		t.Fatal("no colleague acknowledged the restored machine's records")
	}
	if _, err := bp.d.pullFrom(b.addr); err != nil {
		t.Fatal(err)
	}
	pullOn(t, b, bp.addr)

	st := bp.d.members.UserState(user, nil)
	ms, ok := st.Machines[old]
	if !ok || !ms.Removed || !ms.Retired {
		t.Fatalf("the colleague's state of the old key: %+v", ms)
	}
	for seq := int64(1); seq <= 3; seq++ {
		if !st.Counts(old, old, room.RoomID, seq) {
			t.Errorf("the colleague does not count the old key's turn %d", seq)
		}
	}
	if _, err := st.Check(*a.d.id.Chain, old); err == nil {
		t.Error("the colleague accepts the old key for a live act")
	}
	for _, p := range []struct {
		name  string
		held  func(text string) bool
		store func() *Store
	}{
		{"colleague", func(text string) bool { return has(t, bp, room.RoomID, text) }, func() *Store { return bp.store }},
		{"restored machine", func(text string) bool { return rm.holds(t, text) },
			func() *Store { b.use(t); s, _ := b.d.storeFor(room.RoomID); return s }},
	} {
		for _, text := range []string{"BEFORE THE COPY", "PAST THE COPY", "UNDER THE NEW KEY"} {
			if !p.held(text) {
				t.Errorf("the %s does not hold %q", p.name, text)
			}
		}
		if cs, err := p.store().ListConflicts(); err != nil || len(cs) != 0 {
			t.Errorf("the %s holds sequence conflicts %v (%v)", p.name, cs, err)
		}
	}
	if seen := b.d.members.RemovalsSeen(user); len(seen) != 1 {
		t.Errorf("the restored machine's events name the removals %v, and are to name the retirement", seen)
	}
	if !b.d.members.UserState(user, nil).Counts(old, old, room.RoomID, 2) {
		t.Error("the restored machine does not count the old key's turn past the copy, which it fetched back")
	}
}

// A restored machine posts the retirement's cutoff in a room only once it has exchanged the room
// with a peer, at the last of the old key's turns it then holds, so that the turn past the copy it
// fetched back counts; and an event that whoever holds the old key signs past that, a turn or a
// change to the guest list, never counts on the colleague who takes the cutoff (D-367, a machine
// restored from a copy taken while it ran is given a new key, and its old key is retired).
func TestAnEventTheRetiredKeySignsPastTheRetirementsCutoffNeverCounts(t *testing.T) {
	rm := restoreAfterLoss(t)
	a, b, bp, room, user, old := rm.a, rm.b, rm.bp, rm.room, rm.user, rm.old

	var page passkeyPage
	b.local(t, "/identity/custody", struct{}{}, &page)
	var done identityResult
	b.localSign(t, rm.pk, page.Credential, page, &done)
	if done.Status != "attested" {
		t.Fatalf("the passkey's signature over where the new key runs was not taken: %+v", done)
	}
	if n := b.d.pushIdentityRecords(time.Now()); n == 0 {
		t.Fatal("no colleague acknowledged the restored machine's records")
	}
	cutoffOf := func(st *UserState) (int64, bool) {
		for _, c := range st.Cutoffs {
			if c.Room == room.RoomID && c.Machine == old && c.Poster == b.d.id.PeerID {
				return c.Last, true
			}
		}
		return 0, false
	}
	// Whoever holds the old key gets one event at a sequence far above the key's own to the
	// colleague before the restored machine exchanges the room with it.
	a.use(t)
	aStore, _ := a.d.storeFor(room.RoomID)
	held, _ := aStore.ListRoom(room.RoomID)
	far := held[len(held)-1]
	far.PeerSequence = 1 << 62
	far.Content = "FAR AHEAD"
	far.SignForUser(a.d.id.private, *a.d.id.Chain, nil)
	if _, err := bp.store.Insert(&far); err != nil {
		t.Fatal(err)
	}
	b.use(t)
	b.d.postCutoffs()
	if last, ok := cutoffOf(b.d.members.UserState(user, nil)); ok {
		t.Fatalf("the restored machine posted the retirement's cutoff at %d from its copy, before exchanging the room", last)
	}
	pullOn(t, b, bp.addr)
	b.d.postCutoffs()
	a.use(t)
	want, err := aStore.lastOf(room.RoomID, old)
	if err != nil {
		t.Fatal(err)
	}
	b.use(t)
	if last, ok := cutoffOf(b.d.members.UserState(user, nil)); !ok || last != want {
		t.Fatalf("the restored machine's cutoff of the old key is %d (posted %v), want the last turn the old key wrote, %d", last, ok, want)
	}
	if _, err := bp.d.pullFrom(b.addr); err != nil {
		t.Fatal(err)
	}
	st := bp.d.members.UserState(user, nil)
	if _, ok := cutoffOf(st); !ok {
		t.Fatal("the colleague does not hold the retirement's cutoff")
	}
	if st.Counts(old, old, room.RoomID, far.PeerSequence) || st.Counts(old, old, room.RoomID, want+1) {
		t.Error("an event far above the old key's own sequences raised the retirement's bound")
	}
	for seq := int64(1); seq <= want; seq++ {
		if !st.Counts(old, old, room.RoomID, seq) {
			t.Errorf("the colleague does not count the old key's turn %d", seq)
		}
	}

	// Whoever holds the old key, from the lost server's disk or a copy, signs a turn and an
	// invitation past the cutoff.
	eve := newTestUser(t)
	a.use(t)
	if err := a.d.members.Allow(eve.id, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.MarkVerified(eve.id); err != nil {
		t.Fatal(err)
	}
	say1(t, a, room, "AFTER THE RETIREMENT")
	inv, err := a.d.inviteUserEvent(room.RoomID, eve.id)
	if err != nil {
		t.Fatal(err)
	}
	evs, _ := aStore.ListRoom(room.RoomID)
	var turn *Event
	for i := range evs {
		if evs[i].Content == "AFTER THE RETIREMENT" {
			turn = &evs[i]
		}
	}
	if turn == nil || turn.PeerSequence <= want || inv.PeerSequence <= want {
		t.Fatalf("the old key's later events are not past its cutoff: %+v %+v", turn, inv)
	}
	for name, ev := range map[string]Event{"turn": *turn, "invitation": *inv} {
		bp.d.mu.Lock()
		err := bp.d.judgeEvent(&ev)
		bp.d.mu.Unlock()
		if !errors.Is(err, errNotCounting) {
			t.Errorf("the colleague judges the old key's %s past the retirement's cutoff %v", name, err)
		}
	}
	// Stored before the cutoff reached the colleague, the invitation still counts for nobody.
	if _, err := bp.store.Insert(inv); err != nil {
		t.Fatal(err)
	}
	bp.d.mu.Lock()
	g, err := bp.d.refreshGuestList(bp.store, room.RoomID)
	bp.d.mu.Unlock()
	if err != nil || g.Admitted[eve.id] {
		t.Errorf("the colleague lets in the stranger the old key invited past the retirement's cutoff: %+v %v", g, err)
	}
}

// custodyOnPage sends a hosted page's "custody" line, with rest after it when rest is not empty,
// to m's daemon, and gives the status and body of its answer.
func custodyOnPage(t *testing.T, m *machine, rest string) (string, []byte) {
	t.Helper()
	page, machineEnd := net.Pipe()
	go func() {
		defer machineEnd.Close()
		m.d.serveCustody(machineEnd, rest)
	}()
	defer page.Close()
	raw, err := io.ReadAll(page)
	if err != nil {
		t.Fatal(err)
	}
	head, body, _ := strings.Cut(string(raw), "\n")
	f := strings.Fields(head)
	if len(f) != 3 {
		t.Fatalf("the custody line was answered %q", raw)
	}
	return f[0], []byte(body)
}

// A restored machine whose user's passkey has not signed where its new key runs keeps every
// turn it holds and says one more, while the colleague and the colleague's machine refuse it:
// the records it owes are acknowledged by nobody, the colleague's pull from it fails and so
// does its pull from the colleague. Once the passkey signs on its hosted page, which asks for
// no sign-in, the colleague takes its records and its turns (D-373, the user's passkey attests
// where each of their machines runs).
func TestARestoredMachineIsRefusedUntilItsUsersPasskeySignsAndThenShares(t *testing.T) {
	rm := restoreAfterLoss(t)
	b, bp, room := rm.b, rm.bp, rm.room

	if n := b.d.pushIdentityRecords(time.Now()); n != 0 {
		t.Errorf("%d colleagues acknowledged the records of a machine whose new key no passkey has placed", n)
	}
	if _, err := bp.d.pullFrom(b.addr); err == nil && has(t, bp, room.RoomID, "UNDER THE NEW KEY") {
		t.Error("the colleague took a turn from a machine whose new key no passkey has placed")
	}
	b.use(t)
	if _, err := b.d.pullFrom(bp.addr); err == nil {
		t.Error("the colleague's machine served a machine whose new key no passkey has placed")
	}
	for _, text := range []string{"BEFORE THE COPY", "UNDER THE NEW KEY"} {
		if !rm.holds(t, text) {
			t.Errorf("the restored machine, while refused, does not hold %q", text)
		}
	}

	// The operator certifies the new key as one it hosts, before the daemon's first start
	// as it does for a restored hosted machine, since a colleague takes a machine whose record says it is hosted only with its operator's
	// certificates (D-357, a hosted machine is marked by a certificate from its operator's key).
	root, opKey := newSoftRoot(t), stateKeyFrom("operator/restore")
	withRoots(t, root)
	now := time.Now()
	hosting := Hosting{Operator: signOperator(t, root, testDomain, opKey, now.Add(-time.Hour), now.Add(time.Hour)),
		Machine: CertifyHosted(opKey.priv, testDomain, rm.user, b.d.id.private.Public().(ed25519.PublicKey), "k3x9q."+testDomain)}
	raw, _ := json.Marshal(hosting)
	writeFile(t, filepath.Join(b.d.home, hostingFile), raw)
	b.d.reloadHosting(true)
	if b.d.id.Chain.Hosting == nil {
		t.Fatal("the operator's certificates of the new key were not taken")
	}
	// The hosted page asks the machine what to sign, and the record names the new key and says
	// it is hosted.
	b.d.pageStatic = x25519FromEd25519(b.d.id.private)
	status, body := custodyOnPage(t, b, "")
	var ask custodyAsk
	if err := json.Unmarshal(body, &ask); status != "200" || err != nil {
		t.Fatalf("the page's custody line was answered %s %s", status, body)
	}
	if !ask.Needed || !ask.Restored || ask.Record == nil || ask.Record.Machine != rm.r.New || ask.Record.Where != CustodyHosted || ask.Credential != b.d.id.Passkey {
		t.Fatalf("the page was asked to sign %+v", ask)
	}
	// A signature over another answer, as a page that put "controlled" before the user would get, is
	// not taken.
	wrong := NewCustody(rm.user, rm.r.New, ask.Record.Name, ask.Record.Serial, CustodyControlled)
	wh := wrong.Hash()
	line, _ := json.Marshal(custodyLine{Assertion: rm.pk.assert(t, wh[:])})
	if status, body := custodyOnPage(t, b, string(line)); status == "200" || !awaitsCustody(b.d.id) {
		t.Fatalf("a signature over a record the machine did not offer was taken: %s %s", status, body)
	}
	// The passkey signs the custody record and the retirement of the old key with one assertion over
	// the restore record the signing page builds from the two (D-397).
	if ask.Retires == nil || ask.Retires.Machine != rm.old || !ask.Retires.Retires() {
		t.Fatalf("the page was not asked to retire the old key: %+v", ask.Retires)
	}
	h := restorePair{Custody: *ask.Record, Retirement: *ask.Retires}.record().Hash()
	line, _ = json.Marshal(custodyLine{Assertion: rm.pk.assert(t, h[:])})
	status, body = custodyOnPage(t, b, string(line))
	var done identityResult
	if err := json.Unmarshal(body, &done); status != "200" || err != nil || done.Status != "attested" {
		t.Fatalf("the passkey's signature was answered %s %s", status, body)
	}
	if c := b.d.id.Chain.Custody; c == nil || c.Machine != rm.r.New || c.Where != CustodyHosted {
		t.Fatalf("the machine's chain carries custody %+v", c)
	}
	if status, body := custodyOnPage(t, b, ""); status != "200" || !strings.Contains(string(body), `"needed":false`) {
		t.Errorf("once signed, the custody line is answered %s %s", status, body)
	}
	b.d.background.Wait()
	if n := b.d.pushIdentityRecords(time.Now()); n == 0 && !bp.d.members.UserState(rm.user, nil).Machines[rm.old].Retired {
		t.Fatal("no colleague acknowledged the restored machine's records once its passkey signed")
	}
	if ms := bp.d.members.UserState(rm.user, nil).Machines[rm.old]; !ms.Retired {
		t.Fatalf("the colleague did not take the old key's retirement once the passkey signed: %+v", ms)
	}
	if _, err := bp.d.pullFrom(b.addr); err != nil {
		t.Fatal(err)
	}
	if !has(t, bp, room.RoomID, "UNDER THE NEW KEY") {
		t.Error("the colleague does not hold the restored machine's turn once its passkey signed")
	}
}

// A restored machine that waits for its user's passkey says that it was restored, that
// colleagues refuse it until the user signs, and where to sign: in /cogmer:self-status and each
// Claude Code session's first hook, on its own page, and on its hosted page's reading of its chain. Once the
// passkey signs, the mark goes and nothing says it (D-373, the user's passkey attests where each
// of their machines runs; D-367, a machine restored from a copy taken while it ran is given a new
// key).
func TestARestoredMachineSaysItWasRestoredAndWhereToSign(t *testing.T) {
	rm := restoreAfterLoss(t)
	b := rm.b
	b.use(t)
	text := restoredText()
	for _, want := range []string{"was restored with a new key", "colleagues' machines refuse it until your passkey signs where it runs",
		"keeps everything it holds", "run /cogmer:self-machines and tap Sign with my passkey"} {
		if !strings.Contains(text, want) {
			t.Errorf("the restored machine's line lacks %q:\n%s", want, text)
		}
	}
	// The notice reads no identity file of an older data version, which the daemon and the
	// commands migrate first, and leaves the mark for the session after they have.
	if dataVersion > 0 {
		if err := os.WriteFile(dataVersionPath(), []byte(strconv.Itoa(dataVersion-1)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := restoredNotice(); got != "" {
			t.Errorf("the notice read data of an older version and said %q", got)
		}
		if _, err := os.Stat(restoredMarkPath(b.d.home)); err != nil {
			t.Errorf("the notice removed the mark on data of an older version: %v", err)
		}
	}
	if err := writeDataVersion(dataVersion); err != nil {
		t.Fatal(err)
	}
	if got := restoredNotice(); got != "cogmer: "+text {
		t.Errorf("the session's first hook is given %q", got)
	}
	var out strings.Builder
	writeRestoredNotice(&out, b.d.id)
	if !strings.Contains(out.String(), text) {
		t.Errorf("/cogmer:self-status says %q", out.String())
	}
	if st := b.d.identityState(); !st.NeedsCustody || !st.Restored {
		t.Errorf("the machine's page is told %+v", st)
	}
	rec := httptest.NewRecorder()
	b.d.handleHostedChain(rec, httptest.NewRequest(http.MethodGet, "/hosted/chain", nil))
	var hc hostedChain
	if err := json.Unmarshal(rec.Body.Bytes(), &hc); err != nil || !hc.NeedsCustody || !hc.Restored {
		t.Errorf("the hosted page reads %s", rec.Body.String())
	}
	page := mustRead(t, "../../web/hosted/hosted.js")
	for _, want := range []string{"Your machine was restored with a new key", "refuse it until your passkey signs that it is your machine hosted by",
		"keeps everything it holds meanwhile", "params.has('custody')"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("the hosted page lacks %q", want)
		}
	}

	var signPage passkeyPage
	b.local(t, "/identity/custody", struct{}{}, &signPage)
	var done identityResult
	b.localSign(t, rm.pk, signPage.Credential, signPage, &done)
	if got := restoredNotice(); got != "" {
		t.Errorf("once the passkey signed, the session's first hook is given %q", got)
	}
	if _, err := os.Stat(restoredMarkPath(b.d.home)); !os.IsNotExist(err) {
		t.Errorf("the mark of the restore is still there: %v", err)
	}
	out.Reset()
	writeRestoredNotice(&out, b.d.id)
	if st := b.d.identityState(); out.Len() != 0 || st.NeedsCustody || st.Restored {
		t.Errorf("once the passkey signed, self-status says %q and the page is told %+v", out.String(), st)
	}
}

// Each Claude Code session's first hook shows the person the line for a restored machine while the
// re-key's mark is there, and never gives it to the model, since a session started for something
// else would carry it in its context (D-419, a machine given a new key after a restore waits for its
// user's passkey to sign where it runs). It runs nothing for it once the mark is gone, nor for a host
// that shows no systemMessage, where only the model would read the line.
func TestTheSessionStartHookShowsARestoredMachinesLineToThePersonAlone(t *testing.T) {
	home := t.TempDir()
	ran := filepath.Join(t.TempDir(), "ran")
	bin := standInProgram(t, t.TempDir(), "cogmer",
		`case "$1" in version) echo 9.9.9;; notice) [ "$2" = --restored ] && echo "RESTORED LINE"; echo x >> "`+ran+`";; esac`,
		"echo 9.9.9")
	if got := systemMessage(startHook(t, home, bin)); got != "" {
		t.Errorf("with no mark the hook shows %q", got)
	}
	writeFile(t, filepath.Join(home, restoredMarkFile), []byte("x\n"))
	v := startHook(t, home, bin)
	if got := systemMessage(v); got != "RESTORED LINE" {
		t.Errorf("with the mark the hook shows %q", got)
	}
	if h, _ := v["hookSpecificOutput"].(map[string]any); strings.Contains(h["additionalContext"].(string), "RESTORED LINE") {
		t.Errorf("the model is given the line: %v", h)
	}
	_ = os.Remove(ran)
	v = startHook(t, home, bin, "codex")
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), "RESTORED LINE") {
		t.Errorf("Codex's session start carries the line: %s", raw)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("Codex's session start ran the notice, whose line only the model would read")
	}
}

// A notice that hangs or is slow costs a session start at most the hook's one-second bound, and the
// session starts with no line. With a restored machine's mark and a finished install's both there,
// the install's notice waits for a later session rather than adding a second wait.
func TestASlowNoticeDelaysNoSessionStartPastItsBound(t *testing.T) {
	home := t.TempDir()
	bin := standInProgram(t, t.TempDir(), "cogmer",
		`case "$1" in version) echo 9.9.9;; notice) sleep 30; echo "LATE LINE";; esac`,
		"echo 9.9.9")
	writeFile(t, filepath.Join(home, restoredMarkFile), []byte("x\n"))
	writeFile(t, filepath.Join(home, "install-notice"), []byte("9.9.9\n"))
	start := time.Now()
	v := startHook(t, home, bin)
	took := time.Since(start)
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), "LATE LINE") {
		t.Errorf("the session start carries a line the notice wrote late: %s", raw)
	}
	// One bound: the mark checked below shows the install's notice added no second wait.
	if took > oneBoundStart {
		t.Errorf("the session start took %s with a notice that hangs", took)
	}
	t.Logf("the session start took %s with a notice that hangs", took)
	if _, err := os.Stat(filepath.Join(home, "install-notice")); err != nil {
		t.Errorf("the finished install's mark is gone, so no later session announces it: %v", err)
	}

	// The install's notice alone is bounded the same way.
	if err := os.Remove(filepath.Join(home, restoredMarkFile)); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	if got := systemMessage(startHook(t, home, bin)); got != "" {
		t.Errorf("the session start shows %q from an install notice that hangs", got)
	}
	if took := time.Since(start); took > oneBoundStart {
		t.Errorf("the session start took %s with an install notice that hangs", took)
	}
}

// A session start whose notice runs on a state directory of an earlier data version leaves the
// migration to the daemon and the commands, as a hook does, so that no session start waits on one
// (D-256, the databases are copied before the state directory is migrated).
func TestASessionStartRunsNoMigrationForItsNotice(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	if dataVersion == 0 {
		t.Skip("a build that knows no data version has nothing to upgrade to")
	}
	real := buildVersion(t, t.TempDir(), "0.0.1-notice")
	home := useHome(t)
	roomBeforeATable(t, "room-a", "kept")
	writeFile(t, filepath.Join(home, restoredMarkFile), []byte("x\n"))
	writeFile(t, filepath.Join(home, "install-notice"), []byte("0.0.1\n"))
	// The daemon a session start launches migrates by design, so the stand-in starts none and
	// hands every other subcommand to the real program.
	ran := filepath.Join(t.TempDir(), "ran")
	bin := standInProgram(t, t.TempDir(), "cogmer",
		`case "$1" in daemon) ;; notice) echo "$2" >> "`+ran+`"; exec "`+real+`" "$@";; *) exec "`+real+`" "$@";; esac`,
		"")
	v := startHook(t, home, bin)
	calls, _ := os.ReadFile(ran)
	if !strings.Contains(string(calls), "--restored") {
		t.Fatalf("the session start never ran the notice for the restored machine (%q), so this test checks nothing", calls)
	}
	if got := systemMessage(v); !strings.Contains(got, "is installed") {
		t.Errorf("the session start shows %q, not the finished install's line", got)
	}
	if _, err := os.Stat(filepath.Join(home, dataVersionFile)); err == nil {
		t.Error("the session start recorded a data version, so its notice migrated the state directory")
	}
	if backups, _ := filepath.Glob(filepath.Join(home, "backup*")); len(backups) != 0 {
		t.Errorf("the session start copied the databases for a migration: %v", backups)
	}
	if _, err := os.Stat(filepath.Join(home, restoredMarkFile)); err != nil {
		t.Errorf("the notice removed the restore's mark from data it does not read: %v", err)
	}
}

// A re-key refuses a machine that speaks for no user and a state directory whose daemon
// answers; and one that stopped between putting its key
// and its identity file in place is finished with the same key (D-367).
func TestAReKeyRefusesWhatItCannotDoAndFinishesWhatItStarted(t *testing.T) {
	closedAddrs(t)
	plain := newMachine(t)
	plain.use(t)
	if _, err := LoadIdentity(); err != nil {
		t.Fatal(err)
	}
	if _, err := rekeyStateDirectory(plain.d.home); err == nil || !strings.Contains(err.Error(), "speaks for no user") {
		t.Errorf("a machine with no user: %v", err)
	}

	a := newMachine(t)
	makePasskeyUser(t, a, newSoftPasskey(t))
	a.use(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COGMER_ADDR", l.Addr().String())
	if _, err := rekeyStateDirectory(a.d.home); err == nil || !strings.Contains(err.Error(), "daemon answers") {
		t.Errorf("with a daemon answering: %v", err)
	}
	l.Close()
	closedAddrs(t)

	copied := t.TempDir()
	copyTree(t, a.d.home, filepath.Join(copied, stateDirName))
	dir := filepath.Join(copied, stateDirName)
	setHome(t, copied)
	before, _ := os.ReadFile(filepath.Join(dir, "identity.json"))
	r, err := rekeyStateDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "identity.json"))
	// Put back the state of a re-key that put its key in place and stopped.
	if err := os.WriteFile(filepath.Join(dir, "identity.json")+rekeyNew, after, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.json"), before, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := rekeyStateDirectory(dir)
	if err != nil || again.New != r.New {
		t.Fatalf("the interrupted re-key was finished as %+v (%v), not with %s", again, err, r.New)
	}
	id, err := LoadIdentity()
	if err != nil || id.PeerID != r.New {
		t.Fatalf("the finished state directory loads as %v (%v)", id, err)
	}
}
