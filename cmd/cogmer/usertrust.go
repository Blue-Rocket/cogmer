package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"time"
)

// --- trusting a machine because its chain ends at a user this machine knows ---
//
// A colleague is a user, and a user is a passkey that certifies each of their machines by its
// custody record (D-219, a user is a master key that certifies each of their machines; D-445, a
// machine's certificate is the custody record its user's passkey signs, and a user has no shared
// key), so a colleague verified once is verified for every machine of theirs. Each check below takes the key that signed something, the chain that came
// with it, and this machine's records of the user the chain ends at, and answers the
// one question the caller asks: whether the key speaks for that user now.
//
// Every path here is taken only when a chain is presented. A connection, a sync request, an
// offer or an exchange of lists that presents none is refused before it reaches them (D-370, a
// passkey user counts only with a stamp from cogmer's stamp service). An event a key signed
// before user identities, which carries no chain, is still read in a room that holds one.

// UserState resolves what this machine holds for user, with the records of extra
// added when it is given, so that a chain that came with an event or a request is
// judged together with whatever this machine already knows of its user: a removal
// held here still removes the machine the chain certifies (D-220, a removal is a notice, and each
// room's cutoff is an event the user's machines post).
func (m *Membership) UserState(user string, extra *Chain) *UserState {
	st := m.userState(user, extra)
	st.Tasks = m.taskKeys(user, extra)
	st.Cutoffs = m.cutoffsOf(user)
	return st
}

func (m *Membership) userState(user string, extra *Chain) *UserState {
	rs, _, _ := m.IdentityRecords(user)
	if extra != nil && extra.Custody != nil {
		rs.Custody = append(rs.Custody, *extra.Custody)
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
	// The key a join record names: a task's.
	session := ""
	if c.Task != nil {
		session = c.Task.Session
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
	if c.Custody != nil && c.Custody.VerifyFor(user, c.Custody.Machine) == nil {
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
	// A renewal's machine is one of the user's, which its custody record certifies.
	if r := c.Renewal; r != nil && r.Custody.VerifyFor(user, r.Machine) == nil {
		if err := put(RecordCustody, r.Custody); err != nil {
			return err
		}
	}
	if c.Task != nil && c.Task.VerifyFor(user, c.Task.Session) == nil {
		if err := put(RecordCloudTask, storedTask{User: user, Task: *c.Task}); err != nil {
			return err
		}
	}
	if c.Hosting != nil {
		return m.StoreHosting(user, *c.Hosting)
	}
	return nil
}

// RemovalsSeen is the hex hashes of every valid removal this machine holds for
// user, sorted, which an event signed for the user names so that a receiver lacking one knows to fetch
// it (D-221, an event whose removal notices the receiver lacks is withheld from the assistant until fetched).
func (m *Membership) RemovalsSeen(user string) []string {
	st := m.UserState(user, nil)
	var out []string
	for h, r := range st.Removals {
		// A retirement marks none of its machine's events, so a receiver that lacks it
		// judges every event as it would holding it, and an event names none (D-367, a machine restored from a copy taken while it
		// ran is given a new key, and its old key is retired with every event it signed
		// still counting; D-221, an event whose removal notices the receiver lacks is withheld from the assistant until fetched; D-239, an event a machine signs for its user names the user, the
		// signing key and the removals seen).
		if r.Retires() {
			continue
		}
		out = append(out, hex.EncodeToString(h[:]))
	}
	sort.Strings(out)
	return out
}

// checkLiveChain is the check for a live act, which is a connection, a sync request, an offer
// of a room or an exchange of lists between the user's machines: the chain verifies to user and ends at signer, and the
// machine is not removed in what this machine holds for the user,
// a hosted machine's operator certificate is current and its key not revoked (D-356,
// the root certifies an operator's domain and key for a period; D-358, the
// root signs a numbered list of revoked operator keys), a passkey user is stamped (D-370, a
// passkey user counts only with a stamp from cogmer's stamp service, which stamps only for a
// domain the root certifies), and a task's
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
	// The stamp a chain carries is kept from the first live act that passes, so that the user's
	// chains that carry none, such as a task's whose domain's copy of chains could not be read,
	// count here afterwards (D-370, each machine keeps the stamps of the users whose chains it has
	// verified).
	if link.Stamped && c.Stamp != nil {
		if err := m.HoldStamp(user, *c.Stamp); err != nil {
			log.Printf("identity: the stamp of %.24s was not kept: %v", user, err)
		}
	}
	return link, nil
}

// withHostingFor is link with its operator's certificates required and checked when its custody
// record says it is hosted (D-412, a machine whose custody record says it is hosted is judged with
// its operator's certificates): a chain that leaves out its operator's certificates is given the
// pair this machine kept for the machine, and a hosted machine is refused when no pair is carried
// or kept. Of several kept pairs, one that counts now and is not revoked is taken, and otherwise
// the one that ends last, which LiveAt or checkOperator then refuses (D-357, a hosted machine is
// marked by a certificate from its operator's key; D-358, the root signs a numbered list of revoked
// operator keys).
func (m *Membership) withHostingFor(user string, link ChainLink, now time.Time) (ChainLink, error) {
	if link.Hosted != nil || link.Kind != KindMachine {
		return link, nil
	}
	hosted := link.Custody != nil && link.Custody.Where == CustodyHosted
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
	if hosted {
		return ChainLink{}, errors.New("the machine's user's passkey says it is hosted, and neither its chain nor this machine carries its operator's certificates")
	}
	return link, nil
}

// judgeEvent decides whether an event signed for a user that has verified is stored here: its chain
// is checked against what this machine holds for its user (D-224, a conflict between
// identity records goes to the higher serial, then to the lowest hash), and an event past a
// cutoff of its key that counts in the event's room is not stored (D-220, a removal is a notice,
// and each room's cutoff is an event the user's machines post). A removed key's event that awaits
// a cutoff is stored, shown and held from every assistant until the cutoff arrives (D-221, an event
// whose removal notices the receiver lacks is withheld from the assistant until fetched), so that a
// machine of the user's that posts the cutoff holds the turns it names. The chain's records are kept
// when they are new, so that the next check has them.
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
	if link.Kind != KindTask {
		if _, ok := st.Machines[link.Machine]; !ok || link.Machine != link.Signer {
			return errNotCounting
		}
	}
	if st.PastCutoff(link.Signer, ev.RoomID, ev.PeerSequence) {
		return errNotCounting
	}
	// A cloud task's events count in a room only once its user's passkey has signed that the task
	// takes part there (D-381).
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

// errNotCounting is an event whose machine is removed past its cutoff in the event's room. Such
// an event is not stored, and not stored is all it needs: sync is a pull, so it is never marked held
// and stays on offer.
var errNotCounting = errors.New("the machine that signed it is removed past its cutoff")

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
