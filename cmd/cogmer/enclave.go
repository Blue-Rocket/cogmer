package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// An enclave is a room type fixed when the room is founded, by the tag its identifier is
// hashed under (D-374, an enclave is a room type fixed at creation, which admits only machines
// on computers their users control or hosted by operators it allows). Its turns are held only by machines whose custody record,
// signed by their user's passkey, says the user controls the computer they run on, and by cloud
// sessions, whose custodian is the model provider that receives the turns anyway (D-115, a centralized
// component must trace to a disclosed tradeoff that benefits the users it affects). A
// newcomer receives its turns only from their admission on (D-376), and a guest's turns after
// a newcomer's admission are held from the newcomer until the guest acknowledges them (D-377).

// enclaveMetaKey is the key of a turn's signed metadata that holds, for a turn written in an
// enclave, the guests its machine held admitted and those of them its user had not yet
// acknowledged.
const enclaveMetaKey = "enclave"

// enclaveAudience is what a turn written in an enclave says about who it was written for.
type enclaveAudience struct {
	// Guests are the users on the enclave's list when the turn was written, as its machine
	// held the list.
	Guests []string `json:"guests"`
	// Unacked are the guests among them whom the turn's user had not acknowledged.
	Unacked []string `json:"unacked,omitempty"`
}

// audienceOf reads a turn's enclave audience from its signed metadata, and reports false for a
// turn that carries none.
func audienceOf(meta json.RawMessage) (enclaveAudience, bool) {
	if len(meta) == 0 {
		return enclaveAudience{}, false
	}
	var m struct {
		Enclave *enclaveAudience `json:"enclave"`
	}
	if json.Unmarshal(meta, &m) != nil || m.Enclave == nil {
		return enclaveAudience{}, false
	}
	return *m.Enclave, true
}

// admitsToEnclave refuses a machine an enclave may not hold: one whose chain carries no custody
// record saying its user controls the computer it runs on, unless its custody record says it
// is hosted, its user's domain is on the enclave's list of custodians, and the machine carries
// that domain's operator's certificate, which the root signed (D-374). A cloud task's key is admitted, since its custodian is the model provider, which receives
// the turns injected into it anyway.
func admitsToEnclave(link ChainLink, custodians []string) error {
	if link.Kind == KindTask {
		return nil
	}
	if link.Custody == nil {
		return errors.New("the machine carries no record, signed by its user's passkey, of where it runs, and an enclave admits only a machine on a computer its user controls or one its list allows")
	}
	if link.Custody.Where == CustodyControlled {
		return nil
	}
	if _, domain, err := splitUserID(link.User); err == nil && link.Custody.Where == CustodyHosted &&
		slices.Contains(custodians, domain) && link.Hosted != nil && link.Hosted.Domain == domain {
		return nil
	}
	return fmt.Errorf("the machine runs on %s, and the enclave admits only a machine on a computer its user controls or one hosted by %s", link.Custody.Text(link.User), custodianText(custodians))
}

// custodianText names an enclave's custodians for a person.
func custodianText(custodians []string) string {
	if len(custodians) == 0 {
		return "nobody else"
	}
	return "an operator of " + strings.Join(custodians, " or ")
}

// withStoredHosting is link with the operator certificate this machine keeps for its machine, when
// the chain that came with an event carried none, since a relay can drop it (D-357).
func (m *Membership) withStoredHosting(user string, link ChainLink) ChainLink {
	if link.Hosted != nil || link.Custody == nil || link.Custody.Where != CustodyHosted {
		return link
	}
	for _, h := range m.HostingOf(user) {
		if h.Machine.Machine != link.Machine {
			continue
		}
		if hl, err := h.Verify(user, link.Machine); err == nil && m.checkOperator(&hl) == nil {
			link.Hosted = &hl
			return link
		}
	}
	return link
}

// checkCustodianList refuses a list of custodians that is not sorted, names a domain twice, or
// names something that is not a host name in lower case.
func checkCustodianList(cs []string) error {
	for i, c := range cs {
		if err := checkDomain(c); err != nil {
			return err
		}
		if i > 0 && cs[i-1] >= c {
			return errors.New("an enclave's custodians are not sorted, or name a domain twice")
		}
	}
	return nil
}

// custodianCandidates is every domain this machine may offer as an enclave's custodian: its
// user's own domain first, when it holds the root's current certificate of it, then each domain
// whose operator certificate it holds for a colleague's hosted machine that counts now, each
// once. A domain enters the list only through a certificate the root signed.
func (d *Daemon) custodianCandidates() []string {
	var out []string
	seen := map[string]bool{}
	add := func(dom string) {
		if dom != "" && !seen[dom] {
			seen[dom] = true
			out = append(out, dom)
		}
	}
	if d.id.HasUser() && IsP256ID(d.id.User) {
		if _, own, err := UserKey(d.id.User); err == nil {
			if raw, err := os.ReadFile(filepath.Join(d.homeDirectory(), domainCertFile)); err == nil {
				var c OperatorCert
				var revoked *RevocationList
				if l, ok := d.members.Revocations(); ok {
					revoked = &l
				}
				if decodeExactly(raw, &c) == nil && c.certifiesDomainAt(own, time.Now(), revoked) == nil {
					add(own)
				}
			}
		}
	}
	var rest []string
	for _, u := range d.members.UsersWithHosting() {
		for _, h := range d.members.HostingOf(u) {
			hl, err := h.Verify(u, h.Machine.Machine)
			if err != nil || hl.LiveAt(time.Now()) != nil || d.members.checkOperator(&hl) != nil {
				continue
			}
			rest = append(rest, hl.Domain)
		}
	}
	sort.Strings(rest)
	for _, r := range rest {
		add(r)
	}
	return out
}

// checkCustodianChoice takes the domains a user chose as an enclave's custodians, refusing any this
// machine does not offer, and gives them sorted and each once.
func (d *Daemon) checkCustodianChoice(chosen []string) ([]string, error) {
	offered := d.custodianCandidates()
	var out []string
	for _, c := range chosen {
		c = strings.ToLower(strings.TrimSpace(c))
		if !slices.Contains(offered, c) {
			return nil, fmt.Errorf("%s is not a domain whose operator's certificate this machine holds, so an enclave cannot allow it; it can allow %s", c, custodianText(offered))
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out, nil
}

// enclaveRefusal says why this machine may hold no enclave whose custodians are those given, and
// is empty when it may.
func (d *Daemon) enclaveRefusal(custodians []string) string {
	return enclaveRefusalOf(d.id, d.cloud != nil, custodians)
}

// enclaveRefusalOf is enclaveRefusal for the machine whose identity is id, a cloud session when
// cloud is set.
func enclaveRefusalOf(id *Identity, cloud bool, custodians []string) string {
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain == nil {
		return "An enclave is only for a user whose identity is a passkey, on a machine that says where it runs."
	}
	if cloud {
		return ""
	}
	link := ChainLink{User: id.User, Kind: KindMachine, Machine: id.PeerID, Custody: id.Chain.Custody}
	if h := id.Chain.Hosting; h != nil {
		if hl, err := h.Verify(id.User, id.PeerID); err == nil {
			link.Hosted = &hl
		}
	}
	if err := admitsToEnclave(link, custodians); err != nil {
		if link.Custody != nil && link.Custody.Where == CustodyHosted {
			allows := "allows no hosted machine, so it keeps its turns only on computers the people in it control and in their cloud sessions"
			if len(custodians) > 0 {
				allows = "allows only the machines hosted by the operator of " + strings.Join(custodians, " or ") +
					", besides computers the people in it control and their cloud sessions"
			}
			own := ""
			if _, domain, err := splitUserID(id.User); err == nil && !slices.Contains(custodians, domain) {
				own = " An enclave that allows the operator of " + domain + " can be held here."
			}
			return fmt.Sprintf("This machine runs on %s, and this enclave %s.%s Otherwise take part from a cloud session or from a machine on a computer you control.",
				link.Custody.Text(link.User), allows, own)
		}
		return "This machine has not said where it runs, and an enclave keeps its turns only on computers the people in it control. Say where it runs on its identity page first."
	}
	return ""
}

// enclaveMeta is the signed metadata a turn written now in roomID carries, with meta's own
// keys, when the room is an enclave: the users this machine holds on its list, and those of
// them its user has not acknowledged. Called with d.mu held.
func (d *Daemon) enclaveMeta(roomID string, meta map[string]any) map[string]any {
	if !d.members.IsEnclave(roomID) {
		return meta
	}
	g := d.guestList(roomID)
	a := enclaveAudience{Guests: []string{}}
	if g != nil {
		for u, on := range g.Admitted {
			if on {
				a.Guests = append(a.Guests, u)
			}
		}
	}
	sort.Strings(a.Guests)
	a.Unacked = d.inheritPending(roomID)
	out := map[string]any{}
	for k, v := range meta {
		out[k] = v
	}
	out[enclaveMetaKey] = a
	return out
}

// Pending is every newcomer to an enclave this machine's user has not acknowledged.
func (m *Membership) Pending(roomID string) []string {
	rows, err := m.db.Query(`SELECT user FROM enclave_pending WHERE room_id = ? ORDER BY user`, roomID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			out = append(out, u)
		}
	}
	return out
}

func (m *Membership) setPending(roomID, user string, pending bool) error {
	if pending {
		_, err := m.db.Exec(`INSERT OR IGNORE INTO enclave_pending (room_id, user) VALUES (?, ?)`, roomID, user)
		return err
	}
	_, err := m.db.Exec(`DELETE FROM enclave_pending WHERE room_id = ? AND user = ?`, roomID, user)
	return err
}

// notePending records the newcomers to an enclave that this machine's user has to acknowledge,
// given the list cached before a change (before) and the list after it (after): each user
// admitted now and not before, while this machine's user was already a guest, whom this
// machine's user did not invite and has not acknowledged. A machine that holds no earlier list,
// as one that has just joined, records none, since its user saw the list when joining. Called
// with d.mu held, after the room's guest events were stored.
func (d *Daemon) notePending(store *Store, before, after *GuestList) {
	if after == nil || !after.Enclave || !d.id.HasUser() {
		return
	}
	me := d.id.User
	acked := map[string]bool{}
	if evs, err := d.countingGuestEvents(store, after.Room); err == nil {
		for _, e := range evs {
			if e.Kind == GuestAck && e.Author == me {
				acked[e.Subject] = true
			}
		}
	}
	invitedBy := map[string]string{}
	for _, c := range after.Changes {
		if c.Kind == GuestInvite {
			invitedBy[c.Subject] = c.Author
		}
	}
	for u, on := range after.Admitted {
		switch {
		case u == me:
		case !on || acked[u] || invitedBy[u] == me:
			_ = d.members.setPending(after.Room, u, false)
		case before != nil && before.Admitted[me] && !before.Admitted[u]:
			if err := d.members.setPending(after.Room, u, true); err != nil {
				log.Printf("enclave: could not record %s as a newcomer to acknowledge: %v", PeerName(u), err)
			}
		}
	}
}

// enclaveServing is, for a guest's machine asking for an enclave, what of each signer's turns
// it is sent: before[signer] is the sequence through which the signer's turns were written
// before the asker's user was admitted, which it never receives (D-376), and until[signer] is
// the last of the signer's turns it receives while the signer's user has not acknowledged the
// asker's user (D-377). A signer absent from until is sent everything past before.
type enclaveServing struct {
	before map[string]int64
	until  map[string]int64
	// skip is each turn past before that names no place for the asker, which is left out.
	skip map[string]map[int64]bool
}

// sends reports whether an event is sent to the asker: every change to the room's structure, since
// the guest list's changes reach every guest, and a turn past before, within until and not
// skipped. An event of a type this build does not know is judged as a turn, since it may hold
// what a newcomer is not sent (D-513, an event of a type a machine does not know is kept and
// passed on). Sync and the image handler both judge a turn by it, so that an image reaches a
// guest only through a turn the guest receives (D-376, a newcomer receives an enclave's turns
// from their admission on; D-377, a guest's turns are held from a newcomer until the guest
// acknowledges them). The zero value sends everything, as an ordinary room does.
func (s enclaveServing) sends(e *Event) bool {
	if isStructureEventType(e.EventType) {
		return true
	}
	signer := e.signerKey()
	if e.PeerSequence <= s.before[signer] {
		return false
	}
	if last, ok := s.until[signer]; ok && e.PeerSequence > last {
		return false
	}
	return !s.skip[signer][e.PeerSequence]
}

// servingFor computes what of an enclave asker's user is sent. Called with d.mu held, or
// from a request handler, since it only reads.
func (d *Daemon) servingFor(store *Store, roomID, asker string) (enclaveServing, error) {
	out := enclaveServing{before: map[string]int64{}, until: map[string]int64{}, skip: map[string]map[int64]bool{}}
	acked := map[string]bool{} // authors who acknowledged the asker or invited them
	evs, err := d.countingGuestEvents(store, roomID)
	if err != nil {
		return out, err
	}
	if g := d.guestList(roomID); g != nil {
		for _, c := range g.Changes {
			if c.Kind == GuestInvite && c.Subject == asker {
				acked[c.Author] = true
			}
		}
	}
	for _, e := range evs {
		if e.Kind == GuestAck && e.Subject == asker {
			acked[e.Author] = true
		}
	}
	rows, err := store.db.Query(`SELECT signer, peer_id, peer_sequence, metadata FROM events
		WHERE room_id = ? AND event_type IN (?, ?, ?) ORDER BY signer, peer_sequence`,
		roomID, EventUserPrompt, EventAssistantMessage, EventUserImage)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	listed := map[string]bool{}  // signers with a turn that names the asker among its guests
	unacked := map[string]bool{} // signers with a turn that names the asker as unacknowledged
	for rows.Next() {
		var signer, peer string
		var seq int64
		var meta sql.NullString
		if err := rows.Scan(&signer, &peer, &seq, &meta); err != nil {
			return out, err
		}
		// A row that holds only a turn's outline carries no metadata, so its audience is not
		// known here, and it judges nothing: such a row reached this machine from a machine of
		// its own user that held it for that user, and a machine of another user is sent no
		// outline (D-442, every non-cloud machine of a user holds the structure of the user's
		// ordinary rooms). The whole turns around it say where the asker's admission falls.
		if peer == asker || !meta.Valid {
			continue
		}
		a, _ := audienceOf(json.RawMessage(meta.String))
		in := slices.Contains(a.Guests, asker)
		switch {
		case !in && !listed[signer]:
			out.before[signer] = seq
		case !in:
			if out.skip[signer] == nil {
				out.skip[signer] = map[int64]bool{}
			}
			out.skip[signer][seq] = true
		default:
			listed[signer] = true
			if !acked[peer] && slices.Contains(a.Unacked, asker) && !unacked[signer] {
				unacked[signer] = true
				out.until[signer] = seq - 1
			}
		}
	}
	return out, rows.Err()
}

// heldFrom is, for this machine's user, each newcomer to the enclave they have not
// acknowledged, as the view and the prompt hook show them.
type uiNewcomer struct {
	User   string `json:"user"`
	Name   string `json:"name"`
	Domain string `json:"domain,omitempty"`
	// Hosted is each of the newcomer's machines their domain's operator hosts, whose
	// computer keeps the enclave's turns.
	Hosted []uiHostedMachine `json:"hosted,omitempty"`
}

// isUnacknowledgedNewcomer reports whether user is a newcomer to the enclave roomID whom this
// machine's user has not acknowledged.
func (d *Daemon) isUnacknowledgedNewcomer(roomID, user string) bool {
	for _, u := range d.members.Pending(roomID) {
		if u == user {
			return true
		}
	}
	return false
}

func (d *Daemon) newcomers(roomID string) []uiNewcomer {
	var out []uiNewcomer
	for _, u := range d.members.Pending(roomID) {
		n := uiNewcomer{User: u, Name: d.members.Label(u), Hosted: d.members.HostedMachines(u)}
		if _, dom, err := UserKey(u); err == nil && dom != d.domain() {
			n.Domain = dom
		}
		out = append(out, n)
	}
	return out
}

// newcomerLine is what the prompt hook shows the user, through its systemMessage, for a session
// in an enclave with newcomers its user has not acknowledged, and is empty otherwise.
func (d *Daemon) newcomerLine(room Room) string {
	ns := d.newcomers(room.RoomID)
	if len(ns) == 0 {
		return ""
	}
	var names []string
	for _, n := range ns {
		s := n.Name
		if s == "" {
			s = PeerName(n.User)
		}
		if n.Domain != "" {
			s += " (" + n.Domain + ")"
		}
		names = append(names, s)
	}
	return fmt.Sprintf("cogmer: %s joined the enclave %s. Your turns are not shared with them until you acknowledge them in the view.",
		strings.Join(names, ", "), room.RoomName)
}

// newcomerNotice is newcomerLine for the newcomers a session has not yet been told of, and
// records them as told. Called with d.mu held.
func (d *Daemon) newcomerNotice(room Room, session string) string {
	if session == "" || !d.members.IsEnclave(room.RoomID) {
		return ""
	}
	fresh := false
	for _, u := range d.members.Pending(room.RoomID) {
		k := session + "\x00" + room.RoomID + "\x00" + u
		if d.newcomerShown == nil {
			d.newcomerShown = map[string]bool{}
		}
		if !d.newcomerShown[k] {
			d.newcomerShown[k], fresh = true, true
		}
	}
	if !fresh {
		return ""
	}
	return d.newcomerLine(room)
}

// enclaveNote is what creating an enclave tells the user.
const enclaveNote = "\nThis room is an enclave, which is fixed for it. Its turns are kept only on machines whose users\n" +
	"said, with their passkey, that they control the computer, on machines hosted by an operator the\n" +
	"enclave allows, and in cloud sessions. A colleague you invite receives its turns from their admission on, and the others'\n" +
	"turns reach them once each of the others acknowledges them.\n"

// enclaveViewNote is what the view says about an enclave on this machine: why the machine holds
// none of it; on a machine of the user's that holds it, which removed machines it waits for a
// cutoff for (D-444, each machine of the user that finds no cutoff following from a removal notice
// in a room whose structure it holds posts one); and in a cloud session, that none of the user's
// machines keeps the enclave when none holds its structure (D-442, every non-cloud machine of a
// user holds the structure of the user's ordinary rooms, and an enclave the user joined only from
// cloud sessions reaches none of them), or else that each hosted machine of the user's the enclave
// does not allow keeps no copy, with where the user's cloud sessions get its history (D-371, a
// hosted user's cloud session in an enclave syncs with the machines the enclave admits).
func (d *Daemon) enclaveViewNote(roomID string) string {
	allowed := d.members.EnclaveCustodians(roomID)
	if why := d.enclaveRefusal(allowed); why != "" {
		return why
	}
	if d.cloud == nil {
		return d.cutoffWaitNote(roomID)
	}
	if !d.id.HasUser() {
		return ""
	}
	if d.noMachineKeepsEnclave(roomID) {
		return noMachineKeepsText
	}
	hosted := hostedOutsideEnclave(d.members.HostedMachines(d.id.User), allowed)
	if len(hosted) == 0 {
		return ""
	}
	verb := "keeps"
	if len(hosted) > 1 {
		verb = "keep"
	}
	return "Your " + joinHosted(hosted) + ", " + verb + " no copy of this enclave. " + enclaveHistoryText(allowed)
}

// noMachineKeepsText is what a cloud session's page of an enclave says when none of the user's
// machines keeps the enclave.
const noMachineKeepsText = "None of your machines keeps a copy of this enclave, so your cloud sessions get its history only from your colleagues' machines, and a new session sees earlier turns only while one of those is on."

// noMachineKeepsEnclave reports, in a cloud session, whether none of the user's machines holds the
// enclave's structure: whether the user's room list names the enclave and names no machine of the
// user's that the enclave admits as having joined it. Only those machines hold an enclave's
// structure, which they pass among themselves, so an enclave joined only from cloud sessions
// reaches none of them (D-442, every non-cloud machine of a user holds the structure of the user's
// ordinary rooms; D-450, the machine that answers a cloud task's fetch of the user's lists writes
// the task's rooms onto them). A room the list does not name yet is not judged.
func (d *Daemon) noMachineKeepsEnclave(roomID string) bool {
	v, ok := d.members.roomEntryOf(d.id.User, roomID)
	if !ok {
		return false
	}
	return !slices.ContainsFunc(v.Machines, func(m string) bool { return d.holdsStructure(m, roomID) })
}

// cutoffWaitNote is what an enclave's page on a machine of the user's that holds it says while the
// enclave waits for a cutoff: each machine of the user's that a removal notice which is not a
// retirement removed, that signed an event the enclave holds here, and for which the enclave holds
// no cutoff following from that notice. Only the user's machines the enclave admits post its
// cutoffs, so the page says what it waits for until one arrives (D-444, each machine of the user
// that finds no cutoff following from a removal notice in a room whose structure it holds posts
// one). A cloud session holds no structure and posts none, so its page says nothing of it, and a
// colleague's page marks each such turn instead, as not given to an assistant until a cutoff comes
// (D-221, an event whose removal notices the receiver lacks is withheld from the assistant until
// fetched). It is empty when the enclave waits for none.
func (d *Daemon) cutoffWaitNote(roomID string) string {
	if d.cloud != nil || !d.id.HasUser() {
		return ""
	}
	store, err := d.storeFor(roomID)
	if err != nil {
		return ""
	}
	st := d.members.UserState(d.id.User, nil)
	seen := map[string]bool{}
	var names []string
	for _, n := range st.Removals {
		if n.Retires() || seen[n.Machine] || st.hasCutoff(roomID, n.Hash()) {
			continue
		}
		if signed, err := store.signedIn(roomID, n.Machine); err != nil || !signed {
			continue
		}
		seen[n.Machine] = true
		name := PeerName(n.Machine)
		if ms, ok := st.Machines[n.Machine]; ok && ms.Custody.Name != "" {
			name = ms.Custody.Name
		}
		names = append(names, "‘"+name+"’")
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return "This enclave waits for a cutoff for the removed machine " + names[0] + "."
	}
	sort.Strings(names)
	return "This enclave waits for a cutoff for each of the removed machines " +
		strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1] + "."
}

// offerEnclaveNote is what a user is told, before joining, of an offered room the offer
// proves an enclave: that it is one and which operators it allows, and for each machine of
// the user's own hosted by an operator it does not allow, that the machine will keep no copy and
// where the user's cloud sessions get the enclave's history (D-371, a hosted user's cloud
// session in an enclave syncs with the machines the enclave admits). It is empty for an
// ordinary room.
func (m *Membership) offerEnclaveNote(user string, f *EnclaveFounding) string {
	if f == nil {
		return ""
	}
	note := "This room is an enclave: its turns are kept only on computers the people in it control"
	if len(f.Custodians) > 0 {
		note += ", or by " + strings.Join(f.Custodians, " or ")
	}
	note += "."
	if hosted := hostedOutsideEnclave(m.HostedMachines(user), f.Custodians); len(hosted) > 0 {
		note += " Your " + joinHosted(hosted) + ", won't keep a copy. " + enclaveHistoryText(f.Custodians)
	}
	return note
}

// hostedOutsideEnclave is each of hosted whose domain is not among an enclave's custodians.
func hostedOutsideEnclave(hosted []uiHostedMachine, custodians []string) []uiHostedMachine {
	var out []uiHostedMachine
	for _, h := range hosted {
		if !slices.Contains(custodians, h.Domain) {
			out = append(out, h)
		}
	}
	return out
}

// joinHosted names hosted machines, each with the domain whose operator hosts it.
func joinHosted(hosted []uiHostedMachine) string {
	var names []string
	for _, h := range hosted {
		names = append(names, "\u2018"+h.Machine+"\u2019, hosted by "+h.Domain)
	}
	switch len(names) {
	case 1:
		return names[0]
	case 2:
		return names[0] + ", and " + names[1]
	}
	return strings.Join(names[:len(names)-1], "; ") + "; and " + names[len(names)-1]
}

// enclaveHistoryText says where a user's cloud sessions get an enclave's history. Where the
// enclave allows operators, their hosted machines hold it too, so it names the machines the
// enclave allows rather than computers.
func enclaveHistoryText(custodians []string) string {
	from := "your colleagues' computers and your own"
	if len(custodians) > 0 {
		from = "the machines the enclave allows"
	}
	return "Your cloud sessions get the room's history from " + from + ", so a new session sees earlier turns only while one of those is on."
}

// UsersWithHosting is every user this machine keeps a hosted machine's certificates for.
func (m *Membership) UsersWithHosting() []string {
	rows, err := m.db.Query(`SELECT DISTINCT user FROM identity_records WHERE kind = ? ORDER BY user`, RecordHosting)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			out = append(out, u)
		}
	}
	return out
}

// inheritPending is every newcomer this machine's user has not acknowledged in the enclave: those
// this machine recorded, and those the newest turn of the user's own from another of their
// machines names as unacknowledged, so that a machine that joined after a newcomer was admitted,
// such as a new cloud session, holds its turns from them as the user's other machines do (D-377).
// A newcomer the user acknowledged or invited is left out, and is recorded as acknowledged here.
// Called with d.mu held.
func (d *Daemon) inheritPending(roomID string) []string {
	pending := d.members.Pending(roomID)
	store, err := d.storeFor(roomID)
	if err != nil || !d.id.HasUser() {
		return pending
	}
	me := d.id.User
	var meta sql.NullString
	// The newest turn whose metadata is held: a row that holds only a turn's outline says
	// nothing of whom it was held from (D-441, an event is signed over a digest of its text and
	// metadata, so that its outline verifies without them).
	_ = store.db.QueryRow(`SELECT metadata FROM events WHERE room_id = ? AND peer_id = ? AND signer <> ?
		AND event_type IN (?, ?, ?) AND metadata IS NOT NULL ORDER BY timestamp DESC LIMIT 1`,
		roomID, me, d.id.PeerID, EventUserPrompt, EventAssistantMessage, EventUserImage).Scan(&meta)
	a, ok := audienceOf(json.RawMessage(meta.String))
	if !ok || len(a.Unacked) == 0 {
		return pending
	}
	settled := map[string]bool{}
	if evs, err := d.countingGuestEvents(store, roomID); err == nil {
		for _, e := range evs {
			if e.Author == me && (e.Kind == GuestAck || e.Kind == GuestInvite) {
				settled[e.Subject] = true
			}
		}
	}
	g := d.guestList(roomID)
	for _, u := range a.Unacked {
		if settled[u] || g == nil || !g.Admitted[u] || slices.Contains(pending, u) {
			continue
		}
		if err := d.members.setPending(roomID, u, true); err == nil {
			pending = append(pending, u)
		}
	}
	sort.Strings(pending)
	return pending
}

// enclaveJoinRefusal says why this machine holds none of roomID, when the room is an enclave
// that does not admit it, and is empty otherwise.
func enclaveJoinRefusal(m *Membership, id *Identity, roomID string) string {
	if !m.IsEnclave(roomID) {
		return ""
	}
	return enclaveRefusalOf(id, id.Chain.IsTask(), m.EnclaveCustodians(roomID))
}
