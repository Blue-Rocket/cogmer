package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
)

// What a user's identity records add up to. Every receiver holding the same
// records for a user computes the same state from them, whatever order they
// arrived in, with no clock and no server, because nothing here reads anything
// but the records (D-224, a conflict between identity records goes to the higher
// level, then to a removal, then to the lowest hash). That is what lets records
// travel from any peer in any order and still settle (D-222, a machine tells
// every machine it knows of each machine it adds).
//
// A record's hash is used here only once the record has verified. A record under
// a scheme this build does not know hashes to zero, which is the lowest hash and
// would win every tie it entered.

// Claim is what D-224 needs to know of a record to rank it against another.
type Claim struct {
	Level   Level
	Removal bool
	Hash    [32]byte
}

// Prevails reports whether a wins over b: the higher level, then a removal over
// an addition, then the lower hash. The hash is the last resort because it is
// the one thing every receiver sees alike and no signer can choose usefully, so
// two identical claims prevail over neither.
func Prevails(a, b Claim) bool {
	if a.Level != b.Level {
		return a.Level > b.Level
	}
	if a.Removal != b.Removal {
		return a.Removal
	}
	return bytes.Compare(a.Hash[:], b.Hash[:]) < 0
}

// RecordSet is every identity record a receiver holds for one user.
type RecordSet struct {
	Shared   []SharedKeyCert `json:"shared"`
	Machines []MachineCert   `json:"machines"`
	Removals []Removal       `json:"removals"`
}

type MachineState struct {
	Cert    MachineCert
	Current bool // certified under the user's current shared version
	Removed bool
	// Cutoffs maps a room to the machine's last counting sequence there, and is
	// set only for a removed machine. A room absent counts nothing.
	Cutoffs map[string]int64
	// SessionCutoffs maps a room and then a session key to the session's last
	// counting sequence there, and is set only for a removed cloud key, whose
	// sessions sign its turns (D-250, a removal of a cloud key names a cutoff for each
	// of its session keys in each room). A session key absent counts nothing.
	SessionCutoffs map[string]map[string]int64
	// Retired is set for a removed machine whose every removal is a retirement, which
	// names no cutoff, so that every event it signed counts (D-367, a machine restored
	// from a copy taken while it ran is given a new key, and its old key is retired with
	// every event it signed still counting).
	Retired bool
	// Disowned is set for a machine whose every certificate is under a shared key the
	// user disowned, which is removed from the start (D-314, a user can disown a
	// shared key they did not make, and its machines are removed from the start).
	Disowned bool
}

// counts reports whether the event with this sequence in room, signed by signer,
// which is the machine itself or one of a cloud key's sessions, counts. A cloud
// key's sessions are judged by their own cutoffs, since each numbers its own events
// and the cloud key signs none (D-249, each key that signs in a room counts its own
// sequence from 1).
func (m *MachineState) counts(signer, room string, sequence int64) bool {
	if !m.Current {
		return false
	}
	if !m.Removed || m.Retired {
		return true
	}
	var cutoff int64
	var ok bool
	if m.Cert.Kind == KindCloud {
		cutoff, ok = m.SessionCutoffs[room][signer]
	} else {
		cutoff, ok = m.Cutoffs[room]
	}
	return ok && sequence <= cutoff
}

// Discarded is a record that failed a check or lost a conflict, kept with its
// reason so that the room page can show it and a test can name it.
type Discarded struct {
	Hash   [32]byte
	Kind   string // "shared", "machine" or "removal"
	Reason string
}

type UserState struct {
	User       string
	Current    uint64            // 0 when no shared-key certificate is valid
	SharedKeys map[uint64]string // the winning shared key of each version
	// SharedCerts is the hash of the winning certificate of each version.
	SharedCerts map[uint64][32]byte
	Machines    map[string]*MachineState
	Removals    map[[32]byte]Removal // every valid removal, by hash
	Discarded   []Discarded
	// Tasks holds each cloud task key of the user that a verified passkey certificate this
	// machine holds or was given names, which no machine certificate does (D-386, a cloud task
	// with no cloud value is certified by one passkey assertion that also approves it for its
	// first room). Resolve sets none; Membership.UserState does.
	Tasks map[string]bool
	// Disowned holds each version of the winning chain whose key a later certificate
	// on that chain disowns: the one it names and every one after it before itself
	// (D-314).
	Disowned map[uint64]bool
}

// shortHash names a record in a reason. Eight bytes tell records apart for a
// person reading the room page; the full hash is in Discarded.Hash.
func shortHash(h [32]byte) string { return hex.EncodeToString(h[:8]) }

// Resolve computes the state of user's identity from rs. A record that does not
// verify yet may verify once another arrives, such as a machine certificate
// whose shared-key certificate is still in transit, so the caller reruns Resolve
// over the whole set whenever it grows rather than carrying a verdict forward.
//
// Of several certificates for one machine, the one under the highest shared
// version wins, then the one with the highest serial, then the lowest hash, so
// that renaming a machine, which certifies it again under a new serial, always
// changes its name everywhere (D-224, a conflict between identity records goes
// to the higher level, then to a removal, then to the lowest hash, applied to
// one machine's own certificates).
func Resolve(user string, rs RecordSet) *UserState {
	s := &UserState{
		User:        user,
		SharedKeys:  map[uint64]string{},
		SharedCerts: map[uint64][32]byte{},
		Machines:    map[string]*MachineState{},
		Removals:    map[[32]byte]Removal{},
		Disowned:    map[uint64]bool{},
	}
	discard := func(h [32]byte, kind, reason string) {
		s.Discarded = append(s.Discarded, Discarded{Hash: h, Kind: kind, Reason: reason})
	}

	// 1. Shared-key certificates. An Ed25519 master chooses each version, and two
	// for one version with different keys are both from the master, so D-224 comes
	// down to the lowest hash. A passkey's certificates form a chain, whose longest
	// valid branch wins (D-310, a shared key's version is the length of the chain of
	// certificates that leads to it).
	if IsP256ID(user) {
		s.resolveChain(rs.Shared, discard)
	} else {
		s.resolveVersions(rs.Shared, discard)
	}

	// 2. Machine certificates, each checked against the winning shared key of
	// its version, so one signed by a key that lost in step 1 fails here.
	certsByMachine := map[string]map[[32]byte]MachineCert{}
	for _, c := range rs.Machines {
		if c.User != user {
			discard(c.Hash(), "machine", "certificate is for another user")
			continue
		}
		key, ok := s.SharedKeys[c.SharedVersion]
		if !ok {
			discard(c.Hash(), "machine", fmt.Sprintf("no valid shared-key certificate for version %d", c.SharedVersion))
			continue
		}
		pub, _ := PublicFromPeerID(key) // a winning key has verified, so it parses
		if err := c.VerifyBy(pub); err != nil {
			discard(c.Hash(), "machine", fmt.Sprintf("not signed by the winning shared key of version %d: %v",
				c.SharedVersion, err))
			continue
		}
		if certsByMachine[c.Machine] == nil {
			certsByMachine[c.Machine] = map[[32]byte]MachineCert{}
		}
		keepLeastSigned(certsByMachine[c.Machine], c.Hash(), c, func(c MachineCert) string { return c.Signature })
	}
	for machine, certs := range certsByMachine {
		// A machine certified under a key the user did not disown, before the first
		// disowned key that certified it, is the user's, since only a key the user holds
		// signs such a certificate, so a disowned key's certificates of it are set aside
		// and remove nothing; this keeps a hostile key that certified the user's own
		// machines from having them removed when the user disowns it. Any other machine
		// a disowned key certified is removed from the start, and a later certificate of
		// it restores nothing, as no later certificate restores a removed machine
		// (D-314; D-224, a conflict between identity records goes to the higher level).
		var first uint64
		own := map[[32]byte]MachineCert{}
		for h, c := range certs {
			if s.Disowned[c.SharedVersion] {
				if first == 0 || c.SharedVersion < first {
					first = c.SharedVersion
				}
				continue
			}
			own[h] = c
		}
		disowned := first > 0
		for _, c := range own {
			if first > 0 && c.SharedVersion < first {
				disowned = false
			}
		}
		if first > 0 && !disowned {
			for h := range certs {
				if _, ok := own[h]; !ok {
					discard(h, "machine", fmt.Sprintf("certified under the shared key of version %d, which the user disowned", certs[h].SharedVersion))
				}
			}
			certs = own
		}
		// The highest version is the user's latest word on the machine. Under one
		// version every certificate is a shared-level addition of the same
		// machine, so they are not rivals as D-224 means them but successive
		// words on one machine: a rename certifies the machine again with a new,
		// higher serial, and the highest serial wins so that a rename always takes
		// effect. Only between equal serials does D-224's lowest hash decide.
		var win [32]byte
		found := false
		for h, c := range certs {
			if !found {
				win, found = h, true
				continue
			}
			if certSupersedes(c, h, certs[win], win) {
				win = h
			}
		}
		cert := certs[win]
		ms := &MachineState{Cert: cert, Current: cert.SharedVersion == s.Current}
		if disowned {
			ms.Removed, ms.Disowned, ms.Cutoffs = true, true, map[string]int64{}
		}
		s.Machines[machine] = ms
		for h := range certs {
			if h != win {
				discard(h, "machine", fmt.Sprintf("superseded by certificate %s for the same machine", shortHash(win)))
			}
		}
	}

	// 3. Removals. The signature is checked before the signer's authority, so a
	// removal under a scheme this build does not know is reported as needing an
	// upgrade rather than as an unauthorized signer.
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
		if err := s.mayRemove(r); err != nil {
			discard(h, "removal", err.Error())
			continue
		}
		s.Removals[h] = r
	}

	// 4. Every valid removal takes effect. A removal and the certificate it
	// removes are not in conflict, since the removal presupposes the certificate
	// it ends; ranking them by level would keep every machine that removed itself
	// (D-220, a removal names the last event of a machine that counts). A removal
	// of a machine with no certificate here stays in Removals, so the machine is
	// removed when its certificate arrives and Resolve runs again.
	for _, r := range s.Removals {
		m, ok := s.Machines[r.Machine]
		if !ok || m.Removed {
			continue
		}
		m.Removed = true
		m.Cutoffs, m.SessionCutoffs = removalCutoffs(r.Machine, s.Removals)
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

// resolveVersions settles an Ed25519 master's shared-key certificates, each of which
// names its own version: of two for one version, the lowest hash wins.
func (s *UserState) resolveVersions(certs []SharedKeyCert, discard func([32]byte, string, string)) {
	sharedByVersion := map[uint64]map[[32]byte]SharedKeyCert{}
	for _, c := range certs {
		if c.User != s.User {
			discard(c.Hash(), "shared", "certificate is for another user")
			continue
		}
		if err := c.Verify(); err != nil {
			discard(c.Hash(), "shared", err.Error())
			continue
		}
		if sharedByVersion[c.Version] == nil {
			sharedByVersion[c.Version] = map[[32]byte]SharedKeyCert{}
		}
		keepLeastSigned(sharedByVersion[c.Version], c.Hash(), c, func(c SharedKeyCert) string { return c.Signature })
	}
	for v, certs := range sharedByVersion {
		win := bestHash(certs, func([32]byte) Claim { return Claim{Level: LevelMaster} })
		s.SharedKeys[v] = certs[win].SharedKey
		s.SharedCerts[v] = win
		if v > s.Current {
			s.Current = v
		}
		for h := range certs {
			if h != win {
				discard(h, "shared", fmt.Sprintf(
					"lost to shared-key certificate %s for version %d under D-224 (a conflict goes to the higher level, then a removal, then the lowest hash)",
					shortHash(win), v))
			}
		}
	}
}

// resolveChain settles a passkey's shared-key certificates. A certificate counts only
// when every certificate before it is held and counts, and its version is one more
// than the one it names, so a version is the length of a chain and no signer chooses
// it, and one it disowns is before it in its chain. Of the certificates that count,
// the one with the highest version wins, then the lowest hash, and the certificates
// that lead to it are the shared keys of each version. A certificate whose chain does
// not lead to the winner is discarded, and so is every machine certificate under it,
// since step 2 checks each against the key of its version on the winning chain.
func (s *UserState) resolveChain(certs []SharedKeyCert, discard func([32]byte, string, string)) {
	byHash := map[[32]byte]SharedKeyCert{}
	for _, c := range certs {
		if c.User != s.User {
			discard(c.Hash(), "shared", "certificate is for another user")
			continue
		}
		if c.Scheme != passkeySharedScheme {
			discard(c.Hash(), "shared", "a passkey's user has only certificates its passkey signs")
			continue
		}
		if err := c.Verify(); err != nil {
			discard(c.Hash(), "shared", err.Error())
			continue
		}
		keepLeastSigned(byHash, c.Hash(), c, func(c SharedKeyCert) string { return assertionOrder(c.Assertion) })
	}
	// counts gives each certificate's verdict, following the chain back. A chain
	// cannot loop, since each link's version is one below the version of the link
	// after it, and a loop would need a link of a version above its own.
	verdict := map[[32]byte]string{}
	var counts func(h [32]byte) string
	counts = func(h [32]byte) string {
		if v, ok := verdict[h]; ok {
			return v
		}
		c := byHash[h]
		reason := ""
		if c.Previous != "" {
			prev := namedHash(c.Previous)
			p, held := byHash[prev]
			switch {
			case !held:
				reason = fmt.Sprintf("the certificate before it, %s, is not held", shortHash(prev))
			case p.Version+1 != c.Version:
				reason = fmt.Sprintf("its version %d is not one more than %d, the version of the certificate before it",
					c.Version, p.Version)
			default:
				if r := counts(prev); r != "" {
					reason = fmt.Sprintf("the certificate before it does not count: %s", r)
				}
			}
		}
		if reason == "" && c.Disowns != "" && !s.disownsBefore(byHash, c) {
			reason = "the certificate it disowns is not before it in its chain"
		}
		verdict[h] = reason
		return reason
	}
	valid := map[[32]byte]SharedKeyCert{}
	for h, c := range byHash {
		if r := counts(h); r != "" {
			discard(h, "shared", r)
			continue
		}
		valid[h] = c
	}
	if len(valid) == 0 {
		return
	}
	var tip [32]byte
	found := false
	for h, c := range valid {
		if !found {
			tip, found = h, true
			continue
		}
		t := valid[tip]
		if c.Version > t.Version || c.Version == t.Version &&
			Prevails(Claim{Level: LevelMaster, Hash: h}, Claim{Level: LevelMaster, Hash: tip}) {
			tip = h
		}
	}
	s.Current = valid[tip].Version
	onChain := map[[32]byte]bool{}
	var disowning []SharedKeyCert
	for h := tip; ; {
		c := valid[h]
		onChain[h] = true
		s.SharedKeys[c.Version] = c.SharedKey
		s.SharedCerts[c.Version] = h
		if c.Disowns != "" {
			disowning = append(disowning, c)
		}
		if c.Previous == "" {
			break
		}
		h = namedHash(c.Previous)
	}
	for _, c := range disowning {
		// A certificate disowns the one it names and every one after it before itself,
		// all of which are on its own chain, which is this one, so that a user who finds
		// several keys they did not make in a row disowns them all at once (D-314).
		first := valid[namedHash(c.Disowns)].Version
		for v := first; v < c.Version; v++ {
			s.Disowned[v] = true
		}
	}
	for h, c := range valid {
		if !onChain[h] {
			discard(h, "shared", fmt.Sprintf(
				"its chain, of length %d, does not lead to the winning certificate %s, of length %d, under D-310 (the longest chain wins, then the lowest hash)",
				c.Version, shortHash(tip), s.Current))
		}
	}
}

// disownsBefore reports whether the certificate c disowns is one before it in its own
// chain, which byHash holds once c's chain counts.
func (s *UserState) disownsBefore(byHash map[[32]byte]SharedKeyCert, c SharedKeyCert) bool {
	for cur := c.Previous; cur != ""; {
		if cur == c.Disowns {
			return true
		}
		p, ok := byHash[namedHash(cur)]
		if !ok {
			return false
		}
		cur = p.Previous
	}
	return false
}

// namedHash reads a hash a certificate names, which its Verify has checked.
func namedHash(s string) [32]byte {
	var h [32]byte
	raw, _ := b64Strict.DecodeString(s)
	copy(h[:], raw)
	return h
}

// assertionOrder writes an assertion as one string, so that of two copies of one
// certificate whose assertions differ the lesser is kept, whichever came first.
func assertionOrder(a *Assertion) string {
	if a == nil {
		return ""
	}
	return a.AuthenticatorData + "." + a.ClientDataJSON + "." + a.Signature
}

// mayRemove decides whether a verified removal's signer has the authority it
// claims. The master may remove any machine, and so may the shared key of the
// current version. A removal signed by an older shared key does not count, so
// that a thief holding a stolen machine's old shared key cannot mark the user's
// events for good: certifying a new shared key ends what the old one can do, and
// the machine that certifies it signs again, under the new key, the removals it
// holds (D-220, a removal names the last event of a machine that counts). A
// machine or cloud key may remove only itself, of any version, and only once
// certified, which is also what leaves a session key, which has no machine
// certificate, unable to remove anything.
func (s *UserState) mayRemove(r Removal) error {
	switch r.SignerLevel {
	case LevelMaster:
		if r.Signer != s.User {
			return errors.New("removal at the master level is signed by a key other than the user's master key")
		}
	case LevelShared:
		if key, ok := s.SharedKeys[r.SignerVersion]; !ok || key != r.Signer {
			return fmt.Errorf("removal at the shared level is not signed by the winning shared key of version %d",
				r.SignerVersion)
		}
		if r.SignerVersion != s.Current {
			return fmt.Errorf("removal is signed by the shared key of version %d, and only the current version %d may remove",
				r.SignerVersion, s.Current)
		}
	case LevelMachine:
		if r.Signer != r.Machine {
			return errors.New("a machine may remove only itself")
		}
		if _, ok := s.Machines[r.Signer]; !ok {
			return errors.New("removal is signed by a key with no valid machine certificate")
		}
	default:
		return fmt.Errorf("removal signer level %d is not a level", r.SignerLevel)
	}
	return nil
}

// removalCutoffs gives each room the lowest sequence any removal of machine
// allows there, and each session key in each room the lowest any removal allows it,
// a room or a session a removal leaves out counting as 0, so that a cutoff only
// moves earlier whoever signs next (D-220, a removal names the last event of a
// machine that counts; D-250, a removal of a cloud key names a cutoff for each of
// its session keys in each room). A removal under the machine scheme names no
// session, and one under the cloud scheme no room, so a removal of a cloud key under
// the machine scheme leaves every session of it counting nothing. A cutoff whose
// lowest is 0 is left out, which reads the same as a cutoff of 0.
//
// A retirement names no cutoff and limits nothing, so it is left out here, and a machine
// that only retirements remove counts every event (onlyRetired).
func removalCutoffs(machine string, removals map[[32]byte]Removal) (map[string]int64, map[string]map[string]int64) {
	var mine []Removal
	rooms := map[string]bool{}
	sessions := map[[2]string]bool{}
	for _, r := range removals {
		if r.Machine != machine || r.Retires() {
			continue
		}
		mine = append(mine, r)
		for _, c := range r.Cutoffs {
			rooms[c.Room] = true
		}
		for _, c := range r.SessionCutoffs {
			sessions[[2]string{c.Room, c.Session}] = true
		}
	}
	out := map[string]int64{}
	for room := range rooms {
		low := int64(-1)
		for _, r := range mine {
			var seq int64
			for _, c := range r.Cutoffs {
				if c.Room == room {
					seq = c.Sequence
				}
			}
			if low < 0 || seq < low {
				low = seq
			}
		}
		if low > 0 {
			out[room] = low
		}
	}
	bySession := map[string]map[string]int64{}
	for key := range sessions {
		low := int64(-1)
		for _, r := range mine {
			var seq int64
			for _, c := range r.SessionCutoffs {
				if c.Room == key[0] && c.Session == key[1] {
					seq = c.Sequence
				}
			}
			if low < 0 || seq < low {
				low = seq
			}
		}
		if low > 0 {
			if bySession[key[0]] == nil {
				bySession[key[0]] = map[string]int64{}
			}
			bySession[key[0]][key[1]] = low
		}
	}
	return out, bySession
}

// onlyRetired reports whether every removal of machine is a retirement, so that every
// event it signed counts (D-367, a machine restored from a copy taken while it ran is
// given a new key, and its old key is retired with every event it signed still
// counting). A removal with cutoffs beside a retirement limits the machine as it would
// alone, since a cutoff only moves earlier (D-220, a removal names the last event of a
// machine that counts).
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

// certSupersedes reports whether machine certificate a, with hash ha, is the
// user's later word on its machine than b: the higher shared version, then the
// higher serial, which a rename takes, then the lower hash. It is a total order
// on distinct hashes, so Resolve's choice does not depend on map order.
func certSupersedes(a MachineCert, ha [32]byte, b MachineCert, hb [32]byte) bool {
	if a.SharedVersion != b.SharedVersion {
		return a.SharedVersion > b.SharedVersion
	}
	if a.Serial != b.Serial {
		return a.Serial > b.Serial
	}
	return Prevails(Claim{Level: LevelShared, Hash: ha}, Claim{Level: LevelShared, Hash: hb})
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
// under machine, counts. Signer is machine itself for a machine's event, and the
// session key for a cloud session's, whose machine is its cloud key. An unknown
// machine's event does not count, since nothing yet says the user vouches for it.
//
// A machine not certified under the current shared key is suspended: none of its
// events count until the user certifies it again, which only the user can do once
// a new key exists, so a machine a thief added with the old key stays out of every
// transcript for good.
func (s *UserState) Counts(machine, signer, room string, sequence int64) bool {
	m, ok := s.Machines[machine]
	if !ok {
		return machine == signer && s.Tasks[signer] && s.CountsTask(signer, room, sequence)
	}
	return m.counts(signer, room, sequence)
}

// List gives the certificates of the machines not removed, the list a machine
// sends the user's other machines (D-222, a machine tells every machine it knows
// of each machine it adds). It is sorted by serial, the number shown beside a
// machine's name, then by key, since two machines can share a serial.
func (s *UserState) List() []MachineCert {
	var out []MachineCert
	for _, m := range s.Machines {
		if !m.Removed {
			out = append(out, m.Cert)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Serial != out[j].Serial {
			return out[i].Serial < out[j].Serial
		}
		return out[i].Machine < out[j].Machine
	})
	return out
}

// Check verifies a chain that came with something signer signed, and refuses it
// when this state knows better: its shared-key certificate lost its version, or
// its machine has been removed. A passkey's chain is accepted only when its
// shared-key certificate is on the chain this state resolves, so a certificate
// one past the head held counts at once, and one further ahead waits for the
// certificates before it, which the caller asks for (D-310, a shared key's version
// is the length of the chain of certificates that leads to it). A chain for a
// machine this state has not heard of is accepted, because the chain carries its
// own proof. A removal held for a machine whose certificate is not
// in the state still refuses the chain, since adding the chain's certificate to
// the records would make the machine removed. A machine-level removal cannot be
// such a removal, as it needs the certificate to be valid at all.
//
// Check is for a live act: a connection, a sync request or an admission proof.
// An event's chain goes to CheckEvent instead, since an event of a removed
// machine still counts up to its cutoff (D-220, a removal names the last event
// of a machine that counts).
//
// A machine certified only under an older version than this state's current
// one is suspended and refused, whatever chain it presents, until the user
// certifies it under the current key.
//
// Check reads no clock: a live act also calls LiveAt on the link.
func (s *UserState) Check(c Chain, signer string) (ChainLink, error) {
	link, err := s.CheckEvent(c, signer)
	if err != nil {
		return ChainLink{}, err
	}
	// A passkey's certificate counts only on the chain this state resolves, which holds the
	// chain's own certificate, so one whose chain does not lead back to the passkey, at whatever
	// version, waits for the links before it (D-310, a shared key's version is the length of the
	// chain of certificates that leads to it).
	if c.Shared != (SharedKeyCert{}) && c.Shared.Scheme == passkeySharedScheme && s.SharedKeys[c.Shared.Version] != c.Shared.SharedKey {
		return ChainLink{}, &lacksLinksError{version: c.Shared.Version}
	}
	// A task's key is the passkey's to certify, and no shared key suspends it; a renewal under a
	// shared key the user has since replaced extends nothing.
	if link.Kind == KindTask {
		if link.SharedVersion != 0 && link.SharedVersion < s.Current {
			link.Expires = link.TaskExpires
		}
		for _, r := range s.Removals {
			if r.Machine == link.Machine {
				return ChainLink{}, fmt.Errorf("task %.24s has been removed", link.Machine)
			}
		}
		return link, nil
	}
	if m, ok := s.Machines[link.Machine]; ok && m.Disowned {
		return ChainLink{}, fmt.Errorf("machine %.24s was certified only under a shared key its user disowned", link.Machine)
	}
	if link.SharedVersion < s.Current {
		if m, ok := s.Machines[link.Machine]; !ok || !m.Current {
			return ChainLink{}, fmt.Errorf("machine %.24s is not certified under the current shared key, version %d, so it is suspended",
				link.Machine, s.Current)
		}
	}
	// Every removed machine has a removal here, so this also covers
	// MachineState.Removed.
	for _, r := range s.Removals {
		if r.Machine == link.Machine {
			return ChainLink{}, fmt.Errorf("machine %.24s has been removed", link.Machine)
		}
	}
	return link, nil
}

// lacksLinksError is a live act whose shared-key certificate this state cannot follow back to
// the user's passkey, which counts once the certificates before it are held.
type lacksLinksError struct{ version uint64 }

func (e *lacksLinksError) Error() string {
	return fmt.Sprintf("this machine lacks the certificates before shared-key version %d, and asks for them", e.version)
}

// CheckEvent verifies the chain that came with an event signer signed, and
// refuses it when its shared-key certificate lost its version, as Check does.
// It does not refuse a removed or suspended machine, because whether such a
// machine's event counts is Counts's question: a removed machine's events count
// up to its cutoff (D-220, a removal names the last event of a machine that
// counts), and a suspended machine's count for nothing until the user certifies
// it again (D-234, a machine not certified under the current shared key is
// suspended until it is certified again). Refusing either here would leave the
// event with no verdict to give once the user's records change.
func (s *UserState) CheckEvent(c Chain, signer string) (ChainLink, error) {
	link, err := c.Verify(s.User, signer)
	if err != nil {
		return ChainLink{}, err
	}
	if key, ok := s.SharedKeys[c.Shared.Version]; ok && c.Shared != (SharedKeyCert{}) && key != c.Shared.SharedKey {
		return ChainLink{}, fmt.Errorf("the chain's shared-key certificate for version %d lost to another under D-224 (a conflict goes to the higher level, then a removal, then the lowest hash)",
			c.Shared.Version)
	}
	return link, nil
}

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

// Lacks reports whether an event naming this shared version and these removals
// names records this state does not hold, which is the test for withholding it
// from the assistant until they are fetched (D-221, an event whose identity
// version the receiver lacks is withheld until fetched).
func (s *UserState) Lacks(version uint64, removals [][32]byte) bool {
	if version > s.Current {
		return true
	}
	for _, h := range removals {
		if _, ok := s.Removals[h]; !ok {
			return true
		}
	}
	return false
}
