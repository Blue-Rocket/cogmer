package main

import (
	"encoding/json"
	"log"
	"slices"
	"sort"
	"sync"
	"time"
)

// --- vouching: a room accepts the people its verified members verified ---
//
// A user accepts a colleague's turns when the user verified the colleague, or when the colleague
// is joined to somebody the user verified by a chain of guests of the room, each two of them
// neighbours in the chain because each vouched for the other in the room (D-470, a room accepts
// the people its verified members verified). A vouch is an event in the room, signed for its user
// by one of the user's machines like every change to the guest list, and a machine posts one for
// each guest its user verified, so that the two vouches between two guests are the record that
// each verified the other. The machine that carried a vouch to this one adds nothing to it: a
// relaying machine can withhold a vouch and cannot make one, since it would need the vouching
// user's machine's key.

// vouchRow is one vouch a room's cache holds whose author and subject are on the list: its author,
// whom it vouches for, the name the author gave them, whether a counted invitation of the author's
// let them in, and the machine and sequence that signed it.
type vouchRow struct {
	Voucher, Subject, Name string
	LetIn                  bool
	Machine                string
	Sequence               int64
}

// cachedVouches is every vouch the cache holds for a room, in the order the list gives them.
func (m *Membership) cachedVouches(room string) []vouchRow {
	rows, err := m.db.Query(`SELECT voucher, subject, name, let_in, machine_key, sequence FROM room_vouches
		WHERE room_id = ? ORDER BY position`, room)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []vouchRow
	for rows.Next() {
		var v vouchRow
		var letIn int
		if rows.Scan(&v.Voucher, &v.Subject, &v.Name, &letIn, &v.Machine, &v.Sequence) == nil {
			v.LetIn = letIn != 0
			out = append(out, v)
		}
	}
	return out
}

// countingVouches is the vouches of rows whose signing machine counts for its user in the room
// now: a machine the user's records certify, which is not a cloud session, and which no removal
// this machine holds cuts off before the vouch or leaves awaiting its cutoff. A removal can arrive
// after the vouch was stored, so this is judged each time the vouches are read, and a stolen
// machine's vouch stops counting once its removal arrives (D-220, a removal is a notice, and each
// room's cutoff is an event the user's machines post).
func (m *Membership) countingVouches(room string, rows []vouchRow) []vouchRow {
	states := map[string]*UserState{}
	var out []vouchRow
	for _, v := range rows {
		st, ok := states[v.Voucher]
		if !ok {
			st = m.UserState(v.Voucher, nil)
			states[v.Voucher] = st
		}
		if _, ok := st.Machines[v.Machine]; !ok {
			continue
		}
		if st.keyStanding(v.Machine, room, v.Sequence) != keyCounts {
			continue
		}
		out = append(out, v)
	}
	return out
}

// How a guest accepted through a vouch stands to the guest next to them on the way from
// somebody the user verified.
const (
	// vouchLetInBy is a guest the guest before them let in to the room.
	vouchLetInBy = iota
	// vouchLetIn is a guest who let the guest before them in to the room.
	vouchLetIn
	// vouchKnownTo is a guest who neither let in nor was let in by the guest before them, the two
	// having verified each other outside the room.
	vouchKnownTo
)

// vouched is how a guest the user did not verify is accepted: By is the guest before them on the
// shortest way from somebody the user verified, Name the name By gave them, and How whether By let
// them in, they let By in, or neither.
type vouched struct {
	By   string
	Name string
	How  int
}

// roomTrust is whose events this machine's user accepts in one room: the user's own, those of each
// colleague the user verified, and those of each guest a chain of mutual vouches joins to one of
// them.
type roomTrust struct {
	self     string
	verified func(string) bool
	via      map[string]vouched
	// kept is, by machine key, the turns the user keeps accepting from a guest whose chain broke
	// (keptTurns).
	kept map[string]keptTurns
}

// keptTurns is a machine's turns the user keeps accepting after the chain of vouches that joined
// its user to them broke: those from Low up to Sequence, of User, whom the user reached through Through and
// knew by Name, the name the chain gave them (D-470, a room accepts the people its verified members verified).
type keptTurns struct {
	User, Through, Name string
	Low, Sequence       int64
}

// acceptsEvent reports whether the user accepts the event peer's machine signed at sequence: the
// user accepts peer now, or the event is one of the turns kept from before a chain broke.
func (t *roomTrust) acceptsEvent(peer, machine string, sequence int64) bool {
	if t.accepts(peer) {
		return true
	}
	k, ok := t.kept[machine]
	return ok && k.User == peer && k.Low <= sequence && sequence <= k.Sequence
}

// keptFrom is, for a guest the user no longer accepts but keeps turns of, the guest through whom
// the user reached them, and false for anyone else.
func (t *roomTrust) keptFrom(peer string) (string, bool) {
	if t.accepts(peer) {
		return "", false
	}
	for _, k := range t.kept {
		if k.User == peer {
			return k.Through, true
		}
	}
	return "", false
}

// accepts reports whether the user accepts peer's events in the room.
func (t *roomTrust) accepts(peer string) bool {
	if peer == t.self || t.verified(peer) {
		return true
	}
	_, ok := t.via[peer]
	return ok
}

// vouchFor is how peer is accepted through a vouch, and false for a peer the user verified, the
// user themselves and a peer the user does not accept.
func (t *roomTrust) vouchFor(peer string) (vouched, bool) {
	if peer == t.self || t.verified(peer) {
		return vouched{}, false
	}
	v, ok := t.via[peer]
	return v, ok
}

// directTrust is a roomTrust with no vouches, for a room whose guest list is room_guests, where
// only the user and the colleagues they verified are accepted.
func directTrust(self string, verified func(string) bool) *roomTrust {
	return &roomTrust{self: self, verified: verified, via: map[string]vouched{}}
}

// trustFrom computes a roomTrust from a room's counted vouches. Two guests are neighbours when
// each vouched for the other, and the guests accepted through vouches are those a chain of
// neighbours reaches from the user or from a guest the user verified. Each is reached the shortest
// way, and among ways of one length, the way that says most of how they came in, then through the
// neighbour whose identifier sorts first, so that what the user is shown does not depend on the order
// the vouches arrived in.
func trustFrom(self string, verified func(string) bool, rows []vouchRow) *roomTrust {
	t := directTrust(self, verified)
	type edge struct{ from, to string }
	named := map[edge]vouchRow{}
	nodes := map[string]bool{}
	for _, r := range rows {
		named[edge{r.Voucher, r.Subject}] = r
		nodes[r.Voucher], nodes[r.Subject] = true, true
	}
	neighbours := map[string][]string{}
	// The user's own vouches lead nowhere: whom the user accepts themselves is whom they verify
	// now, and a vouch of theirs for a colleague they have since forgotten would otherwise bring the
	// colleague back to them. Their vouches still count for everyone else.
	for e := range named {
		if e.from == self || e.to == self {
			continue
		}
		if _, back := named[edge{e.to, e.from}]; back {
			neighbours[e.from] = append(neighbours[e.from], e.to)
		}
	}
	for n := range neighbours {
		sort.Strings(neighbours[n])
	}
	seen := map[string]bool{}
	var queue []string
	var start []string
	for n := range nodes {
		if n != self && verified(n) {
			start = append(start, n)
		}
	}
	sort.Strings(start)
	for _, n := range start {
		seen[n] = true
		queue = append(queue, n)
	}
	// The chain is walked a length at a time, so that each guest reached at one length is given the
	// best of the ways of that length: through a neighbour who let them in, then one they let in, then
	// one who only vouched for them, and among those the neighbour whose identifier sorts first. A
	// guest let in by one colleague and later vouched for by another, who verified them in another
	// room, is then still described as let in by the first.
	for len(queue) > 0 {
		best := map[string]vouched{}
		var next []string
		for _, n := range queue {
			for _, m := range neighbours[n] {
				if seen[m] {
					continue
				}
				out, back := named[edge{n, m}], named[edge{m, n}]
				how := vouchKnownTo
				switch {
				case out.LetIn:
					how = vouchLetInBy
				case back.LetIn:
					how = vouchLetIn
				}
				v := vouched{By: n, Name: out.Name, How: how}
				cur, ok := best[m]
				if !ok {
					next = append(next, m)
				}
				if !ok || v.How < cur.How || (v.How == cur.How && v.By < cur.By) {
					best[m] = v
				}
			}
		}
		sort.Strings(next)
		for _, m := range next {
			seen[m] = true
			t.via[m] = best[m]
		}
		queue = next
	}
	return t
}

// RoomTrust is whose events the user self accepts in a room, from what this machine has cached of
// the room's events and of the user's colleagues. A room whose guest list is room_guests holds no
// vouches, and accepts the user and the colleagues they verified.
func (m *Membership) RoomTrust(room, self string) *roomTrust {
	if room == "" || !m.EventListed(room) {
		return directTrust(self, m.IsVerified)
	}
	t := trustFrom(self, m.IsVerified, m.countingVouches(room, m.cachedVouches(room)))
	t.kept = m.chainKept(room)
	return t
}

// trustIn is whose events this machine's user accepts in a room. The user's own machine's key is
// the user's too (isSelf).
func (d *Daemon) trustIn(room string) *roomTrust {
	t := d.members.RoomTrust(room, d.id.Peer())
	own := d.id.PeerID
	verified := t.verified
	t.verified = func(p string) bool { return p == own || verified(p) }
	return t
}

// vouchText is how a guest accepted through a vouch is described beside the name they are shown
// by, with byName the name the user knows the guest before them by: "let in by Tara", "who let in
// Cleo", or "vouched for by Cleo".
func vouchText(v vouched, byName string) string {
	switch v.How {
	case vouchLetInBy:
		return "let in by " + byName
	case vouchLetIn:
		return "who let in " + byName
	}
	return "vouched for by " + byName
}

// vouchNames is, for each guest accepted through a vouch, the name they are shown by and how they
// stand to the guest before them, in names the user knows: a guest the user verified or named by
// the name the user gave, the user as "you", and a guest accepted through a vouch by the name the
// guest before them gave, or else by the name the user's own lists show them by.
func (m *Membership) vouchNames(t *roomTrust) (name map[string]string, text map[string]string) {
	var users []string
	for u, v := range t.via {
		users = append(users, u, v.By)
	}
	for _, k := range t.kept {
		users = append(users, k.User, k.Through)
	}
	shown := m.shownAs(users)
	// A name given through a vouch that looks like any other name somebody could be shown or recognized
	// by, the user's own name, "you", a name the user gave, a name derived from a key, a colleague's claim
	// and another name given through a vouch included, compared as nameKey writes names, is shown with the
	// end of the key, so that a guest in the chain cannot show somebody as a colleague the user knows, and
	// a sentence naming them is never read as one about the user (D-471, a guest accepted through a chain
	// is shown by the name the guest who verified them gave them; D-316, a colleague the user has not named
	// is shown by their claim).
	table := m.names()
	taken := map[string]int{nameKey("you"): 1}
	for k, n := range table.taken {
		taken[k] += n
	}
	// own is each name in taken that is u's own, so that a name is compared with everybody else's.
	own := func(u string) map[string]int {
		out := map[string]int{nameKey(PeerName(u)): 1}
		if !m.Knows(u) {
			out[nameKey(shown[u])]++
		} else if c := table.called[u]; c != "" {
			out[nameKey(c)]++
		}
		return out
	}
	counted := map[string]bool{}
	for _, u := range users {
		if u == t.self || m.Knows(u) || counted[u] {
			continue
		}
		counted[u] = true
		for k, n := range own(u) {
			taken[k] += n
		}
	}
	given := map[string]string{}
	for u, v := range t.via {
		if n := shownName(v.Name); n != "" {
			given[u] = n
		}
	}
	for _, k := range t.kept {
		if _, ok := given[k.User]; !ok && k.Name != "" && !t.accepts(k.User) {
			given[k.User] = k.Name
		}
	}
	for _, n := range given {
		taken[nameKey(n)]++
	}
	// toldApart is n, given to u through a vouch, with the end of u's key where anybody else could be
	// shown or recognized by a name that looks like it.
	toldApart := func(u, n string) string {
		theirs := own(u)[nameKey(n)] + 1
		if taken[nameKey(n)] > theirs {
			return standIn(n, u, standInChars)
		}
		return n
	}
	name, text = map[string]string{}, map[string]string{}
	nameOf := func(u string) string {
		if u == t.self {
			return "you"
		}
		if _, ok := t.via[u]; ok {
			if n := given[u]; n != "" {
				return toldApart(u, n)
			}
		}
		return shown[u]
	}
	for u, v := range t.via {
		name[u] = nameOf(u)
		text[u] = vouchText(v, nameOf(v.By))
	}
	// A guest whose chain broke is described by whom the user reached them through, since only
	// their turns from before it broke are accepted.
	for _, k := range t.kept {
		if _, done := text[k.User]; done || t.accepts(k.User) {
			continue
		}
		text[k.User] = brokenChainText(nameOf(k.Through))
		if k.Name != "" {
			name[k.User] = toldApart(k.User, k.Name)
		}
	}
	return name, text
}

// brokenChainText is how a guest whose chain broke is described, with throughName the guest the user
// reached them through as the user knows them.
func brokenChainText(throughName string) string {
	return "reached through " + throughName + " before that link broke"
}

// vouchHow is how a guest accepted through a vouch stands to the guest before them, as the
// injected block names it.
func vouchHow(v vouched) string {
	switch v.How {
	case vouchLetInBy:
		return "letInBy"
	case vouchLetIn:
		return "letIn"
	}
	return "vouchedFor"
}

// injectedVouch is how a guest accepted through a vouch is given to an assistant, each part a
// field of its own, so that nothing of cogmer's is joined to a name another machine chose (D-471, a
// guest accepted through a chain is shown by the name the guest who verified them gave them).
type injectedVouch struct {
	// Name is the name the guest before them gave them, and By the guest before them as the user
	// knows them; How is "letInBy", "letIn" or "vouchedFor", or "before" for a guest whose chain
	// broke, of whom only turns from before it broke are given, Name then being how the user's lists
	// show them and By the guest the user reached them through.
	Name string `json:"name"`
	By   string `json:"by"`
	How  string `json:"how"`
}

// injectedVouches is injectedVouch for every guest t accepts through a vouch.
func (m *Membership) injectedVouches(t *roomTrust) map[string]*injectedVouch {
	name, _ := m.vouchNames(t)
	byName := func(u string) string {
		if u == t.self {
			return "you"
		}
		if n, ok := name[u]; ok {
			return n
		}
		return m.shownAs([]string{u})[u]
	}
	out := map[string]*injectedVouch{}
	for u, v := range t.via {
		out[u] = &injectedVouch{Name: name[u], By: byName(v.By), How: vouchHow(v)}
	}
	for _, k := range t.kept {
		if _, done := out[k.User]; done || t.accepts(k.User) {
			continue
		}
		n := name[k.User]
		if n == "" {
			n = m.shownAs([]string{k.User})[k.User]
		}
		out[k.User] = &injectedVouch{Name: n, By: byName(k.Through), How: "before"}
	}
	return out
}

// --- posting vouches ---

// postVouches posts, in each room whose structure this machine holds and whose list has its user
// on it, a vouch for each other guest its user verified and has vouched for there from none of the
// user's machines, with the name the user gave them, and is run on the identity loop's every pass
// (D-470, a room accepts the people its verified members verified). A cloud session posts none,
// since it holds no room's structure, and neither does a machine that is removed. A vouch stays
// once posted: it counts while its author and its subject are both on the list, so a revocation
// is what ends it. It returns how many it posted.
func (d *Daemon) postVouches() int {
	id := d.id
	if !id.HasUser() || id.Chain.Task != nil || d.cloud != nil {
		return 0
	}
	if !d.members.UserState(id.User, id.Chain).Current(id.PeerID) {
		return 0
	}
	rooms, err := d.heldRooms()
	if err != nil {
		return 0
	}
	posted := 0
	for _, room := range rooms {
		if !d.members.EventListed(room.RoomID) {
			continue
		}
		posted += d.postRoomVouches(room)
	}
	return posted
}

// postRoomVouches is postVouches for one room.
func (d *Daemon) postRoomVouches(room Room) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	me := d.id.User
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		return 0
	}
	g, _, err := d.resolveRoomGuests(store, room.RoomID)
	if err != nil {
		return 0
	}
	// A removal of a machine that vouched arrives with the user's records, not as an event of the
	// room, so a chain it breaks is noticed here.
	d.checkChains(store, g, room.RoomID, nil, false)
	// A change of the user's that a conflict at its machine's sequence voided is carried again first.
	if d.repostQuarantined(store, room) > 0 {
		if g, err = d.refreshGuestList(store, room.RoomID); err != nil {
			return 0
		}
	}
	if !g.Admitted[me] {
		return 0
	}
	// A vouch of the user's that rests on a verification the user has since forgotten, such as one a
	// copied machine key posted again in a room joined after the forgetting, or one resting on a
	// confirmation the copied key kept unseen from before it, is withdrawn with the forgetting the
	// user's passkey approved, which every machine reads (D-470; D-496; D-498).
	withdrew := false
	forgot := d.members.forgettings(me)
	sent := map[string]bool{}
	for _, v := range g.Vouches {
		if v.Author != me || sent[v.Subject+"\x00"+v.Verification] {
			continue
		}
		for _, f := range forgot[v.Subject] {
			if slices.Contains(f.Forgets, v.Verification) || v.VerifiedAt < f.through() {
				for _, r := range f.Forgets {
					sent[v.Subject+"\x00"+r] = true
				}
				if _, err := d.appendVouchWithdrawal(store, room, v.Subject, f); err != nil {
					log.Printf("guests: could not withdraw a vouch for %s in %s: %v", PeerName(v.Subject), room.RoomName, err)
				} else {
					withdrew = true
				}
				break
			}
		}
	}
	if withdrew {
		if g, err = d.refreshGuestList(store, room.RoomID); err != nil {
			return 0
		}
	}
	// A vouch of the user's counts as made only while its machine counts, so a vouch a removed
	// machine signed, or one that shares its machine's sequence with another event, is made again.
	made := map[string]bool{}
	var mine []vouchRow
	for _, v := range g.Vouches {
		if v.Author == me {
			mine = append(mine, vouchRow{Voucher: v.Author, Subject: v.Subject, Machine: v.Machine, Sequence: v.Sequence})
		}
	}
	for _, v := range d.members.countingVouches(room.RoomID, mine) {
		made[v.Subject] = true
	}
	// Only a colleague the user's lists hold a passkey's confirmation of a link from is vouched
	// for, since that is the one way a colleague is verified (D-451, a colleague is verified only by
	// an invitation link and its reply, each confirmed with a passkey), and the vouch carries that
	// confirmation, without which it counts for nobody (D-496).
	proofs := d.members.verifications(me)
	var owed []string
	for u, on := range g.Admitted {
		if on && u != me && !made[u] && proofs[u] != nil && d.members.IsVerified(u) {
			owed = append(owed, u)
		}
	}
	sort.Strings(owed)
	posted := 0
	for _, u := range owed {
		if _, err := d.appendVouch(store, room, u, d.members.Label(u), proofs[u]); err != nil {
			log.Printf("guests: could not vouch for %s in %s: %v", PeerName(u), room.RoomName, err)
			continue
		}
		posted++
	}
	if posted > 0 {
		d.notify()
	}
	return posted
}

// appendVouch writes a vouch for user, with the name the user gave them and the confirmation of the
// link that verified them, as the room's next event from this machine, and caches the list it
// leaves. Called with d.mu held.
func (d *Daemon) appendVouch(store *Store, room Room, user, name string, verified *LinkConfirm) (*Event, error) {
	if len(name) > maxVouchName {
		name = ""
	}
	if err := verifyVerification(d.id.User, user, verified); err != nil {
		return nil, err
	}
	// A vouch carries only what proves the verification, never the link, which names the room it
	// invited to and its sender's address (D-497).
	raw, err := json.Marshal(vouchContent{Format: vouchFormat, User: user, Name: name, Verified: verified.withoutLink()})
	if err != nil {
		return nil, err
	}
	ev, err := d.appendLocal(store, room, "", GuestVouch, string(raw), nil)
	if err != nil {
		return nil, err
	}
	if _, err := d.refreshGuestList(store, room.RoomID); err != nil {
		return ev, err
	}
	return ev, nil
}

// appendVouchWithdrawal writes, as the room's next event from this machine, the withdrawal of the
// user's vouches for user that rest on a verification the forgetting f undid. Called with d.mu held.
func (d *Daemon) appendVouchWithdrawal(store *Store, room Room, user string, f forgetValue) (*Event, error) {
	if err := f.check(d.id.User, user); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(vouchContent{Format: vouchFormat, User: user, Forgotten: &vouchForgetting{Forgets: f.Forgets, Proof: f.Proof}})
	if err != nil {
		return nil, err
	}
	return d.appendLocal(store, room, "", GuestVouch, string(raw), nil)
}

// --- whose turns are held back, for the page ---

// heldBack records, for each room, the guests whose events this machine refused because its user
// does not accept them, and when it last did, so that the page names them and says what clears it
// (§25, verification is a gate, not a label). It is held in memory: the next refusal after a
// restart records a guest again.
type heldBack struct {
	mu    sync.Mutex
	rooms map[string]map[string]time.Time
}

// maxHeldBack is the most guests heldBack records for one room. Only guests on the room's list are
// recorded, so the bound only matters for a list grown without limit.
const maxHeldBack = 64

func (h *heldBack) note(room, peer string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms == nil {
		h.rooms = map[string]map[string]time.Time{}
	}
	if h.rooms[room] == nil {
		h.rooms[room] = map[string]time.Time{}
	}
	if _, ok := h.rooms[room][peer]; !ok && len(h.rooms[room]) >= maxHeldBack {
		return
	}
	h.rooms[room][peer] = time.Now()
}

// of is the guests whose events were refused in room, sorted.
func (h *heldBack) of(room string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for p := range h.rooms[room] {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// --- turns kept when a chain breaks ---

// heldThrough is, for each machine that signed an event of user in room, the first and last
// sequences of the unbroken run this store holds from the lowest it holds. A machine signs whatever sequence it
// chooses, so a sequence past a gap could later be filled with a turn written after a chain broke,
// and only a run with no gap is known to have been written before (checkChains).
func (s *Store) heldThrough(room, user string) (map[string][2]int64, error) {
	rows, err := s.db.Query(`SELECT COALESCE(signer, peer_id), peer_sequence FROM events
		WHERE room_id = ? AND peer_id = ? ORDER BY COALESCE(signer, peer_id), peer_sequence`, room, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][2]int64{}
	broken := map[string]bool{}
	for rows.Next() {
		var machine string
		var seq int64
		if err := rows.Scan(&machine, &seq); err != nil {
			return nil, err
		}
		run, ok := out[machine]
		switch {
		case !ok:
			out[machine] = [2]int64{seq, seq}
		case broken[machine] || seq == run[1]:
		case seq == run[1]+1:
			out[machine] = [2]int64{run[0], seq}
		default:
			broken[machine] = true
		}
	}
	return out, rows.Err()
}

// chainKept is the turns this machine's user keeps accepting in room from guests whose chain broke,
// by machine key.
func (m *Membership) chainKept(room string) map[string]keptTurns {
	out := map[string]keptTurns{}
	rows, err := m.db.Query(`SELECT machine_key, user, low, sequence, through, name FROM chain_kept WHERE room_id = ?`, room)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var machine string
		var k keptTurns
		if rows.Scan(&machine, &k.User, &k.Low, &k.Sequence, &k.Through, &k.Name) == nil {
			out[machine] = k
		}
	}
	return out
}

// keepChainTurns records that the user keeps accepting user's turns from machine from low up to
// sequence, reached through through from root and known by name. A run recorded before is widened,
// never narrowed.
func (m *Membership) keepChainTurns(room, machine, user, through, root, name string, low, sequence int64) error {
	_, err := m.db.Exec(`INSERT INTO chain_kept (room_id, machine_key, user, low, sequence, through, root, name) VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(room_id, user, machine_key) DO UPDATE SET low = MIN(chain_kept.low, excluded.low),
			sequence = MAX(chain_kept.sequence, excluded.sequence), through = excluded.through,
			root = excluded.root, name = excluded.name`, room, machine, user, low, sequence, through, root, name)
	return err
}

// chainState is the vouches that counted when each room's chains were last looked at, so that a
// chain that breaks is noticed (checkChains). It is held in memory, and the vouches the guest list's
// cache held stand in for it after a restart.
type chainState struct {
	mu    sync.Mutex
	rooms map[string][]vouchRow
}

func (c *chainState) swap(room string, rows []vouchRow) ([]vouchRow, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rooms == nil {
		c.rooms = map[string][]vouchRow{}
	}
	prev, ok := c.rooms[room]
	c.rooms[room] = rows
	return prev, ok
}

// checkChains notices each guest the user accepted through a chain of vouches and no longer does,
// because a guest in the chain was revoked or a machine that vouched was removed, and keeps
// accepting the turns that guest wrote before the chain broke: up to the cutoff a revocation of
// theirs names (D-236, a revocation names the last turn of each of the revoked user's machines that
// counts), and through the unbroken run of each machine of theirs this machine holds (D-470, a room
// accepts the people its verified members verified). Whom the user verified is the same on both sides of
// the comparison, so forgetting a colleague keeps nothing. old is the vouches the cache held before
// a change to the list, which stand in for the last look when this daemon has not looked at the
// room since it started. Called with d.mu held.
func (d *Daemon) checkChains(store *Store, g *GuestList, room string, old []vouchRow, haveOld bool) {
	if g == nil || !d.id.HasUser() {
		return
	}
	cur := d.members.countingVouches(room, d.members.cachedVouches(room))
	prev, ok := d.chains.swap(room, cur)
	if !ok {
		if !haveOld {
			return
		}
		prev = old
	}
	// Only a chain a revocation broke keeps anything. A vouch that stopped counting because its
	// machine was removed with a cutoff before it never counted, and one awaiting its machine's
	// cutoff counts again once the cutoff falls after it, as a removed machine's turns do (D-220, a
	// removal is a notice, and each room's cutoff is an event the user's machines post); a vouch that
	// shares its machine's sequence with another event counts for nobody.
	held := map[[2]any]bool{}
	for _, r := range cur {
		held[[2]any{r.Machine, r.Sequence}] = true
	}
	var revokedOnly []vouchRow
	for _, r := range d.members.countingVouches(room, prev) {
		if held[[2]any{r.Machine, r.Sequence}] || !g.Admitted[r.Voucher] || !g.Admitted[r.Subject] {
			revokedOnly = append(revokedOnly, r)
		}
	}
	self, own := d.id.Peer(), d.id.PeerID
	verified := func(p string) bool { return p == own || d.members.IsVerified(p) }
	before, after := trustFrom(self, verified, revokedOnly), trustFrom(self, verified, cur)
	for u, v := range before.via {
		if after.accepts(u) {
			continue
		}
		// The guest through whom the user reached them is the guest the revocation took out of the
		// room, the one nearest the user when the way back towards somebody the user verified passes
		// more than one, since that is the link that broke; failing one, it is the nearest on the
		// way back whom the user still accepts. The root is the colleague the user verified at the
		// start of the chain.
		through, root, revoked := v.By, v.By, ""
		if on, ever := g.Admitted[v.By]; ever && !on {
			revoked = v.By
		}
		for steps := 0; steps <= len(before.via); steps++ {
			next, ok := before.via[root]
			if !ok {
				break
			}
			if !after.accepts(through) {
				through = next.By
			}
			root = next.By
			if on, ever := g.Admitted[root]; ever && !on {
				revoked = root
			}
		}
		if revoked != "" && revoked != u {
			through = revoked
		}
		runs, err := store.heldThrough(room, u)
		if err != nil {
			continue
		}
		// A revocation's cutoff names machines its maker chose, so only machines the guest's records
		// certify are kept from it.
		machines := d.members.UserState(u, nil).Machines
		for machine, seq := range g.Cutoffs[u] {
			if _, ok := machines[machine]; !ok {
				continue
			}
			run, ok := runs[machine]
			if !ok {
				run = [2]int64{1, seq}
			}
			run[1] = max(run[1], seq)
			runs[machine] = run
		}
		for machine, run := range runs {
			if err := d.members.keepChainTurns(room, machine, u, through, root, shownName(v.Name), run[0], run[1]); err != nil {
				log.Printf("guests: could not keep the turns of %s in %s: %v", PeerName(u), room, err)
			}
		}
		if len(runs) > 0 {
			log.Printf("guests: the chain through %s to %s broke in %s; their turns up to now stay", PeerName(through), PeerName(u), room)
		}
	}
}
