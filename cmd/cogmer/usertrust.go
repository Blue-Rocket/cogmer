package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

// --- trusting a machine because its chain ends at a user this machine knows ---
//
// A colleague is a user, and a user is a master key that certifies machines through
// a shared key (D-219, a user is a master key that certifies machines through a
// shared key), so a colleague verified once is verified for every machine of
// theirs. Each check below takes the key that signed something, the chain that came
// with it, and this machine's records of the user the chain ends at, and answers the
// one question the caller asks: whether the key speaks for that user now.
//
// Every path here is taken only when a chain is presented. A peer that presents none
// is judged by its own key, as it always was, so a machine with no user identity and
// every colleague of it behave as they did before the user identity existed.

// UserState resolves what this machine holds for user, with the records of extra
// added when it is given, so that a chain that came with an event or a request is
// judged together with whatever this machine already knows of its user: a removal
// held here still removes the machine the chain certifies (D-220, a removal names the
// last event of a machine that counts), and a shared key newer than the chain's still
// suspends it (D-234, a machine not certified under the current shared key is
// suspended).
func (m *Membership) UserState(user string, extra *Chain) *UserState {
	st := m.userState(user, extra)
	st.Tasks = m.taskKeys(user, extra)
	return st
}

func (m *Membership) userState(user string, extra *Chain) *UserState {
	rs, _, _ := m.IdentityRecords(user)
	if extra != nil {
		// A task's chain carries no machine certificate, and a shared-key certificate only
		// with a renewal.
		if extra.Shared != (SharedKeyCert{}) {
			rs.Shared = append(rs.Shared, extra.Shared)
		}
		if extra.Machine != (MachineCert{}) {
			rs.Machines = append(rs.Machines, extra.Machine)
		}
	}
	return Resolve(user, rs)
}

// StoreChain keeps the records of a chain that has verified, so that a later check
// of the user's machines has them without the chain (D-239, the certificates travel
// with events, and a store keeps each once). A record already held is left as it was.
func (m *Membership) StoreChain(c Chain) error {
	user := c.UserID()
	put := func(kind string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, _, err = m.PutIdentityRecord(kind, user, raw)
		return err
	}
	if c.Shared != (SharedKeyCert{}) {
		if err := put(RecordShared, c.Shared); err != nil {
			return err
		}
	}
	if c.Machine != (MachineCert{}) {
		if err := put(RecordMachine, c.Machine); err != nil {
			return err
		}
	}
	// The key a join record names: a cloud key's session's, or a task's.
	session := ""
	switch {
	case c.Session != nil:
		session = c.Session.Session
	case c.Task != nil:
		session = c.Task.Session
	case c.Vouch != nil:
		session = c.Vouch.Session
	}
	if c.Stamp != nil && c.Stamp.VerifyFor(user) == nil && !m.stampKeyWithdrawn(c.Stamp.KeyCert.Key) {
		if err := m.HoldStamp(user, *c.Stamp); err != nil {
			return err
		}
	}
	if c.Domain != nil {
		if _, domain, err := splitUserID(user); err == nil && c.Domain.Domain == domain {
			if _, err := m.HoldDomainCert(*c.Domain); err != nil {
				log.Printf("operators: the certificate of %.64s in a chain does not verify: %v", domain, err)
			}
		}
	}
	if c.Custody != nil && c.Custody.VerifyFor(user, c.Machine.Machine) == nil {
		if err := put(RecordCustody, *c.Custody); err != nil {
			return err
		}
	}
	for _, j := range c.Joins {
		if session != "" && j.VerifyFor(user, session) == nil {
			if err := put(RecordCloudJoin, j); err != nil {
				return err
			}
		}
	}
	// An earlier key's record is kept as that key's, once it verifies for it; whether the
	// session's key takes part under it is checkJoined's question, with the chain's handovers.
	for _, j := range c.EarlierJoins {
		if c.Session != nil && j.VerifyFor(user, j.Session) == nil {
			if err := put(RecordCloudJoin, j); err != nil {
				return err
			}
		}
	}
	if c.Task != nil && c.Task.VerifyFor(user, c.Task.Session) == nil {
		if err := put(RecordCloudTask, storedTask{User: user, Task: *c.Task}); err != nil {
			return err
		}
	}
	if c.Grant != nil && c.Vouch != nil && c.Grant.VerifyFor(user) == nil {
		if _, err := c.Vouch.verifyUnder(*c.Grant, c.Vouch.Session); err == nil {
			if err := put(RecordTokenTask, storedTokenTask{User: user, Grant: *c.Grant, Vouch: *c.Vouch}); err != nil {
				return err
			}
		}
	}
	if c.Session != nil {
		return put(RecordSession, *c.Session)
	}
	if c.Hosting != nil {
		return m.StoreHosting(user, *c.Hosting)
	}
	return nil
}

// RemovalsSeen is the hex hashes of every valid removal this machine holds for
// user, sorted, which a v4 event names so that a receiver lacking one knows to fetch
// it (D-221, an event whose identity version the receiver lacks is withheld until
// fetched).
func (m *Membership) RemovalsSeen(user string) []string {
	st := m.UserState(user, nil)
	var out []string
	for h, r := range st.Removals {
		// A retirement marks none of its machine's events, so a receiver that lacks it
		// judges every event as it would holding it, and an event names none, so that a
		// receiver from before the retirement's scheme does not withhold the user's turns
		// for a record it cannot read (D-367, a machine restored from a copy taken while it
		// ran is given a new key, and its old key is retired with every event it signed
		// still counting; D-221, an event whose identity version the receiver lacks is
		// withheld from the assistant until fetched; D-239, an event a machine signs for its user names
		// the user, the signing key, the shared-key version and the removals seen).
		if r.Retires() {
			continue
		}
		out = append(out, hex.EncodeToString(h[:]))
	}
	sort.Strings(out)
	return out
}

// checkLiveChain is the check for a live act, which is a connection, a sync request
// or a verification step: the chain verifies to user and ends at signer, and the
// machine is neither removed nor suspended in what this machine holds for the user,
// a hosted machine's operator certificate is current and its key not revoked (D-356,
// the root certifies an operator's domain and key for a period; D-358, the
// root signs a numbered list of revoked operator keys), a passkey user is stamped (D-370, a
// passkey user counts only with a stamp from cogmer's stamp service, which stamps only for a
// domain the root certifies), and a session
// certificate has not expired (D-101, peer connections are TLS pinned
// to a key this machine has recorded, and refuse a removed machine).
func (m *Membership) checkLiveChain(user, signer string, c Chain, now time.Time) (ChainLink, error) {
	return m.checkLiveChainFor(user, signer, c, now, false)
}

// checkLiveChainFor is checkLiveChain that, when renewing is true, also passes a task whose
// certificate has run out, so that one of its user's machines can renew it (D-387, the user's
// machines renew a cloud task's certificate for three days at a time, and a task none renews
// pauses its sharing).
func (m *Membership) checkLiveChainFor(user, signer string, c Chain, now time.Time, renewing bool) (ChainLink, error) {
	if c.UserID() != user {
		return ChainLink{}, errors.New("the chain ends at another user")
	}
	link, err := m.UserState(user, &c).Check(c, signer)
	if err != nil {
		// A certificate whose chain this machine cannot follow back counts once the links before it
		// are fetched (D-310, a shared key's version is the length of the chain of certificates
		// that leads to it).
		var lacks *lacksLinksError
		if errors.As(err, &lacks) {
			_ = m.WantIdentity(user, []string{"shared:" + strconv.FormatUint(lacks.version, 10)}, "", signer, "")
		}
		return ChainLink{}, err
	}
	if link, err = m.withHostingFor(user, link, now); err != nil {
		return ChainLink{}, err
	}
	if !(renewing && link.Kind == KindTask) {
		if err := link.LiveAt(now); err != nil {
			return ChainLink{}, err
		}
	}
	if err := m.checkOperator(link.Hosted); err != nil {
		return ChainLink{}, err
	}
	if err := m.checkStamped(user, link); err != nil {
		return ChainLink{}, err
	}
	if err := checkCustody(user, link); err != nil {
		return ChainLink{}, err
	}
	return link, nil
}

// heldByOwnDomain reports whether link's custody record says the machine runs on a computer held
// by its user's own domain, which is what a hosted machine's always says (D-373, the user's
// passkey attests where each of their machines runs), so that the user's passkey, and not
// whatever the chain carries, marks the machine hosted.
func heldByOwnDomain(user string, link ChainLink) bool {
	if link.Custody == nil || link.Custody.Where != CustodyHeld {
		return false
	}
	_, domain, err := splitUserID(user)
	return err == nil && strings.EqualFold(link.Custody.Holder, domain)
}

// withHostingFor is link judged as hosted wherever this machine knows it is: a chain that leaves
// out its operator's certificates is given the pair this machine kept for the machine, and a
// machine whose custody record names its user's own domain as the holder is refused when no pair
// is carried or kept. Of several kept pairs, one that counts now and is not revoked is taken, and
// otherwise the one that ends last, which LiveAt or checkOperator then refuses (D-357, a hosted
// machine is marked by a certificate from its operator's key; D-358, the root signs a numbered
// list of revoked operator keys).
func (m *Membership) withHostingFor(user string, link ChainLink, now time.Time) (ChainLink, error) {
	if link.Hosted != nil || link.Kind != KindMachine {
		return link, nil
	}
	var best *HostedLink
	for _, h := range m.HostingOf(user) {
		if h.Machine.Machine != link.Machine {
			continue
		}
		hl, err := h.Verify(user, link.Machine)
		if err != nil {
			continue
		}
		if hl.LiveAt(now) == nil && m.checkOperator(&hl) == nil {
			best = &hl
			break
		}
		if best == nil || hl.NotAfter.After(best.NotAfter) {
			best = &hl
		}
	}
	if best != nil {
		link.Hosted = best
		return link, nil
	}
	if IsP256ID(user) && heldByOwnDomain(user, link) {
		return ChainLink{}, errors.New("the machine runs on a computer its user's domain holds, and neither its chain nor this machine carries its operator's certificates")
	}
	return link, nil
}

// judgeEvent decides whether a v4 event that has verified counts here: its chain
// is checked against what this machine holds for its user (D-224, a conflict between
// identity records goes to the higher level, then a removal, then the lowest hash), and its machine must count for the
// event's room and sequence, so that a removed machine's events past its cutoff and
// every event of a suspended machine are not stored (D-220, a removal names the last
// event of a machine that counts; D-234, a suspended machine's turns appear nowhere). The chain's
// records are kept when they are new, so that the next check has them.
//
// It is called with d.mu held, since it runs in the loop that writes the room.
func (d *Daemon) judgeEvent(ev *Event) error {
	if ev.Chain == nil {
		return errors.New("an event signed for a user carries no chain")
	}
	st := d.members.UserState(ev.PeerID, ev.Chain)
	link, err := st.CheckEvent(*ev.Chain, ev.Signer)
	if err != nil {
		return err
	}
	if err := d.members.StoreChain(*ev.Chain); err != nil {
		return fmt.Errorf("keeping the chain: %w", err)
	}
	if link.Kind == KindTask {
		if !st.CountsTask(link.Signer, ev.RoomID, ev.PeerSequence) {
			return errNotCounting
		}
	} else if !st.Counts(link.Machine, link.Signer, ev.RoomID, ev.PeerSequence) {
		return errNotCounting
	}
	if err := d.members.checkEventCustody(ev.PeerID, link); err != nil {
		return err
	}
	// A passkey user's cloud session's events count in a room only once its user's passkey has
	// signed that the session takes part there (D-381).
	if err := d.members.checkJoined(ev.PeerID, link, ev.Chain, ev.RoomID); err != nil {
		return err
	}
	// An enclave's events count only from a machine it admits (D-374).
	if d.members.IsEnclave(ev.RoomID) {
		if err := admitsToEnclave(d.members.withStoredHosting(ev.PeerID, link), d.members.EnclaveCustodians(ev.RoomID)); err != nil {
			return err
		}
	}
	return nil
}

// checkEventCustody refuses an event of a passkey user's machine when neither its chain nor this
// machine holds a custody record of that machine that the user's passkey signed, so that a machine
// the holder of the user's shared key made and the user never saw adds nothing to a room (D-373,
// the user's passkey attests where each of their machines runs). The event is not stored and stays
// on offer, as one whose machine does not count is, so it arrives once the record does.
func (m *Membership) checkEventCustody(user string, link ChainLink) error {
	if !IsP256ID(user) || link.Kind != KindMachine || link.Custody != nil {
		return nil
	}
	for _, c := range m.custodyRecords(user, link.Machine) {
		if c.Where != CustodyCloud && c.VerifyFor(user, link.Machine) == nil {
			return nil
		}
	}
	return errNoCustody
}

// errNoCustody is an event of a passkey user's machine of which no custody record is held.
var errNoCustody = noCustodyError{}

type noCustodyError struct{}

func (noCustodyError) Error() string {
	return "no record signed by its user's passkey says where the machine that signed it runs"
}

// Is makes an event refused for want of a custody record one that does not count, which sync
// leaves on offer.
func (noCustodyError) Is(target error) bool { return target == errNotCounting }

// errNotCounting is an event whose machine is removed past its cutoff in the
// event's room, or suspended. Such an event is not stored, and not stored is all it
// needs: sync is a pull, so it is never marked held and stays on offer, and a
// suspension lifted later brings it on the next poll (D-234, a suspended machine is
// lifted by certifying it again).
var errNotCounting = errors.New("the machine that signed it is removed past its cutoff or suspended")

// isSelf reports whether an identifier is this machine's own peer: its user, when it
// has one, or its own key. A user's own events from another of the user's machines
// are the user's own (D-232, a user's own turn from another session is injected as a
// turn of theirs), and need no verification of anybody.
func (d *Daemon) isSelf(peer string) bool {
	return peer == d.id.Peer() || peer == d.id.PeerID
}

// authorVerified is the verification gate by user (D-054, verification gates
// synchronization and injection): an event or a request
// passes when its peer is this machine's own user or a colleague verified here,
// whichever machine of theirs it came from.
func (d *Daemon) authorVerified(peer string) bool {
	return d.isSelf(peer) || d.members.IsVerified(peer)
}
