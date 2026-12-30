package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
)

// --- a user's lists, copied between the user's machines (D-228) ---
//
// A user's colleagues, their verifications and labels, and the user's room list
// belong to the user, so every machine of the user holds a copy (D-228, a user's
// colleagues, verifications, labels and rooms belong to the user and are copied
// between the user's machines). An entry is one field of a colleague or a room, such
// as a colleague's label or whether one machine of the user has joined a room, so
// that changes to different fields made on different machines at the same time all
// survive, where an entry holding a whole colleague would let one change overwrite
// the other. Each change to an entry is a signed ListChange whose value is the
// field's new value, with a counter one more than the highest this machine has seen
// for the entry; MergeListChanges settles each entry on the highest counter, then the
// lowest hash, so every machine holding the same changes reaches the same value with
// no clock. A colleague or a room is rebuilt from its fields when the lists are read.
//
// The changes are kept in identity_records with the user's other records, and the
// tables a machine reads on its hot paths (known_peers, offers, room_machines) are
// made to follow the merged lists whenever new changes arrive. A machine with no user
// identity writes no change, and behaves as it did before lists were copied.

// The entries of the user's lists. A colleague's are colleague:<id>:label, colleague:<id>:verified,
// colleague:<id>:forgotten and colleague:<id>:endpoints; a room's are room:<id>:name,
// room:<id>:offer, room:<id>:cloud and room:<id>:machine:<machine-key>. The user's default machine
// is the entry default, whose value is the machine's key, and a hosted machine the user declined as
// the default is declined-default:<machine-key> (D-439, a user with an identity gets a hosted
// machine through the account service, whose add page offers it as the default; D-443, the user's
// first machine is their default machine until the user designates another). A peer identifier
// holds a colon (ed25519:...) and a room identifier does not, so a colleague's entry splits at its
// last colon, since no field of a colleague holds one, and a room's at the first colon after room:,
// since a machine's field does.
const (
	entryColleague = "colleague:"
	entryRoom      = "room:"
	// entryDefault holds the key of the user's default machine.
	entryDefault = "default"
	// entryDeclinedDefault is followed by a machine's key, and holds true once the user declined
	// that machine as the default, so that no page offers it as the default again.
	entryDeclinedDefault = "declined-default:"

	fieldLabel     = "label"
	fieldVerified  = "verified"
	fieldForgotten = "forgotten"
	fieldEndpoints = "endpoints"
	// fieldVerifiedBy is "link" for a colleague verified by an invitation link and its reply,
	// and empty for one verified with no record of how (D-404). A program that does not know it leaves
	// it alone, and reads the colleague as verified as before.
	fieldVerifiedBy = "verifiedBy"
	fieldName       = "name"
	fieldOffer      = "offer"
	fieldMachine    = "machine:"
	// fieldCloud is true for a room that only the user's cloud sessions have joined, which the
	// machine that answered a session's fetch of the lists writes (D-450, the machine that answers
	// a cloud task's fetch of the lists writes the task's rooms onto them). A cloud session is
	// not one of the user's machines (D-230, a cloud task or a cloud session is never a machine of
	// the user's own), so the field names no machine.
	fieldCloud = "cloud"
	// fieldGuests is the colleagues' machines that the user's cloud sessions in a room reported
	// syncing with there, which the machine that answered a session's fetch of the lists writes, so
	// that the user's default machine can fetch the room from them (D-450, the machine that answers
	// a cloud task's fetch of the lists writes the task's rooms onto them). They are none of the
	// user's machines, and only the default reads them.
	fieldGuests = "guests"
)

// colleagueEntry is a colleague as their fields leave them: the label the user gave
// them, when the user verified them, whether the user forgot them, and the addresses
// a machine of the user had for them, so that another machine of the user can reach a
// colleague it never paired with.
type colleagueEntry struct {
	Label     string
	Verified  string
	Forgotten bool
	Endpoints []string
	// VerifiedBy is "link" when links verified the colleague, and empty otherwise.
	VerifiedBy string
	// LabelBy is the machine whose change set the label, which says where a colleague
	// recorded from the lists came from (D-315). It is read from the change and is no
	// field of the lists.
	LabelBy string
	// Proof is the user's passkey's confirmation of the link that verified the colleague, the latest
	// that no forgetting undid, which a vouch carries (D-496). It is nil for a colleague not verified.
	Proof *LinkConfirm
	// Live is every verification of the colleague that no forgetting undid, by its reference, which
	// a forgetting names.
	Live []string
	// ForgetApproved is whether the lists hold a forgetting of the colleague that the user's passkey
	// approved, which takes away a verification here that no record on the lists stands behind.
	ForgetApproved bool
}

// verifiedValue is the value of a colleague's verified field: when the user verified them and the
// user's passkey's confirmation of the link they sent, without which the field verifies nobody
// (D-496, a change to who may read a room or whom the user trusts counts only with its author's
// passkey on it).
type verifiedValue struct {
	At    string       `json:"at"`
	Proof *LinkConfirm `json:"proof"`
}

// forgetValue is the value of a colleague's forgotten field. A forgetting counts only with the
// user's passkey's approval of forgetting that colleague, which names every verification of them it
// undoes, so that a verification made since, on any machine, stands whatever the counters say, and a
// copy of an old forgetting undoes nothing made after it. Not being forgotten needs no approval, since
// it verifies nobody.
type forgetValue struct {
	Forgotten bool         `json:"forgotten"`
	Forgets   []string     `json:"forgets,omitempty"`
	Proof     *memberProof `json:"proof,omitempty"`
}

// through is the time the approval of v carries, which the signing page held near its own clock: v
// undoes every verification of its colleague confirmed before it, as well as each it names
// (D-498, a colleague is verified on the user's lists while a verification the passkey confirmed stands that no forgetting undoes).
func (v forgetValue) through() int64 {
	if v.Proof == nil || v.Proof.Act == nil {
		return 0
	}
	return v.Proof.Act.At
}

// undoes reports whether v undoes the verification conf, whose reference is ref.
func (v forgetValue) undoes(ref string, conf *LinkConfirm) bool {
	return slices.Contains(v.Forgets, ref) || (conf != nil && conf.At < v.through())
}

// check verifies that v's approval forgets peer for user.
func (v forgetValue) check(user, peer string) error {
	if v.Proof == nil {
		return errors.New("a forgetting carries no approval of the user's passkey")
	}
	return v.Proof.check(memberChange{Kind: changeForget, User: user, Subject: peer, Forgets: v.Forgets})
}

// roomEntry is a room on the user's room list: its name, the user's machines from
// which a session has joined it, and, for a room that was offered and not yet joined,
// who offered it and where they listen (D-105, an
// invitation is delivered to a paired guest as an offer over the paired channel). It holds nothing of the
// room's guests or turns, which stay on the machines that joined (D-228).
type roomEntry struct {
	Name     string
	Machines []string
	// Cloud is whether only the user's cloud sessions have joined the room (D-450, the machine
	// that answers a cloud task's fetch of the lists writes the task's rooms onto them).
	Cloud     bool
	OfferedBy string
	Endpoint  string
	Enclave   *EnclaveFounding
	// Guests are colleagues' machines that hold the room's turns, as the user's cloud sessions
	// there reported them, which only the default reads (recordGuestMachines).
	Guests []guestMachine
}

// roomOffer is the value of a room's offer field; both empty is no offer. Enclave is an
// enclave's founding, so that a session on another of the user's machines is told before
// joining that the room is an enclave (D-371).
type roomOffer struct {
	OfferedBy string           `json:"offeredBy,omitempty"`
	Endpoint  string           `json:"endpoint,omitempty"`
	Enclave   *EnclaveFounding `json:"enclave,omitempty"`
}

// userLists is the user's lists rebuilt from their settled fields.
type userLists struct {
	colleagues map[string]colleagueEntry
	rooms      map[string]roomEntry
	// designated is the machine the settled designation names, whether or not that machine
	// counts; defaultMachine is the default as the user's machines resolve it.
	designated string
	// declined holds each machine the user declined as the default.
	declined map[string]bool
}

// splitEntry parses an entry into its kind, the colleague or room it belongs to, and
// the field. An entry in another form, such as one written by a build that held a
// whole colleague in one entry, gives ok false and is ignored.
func splitEntry(entry string) (kind, id, field string, ok bool) {
	if entry == entryDefault {
		return entryDefault, "", "", true
	}
	if rest, found := strings.CutPrefix(entry, entryDeclinedDefault); found {
		return entryDeclinedDefault, rest, "", rest != ""
	}
	if rest, found := strings.CutPrefix(entry, entryColleague); found {
		i := strings.LastIndex(rest, ":")
		if i <= 0 || i == len(rest)-1 {
			return "", "", "", false
		}
		return entryColleague, rest[:i], rest[i+1:], true
	}
	if rest, found := strings.CutPrefix(entry, entryRoom); found {
		id, field, ok = strings.Cut(rest, ":")
		return entryRoom, id, field, ok && id != "" && field != ""
	}
	return "", "", "", false
}

// rebuildLists makes each colleague and room from its settled fields. A value that
// does not parse leaves its field as if it had never been written.
func rebuildLists(merged map[string]ListChange) userLists {
	l := userLists{colleagues: map[string]colleagueEntry{}, rooms: map[string]roomEntry{}, declined: map[string]bool{}}
	for entry, c := range merged {
		kind, id, field, ok := splitEntry(entry)
		if !ok {
			continue
		}
		switch kind {
		case entryDefault:
			l.designated = c.designee()
		case entryDeclinedDefault:
			var declined bool
			if _, err := PublicFromPeerID(id); err == nil && json.Unmarshal([]byte(c.Value), &declined) == nil && declined {
				l.declined[id] = true
			}
		case entryColleague:
			v := l.colleagues[id]
			switch field {
			case fieldLabel:
				// A label another machine wrote is held to the rule a name typed here
				// is, since it becomes this machine's name for the colleague.
				var label string
				json.Unmarshal([]byte(c.Value), &label)
				v.Label, v.LabelBy = sanitizeName(label), c.Signer
			case fieldVerified:
				// Whether the colleague is verified is settled from every verification the lists
				// hold and the forgettings that undo them (settleVerifications), not from one change.
			case fieldForgotten:
				var f forgetValue
				if json.Unmarshal([]byte(c.Value), &f) == nil {
					v.Forgotten = f.Forgotten
				}
			case fieldEndpoints:
				json.Unmarshal([]byte(c.Value), &v.Endpoints)
			case fieldVerifiedBy:
				// Read from the verification itself, which only a link makes.
			default:
				continue
			}
			l.colleagues[id] = v
		case entryRoom:
			v := l.rooms[id]
			switch {
			case field == fieldName:
				// A name another machine wrote is held to the form a room's name
				// takes, and one of any other form leaves the field unwritten
				// (D-134, a room's name is generated from two word lists).
				var name string
				json.Unmarshal([]byte(c.Value), &name)
				v.Name = sanitizeRoomName(name)
			case field == fieldCloud:
				json.Unmarshal([]byte(c.Value), &v.Cloud)
			case field == fieldGuests:
				// Held to the same bound and form as the machine that wrote them, whatever another
				// machine's change carries.
				var guests []guestMachine
				if json.Unmarshal([]byte(c.Value), &guests) == nil {
					v.Guests = cleanGuestMachines("", guests)
				}
			case field == fieldOffer:
				var o roomOffer
				if json.Unmarshal([]byte(c.Value), &o) == nil {
					v.OfferedBy, v.Endpoint, v.Enclave = o.OfferedBy, o.Endpoint, nil
					if o.Enclave.founds(id) {
						v.Enclave = o.Enclave
					}
				}
			case strings.HasPrefix(field, fieldMachine):
				var joined bool
				if json.Unmarshal([]byte(c.Value), &joined) == nil && joined {
					v.Machines = uniqueSorted(append(v.Machines, strings.TrimPrefix(field, fieldMachine)))
				}
			default:
				continue
			}
			l.rooms[id] = v
		}
	}
	return l
}

// trustedListChanges is every change to user's lists signed by a machine whose custody record the
// user's records hold and that no removal names. ListChange says which key signed it, and only the
// user's records say whether that key speaks for the user (D-445, a machine's certificate is the
// custody record its user's passkey signs, and a user has no shared key). A cloud
// key writes no change, since a cloud session takes the user's lists from the user's
// machines and gives them none (D-245, a cloud session takes its user's lists only
// from one of the user's machines).
func (m *Membership) trustedListChanges(user string) []ListChange {
	rs, changes, err := m.IdentityRecords(user)
	if err != nil {
		return nil
	}
	st := Resolve(user, rs)
	var out []ListChange
	for _, c := range changes {
		if st.Current(c.Signer) {
			out = append(out, c)
		}
	}
	return out
}

// UserLists is the user's lists as every machine holding the same changes settles
// them, by entry.
func (m *Membership) UserLists(user string) map[string]ListChange {
	return MergeListChanges(user, m.trustedListChanges(user))
}

// lists is the user's lists rebuilt into colleagues and rooms, each colleague verified as the user's
// passkey's records on the lists say.
func (m *Membership) lists(user string) userLists {
	changes := countingListChanges(user, m.trustedListChanges(user))
	l := rebuildLists(MergeListChanges(user, changes))
	settleVerifications(user, &l, m.passkeyListChanges(user))
	return l
}

// passkeyListChanges is every change to user's lists this machine holds, whichever machine of the
// user carried it and whether or not that machine still counts, for the verifications and forgettings
// they carry, each of which counts by the user's passkey's record in it (D-498, a colleague is verified on the user's lists while a verification the passkey confirmed stands that no forgetting undoes), so that removing the machine that carried a forgetting brings back nothing it undid.
func (m *Membership) passkeyListChanges(user string) []ListChange {
	_, changes, err := m.IdentityRecords(user)
	if err != nil {
		return nil
	}
	return changes
}

// countingListChanges is changes without each forgetting that does not carry the user's passkey's
// approval, which counts for nothing, so that it neither settles its entry nor hides a forgetting
// that does (D-496).
func countingListChanges(user string, changes []ListChange) []ListChange {
	out := changes[:0:0]
	for _, c := range changes {
		if kind, peer, field, ok := splitEntry(c.Entry); ok && kind == entryColleague && field == fieldForgotten {
			var f forgetValue
			if json.Unmarshal([]byte(c.Value), &f) == nil && f.Forgotten && f.check(user, peer) != nil {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// settleVerifications makes each colleague in l verified when some change the lists hold carries the
// user's passkey's confirmation of a link the colleague sent and no forgetting the lists hold names
// that confirmation or was approved after it was confirmed, whatever order the changes came in and
// whatever their counters (D-496; D-498). A colleague so verified is not forgotten. A verification's
// time is the latest of those that stand.
func settleVerifications(user string, l *userLists, changes []ListChange) {
	type held struct {
		at    string
		proof *LinkConfirm
	}
	verifs := map[string]map[string]held{}
	forgettings := map[string][]forgetValue{}
	forgot := map[string]bool{}
	for _, c := range changes {
		kind, peer, field, ok := splitEntry(c.Entry)
		if !ok || kind != entryColleague || c.User != user {
			continue
		}
		switch field {
		case fieldVerified:
			var v verifiedValue
			if json.Unmarshal([]byte(c.Value), &v) != nil || v.Proof == nil {
				continue
			}
			if _, err := time.Parse(time.RFC3339, v.At); err != nil {
				continue
			}
			if verifyVerification(user, peer, v.Proof) != nil {
				continue
			}
			if verifs[peer] == nil {
				verifs[peer] = map[string]held{}
			}
			ref := verificationRef(v.Proof)
			if h, ok := verifs[peer][ref]; !ok || v.At > h.at {
				verifs[peer][ref] = held{v.At, v.Proof}
			}
		case fieldForgotten:
			var f forgetValue
			if json.Unmarshal([]byte(c.Value), &f) != nil || !f.Forgotten || f.check(user, peer) != nil {
				continue
			}
			forgot[peer] = true
			forgettings[peer] = append(forgettings[peer], f)
		}
	}
	// A colleague a verification names is on the lists whichever machine carried it.
	for peer := range verifs {
		if _, ok := l.colleagues[peer]; !ok && CheckUserID(peer) == nil {
			l.colleagues[peer] = colleagueEntry{}
		}
	}
	for peer, v := range l.colleagues {
		v.Verified, v.VerifiedBy, v.Proof, v.Live = "", "", nil, nil
		var refs []string
		for ref, h := range verifs[peer] {
			if !slices.ContainsFunc(forgettings[peer], func(f forgetValue) bool { return f.undoes(ref, h.proof) }) {
				refs = append(refs, ref)
			}
		}
		sort.Strings(refs)
		for _, ref := range refs {
			h := verifs[peer][ref]
			v.Live = append(v.Live, ref)
			if h.at > v.Verified {
				v.Verified, v.Proof = h.at, h.proof
			}
		}
		if v.Proof != nil {
			v.VerifiedBy, v.Forgotten = verifiedByLink, false
		}
		v.ForgetApproved = forgot[peer]
		l.colleagues[peer] = v
	}
}

// forgettings is, for each colleague, every forgetting of them the user's lists hold that the user's
// passkey approved.
func (m *Membership) forgettings(user string) map[string][]forgetValue {
	out := map[string][]forgetValue{}
	for _, c := range m.passkeyListChanges(user) {
		kind, peer, field, ok := splitEntry(c.Entry)
		if !ok || kind != entryColleague || field != fieldForgotten || c.User != user {
			continue
		}
		var f forgetValue
		if json.Unmarshal([]byte(c.Value), &f) != nil || !f.Forgotten || f.check(user, peer) != nil {
			continue
		}
		out[peer] = append(out[peer], f)
	}
	return out
}

// verifications is, for each colleague the user's lists hold as verified, the confirmation of the
// link that verified them.
func (m *Membership) verifications(user string) map[string]*LinkConfirm {
	out := map[string]*LinkConfirm{}
	for peer, v := range m.lists(user).colleagues {
		if v.Proof != nil {
			out[peer] = v.Proof
		}
	}
	return out
}

// RecordVerification records that the user's passkey confirmed a link peer sent: here, and on the
// user's lists with the confirmation, so that each of the user's machines takes it as a verification
// and none takes one without it (D-496; D-404, an invitation link and its reply verify two
// colleagues over a channel they trust).
func (m *Membership) RecordVerification(id *Identity, peer string, conf *LinkConfirm) error {
	if err := verifyVerification(id.User, peer, conf); err != nil {
		return err
	}
	if err := m.MarkVerifiedByLink(peer); err != nil {
		return err
	}
	if !id.HasUser() {
		return nil
	}
	// The lists carry the confirmation without the link, which they need no more than a room does.
	return errors.Join(
		m.writeListChange(id, entryColleague+peer+":"+fieldVerified, verifiedValue{At: time.Now().UTC().Format(time.RFC3339), Proof: conf.withoutLink()}),
		m.RecordColleague(id, peer),
	)
}

// RecordForgetting writes the user's passkey's approval of forgetting peer to the user's lists, so
// that every machine of the user forgets them (D-073, forgetting a peer changes no room's guest list;
// D-496).
func (m *Membership) RecordForgetting(id *Identity, peer string, forgets []string, p memberProof) error {
	v := forgetValue{Forgotten: true, Forgets: forgets, Proof: &p}
	p = p.bare()
	v.Proof = &p
	if err := v.check(id.User, peer); err != nil {
		return err
	}
	return m.writeListChange(id, entryColleague+peer+":"+fieldForgotten, v)
}

// prepareForget is the forgetting of peer the user's passkey is asked to approve, naming every
// verification of them the user's lists hold that no forgetting undid.
func (m *Membership) prepareForget(id *Identity, peer string) memberChange {
	return memberChange{Kind: changeForget, User: id.User, Subject: peer, Forgets: m.lists(id.User).colleagues[peer].Live, Nonce: newChangeNonce()}
}

// listCounter is the highest counter of a trusted change this machine holds for an
// entry, so that its next change is one more and outranks every change that counts.
// A change from a machine that speaks for nobody, or one at or above maxListCounter,
// counts for nothing, and counting it would let it push this machine's counters
// toward the bound. For the default, the next default a removal notice names counts as a
// designation (noticeDesignations), so that a designation the user makes later outranks it.
func (m *Membership) listCounter(user, entry string) uint64 {
	var top uint64
	for _, c := range m.trustedListChanges(user) {
		if c.Entry == entry && c.Counter < maxListCounter && c.Counter > top {
			top = c.Counter
		}
	}
	if entry == entryDefault {
		if rs, _, err := m.IdentityRecords(user); err == nil {
			for _, n := range noticeDesignations(user, Resolve(user, rs)) {
				top = max(top, n.Counter)
			}
		}
	}
	return top
}

// writeListChange signs and keeps one change to an entry of the user's lists. The
// machine's other machines receive it at their next exchange of lists (D-222, a
// machine sends its records to every machine of the user until each has
// acknowledged).
func (m *Membership) writeListChange(id *Identity, entry string, v any) error {
	if !id.HasUser() {
		return nil
	}
	return m.writeListChangeAt(id, entry, v, m.listCounter(id.User, entry)+1)
}

// writeListChangeAt signs and keeps a change with the counter given, which only a
// designation of the default sets other than as one more than the highest seen.
func (m *Membership) writeListChangeAt(id *Identity, entry string, v any, counter uint64) error {
	// A cloud session writes no change to the user's lists, since no machine takes one
	// from it (D-245).
	if !id.HasUser() || id.private == nil || id.Chain.IsTask() {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c := SignListChange(id.private, id.User, entry, string(raw), counter)
	body, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, _, err = m.PutIdentityRecord(RecordList, id.User, body)
	return err
}

// writeFieldIfChanged writes a change to one field only when the value differs from
// what the settled lists hold for it, so that a machine recording a verification
// leaves untouched a label another machine changed at the same time. A field the
// lists do not hold reads as its zero value, which is what rebuildLists gives it.
func (m *Membership) writeFieldIfChanged(id *Identity, entry string, was, now any) error {
	a, err := json.Marshal(was)
	if err != nil {
		return err
	}
	b, err := json.Marshal(now)
	if err != nil {
		return err
	}
	if string(a) == string(b) {
		return nil
	}
	return m.writeListChange(id, entry, now)
}

// RecordColleague writes a change for each field of a colleague that this machine now
// holds differently from the user's lists: labeled, verified, forgotten, or paired
// again, which writes forgotten false. Called after pairing, labeling, verifying or
// forgetting, so that the user's other machines know the colleague the same way
// (D-228; D-073, forgetting a peer on one machine forgets them on every machine).
// Forgetting writes only the forgotten field, so a later pairing on any machine
// undoes it under the counter.
func (m *Membership) RecordColleague(id *Identity, peer string) error {
	if !id.HasUser() {
		return nil
	}
	was := m.lists(id.User).colleagues[peer]
	pre := entryColleague + peer + ":"
	// A forgetting and a verification are written only with the passkey's record of them
	// (RecordForgetting, RecordVerification).
	if !m.Knows(peer) {
		return nil
	}
	now := colleagueEntry{Label: m.Label(peer), Endpoints: m.PeerEndpointsOf(peer)}
	var errs []error
	if was.Forgotten {
		errs = append(errs, m.writeListChange(id, pre+fieldForgotten, forgetValue{}))
	}
	return errors.Join(append(errs,
		m.writeFieldIfChanged(id, pre+fieldLabel, was.Label, now.Label),
		m.writeFieldIfChanged(id, pre+fieldEndpoints, was.Endpoints, now.Endpoints),
	)...)
}

// roomEntryOf is a room as the user's lists hold it, and whether they hold it.
func (m *Membership) roomEntryOf(user, roomID string) (roomEntry, bool) {
	v, ok := m.lists(user).rooms[roomID]
	return v, ok
}

// RecordRoomOnList writes the changes that put a room on the user's room list, or
// change it there: change edits the room as the lists hold it now, and one change is
// written for each field it alters, a machine's joining being a field of that
// machine's own (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines).
func (m *Membership) RecordRoomOnList(id *Identity, roomID, name string, change func(*roomEntry)) error {
	if !id.HasUser() {
		return nil
	}
	was, _ := m.roomEntryOf(id.User, roomID)
	now := was
	now.Machines = append([]string(nil), was.Machines...)
	if name != "" {
		now.Name = name
	}
	if change != nil {
		change(&now)
	}
	now.Machines = uniqueSorted(now.Machines)
	pre := entryRoom + roomID + ":"
	errs := []error{
		m.writeFieldIfChanged(id, pre+fieldName, was.Name, now.Name),
		m.writeFieldIfChanged(id, pre+fieldCloud, was.Cloud, now.Cloud),
		m.writeFieldIfChanged(id, pre+fieldGuests, nonEmpty(was.Guests), nonEmpty(now.Guests)),
		m.writeFieldIfChanged(id, pre+fieldOffer, roomOffer{was.OfferedBy, was.Endpoint, was.Enclave}, roomOffer{now.OfferedBy, now.Endpoint, now.Enclave}),
	}
	joined := func(list []string) map[string]bool {
		out := map[string]bool{}
		for _, k := range list {
			out[k] = true
		}
		return out
	}
	before, after := joined(was.Machines), joined(now.Machines)
	for _, k := range uniqueSorted(append(append([]string(nil), was.Machines...), now.Machines...)) {
		errs = append(errs, m.writeFieldIfChanged(id, pre+fieldMachine+k, before[k], after[k]))
	}
	return errors.Join(errs...)
}

// withMachine is the change for a machine joining a room. A machine stays on the room's
// entry once it has joined, whether or not a session there is still in the room (D-449, a
// machine whose last session leaves a room keeps its turns and its place on the user's
// room list).
func withMachine(machine string) func(*roomEntry) {
	return func(v *roomEntry) {
		v.Machines = append(v.Machines, machine)
		v.OfferedBy, v.Endpoint = "", ""
	}
}

// nonEmpty is guests, or nil when there are none, so that an empty list and none are the same
// value of the field.
func nonEmpty(guests []guestMachine) []guestMachine {
	if len(guests) == 0 {
		return nil
	}
	return guests
}

func uniqueSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// RoomOnList finds a room on the user's room list by its name or identifier, so a
// session on any of the user's machines can join it by name (D-228). A name two rooms
// share finds neither, as FindRoom refuses an ambiguous name.
func (m *Membership) RoomOnList(user, nameOrID string) (string, roomEntry, bool) {
	var hits []string
	var found roomEntry
	for id, v := range m.lists(user).rooms {
		if id == nameOrID || v.Name == nameOrID {
			hits = append(hits, id)
			found = v
		}
	}
	if len(hits) != 1 {
		return "", roomEntry{}, false
	}
	return hits[0], found, true
}

// listedRoom is a room on the user's room list that this machine has not recorded.
type listedRoom struct {
	RoomID string
	Name   string
}

// RoomsToJoin lists the rooms on the user's room list that no session here has joined
// and that this machine has not been offered, by name, so that a machine where no
// session has joined one says it is there to join rather than that there are no rooms
// (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines). A
// room held here only for its structure, or kept here as the default, is among them.
func (m *Membership) RoomsToJoin(user string) []listedRoom {
	here := map[string]bool{}
	if rooms, err := m.SessionRooms(); err == nil {
		for _, r := range rooms {
			here[r.RoomID] = true
		}
	}
	for _, o := range m.Offers() {
		here[o.RoomID] = true
	}
	var out []listedRoom
	for id, v := range m.lists(user).rooms {
		if !here[id] {
			out = append(out, listedRoom{RoomID: id, Name: firstNonEmpty(v.Name, id)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// JoinFromList records here a room found on the user's room list, so that this
// machine fetches it. The user's machines that joined it are where its events are
// fetched from (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines), and until the room's guest list arrives among them the
// user is recorded as its guest, which makes every machine of the user a place to ask
// and lets a machine of the user that has joined answer. A room offered and not yet
// joined by any of the user's machines is fetched from the machine that offered it,
// as an offer accepted here would be.
func (m *Membership) JoinFromList(id *Identity, roomID string, v roomEntry, showOnly bool) error {
	if err := m.promoteRoom(id.PeerID, roomID, firstNonEmpty(v.Name, roomID), showOnly); err != nil {
		return err
	}
	if err := m.RecordEnclaveFounding(roomID, v.Enclave); err != nil {
		return err
	}
	if err := m.Invite(roomID, id.User); err != nil {
		return err
	}
	if err := m.recordListedMachines(id, roomID); err != nil {
		return err
	}
	if err := m.recordColleagueRoomMachines(id, roomID); err != nil {
		return err
	}
	if v.OfferedBy != "" {
		if !m.Knows(v.OfferedBy) {
			// Nobody is present, so the colleague who offered the room is recorded with
			// no name, shown by their claim with the end of their key (D-316).
			if _, err := m.RecordUnattended(id, v.OfferedBy, "", "the offer of "+firstNonEmpty(v.Name, roomID)); err != nil {
				return err
			}
		}
		if err := m.SetPeerEndpoint(v.OfferedBy, v.Endpoint); err != nil {
			return err
		}
		if err := m.Invite(roomID, v.OfferedBy); err != nil {
			return err
		}
		if err := m.RecordRoomMachine(roomID, v.OfferedBy, v.OfferedBy); err != nil {
			return err
		}
	}
	return nil
}

// ApplyUserLists makes this machine's tables follow the user's lists as they have
// settled: each colleague known, labeled, verified or forgotten as the lists say, an
// offered room waiting here as an offer, and each room joined here reaching the user's
// machines that joined it. Each machine's joining a room is its own entry, so two
// machines joining at once both stand and nothing here has to say it again.
func (m *Membership) ApplyUserLists(id *Identity) error {
	if !id.HasUser() {
		return nil
	}
	var errs []error
	errs = append(errs, m.applyRemovals(id))
	l := m.lists(id.User)
	// Verified colleagues first, then by key, so that a machine applying the lists
	// afresh records them in one order whatever order a map happens to give.
	for _, peer := range listOrder(l) {
		v := l.colleagues[peer]
		if err := CheckUserID(peer); err != nil || peer == id.User {
			continue
		}
		if err := m.applyColleague(id, l, peer, v); err != nil {
			errs = append(errs, err)
		}
	}
	for roomID, v := range l.rooms {
		if err := m.applyRoom(id, roomID, v); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, m.revertUntrusted(id, l), m.keepAsDefault(id))
	return errors.Join(errs...)
}

// keepAsDefault has this machine, when it is the user's default, keep every ordinary room it
// holds only for its structure, so that it holds the turns of every ordinary room the user is in
// with no session here (D-443, the user's first machine is their default machine until the user
// designates another). An enclave is left as it is, since the default joins no enclave for being
// the default (D-374, an enclave is a room type fixed at creation). A machine that stops being the
// default keeps each room it kept until the new default's poll says it holds the room's turns, and
// then holds the room only for its structure (handOverIfHeld).
func (m *Membership) keepAsDefault(id *Identity) error {
	if !id.HasUser() || id.Chain.IsTask() || inCloudContainer() || m.defaultMachine(id.User) != id.PeerID {
		return nil
	}
	rooms, err := m.StructureRooms()
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range rooms {
		if m.IsEnclave(r.RoomID) {
			continue
		}
		errs = append(errs, m.keepRoom(id, r.RoomID), m.recordListedMachines(id, r.RoomID))
	}
	return errors.Join(errs...)
}

// recordListedMachines records, as a room's machines here, those of the user's machines that the
// user's room list names as having joined it, and the user's default machine, which holds the
// turns of every ordinary room (D-103, an address belongs to a machine and is stored in one place), so that a turn written here reaches the default and
// the default's reaches this machine. A cloud session records them too, so that a turn it writes
// reaches the default while the session runs.
func (m *Membership) recordListedMachines(id *Identity, roomID string) error {
	if !id.HasUser() {
		return nil
	}
	v, _ := m.roomEntryOf(id.User, roomID)
	for _, k := range v.Machines {
		if k == id.PeerID {
			continue
		}
		if err := m.RecordRoomMachine(roomID, k, id.User); err != nil {
			return err
		}
	}
	if err := m.recordGuestMachines(id, roomID, v.Guests); err != nil {
		return err
	}
	return m.recordDefaultInRoom(id, roomID)
}

// recordGuestMachines has the user's default machine record, as an ordinary room's machines, the
// colleagues' machines the user's cloud sessions there reported syncing with, so that its poll
// fetches the room from them, a room only those sessions wrote in included, after every session has
// ended (D-450, the machine that answers a cloud task's fetch of the lists writes the task's rooms
// onto them; D-443, the user's first machine is their default machine, which joins every ordinary
// room and keeps its turns). A machine is recorded
// at the address the entry gives, or else at its domain's relay by its key, and only when this
// machine holds no address of it. Only a colleague this machine knows is recorded, since a cloud
// session's report adds no colleague, and while the room's guest list has not arrived the colleague
// is recorded as its guest, as the colleague who offered a room is (JoinFromList), and the guest
// list replaces that once it arrives. Every other machine of the user's, a cloud session included,
// leaves them alone: they are none of the user's machines (D-230), and a machine that holds a room
// only for its structure asks only the user's own machines (D-442, every non-cloud machine of a
// user holds the structure of the user's ordinary rooms). An enclave records none, since the
// default joins no enclave for being the default.
func (m *Membership) recordGuestMachines(id *Identity, roomID string, guests []guestMachine) error {
	if !id.HasUser() || len(guests) == 0 || id.Chain.IsTask() || inCloudContainer() || m.IsEnclave(roomID) ||
		m.defaultMachine(id.User) != id.PeerID {
		return nil
	}
	if _, ok := m.RoomByID(roomID); !ok {
		return nil
	}
	listed := m.EventListed(roomID)
	var errs []error
	for _, g := range cleanGuestMachines(id.User, guests) {
		if !m.Knows(g.User) || m.IsRoomMachine(roomID, g.Machine) {
			continue
		}
		// A machine recorded here for another user stays that user's, whatever the report says.
		if u := m.machineUser(g.Machine); u != "" && u != g.User {
			continue
		}
		if e, _ := m.MachineEndpoint(g.Machine); e == "" {
			addr := g.Endpoint
			if addr == "" {
				_, domain, err := splitUserID(g.User)
				pub, perr := PublicFromPeerID(g.Machine)
				if err != nil || perr != nil {
					continue
				}
				addr = relayEndpoint(pub, domain)
			}
			if err := m.setMachineEndpointIfOwned(g.Machine, g.User, addr); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if !listed {
			if err := m.Invite(roomID, g.User); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		errs = append(errs, m.RecordRoomMachine(roomID, g.Machine, g.User))
	}
	return errors.Join(errs...)
}

// recordDefaultInRooms records the user's default machine in every room whose turns this machine
// holds, as recordDefaultInRoom does for one.
func (m *Membership) recordDefaultInRooms(id *Identity) error {
	rooms, err := m.Rooms()
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range rooms {
		errs = append(errs, m.recordDefaultInRoom(id, r.RoomID))
	}
	return errors.Join(errs...)
}

// recordDefaultInRoom records the user's default machine as one of an ordinary room's machines
// here, at the address its requests gave or else at its domain's relay by its key, as a machine
// that signed a turn here is recorded (recordTurnMachine). An enclave records it only when the
// default joined the enclave, which the user's room list then names (D-374).
func (m *Membership) recordDefaultInRoom(id *Identity, roomID string) error {
	if !id.HasUser() || m.IsEnclave(roomID) {
		return nil
	}
	def := m.defaultMachine(id.User)
	if def == "" {
		return nil
	}
	return m.recordTurnMachine(id.PeerID, roomID, def, id.User)
}

// revertUntrusted undoes here what a change applied earlier made, once no trusted
// change holds its entry: the change's machine was removed after it was
// applied. Every change this machine holds is merged, and an entry whose settled
// value the trusted lists lack is taken back where taking it back loses nothing the
// user chose on this machine: a colleague's label, and an offer of a room. A colleague forgotten by such a change stays forgotten, since forgetting
// keeps nothing to restore, and a machine recorded as having joined a room stays
// recorded, since a machine that speaks for nobody is refused whatever is recorded.
func (m *Membership) revertUntrusted(id *Identity, trusted userLists) error {
	_, changes, err := m.IdentityRecords(id.User)
	if err != nil {
		return err
	}
	all := rebuildLists(MergeListChanges(id.User, countingListChanges(id.User, changes)))
	var errs []error
	// A verification is not taken back here: it counts by the user's passkey's record in it,
	// whichever machine carried it (D-498).
	for peer, was := range all.colleagues {
		if peer == id.User || !m.Knows(peer) {
			continue
		}
		if t, ok := trusted.colleagues[peer]; ok && t.Label == was.Label {
			continue
		}
		if was.Label != "" && m.Label(peer) == was.Label {
			// The label is taken back to no name, and the colleague is shown by their
			// claim with the end of their key until the user names them (D-316).
			errs = append(errs, m.clearName(peer), m.RecordColleague(id, peer))
		}
	}
	for roomID, was := range all.rooms {
		if was.OfferedBy == "" || trusted.rooms[roomID].OfferedBy == was.OfferedBy {
			continue
		}
		if o, ok := m.FindOffer(roomID); ok && o.RoomID == roomID && o.Host == was.OfferedBy {
			errs = append(errs, m.DropOffer(roomID))
		}
	}
	return errors.Join(errs...)
}

func (m *Membership) applyColleague(id *Identity, l userLists, peer string, v colleagueEntry) error {
	if v.Forgotten {
		if m.Knows(peer) {
			return m.Forget(peer)
		}
		return nil
	}
	// Whether the colleague is verified is applied first. Only a verification the user's passkey
	// confirmed is taken from the lists, and the lists take one away only by a forgetting the passkey
	// approved, which leaves the colleague unverified here even when a later change records them
	// again (D-498).
	if v.ForgetApproved && v.Verified == "" && m.IsVerified(peer) {
		if err := m.setVerifiedAt(peer, ""); err != nil {
			return err
		}
	}
	if m.Knows(peer) && v.Verified != "" && !m.IsVerified(peer) {
		if err := m.setVerifiedAt(peer, v.Verified); err != nil {
			return err
		}
	}
	if err := m.settleName(id, l, peer, v); err != nil {
		return err
	}
	if v.Verified != "" && !m.IsVerified(peer) {
		if err := m.setVerifiedAt(peer, v.Verified); err != nil {
			return err
		}
	}
	if v.VerifiedBy != "" {
		if err := m.setVerifiedBy(peer, v.VerifiedBy); err != nil {
			return err
		}
	}
	if len(m.PeerEndpointsOf(peer)) == 0 {
		for _, e := range v.Endpoints {
			if err := m.SetPeerEndpoint(peer, e); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Membership) applyRoom(id *Identity, roomID string, v roomEntry) error {
	if _, joined := m.RoomByID(roomID); !joined {
		if v.OfferedBy != "" && len(v.Machines) == 0 {
			if _, ok := m.FindOffer(roomID); !ok {
				return m.RecordOffer(Offer{RoomID: roomID, RoomName: firstNonEmpty(v.Name, roomID), Host: v.OfferedBy, Endpoint: v.Endpoint, Enclave: v.Enclave})
			}
		}
		if m.holdsStructureOf(id, roomID, v) {
			// An enclave's founding is recorded with the row, so that the room is known for an
			// enclave before any of its events arrive, and is polled and served as one (D-374).
			if err := m.RecordEnclaveFounding(roomID, v.Enclave); err != nil {
				return err
			}
			return m.RecordStructure(roomID, firstNonEmpty(v.Name, roomID))
		}
		return nil
	}
	if err := m.recordListedMachines(id, roomID); err != nil {
		return err
	}
	return m.recordColleagueRoomMachines(id, roomID)
}

// holdsStructureOf reports whether this machine holds, for its structure, a room on the
// user's lists that no session here has joined (D-442, every non-cloud machine of a user
// holds the structure of the user's ordinary rooms). It holds a room one of the user's
// machines or cloud sessions joined (D-450, the machine that answers a cloud task's fetch of
// the lists writes the task's rooms onto them), and not one only offered, since no machine
// of the user's holds an offer's structure to exchange. A cloud session holds none (D-245, a cloud session takes
// its user's lists only from one of the user's machines), and an enclave is held only on
// a machine the enclave admits (D-374, an enclave admits only machines on computers their
// users control or hosted by operators it allows).
func (m *Membership) holdsStructureOf(id *Identity, roomID string, v roomEntry) bool {
	if (len(v.Machines) == 0 && !v.Cloud) || id.Chain.IsTask() || inCloudContainer() {
		return false
	}
	// An enclave that only the user's cloud sessions joined is held for its structure nowhere, since
	// its structure reaches no machine of the user's until one joins it (D-442, every non-cloud
	// machine of a user holds the structure of the user's ordinary rooms).
	if len(v.Machines) == 0 && (v.Enclave != nil || m.IsEnclave(roomID)) {
		return false
	}
	var custodians []string
	switch {
	case v.Enclave.founds(roomID):
		custodians = v.Enclave.Custodians
	case m.IsEnclave(roomID):
		custodians = m.EnclaveCustodians(roomID)
	default:
		return true
	}
	return enclaveRefusalOf(id, false, custodians) == ""
}

// recordColleagueRoomMachines makes, in a cloud session, each colleague the user's
// lists give an address for a place to ask for a room, under the colleague's own
// identifier as an invitation's host is recorded until the colleague's machine names
// itself. A room's sync targets are only the machines of guests its list admits, so a
// colleague who is no guest of the room is never asked. A cloud session then syncs
// with its user's colleagues directly, and not only through one of its user's
// machines, on which it would then depend for every exchange (D-248, a cloud session
// asks its user's colleagues for a room at the addresses its user's lists hold).
func (m *Membership) recordColleagueRoomMachines(id *Identity, roomID string) error {
	if !id.HasUser() || !id.Chain.IsTask() {
		return nil
	}
	for peer, v := range m.lists(id.User).colleagues {
		if v.Forgotten || peer == id.User || len(m.PeerEndpointsOf(peer)) == 0 {
			continue
		}
		if err := m.RecordRoomMachine(roomID, peer, peer); err != nil {
			return err
		}
	}
	return nil
}

// setVerifiedAt records a verification made on another of the user's machines, at
// the time it was made there, or clears one the lists say no longer stands.
func (m *Membership) setVerifiedAt(peer, at string) error {
	var val any
	if at != "" {
		if _, err := time.Parse(time.RFC3339, at); err != nil {
			return nil
		}
		val = at
	}
	_, err := m.db.Exec(`UPDATE known_peers SET verified_at = ? WHERE peer_id = ?`, val, peer)
	return err
}

// setVerifiedBy records how the lists say the colleague was verified.
func (m *Membership) setVerifiedBy(peer, by string) error {
	var val any
	if by == verifiedByLink {
		val = verifiedByLink
	}
	_, err := m.db.Exec(`UPDATE known_peers SET verified_by = ? WHERE peer_id = ?`, val, peer)
	return err
}

// copiedFrom says which of the user's machines a colleague's record was copied from,
// by the name the user gave that machine.
func (m *Membership) copiedFrom(machine string) string {
	if machine == "" {
		return "your other machines"
	}
	var name string
	_ = m.db.QueryRow(`SELECT COALESCE(name,'') FROM machines WHERE machine_key = ?`, machine).Scan(&name)
	return "your machine " + firstNonEmpty(name, PeerName(machine))
}

// settleName gives a colleague the label the user's lists hold for them, which is a name
// the user gave. A label another key has here is written all the same, and both keys
// are then shown with the end of their keys until the user renames one (D-315, a name
// the user gave more than one key is shown with the end of each key).
func (m *Membership) settleName(id *Identity, l userLists, peer string, v colleagueEntry) error {
	want := v.Label
	if want == PeerName(peer) {
		want = ""
	}
	known := m.Knows(peer)
	switch {
	case want == "" && known:
		return nil
	case known && m.Label(peer) == want:
		return nil
	case known:
		return m.writeName(peer, want, "")
	}
	_, err := m.RecordUnattended(id, peer, want, m.copiedFrom(v.LabelBy))
	return err
}

// listOrder lists the colleagues the lists hold, the verified ones first, then by key.
func listOrder(l userLists) []string {
	peers := make([]string, 0, len(l.colleagues))
	for peer := range l.colleagues {
		peers = append(peers, peer)
	}
	sort.Slice(peers, func(i, j int) bool {
		vi, vj := l.colleagues[peers[i]].Verified != "", l.colleagues[peers[j]].Verified != ""
		if vi != vj {
			return vi
		}
		return peers[i] < peers[j]
	})
	return peers
}

// --- the user's default machine, an entry of the user's lists (D-443) ---
//
// The default is the entry default, whose value is a machine's key (D-443, the user's first
// machine is their default machine until the user designates another). The first run designates
// the first machine with counter 1. A machine that is not a cloud session and holds no
// designation designates itself with counter 0, which every designation the user recorded
// outranks, and a cloud session designates nothing. Designations settle as every entry does, on
// the highest counter and then the lowest hash (D-228, a user's colleagues, verifications, labels
// and rooms belong to the user and are copied between the user's machines).
//
// A removal notice that names a next default is a designation of that machine too, which the
// user's passkey made with the removal (D-220, a removal is a notice, and each room's cutoff is an
// event the user's machines post). Its counter, which the passkey signs with the notice, is one
// more than the highest the machine serving the removal page had seen for the default, and at an
// equal counter it outranks a list change, so the notice's next default settles alike on every
// machine holding the same notice whatever designations reach it, and a designation the user makes
// later, one above the highest counter seen, outranks it.

// designee is the machine key a designation names, or "" for a value that is no key.
func (c ListChange) designee() string {
	var k string
	if json.Unmarshal([]byte(c.Value), &k) != nil {
		return ""
	}
	if _, err := PublicFromPeerID(k); err != nil {
		return ""
	}
	return k
}

// designatesItsSigner reports whether the change is a designation of its own signer as the
// default, the one change that may carry counter 0.
func (c ListChange) designatesItsSigner() bool {
	return c.Entry == entryDefault && c.Signer != "" && c.designee() == c.Signer
}

// defaultDesignation is the designation the user's default rests on, and the machine it names.
// Only the trusted designations that name a machine of the user's that counts, a custody record of
// it verifying and no removal naming it, are settled, so that a designation naming a removed
// machine never outranks one naming a machine the user holds. A cloud session has no custody
// record, so no designation of one counts (D-230, a cloud task or a cloud session is never a
// machine of the user's own).
func (m *Membership) defaultDesignation(user string) (ListChange, string, bool) {
	return m.defaultDesignationCounting(user, nil)
}

// defaultDesignationCounting is defaultDesignation with the keys in also counted as machines of
// the user's that count, whatever removes them, so that a restored machine finds the designation
// that named its retired key (carryDefault).
func (m *Membership) defaultDesignationCounting(user string, also map[string]bool) (ListChange, string, bool) {
	rs, changes, err := m.IdentityRecords(user)
	if err != nil {
		return ListChange{}, "", false
	}
	st := Resolve(user, rs)
	counts := func(k string) bool { return st.Current(k) || also[k] }
	var named []ListChange
	for _, c := range changes {
		if c.Entry == entryDefault && counts(c.Signer) && counts(c.designee()) {
			named = append(named, c)
		}
	}
	c, ok := MergeListChanges(user, named)[entryDefault]
	for _, n := range noticeDesignations(user, st) {
		if !counts(n.designee()) {
			continue
		}
		if !ok || n.Counter >= c.Counter {
			c, ok = n, true
		}
		break
	}
	if !ok {
		return ListChange{}, "", false
	}
	return c, c.designee(), true
}

// noticeDesignations is the next default of each removal notice in st that names one, as a
// designation with no signer at the counter the notice carries, which the user's passkey signed
// with it (D-443, the user's first machine is their default machine until the user designates
// another). They are in the order that settles them, the higher counter first and at an equal
// counter the notice with the lower hash, so that the first one whose machine counts is the one
// that settles.
func noticeDesignations(user string, st *UserState) []ListChange {
	type notice struct {
		hash [32]byte
		r    Removal
	}
	var notices []notice
	for h, r := range st.Removals {
		if r.NextDefault != "" && !r.Retires() {
			notices = append(notices, notice{h, r})
		}
	}
	sort.Slice(notices, func(i, j int) bool {
		if a, b := notices[i].r.NextDefaultCounter, notices[j].r.NextDefaultCounter; a != b {
			return a > b
		}
		return bytes.Compare(notices[i].hash[:], notices[j].hash[:]) < 0
	})
	out := make([]ListChange, len(notices))
	for i, n := range notices {
		value, _ := json.Marshal(n.r.NextDefault)
		out[i] = ListChange{User: user, Entry: entryDefault, Value: string(value), Counter: n.r.NextDefaultCounter}
	}
	return out
}

// defaultMachine is the key of the user's default machine, or "" while the user has none.
func (m *Membership) defaultMachine(user string) string {
	_, k, _ := m.defaultDesignation(user)
	return k
}

// designateDefault records machine as the user's default, outranking every designation this
// machine holds.
func (m *Membership) designateDefault(id *Identity, machine string) error {
	return m.writeListChange(id, entryDefault, machine)
}

// settleDefault has this machine, when it is one of the user's that counts and not a cloud
// session, take itself as the default while the user's lists hold no designation of a machine
// that counts, with counter 0, so that a user who lost every machine has the machine they add hold
// their rooms. When the default this machine finds is itself under a designation another machine
// signed, it signs the designation again under its own key with the same counter, so that the
// designation outlives the removal of the machine that made it, whose changes no longer count, and
// after it, and a designation the user makes later, one higher, still outranks it. A cloud session takes no
// designation, since it holds no room's structure (D-442, every non-cloud machine of a user holds
// the structure of the user's ordinary rooms; D-245, a cloud session takes its user's lists only
// from one of the user's machines).
func (m *Membership) settleDefault(id *Identity) error {
	if !id.HasUser() || id.private == nil || id.Chain.IsTask() || inCloudContainer() {
		return nil
	}
	rs, changes, err := m.IdentityRecords(id.User)
	if err != nil {
		return err
	}
	st := Resolve(id.User, rs)
	if !st.Current(id.PeerID) {
		return nil
	}
	if err := m.carryDefault(id, st, changes); err != nil {
		return err
	}
	if _, changes, err = m.IdentityRecords(id.User); err != nil {
		return err
	}
	c, k, ok := m.defaultDesignation(id.User)
	switch {
	case !ok:
		return m.writeListChangeAt(id, entryDefault, id.PeerID, 0)
	case k != id.PeerID || c.Counter == 0 || c.Signer == id.PeerID || c.Signer == "":
		// A next default a removal notice names counts while its machine does, with no machine
		// whose removal could end it, so it needs signing again by no machine.
		return nil
	}
	for _, o := range changes {
		if o.Entry == entryDefault && o.Signer == id.PeerID && o.Counter == c.Counter && o.designee() == id.PeerID {
			return nil
		}
	}
	return m.writeListChangeAt(id, entryDefault, id.PeerID, c.Counter)
}

// carriedSchema records each of the user's removal notices this machine has applied to the user's
// lists, by the notice's hash.
const carriedSchema = `
-- A removal notice of the user's that this machine has applied to the user's lists, by its hash.
-- It is written in the same transaction as the removed machine's changes this machine signed
-- again for it, so that a machine that restarts never carries a change that reached it after it
-- applied the removal (D-458, a removed machine's changes to the user's lists are signed again by
-- the user's other machines).
CREATE TABLE IF NOT EXISTS removals_applied (
  hash TEXT PRIMARY KEY
);`

// errCannotCarryYet is listChangesToCarry's answer on a machine whose signature does not count yet.
var errCannotCarryYet = errors.New("this machine signs no change that counts yet")

// markRemovalsApplied records every removal notice of user this machine holds as applied, with
// nothing signed again, for a machine that held none of the removed machines' changes when each
// removal was made.
func (m *Membership) markRemovalsApplied(user string) error {
	rs, _, err := m.IdentityRecords(user)
	if err != nil {
		return err
	}
	var errs []error
	for h := range Resolve(user, rs).Removals {
		_, err := m.db.Exec(`INSERT OR IGNORE INTO removals_applied (hash) VALUES (?)`, hex.EncodeToString(h[:]))
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// applyRemovals applies to the user's lists each removal notice of the user's that this machine
// holds, verifies and has not applied (applyRemoval).
func (m *Membership) applyRemovals(id *Identity) error {
	if !id.HasUser() {
		return nil
	}
	rs, _, err := m.IdentityRecords(id.User)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range Resolve(id.User, rs).Removals {
		errs = append(errs, m.applyRemoval(id, r))
	}
	return errors.Join(errs...)
}

// applyRemoval has this machine, the first time it applies notice, sign again under its own key each
// change to the user's lists that the removed machine signed, that this machine holds at that moment
// and that settles its entry while the removed machine's changes count, so that what the user
// decided on a machine they remove holds on every machine of theirs once the removal makes that
// machine's changes count for nothing (D-458, a removed machine's changes to the user's lists are
// signed again by the user's other machines). The changes and the record that the notice was
// applied are written in one transaction, so a change that reaches this machine afterwards is never
// carried, even after a restart, and a crash carries all of them or none. A machine that cannot
// sign a change that counts, a cloud session or a restored machine before its custody record is in
// its chain, leaves the notice unapplied, and applies it once it can.
func (m *Membership) applyRemoval(id *Identity, notice Removal) error {
	h := notice.Hash()
	key := hex.EncodeToString(h[:])
	var held int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM removals_applied WHERE hash = ?`, key).Scan(&held); err != nil || held > 0 {
		return err
	}
	carried, err := m.listChangesToCarry(id, notice.Machine)
	if errors.Is(err, errCannotCarryYet) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	for _, c := range carried {
		body, err := json.Marshal(c)
		if err != nil {
			return err
		}
		ch := c.Hash()
		if _, err := tx.Exec(`INSERT OR IGNORE INTO identity_records (hash, user, kind, body, received_at) VALUES (?,?,?,?,?)`,
			hex.EncodeToString(ch[:]), id.User, RecordList, string(body), now); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO removals_applied (hash) VALUES (?)`, key); err != nil {
		return err
	}
	return tx.Commit()
}

// listChangesToCarry is each change to the user's lists that machine signed and that settles its
// entry while machine's changes count, signed again by this machine, when this machine is one of
// the user's that counts and not machine itself. Designations of the default are left out: the
// machine a designation names signs it again itself (settleDefault), and a removal of the default
// names the next default (D-443, the user's first machine is their default machine).
//
// The carried change keeps the counter of the change it carries, so a change the user makes later on
// any machine, one above the highest counter that machine has seen, outranks it, as settleDefault's
// carried designation is outranked. A change of another machine at the same counter with another
// value, which the user made at the same time on another machine, then settles against the carried
// one by hash and may win where the removed machine's change had won; either value was the user's.
// Taking the next counter instead would let the carried change tie with a change the user makes
// later on a machine that has not received it, the reason D-443 rejects that for the default.
func (m *Membership) listChangesToCarry(id *Identity, machine string) ([]ListChange, error) {
	if machine == id.PeerID || !id.HasUser() {
		return nil, nil
	}
	if id.private == nil || id.Chain.IsTask() {
		return nil, errCannotCarryYet
	}
	rs, changes, err := m.IdentityRecords(id.User)
	if err != nil {
		return nil, err
	}
	st := Resolve(id.User, rs)
	if !st.Current(id.PeerID) {
		return nil, errCannotCarryYet
	}
	var counted []ListChange
	for _, c := range changes {
		if st.Current(c.Signer) || c.Signer == machine {
			counted = append(counted, c)
		}
	}
	var out []ListChange
	for entry, c := range MergeListChanges(id.User, counted) {
		if c.Signer != machine || entry == entryDefault {
			continue
		}
		out = append(out, SignListChange(id.private, id.User, entry, c.Value, c.Counter))
	}
	return out, nil
}

// carryDefault has a machine restored with a new key take over the designation that named its old
// key, at that designation's counter, so that the default does not move to another machine when
// the retirement of the old key makes the designation stop counting (D-443, the user's first
// machine is their default machine until the user designates another), as a retirement does (D-367,
// a machine restored from a copy taken while it ran is given a new key, and its old key is
// retired). The old keys are the retired machines whose custody record gives this
// machine's name with a lower serial, since a re-key certifies the new key under the machine's
// name and the next serial of its counter (D-419, a machine given a new key after a restore waits
// for its user's passkey to sign where it runs). The designation is the one that settles when
// those keys count; a designation the user makes later, one higher, still outranks the one this
// machine signs, as it outranks a default's own copy of its designation.
//
// The designation this machine signs has another hash than the one that named its old key, so a
// designation another machine made at the same counter, which lost to the original on the hash, may
// win over it. A machine that receives the old key's retirement before this designation settles the
// default on another machine until the designation arrives, and when that machine is itself, it
// keeps every ordinary room as the default meanwhile and hands them back once this machine has said
// it holds them, as any machine that stops being the default does (handOverIfHeld).
func (m *Membership) carryDefault(id *Identity, st *UserState, changes []ListChange) error {
	mine, ok := st.Machines[id.PeerID]
	if !ok {
		return nil
	}
	old := map[string]bool{}
	for k, ms := range st.Machines {
		if k != id.PeerID && ms.Retired && ms.Custody.Name == mine.Custody.Name && ms.Custody.Serial < mine.Custody.Serial {
			old[k] = true
		}
	}
	if len(old) == 0 {
		return nil
	}
	c, k, ok := m.defaultDesignationCounting(id.User, old)
	if !ok || !old[k] {
		return nil
	}
	for _, o := range changes {
		if o.Entry == entryDefault && o.Signer == id.PeerID && o.Counter == c.Counter && o.designee() == id.PeerID {
			return nil
		}
	}
	return m.writeListChangeAt(id, entryDefault, id.PeerID, c.Counter)
}
