package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"sort"
)

// What a user's identity records add up to. Every receiver holding the same
// records for a user computes the same state from them, whatever order they
// arrived in, with no clock and no server, because nothing here reads anything
// but the records (D-224, a conflict between identity records goes to the higher serial, then to the lowest hash). That is what lets records
// travel from any peer in any order and still settle (D-222, a machine tells
// every machine it knows of each machine it adds).
//
// A record's hash is used here only once the record has verified. A record under
// a scheme this build does not know hashes to zero, which is the lowest hash and
// would win every tie it entered.

// Claim is what D-224 (a conflict between identity records goes to the higher serial, then to
// the lowest hash) needs to know of one of a machine's records to rank it against another.
type Claim struct {
	Serial uint64
	Hash   [32]byte
}

// Prevails reports whether a wins over b: the higher serial, which only the machine the records
// name sets, then the lower hash. The hash is the last resort because it is the one thing every
// receiver sees alike and no signer can choose usefully, so two identical claims prevail over
// neither. A removal notice is not ranked against anything: every one that verifies removes its
// machine (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
func Prevails(a, b Claim) bool {
	if a.Serial != b.Serial {
		return a.Serial > b.Serial
	}
	return bytes.Compare(a.Hash[:], b.Hash[:]) < 0
}

// RecordSet is every identity record a receiver holds for one user.
type RecordSet struct {
	Custody  []MachineCustody `json:"custody"`
	Removals []Removal        `json:"removals"`
}

type MachineState struct {
	// Custody is the machine's custody record that prevails among those that verify: the highest
	// serial, then the lowest hash (D-224, a conflict between identity records goes to the higher
	// serial, then to the lowest hash).
	Custody MachineCustody
	Removed bool
	// Retired is set for a removed machine whose every removal is a retirement, whose events
	// count up to the retirement's cutoffs (D-367, a machine restored from a copy taken while it
	// ran is given a new key, and its old key is retired).
	Retired bool
}

// Discarded is a record that failed a check or lost a conflict, kept with its
// reason so that the room page can show it and a test can name it.
type Discarded struct {
	Hash   [32]byte
	Kind   string // "custody" or "removal"
	Reason string
}

type UserState struct {
	User string
	// Machines holds each machine of the user that a custody record verifies for (D-445, a
	// machine's certificate is the custody record its user's passkey signs, and a user has no
	// shared key).
	Machines  map[string]*MachineState
	Removals  map[[32]byte]Removal // every valid removal, by hash
	Discarded []Discarded
	// Tasks holds each cloud task key of the user that a verified passkey certificate this
	// machine holds or was given names (D-386, a cloud task is certified by one passkey assertion
	// that also approves it for its first room). Resolve sets none; Membership.UserState does.
	Tasks map[string]bool
	// Cutoffs is every cutoff of one of the user's removed keys that this machine holds in any
	// room, as the rooms' events posted them (D-220, a removal is a notice, and each room's cutoff
	// is an event the user's machines post). Resolve sets none; Membership.UserState does.
	Cutoffs []RoomCutoff
}

// RoomCutoff is a cutoff event as a receiver judges it: in Room, the last of Machine's sequences
// that counts under the removal notice whose hash is Notice, posted by the key Poster as its event
// PosterSeq of the room.
type RoomCutoff struct {
	Room      string
	Machine   string
	Notice    [32]byte
	Last      int64
	Poster    string
	PosterSeq int64
}

// keyStanding is how an event of one of the user's keys stands under the user's removal notices
// and the room's cutoffs.
type keyStanding int

const (
	// keyCounts is an event of a key no notice removes, or of a removed key at or before every
	// cutoff that counts, once each notice that removes it and is not a retirement has a cutoff in
	// the room.
	keyCounts keyStanding = iota
	// keyAwaitingCutoff is an event of a removed key at or before every cutoff that counts in
	// the room while some notice that removes the key has none there, which is held from every
	// assistant until one arrives (D-221, an event whose removal notices the receiver lacks is
	// withheld from the assistant until fetched).
	keyAwaitingCutoff
	// keyPastCutoff is an event past a cutoff that counts, which never counts, since a cutoff
	// only moves earlier (D-220).
	keyPastCutoff
)

// keyStanding is how the event with this sequence in room, signed by key, stands. Of the cutoffs
// for key in room that follow from a notice removing key that is not a retirement, which where the
// notice names a cutoff in the room is that cutoff alone, the lowest applies, and a cutoff counts as any event does: when its poster, one of the user's machines,
// counts at the cutoff's own sequence, so that a cutoff posted before its poster's later removal
// still counts and one posted after it counts only within the poster's own cutoff (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post) (D-444, each machine of the user that finds no cutoff following from a removal notice in a room whose structure it holds posts one). Of the cutoffs that follow from a retirement, which each of the user's machines posts
// at the last of the old key's events it holds, the highest that counts applies, so that a turn the
// old key wrote counts once any machine of the user's holds it, and no event the old key signs
// later counts (D-367, a machine restored from a copy taken while it ran is given a new key, and
// its old key is retired). A retirement holds nothing back while it has no cutoff.
func (s *UserState) keyStanding(key, room string, sequence int64) keyStanding {
	return s.standingOf(key, room, sequence, map[string]bool{})
}

// standingOf is keyStanding with the keys whose standing is being decided further up, so that a
// cutoff whose poster's own standing depends on it, such as a removed machine's cutoff of itself,
// counts for nothing.
func (s *UserState) standingOf(key, room string, sequence int64, deciding map[string]bool) keyStanding {
	var notices [][32]byte
	retired := false
	for h, r := range s.Removals {
		if r.Machine != key {
			continue
		}
		if r.Retires() {
			retired = true
		} else {
			notices = append(notices, h)
		}
	}
	if len(notices) == 0 && !retired {
		return keyCounts
	}
	deciding[key] = true
	defer delete(deciding, key)
	covered := map[[32]byte]bool{}
	lowest, found := int64(0), false
	highest, bounded := int64(0), false
	for _, c := range s.Cutoffs {
		if c.Room != room || c.Machine != key {
			continue
		}
		r, ok := s.Removals[c.Notice]
		if !ok || r.Machine != key {
			continue
		}
		// Where the notice names a cutoff, only that cutoff follows from it, whoever posts another
		// (D-220).
		if !r.Retires() && !r.takesCutoff(room, c.Last) {
			continue
		}
		if _, ok := s.Machines[c.Poster]; !ok || deciding[c.Poster] {
			continue
		}
		if s.standingOf(c.Poster, room, c.PosterSeq, deciding) != keyCounts || s.unboundedRetired(c.Poster, room, deciding) {
			continue
		}
		if r.Retires() {
			if !bounded || c.Last > highest {
				highest, bounded = c.Last, true
			}
			continue
		}
		covered[c.Notice] = true
		if !found || c.Last < lowest {
			lowest, found = c.Last, true
		}
	}
	if (found && sequence > lowest) || (bounded && sequence > highest) {
		return keyPastCutoff
	}
	for _, h := range notices {
		if !covered[h] {
			return keyAwaitingCutoff
		}
	}
	return keyCounts
}

// unboundedRetired reports whether key is retired and no cutoff following from its retirement counts
// in room yet. Such a key's events count, but a cutoff it posts counts for nothing, since whoever
// else holds the old key could otherwise mark another removed machine's events, or stop the user's
// machines posting a cutoff of their own for it (D-367, a machine restored from a copy taken while
// it ran is given a new key, and its old key is retired).
func (s *UserState) unboundedRetired(key, room string, deciding map[string]bool) bool {
	retired := false
	for _, r := range s.Removals {
		if r.Machine == key && r.Retires() {
			retired = true
			break
		}
	}
	if !retired {
		return false
	}
	deciding[key] = true
	defer delete(deciding, key)
	for _, c := range s.Cutoffs {
		if c.Room != room || c.Machine != key {
			continue
		}
		if r, ok := s.Removals[c.Notice]; !ok || r.Machine != key || !r.Retires() {
			continue
		}
		if _, ok := s.Machines[c.Poster]; !ok || deciding[c.Poster] {
			continue
		}
		if s.standingOf(c.Poster, room, c.PosterSeq, deciding) == keyCounts && !s.unboundedRetired(c.Poster, room, deciding) {
			return false
		}
	}
	return true
}

// PastCutoff reports whether the event with this sequence in room, signed by key, is past a
// cutoff that counts, which no later record can make count unless it is a retirement's, whose
// bound a higher cutoff that counts moves later (D-367). An event that is not is stored, and
// one awaiting a cutoff is shown and held from every assistant until the cutoff arrives (D-221).
func (s *UserState) PastCutoff(key, room string, sequence int64) bool {
	return s.keyStanding(key, room, sequence) == keyPastCutoff
}

// shortHash names a record in a reason. Eight bytes tell records apart for a
// person reading the room page; the full hash is in Discarded.Hash.
func shortHash(h [32]byte) string { return hex.EncodeToString(h[:8]) }

// Resolve computes the state of user's identity from rs. The caller reruns Resolve over the whole
// set whenever it grows rather than carrying a verdict forward, since a removal can arrive before
// the custody record of the machine it removes.
//
// Of several custody records of one machine, the highest serial wins, then the lowest hash, so
// that renaming a machine, which the machine signs with its next serial, always changes its name
// everywhere (D-224, a conflict between identity records goes to the higher serial, then to the
// lowest hash). Custody records of different machines never compete.
func Resolve(user string, rs RecordSet) *UserState {
	s := &UserState{
		User:     user,
		Machines: map[string]*MachineState{},
		Removals: map[[32]byte]Removal{},
	}
	discard := func(h [32]byte, kind, reason string) {
		s.Discarded = append(s.Discarded, Discarded{Hash: h, Kind: kind, Reason: reason})
	}

	// 1. Custody records, each checked against the user's passkey and the machine it names.
	byMachine := map[string]map[[32]byte]MachineCustody{}
	for _, c := range rs.Custody {
		h := c.Hash()
		if c.User != "" && c.User != user {
			discard(h, "custody", "the custody record is for another user")
			continue
		}
		if err := c.VerifyFor(user, c.Machine); err != nil {
			discard(h, "custody", err.Error())
			continue
		}
		if byMachine[c.Machine] == nil {
			byMachine[c.Machine] = map[[32]byte]MachineCustody{}
		}
		keepLeastSigned(byMachine[c.Machine], h, c, func(c MachineCustody) string {
			return c.Signature + "." + assertionOrder(c.Assertion)
		})
	}
	for machine, recs := range byMachine {
		win := bestHash(recs, func(h [32]byte) Claim { return Claim{Serial: recs[h].Serial} })
		s.Machines[machine] = &MachineState{Custody: recs[win]}
		for h := range recs {
			if h != win {
				discard(h, "custody", fmt.Sprintf("superseded by custody record %s of the same machine", shortHash(win)))
			}
		}
	}

	// 2. Removal notices. Each is the user's passkey's word, so one that verifies under
	// the user's key counts, whatever machine it names.
	for _, r := range rs.Removals {
		h := r.Hash()
		if r.User != user {
			discard(h, "removal", "removal is for another user")
			continue
		}
		if err := r.Verify(); err != nil {
			discard(h, "removal", err.Error())
			continue
		}
		s.Removals[h] = r
	}

	// 3. Every valid removal takes effect. A removal and the custody record it ends are not in
	// conflict, since the removal presupposes the record (D-224, a conflict between identity records goes to the higher serial, then to the lowest hash). A removal of a machine with no
	// custody record here stays in Removals, so the machine is removed when its record arrives
	// and Resolve runs again.
	for _, r := range s.Removals {
		m, ok := s.Machines[r.Machine]
		if !ok || m.Removed {
			continue
		}
		m.Removed = true
		m.Retired = onlyRetired(r.Machine, s.Removals)
	}

	sort.Slice(s.Discarded, func(i, j int) bool {
		a, b := s.Discarded[i], s.Discarded[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if c := bytes.Compare(a.Hash[:], b.Hash[:]); c != 0 {
			return c < 0
		}
		return a.Reason < b.Reason
	})
	return s
}

// assertionOrder writes an assertion as one string, so that of two copies of one
// record whose assertions differ the lesser is kept, whichever came first.
func assertionOrder(a *Assertion) string {
	if a == nil {
		return ""
	}
	return a.AuthenticatorData + "." + a.ClientDataJSON + "." + a.Signature
}

// onlyRetired reports whether every removal of machine is a retirement, whose events count up
// to the retirement's cutoffs (D-367, a machine restored from a copy taken while it ran is given
// a new key, and its old key is retired). A removal beside a retirement limits the machine as it
// would alone, since a cutoff only moves earlier (D-220, a removal is a notice, and each room's cutoff is an event
// the user's machines post).
func onlyRetired(machine string, removals map[[32]byte]Removal) bool {
	found := false
	for _, r := range removals {
		if r.Machine != machine {
			continue
		}
		if !r.Retires() {
			return false
		}
		found = true
	}
	return found
}

// keepLeastSigned stores a verified record under its hash. Two copies with one
// hash have the same signed fields, and if their signature strings differ, the
// lesser is kept so that the state does not depend on which copy came first.
func keepLeastSigned[T any](m map[[32]byte]T, h [32]byte, c T, sig func(T) string) {
	if old, ok := m[h]; ok && sig(old) <= sig(c) {
		return
	}
	m[h] = c
}

// bestHash returns the hash whose claim prevails over every other in m. Prevails
// is a total order on distinct hashes, so the result does not depend on the
// order the map yields them in.
func bestHash[T any](m map[[32]byte]T, claim func([32]byte) Claim) [32]byte {
	var win [32]byte
	found := false
	for h := range m {
		if !found {
			win, found = h, true
			continue
		}
		c, w := claim(h), claim(win)
		c.Hash, w.Hash = h, win
		if Prevails(c, w) {
			win = h
		}
	}
	return win
}

// Counts reports whether the event with this sequence in room, signed by signer
// under machine, counts. Signer is machine itself, a machine's key or a task's. An
// unknown machine's event does not count, since nothing yet says the user vouches for
// it, unless it is a task's the user's passkey certified.
func (s *UserState) Counts(machine, signer, room string, sequence int64) bool {
	if _, ok := s.Machines[machine]; !ok {
		return machine == signer && s.Tasks[signer] && s.CountsTask(signer, room, sequence)
	}
	return machine == signer && s.keyStanding(machine, room, sequence) == keyCounts
}

// Current reports whether machine is one of the user's machines that counts now: a custody record
// of it verifies and no removal notice names it (D-445, a machine's certificate is the custody
// record its user's passkey signs, and a user has no shared key).
func (s *UserState) Current(machine string) bool {
	m, ok := s.Machines[machine]
	return ok && !m.Removed
}

// Check verifies a chain that came with something signer signed, and refuses it when this state
// knows better: its machine has been removed. A chain for a machine this state has not heard of is
// accepted, because its custody record carries its own proof. A removal held for a machine whose
// custody record is not in the state still refuses the chain, since adding the chain's record to
// the records would make the machine removed.
//
// Check is for a live act: a connection, a sync request or an admission proof.
// An event's chain goes to CheckEvent instead, since an event of a removed
// machine still counts up to its cutoff (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
//
// Check reads no clock: a live act also calls LiveAt on the link.
func (s *UserState) Check(c Chain, signer string) (ChainLink, error) {
	link, err := s.CheckEvent(c, signer)
	if err != nil {
		return ChainLink{}, err
	}
	// A renewal from a machine the user has removed extends nothing (D-387, the user's machines
	// renew a cloud task's certificate for three days at a time).
	if link.Kind == KindTask && link.RenewedBy != "" {
		for _, r := range s.Removals {
			if r.Machine == link.RenewedBy {
				link.Expires = link.TaskExpires
				break
			}
		}
	}
	// Every removed machine has a removal here, so this also covers MachineState.Removed.
	for _, r := range s.Removals {
		if r.Machine == link.Machine {
			return ChainLink{}, fmt.Errorf("machine %.24s has been removed", link.Machine)
		}
	}
	return link, nil
}

// CheckEvent verifies the chain that came with an event signer signed. A machine's chain that
// carries no custody record is judged with the one this state holds for signer, and refused with
// errNoCustody when it holds none, so that the event stays on offer until the record arrives (D-419,
// a machine given a new key after a restore waits for its user's passkey to sign where it runs). It
// does not refuse a removed machine, because whether such a machine's event counts is Counts's
// question: a removed machine's events count up to its cutoff (D-220, a removal is a notice, and
// each room's cutoff is an event the user's machines post). Refusing it here would leave the event
// with no verdict to give once the user's records change.
func (s *UserState) CheckEvent(c Chain, signer string) (ChainLink, error) {
	if c.Custody == nil && !c.IsTask() {
		m, ok := s.Machines[signer]
		if !ok {
			return ChainLink{}, errNoCustody
		}
		c = c.withCustody(s.User, m.Custody)
	}
	return c.Verify(s.User, signer)
}

// errNoCustody is an event of a machine whose chain carries no custody record and of which the
// receiver holds none.
var errNoCustody = noCustodyError{}

type noCustodyError struct{}

func (noCustodyError) Error() string {
	return "no custody record that the user's passkey signed certifies the machine that signed it"
}

// Is makes an event refused for want of a custody record one that does not count, which sync
// leaves on offer.
func (noCustodyError) Is(target error) bool { return target == errNotCounting }

// MergeListChanges settles each entry of user's copied lists on one change:
// the highest counter, then the lowest hash, so every machine holding the same
// changes settles on the same value with no clock (D-228, a user's colleagues,
// verifications, labels and rooms belong to the user and are copied between the
// user's machines). A change for another user or one that does not verify
// against the key it names is ignored. Whether that key speaks for the user is
// its chain's question, which the caller has answered for each change it passes.
// A change whose counter is at or above maxListCounter is ignored, since nothing
// could outrank it and its entry would keep its value for good.
func MergeListChanges(user string, changes []ListChange) map[string]ListChange {
	out := map[string]ListChange{}
	hashes := map[string][32]byte{}
	for _, c := range changes {
		if c.User != user || c.Counter >= maxListCounter {
			continue
		}
		pub, err := PublicFromPeerID(c.Signer)
		if err != nil || c.VerifyBy(pub) != nil {
			continue
		}
		h := c.Hash()
		old, ok := out[c.Entry]
		if ok {
			oh := hashes[c.Entry]
			switch {
			case c.Counter != old.Counter:
				if c.Counter < old.Counter {
					continue
				}
			case h != oh:
				if bytes.Compare(h[:], oh[:]) > 0 {
					continue
				}
			default:
				// One change twice. Its signed fields are the same, so only a
				// differing encoding of the signature could tell the copies
				// apart, and the lesser is kept so the order they came in does
				// not show.
				if old.Signature <= c.Signature {
					continue
				}
			}
		}
		out[c.Entry] = c
		hashes[c.Entry] = h
	}
	return out
}

// maxListCounter bounds a list change's counter. A change is written one above the
// highest counter seen for its entry, so a counter at the top of its range could
// never be outranked, and one far above any a machine reaches by counting changes
// is refused rather than allowed to hold its entry forever.
const maxListCounter = uint64(1) << 62

// Lacks reports whether an event naming these removals names one this state does not hold, which
// is the test for withholding it from the assistant until they are fetched (D-221, an event whose
// removal notices the receiver lacks is withheld from the assistant until fetched).
func (s *UserState) Lacks(removals [][32]byte) bool {
	for _, h := range removals {
		if _, ok := s.Removals[h]; !ok {
			return true
		}
	}
	return false
}
