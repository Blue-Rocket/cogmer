package main

import (
	"bufio"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// --- invitation links and their replies ---
//
// A user invites a colleague they do not know yet by sending a link over a channel the two
// already trust, such as a chat they share, and the invitation completes only when the colleague
// sends a reply link back over that channel (D-404, an invitation link and its reply verify two
// colleagues over a channel they trust, with no call). Both links carry everything after `#`, so
// the domain's server never receives it, and none of it is a secret: the invitation names the
// inviting user's pairing string, the room's identifier and name, a random value naming the
// invitation, the inviting machine and when it was made; the reply names the colleague's pairing
// string, the invitation's value and the inviting machine.
//
// Opening a link acts on it only once its opener confirms it on the link's page with their
// passkey, which signs a record naming the link and a challenge from the opener's machine
// (LinkConfirm), or accepts an invitation with their first run's tap. A command given a link opens
// that page, or prints its address, and confirms nothing (D-163, only a person's confirmation
// of a link records a verification, and a refused link records nothing). The colleague's confirmation records the inviting user
// as verified by link and the room as awaiting their reply, and gives them the reply; the
// inviting user's confirmation of the reply, on the machine that made the invitation, records the
// colleague as verified by link and puts them on the room's guest list, and the offer then reaches
// the colleague's machines (D-105, an invitation is delivered to a paired guest as an offer).

const (
	// linkConfirmScheme is the passkey's record that confirms a link, under the tag
	// peer-room/link-confirm/v11. A later format takes a new number, and this one is never
	// edited.
	linkConfirmScheme = 11

	linkKindInvitation = "i"
	linkKindReply      = "r"

	// linkInvitationTTL is how long an invitation can be opened and answered.
	linkInvitationTTL = 30 * 24 * time.Hour
	// linkInvitationOld is the age past which confirming a reply says how old the invitation is.
	linkInvitationOld = 7 * 24 * time.Hour

	linkInvitationsFile = "link-invitations.json"
	linkAwaitingFile    = "link-awaiting.json"
	linkSpentFile       = "link-first-run.json"
	// linkHostsFile is what each colleague's confirmed reply said of where their machine runs, by the
	// colleague's user, kept for as long as the colleague is (D-465).
	linkHostsFile = "link-hosts.json"

	// maxLinkPayload bounds a link's fragment, which carries two keys, an address and names.
	maxLinkPayload = 2048
)

// linkPayload is what a link carries after `#`, as base64url of its JSON.
type linkPayload struct {
	Kind       string `json:"k"`
	Peer       string `json:"p"`
	Room       string `json:"r,omitempty"`
	RoomName   string `json:"n,omitempty"`
	Invitation string `json:"i"`
	Machine    string `json:"m"`
	Made       int64  `json:"t,omitempty"`
	// HostedBy is, in a link made on a hosted machine or by a user whose default machine is hosted,
	// the domain whose operator keeps the user's rooms, which is the sending user's own domain, since
	// an operator hosts machines only for its own users, so that whoever the link reaches is told
	// before the two share a room: the inviting user before admitting the colleague who replied (D-465,
	// a reply link says when the replier's machine is hosted, and the inviting user is told before
	// admitting them), and the colleague before accepting the invitation (D-469, an invitation link
	// says when the inviting user's machine is hosted, and the colleague is told before accepting).
	HostedBy string `json:"h,omitempty"`
}

// linkURL is the link to the page that opens payload among domain's signing pages: /i for an
// invitation and /r for a reply, with the payload after `#`.
func linkURL(domain string, p linkPayload) string {
	raw, _ := json.Marshal(p)
	return signBase(domain) + "/" + p.Kind + "#" + base64.RawURLEncoding.EncodeToString(raw)
}

// linkFragment is the part of a link after `#`, from the link or from that part alone.
func linkFragment(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '#'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// isLinkArg reports whether s is an invitation or reply link of a domain, as a command is given it.
func isLinkArg(s, kind string) bool {
	if !strings.HasPrefix(s, "https://") {
		return false
	}
	_, rest, ok := strings.Cut(strings.TrimPrefix(s, "https://"), "/")
	return ok && strings.HasPrefix(rest, kind+"#")
}

// linkKeys is every key a link's JSON can hold, as its page reads them.
var linkKeys = map[string]bool{"k": true, "p": true, "r": true, "n": true, "i": true, "m": true, "t": true, "h": true}

// linkKeysExact reports whether every key of a link's JSON is one of linkKeys, spelled exactly, so that
// no key that Go's decoder matches regardless of case reads differently on the link's page, which
// matches keys exactly, as a second "H" beside "h" would.
func linkKeysExact(raw []byte) bool {
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil {
		return false
	}
	for k := range keys {
		if !linkKeys[k] {
			return false
		}
	}
	return true
}

// parseLink reads a link's fragment and checks what each field can be checked for here.
func parseLink(s string) (linkPayload, string, error) {
	frag := linkFragment(s)
	var p linkPayload
	if frag == "" || len(frag) > maxLinkPayload {
		return p, "", errors.New("that is not a cogmer invitation or reply link")
	}
	raw, err := base64.RawURLEncoding.DecodeString(frag)
	if err != nil || json.Unmarshal(raw, &p) != nil || !linkKeysExact(raw) {
		return p, "", errors.New("that is not a cogmer invitation or reply link")
	}
	peer, _, _ := parsePairing(p.Peer)
	if err := CheckUserID(peer); err != nil {
		return p, "", errors.New("the link names no user")
	}
	if len(p.Invitation) < 16 || len(p.Invitation) > 64 || strings.ContainsAny(p.Invitation, " \n") {
		return p, "", errors.New("the link names no invitation")
	}
	switch p.Kind {
	case linkKindInvitation:
		if _, ok := receivedRoomName(p.RoomName); !ok || !isRoomID(p.Room) {
			return p, "", errors.New("the invitation names no room cogmer made")
		}
	case linkKindReply:
	default:
		return p, "", errors.New("that is not a cogmer invitation or reply link")
	}
	// A link names as its sender's host only the sending user's own domain, the one operator that can
	// host a machine of theirs, so that a link can say nothing else there.
	if _, domain, err := splitUserID(peer); p.HostedBy != "" && (err != nil || p.HostedBy != domain) {
		return p, "", fmt.Errorf("the %s names a host other than its sender's own domain", map[string]string{linkKindInvitation: "invitation", linkKindReply: "reply"}[p.Kind])
	}
	return p, frag, nil
}

// LinkConfirm is the record a user's passkey signs to confirm a link it opened: the link's
// kind, its fragment, and the challenge of the machine that acts on it, which is empty only when
// the confirmation rides a user's first run (D-397, a first run's records are signed by one
// passkey assertion over a record that names each of their hashes).
type LinkConfirm struct {
	Scheme    int        `json:"scheme"`
	Kind      string     `json:"kind"`
	Link      string     `json:"link"`
	Challenge string     `json:"challenge,omitempty"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

func (r LinkConfirm) signingBytes() ([]byte, error) {
	if r.Scheme != linkConfirmScheme {
		return nil, unknownScheme("link confirmation", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/link-confirm/v11")
	b.num(linkConfirmScheme)
	b.str(r.Kind)
	b.str(r.Link)
	b.str(r.Challenge)
	return b, nil
}

// Hash is what the passkey signs.
func (r LinkConfirm) Hash() [32]byte { return recordHash(r.signingBytes()) }

// --- what each side keeps ---

// linkInvitation is an invitation this machine made, kept until it expires.
type linkInvitation struct {
	ID        string      `json:"id"`
	Room      string      `json:"room"`
	RoomName  string      `json:"roomName"`
	Label     string      `json:"label"`
	Made      time.Time   `json:"made"`
	Cancelled bool        `json:"cancelled,omitempty"`
	Replies   []linkReply `json:"replies,omitempty"`
}

// linkReply is a reply the user confirmed for an invitation.
type linkReply struct {
	Peer string    `json:"peer"`
	Name string    `json:"name,omitempty"`
	At   time.Time `json:"at"`
}

// linkAwaiting is an invitation the user confirmed, whose reply the inviting user has yet to open.
type linkAwaiting struct {
	ID       string    `json:"id"`
	Room     string    `json:"room"`
	RoomName string    `json:"roomName"`
	Inviter  string    `json:"inviter"`
	Reply    string    `json:"reply"`
	Made     time.Time `json:"made"`
	// Admitted is when the inviting user's machine offered the room this invitation named, which it
	// does once that user confirms the reply (D-105, an invitation is delivered to a paired guest as an
	// offer).
	Admitted time.Time `json:"admitted,omitempty"`
}

// linkState is the invitations a machine made, those its user confirmed and awaits replies to, and
// the first runs whose acceptance it took, each a file in the state directory.
type linkState struct {
	mu sync.Mutex
}

func (d *Daemon) readLinkFile(name string, v any) {
	raw, err := os.ReadFile(filepath.Join(d.homeDirectory(), name))
	if err == nil {
		_ = json.Unmarshal(raw, v)
	}
}

func (d *Daemon) writeLinkFile(name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := ensureDir(d.homeDirectory()); err != nil {
		return err
	}
	path := filepath.Join(d.homeDirectory(), name)
	if err := writeSynced(path+".tmp", raw); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// linkInvitations is every invitation this machine made that has not expired, under links.mu.
func (d *Daemon) linkInvitationsLocked(now time.Time) map[string]linkInvitation {
	return linkInvitationsIn(d.homeDirectory(), now)
}

// linkInvitationsIn is the invitations by link the machine whose state directory is dir made and
// that have not expired, which a command reads as the daemon does.
func linkInvitationsIn(dir string, now time.Time) map[string]linkInvitation {
	all := map[string]linkInvitation{}
	if raw, err := os.ReadFile(filepath.Join(dir, linkInvitationsFile)); err == nil {
		_ = json.Unmarshal(raw, &all)
	}
	for id, inv := range all {
		if now.Sub(inv.Made) > linkInvitationTTL {
			delete(all, id)
		}
	}
	return all
}

// awaitsReply is whether an invitation this machine made waits for its reply: nobody cancelled it
// and no reply has answered it.
func (inv linkInvitation) awaitsReply() bool { return !inv.Cancelled && len(inv.Replies) == 0 }

func (d *Daemon) linkAwaitingLocked(now time.Time) map[string]linkAwaiting {
	return linkAwaitingIn(d.homeDirectory(), now)
}

// linkAwaitingIn is the invitations the user of the machine whose state directory is dir accepted
// by link there and that have not expired, which a command reads as the daemon does.
func linkAwaitingIn(dir string, now time.Time) map[string]linkAwaiting {
	all := map[string]linkAwaiting{}
	if raw, err := os.ReadFile(filepath.Join(dir, linkAwaitingFile)); err == nil {
		_ = json.Unmarshal(raw, &all)
	}
	for id, a := range all {
		if now.Sub(a.Made) > linkInvitationTTL {
			delete(all, id)
		}
	}
	return all
}

// --- the inviting user: making an invitation ---

// makeLinkInvitation makes an invitation to roomID for a colleague the user calls label, and gives
// its link. Only a machine whose user is a passkey user's, and which is in the room, makes one,
// since the reply has to reach a machine that can put the colleague on the room's guest list.
func (d *Daemon) makeLinkInvitation(roomID, label string, now time.Time) (string, error) {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || d.isTask() {
		return "", errors.New("only a machine of a user whose identity is a passkey makes an invitation link")
	}
	label = sanitizeName(label)
	if label == "" {
		return "", errors.New("say what you call the colleague the invitation is for")
	}
	if err := d.members.NameFree(label, ""); err != nil {
		var taken *NameTakenError
		if errors.As(err, &taken) {
			return "", fmt.Errorf("you already call a colleague %s; to invite them, which needs no link, run %s", label, inEachHost("room-invite "+label))
		}
		return "", err
	}
	room, ok := d.members.RoomByID(roomID)
	if !ok {
		return "", errors.New("this machine holds no such room")
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	inv := linkInvitation{ID: base64.RawURLEncoding.EncodeToString(raw), Room: room.RoomID, RoomName: room.RoomName, Label: label, Made: now.UTC()}
	d.links.mu.Lock()
	all := d.linkInvitationsLocked(now)
	all[inv.ID] = inv
	err := d.writeLinkFile(linkInvitationsFile, all)
	d.links.mu.Unlock()
	if err != nil {
		return "", err
	}
	p := linkPayload{Kind: linkKindInvitation, Peer: pairingString(id.Peer(), d.advertised(), chosenName(id)),
		Room: room.RoomID, RoomName: room.RoomName, Invitation: inv.ID, Machine: id.PeerID, Made: now.Unix(), HostedBy: d.hostedBy()}
	log.Printf("link: an invitation to %s for %s", room.RoomName, label)
	d.notify()
	return linkURL(d.domain(), p), nil
}

// cancelLinkInvitation cancels an invitation, so that its reply is refused.
func (d *Daemon) cancelLinkInvitation(invID string) error {
	d.links.mu.Lock()
	defer d.links.mu.Unlock()
	all := d.linkInvitationsLocked(time.Now())
	inv, ok := all[invID]
	if !ok {
		return errors.New("this machine holds no such invitation")
	}
	inv.Cancelled = true
	all[invID] = inv
	return d.writeLinkFile(linkInvitationsFile, all)
}

// linkWaiting is an invitation the room's page shows while its reply is awaited, or a room the
// user's confirmed invitation awaits the inviting user's opening of the reply for.
type linkWaiting struct {
	Invitation string `json:"invitation"`
	Room       string `json:"room"`
	RoomName   string `json:"roomName"`
	// For an invitation this machine made: whom it is for.
	For string `json:"for,omitempty"`
	// For an invitation the user confirmed: who made it, and the reply to send them again.
	From  string `json:"from,omitempty"`
	Reply string `json:"reply,omitempty"`
}

// linksWaiting is each invitation this machine made that no reply has answered and nobody
// cancelled, and each the user confirmed whose room has not been offered or joined.
func (d *Daemon) linksWaiting(now time.Time) (made, confirmed []linkWaiting) {
	d.links.mu.Lock()
	invs := d.linkInvitationsLocked(now)
	awaits := d.linkAwaitingLocked(now)
	d.links.mu.Unlock()
	for _, inv := range invs {
		if inv.awaitsReply() {
			made = append(made, linkWaiting{Invitation: inv.ID, Room: inv.Room, RoomName: inv.RoomName, For: inv.Label})
		}
	}
	return made, pendingJoins(d.members, awaits)
}

// pendingJoins is each of the invitations awaits that the user accepted by link and whose room
// m neither holds nor holds an offer of, so that its user waits for the inviting user to let them in
// (D-464, accepting an invitation by link is a pending join).
func pendingJoins(m *Membership, awaits map[string]linkAwaiting) []linkWaiting {
	offered := map[string]bool{}
	for _, o := range m.Offers() {
		offered[o.RoomID] = true
	}
	var pending []linkWaiting
	for _, a := range awaits {
		if _, joined := m.RoomByID(a.Room); joined || offered[a.Room] {
			continue
		}
		pending = append(pending, linkWaiting{Invitation: a.ID, Room: a.Room, RoomName: a.RoomName,
			From: m.calledOrKey(a.Inviter), Reply: a.Reply})
	}
	return pending
}

// --- what the opener is asked ---

// linkAsk is what a page shows its opener before they confirm a link: the question, and a
// sentence for each thing they should know first.
type linkAsk struct {
	Kind     string   `json:"kind"`
	Ask      string   `json:"ask"`
	Notes    []string `json:"notes,omitempty"`
	Refused  string   `json:"refused,omitempty"`
	RoomName string   `json:"roomName,omitempty"`
	// RoomPage is, for a reply, the room's page on the computer that made the invitation, where its
	// user cancels the invitation, which the page names when they decline the reply instead of
	// confirming it.
	RoomPage string `json:"roomPage,omitempty"`
	// Hosted is, for a reply, that the machine that made the invitation is hosted, and MachinePage the
	// room's place on that hosted machine's page when its operator's certificate names the page, so
	// that the page that declines or refuses the reply says where its user cancels or makes an
	// invitation.
	Hosted      bool   `json:"hosted,omitempty"`
	MachinePage string `json:"machinePage,omitempty"`
	// Accepted is, for an invitation this machine's user accepted already, what the page shows in place
	// of asking again: the reply to send while the inviting user has not let them in, or that they are
	// in (D-464, accepting an invitation by link is a pending join). The machine issues no challenge for
	// it, so it is never confirmed twice.
	Accepted *linkResult `json:"accepted,omitempty"`
}

// errLinkCancelled is a reply to an invitation the inviting user cancelled.
var errLinkCancelled = errors.New("you cancelled the invitation this reply answers")

// errLinkExpired is an invitation older than linkInvitationTTL.
var errLinkExpired = errors.New("this invitation has expired, since an invitation can be answered for 30 days; ask whoever sent it for a new one")

// previewLink is what the opener of p is asked, or the refusal confirming it would meet.
func (d *Daemon) previewLink(p linkPayload, now time.Time) linkAsk {
	switch p.Kind {
	case linkKindInvitation:
		return d.previewInvitation(p, now)
	default:
		return d.previewReply(p, now)
	}
}

func (d *Daemon) previewInvitation(p linkPayload, now time.Time) linkAsk {
	inviter, _, claimed := parsePairing(p.Peer)
	from := firstNonEmpty(claimed, PeerName(inviter))
	a := linkAsk{Kind: linkKindInvitation, RoomName: p.RoomName, Ask: fmt.Sprintf("Join %s from %s?", p.RoomName, from)}
	if acc, ok := d.acceptedLink(p, now); ok {
		a.Accepted = &acc
		if acc.In {
			a.Ask = fmt.Sprintf("You are in %s", p.RoomName)
		} else {
			a.Ask = fmt.Sprintf("You accepted %s's invitation to %s", acc.From, p.RoomName)
		}
		return a
	}
	if err := d.checkInvitation(p, now); err != nil {
		a.Refused = err.Error()
		return a
	}
	if d.members.Knows(inviter) {
		if l := d.members.Label(inviter); l != "" && claimed != "" && l != claimed {
			a.Notes = append(a.Notes, fmt.Sprintf("You call the colleague with this key %s, and the invitation says they call themselves %s.", l, claimed))
		}
	}
	// The signing page says before this answer to confirm only an invitation that reached the user from
	// the colleague (web/sign/link.js), so the note says only what confirming does.
	a.Notes = append(a.Notes, "Confirming records "+from+" as a colleague you verified by link, and gives you a reply to send back the same way.")
	return a
}

// hostedMeaning is what a colleague's hosted machine means for the user who lets them in to room.
func hostedMeaning(room, domain string) string {
	return fmt.Sprintf("That means the newest turns of %s, yours included, are kept on a server the operator of %s runs, and that operator can read them.", room, domain)
}

// placeRoom says on a reply's page where the room's page is, on which the user cancels an invitation
// or makes one: the room's page on the computer that made the invitation, or, on a hosted machine, the
// room's place on that machine's page when the operator's certificate names it.
func (d *Daemon) placeRoom(a *linkAsk, roomName string, now time.Time) {
	a.RoomName = roomName
	a.RoomPage = d.roomPageOf(roomName)
	if !d.isTask() && hostingStamp(d.homeDirectory()) != "" {
		a.Hosted = true
		if d.id.HasUser() {
			a.MachinePage = hostedRoomPage(d.members, d.id.User, roomName, now)
		}
	}
}

func (d *Daemon) previewReply(p linkPayload, now time.Time) linkAsk {
	peer, _, claimed := parsePairing(p.Peer)
	a := linkAsk{Kind: linkKindReply}
	inv, err := d.findInvitation(p, now)
	switch {
	case errors.Is(err, errLinkCancelled):
		// A reply to a cancelled invitation adds nobody, so the page asks nothing and says what each of
		// the two can do next: the colleague's page cannot learn of the cancel, so the inviting user
		// tells them, and a new invitation is the way to add them.
		d.placeRoom(&a, inv.RoomName, now)
		a.Ask = "You cancelled this invitation"
		a.Refused = fmt.Sprintf("This reply from %s answers your invitation to %s, which you cancelled, so it adds nobody. "+
			"Their page cannot tell that you cancelled it, so tell %s yourself. "+
			"To add them after all, make a new invitation for them with Invite a colleague by link on the room's page, and send it to them; their reply to that one lets them in.",
			inv.Label, inv.RoomName, inv.Label)
		return a
	case err != nil:
		a.Refused = err.Error()
		a.Ask = "This reply can’t be confirmed here"
		return a
	}
	d.placeRoom(&a, inv.RoomName, now)
	a.Ask = fmt.Sprintf("Add %s to %s?", inv.Label, inv.RoomName)
	if err := d.checkReply(inv, peer); err != nil {
		a.Refused = err.Error()
		return a
	}
	// The signing page says before this answer to confirm only a reply that reached the user from the
	// colleague invited, in the chat or email the invitation went to (web/sign/link.js), so the note
	// says only whom the invitation was for and when.
	// Where the colleague's machine runs is said before the passkey's tap, as the hosted sign-up
	// promises its user, from the reply's own word, which the operator's certificate confirms once
	// their machine joins (D-465).
	// What hosting means for the inviting user is said in no more words than the hosting disclosure
	// gives the hosted user: the room's newest turns are kept on a server the domain's operator runs,
	// which that operator can read.
	if p.HostedBy != "" {
		a.Notes = append(a.Notes, fmt.Sprintf("%s's machine is hosted by %s.", inv.Label, p.HostedBy),
			hostedMeaning(inv.RoomName, p.HostedBy))
	}
	a.Notes = append(a.Notes, fmt.Sprintf("You made this invitation for %s %s ago.", inv.Label, roughDuration(now.Sub(inv.Made))))
	if claimed != "" && claimed != inv.Label {
		a.Notes = append(a.Notes, fmt.Sprintf("You invited %s, and the reply says they call themselves %s.", inv.Label, claimed))
	}
	if now.Sub(inv.Made) > linkInvitationOld {
		a.Notes = append(a.Notes, "The invitation is "+roughDuration(now.Sub(inv.Made))+" old, so make sure you remember sending it.")
	}
	for _, r := range inv.Replies {
		if r.Peer != peer {
			a.Notes = append(a.Notes, "Another reply to this invitation came first, and you confirmed it.")
			break
		}
	}
	if d.members.Knows(peer) {
		if l := d.members.Label(peer); l != "" && l != inv.Label {
			a.Notes = append(a.Notes, fmt.Sprintf("This key is already your colleague %s.", l))
		}
	}
	return a
}

// checkInvitation refuses an invitation the opener cannot confirm.
func (d *Daemon) checkInvitation(p linkPayload, now time.Time) error {
	inviter, _, claimed := parsePairing(p.Peer)
	if d.id.HasUser() && inviter == d.id.User {
		return errors.New("this invitation is your own; send it to the colleague it is for")
	}
	if p.Made != 0 && now.Sub(time.Unix(p.Made, 0)) > linkInvitationTTL {
		return errLinkExpired
	}
	return d.linkNameFree(claimed, inviter, true)
}

// linkNameFree refuses a link whose key differs from the key of a colleague who has its name, since
// a link establishes a colleague who is new and never replaces a colleague's key (D-074, a name
// means one master key, and a collision is where a new master key surfaces). claimedOnly is a name
// the link's sender gave themselves, which a colleague already known keeps no matter.
func (d *Daemon) linkNameFree(name, peer string, claimedOnly bool) error {
	if name == "" || (claimedOnly && d.members.Knows(peer)) {
		return nil
	}
	err := d.members.NameFree(name, peer)
	var taken *NameTakenError
	if errors.As(err, &taken) {
		return fmt.Errorf("you already have a colleague called %s with another key. A new key cannot be told from somebody else's sent in %s's name, so a link never replaces one: to take a new key for %s, forget the old one and invite them again", name, name, name)
	}
	return err
}

// findInvitation is the invitation a reply answers, made on this machine.
func (d *Daemon) findInvitation(p linkPayload, now time.Time) (linkInvitation, error) {
	d.links.mu.Lock()
	all := map[string]linkInvitation{}
	d.readLinkFile(linkInvitationsFile, &all)
	d.links.mu.Unlock()
	inv, ok := all[p.Invitation]
	switch {
	case !ok && p.Machine != "" && d.id.HasUser() && p.Machine != d.id.PeerID:
		return inv, fmt.Errorf("this reply answers an invitation made on your machine %s; open it there", d.machineLabel(p.Machine))
	case !ok:
		return inv, errors.New("this reply answers no invitation this machine made")
	case now.Sub(inv.Made) > linkInvitationTTL:
		return inv, errors.New("the invitation this reply answers has expired, since an invitation can be answered for 30 days; make a new one")
	case inv.Cancelled:
		return inv, errLinkCancelled
	}
	return inv, nil
}

// checkReply refuses a reply the inviting user cannot confirm: their own key, a second key after
// a reply was confirmed, or a key that differs from a colleague's of the invitation's name.
func (d *Daemon) checkReply(inv linkInvitation, peer string) error {
	if peer == d.id.User {
		return errors.New("this reply is your own")
	}
	if err := refuseColleagueWithoutPasskey(peer); err != nil {
		return err
	}
	for _, r := range inv.Replies {
		if r.Peer != peer {
			return fmt.Errorf("you already added %s with another reply to this invitation; a second reply is shown and not recorded, so if it is from %s, invite them again", inv.Label, inv.Label)
		}
	}
	return d.linkNameFree(inv.Label, peer, false)
}

// --- acting on a confirmed link ---

// linkResult is what confirming a link did.
type linkResult struct {
	Kind     string `json:"kind"`
	RoomName string `json:"roomName,omitempty"`
	// Reply is the link the colleague sends back, for a confirmed invitation.
	Reply string `json:"reply,omitempty"`
	// Added is the name of the colleague the inviting user added.
	Added string `json:"added,omitempty"`
	// From is the name of the inviting user, for a confirmed invitation.
	From string `json:"from,omitempty"`
	// MachinePage is the address of this machine's page, for a confirmed invitation, where one can be
	// known: a hosted machine's public name, or a computer's loopback address, which is on the
	// browser's computer, since only a browser that signed for this machine asks it what to ask and a
	// computer's machine is signed for on its own page there. A cloud session gives none. Hosted says
	// the machine is hosted, so runs no sessions, and Keeps that it is the user's default, which joins
	// the room once the inviting user lets the user in. In says the inviting user has let them in.
	MachinePage string `json:"machinePage,omitempty"`
	Hosted      bool   `json:"hosted,omitempty"`
	Keeps       bool   `json:"keeps,omitempty"`
	In          bool   `json:"in,omitempty"`
	// RoomPage is the address of the room's page on the computer that made the invitation, for a
	// confirmed reply. Only a browser that signed for this machine asks it what to ask, and a
	// computer's machine is signed for on its own page at its loopback address, so the browser that
	// confirmed the reply is on that computer. A hosted machine or a cloud session gives none.
	RoomPage string `json:"roomPage,omitempty"`
	// Session is, for a confirmed invitation, where the session on this machine that sent the join
	// command with it stands: waiting to be let in, joined, or in another room, which SessionRoom
	// names, so that it joins none (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in). It is empty when no
	// session here sent it.
	Session     string `json:"session,omitempty"`
	SessionRoom string `json:"sessionRoom,omitempty"`
	Error       string `json:"error,omitempty"`
}

// actOnLink records what the user's confirmation of p means. Only a machine whose user is a
// passkey user's acts on a link, since the lists it writes are copied to the user's other machines.
func (d *Daemon) actOnLink(p linkPayload, now time.Time) (linkResult, error) {
	if !d.id.HasUser() || !IsP256ID(d.id.User) || d.isTask() {
		return linkResult{}, errors.New("only one of your machines acts on a link; open it in the browser where your passkey is, or on the computer that runs cogmer")
	}
	if p.Kind == linkKindInvitation {
		return d.acceptInvitation(p, now)
	}
	return d.acceptReply(p, now)
}

// acceptInvitation records the inviting user as a colleague verified by link, the room as awaiting
// the reply, and gives the reply.
func (d *Daemon) acceptInvitation(p linkPayload, now time.Time) (linkResult, error) {
	if err := d.checkInvitation(p, now); err != nil {
		return linkResult{}, err
	}
	inviter, endpoint, claimed := parsePairing(p.Peer)
	_, inviterDomain, err := splitUserID(inviter)
	if err != nil {
		return linkResult{}, err
	}
	if !d.members.Knows(inviter) {
		if err := d.members.RecordGiven(d.id, inviter, claimed, "their invitation link"); err != nil {
			return linkResult{}, err
		}
	}
	if endpoint != "" {
		if err := d.members.SetPeerEndpoint(inviter, endpoint); err != nil {
			return linkResult{}, err
		}
	}
	if err := d.members.MarkVerifiedByLink(inviter); err != nil {
		return linkResult{}, err
	}
	if err := d.members.RecordColleague(d.id, inviter); err != nil {
		log.Printf("link: the verification of %s was not written to your lists: %v", PeerName(inviter), err)
	}
	reply := linkURL(inviterDomain, linkPayload{Kind: linkKindReply, Peer: pairingString(d.id.Peer(), d.advertised(), chosenName(d.id)),
		Invitation: p.Invitation, Machine: p.Machine, HostedBy: d.hostedBy()})
	d.links.mu.Lock()
	all := d.linkAwaitingLocked(now)
	all[p.Invitation] = linkAwaiting{ID: p.Invitation, Room: p.Room, RoomName: p.RoomName, Inviter: inviter, Reply: reply, Made: now.UTC()}
	err = d.writeLinkFile(linkAwaitingFile, all)
	d.links.mu.Unlock()
	if err != nil {
		return linkResult{}, err
	}
	log.Printf("link: confirmed an invitation to %s from %s", p.RoomName, PeerName(inviter))
	d.notify()
	res := linkResult{Kind: linkKindInvitation, RoomName: p.RoomName, Reply: reply, From: d.members.calledOrKey(inviter)}
	d.describeAcceptance(&res, p.Room, inviter, now)
	return res, nil
}

// acceptedLink is what the invitation p's page shows when this machine's user accepted that
// invitation here already: the reply to send again while the inviting user has not let them in, or
// that they are in.
func (d *Daemon) acceptedLink(p linkPayload, now time.Time) (linkResult, bool) {
	if !d.id.HasUser() || d.isTask() {
		return linkResult{}, false
	}
	inviter, _, _ := parsePairing(p.Peer)
	d.links.mu.Lock()
	a, ok := d.linkAwaitingLocked(now)[p.Invitation]
	d.links.mu.Unlock()
	if !ok || a.Inviter != inviter || a.Room != p.Room {
		return linkResult{}, false
	}
	// The reply names the machine the accepted link named, which its sender wrote, so a copy of the
	// invitation naming another machine is no link the user accepted, and is asked again, so that a
	// copy confirmed first never leaves the genuine invitation unconfirmable.
	if r, _, err := parseLink(a.Reply); err != nil || r.Machine != p.Machine {
		return linkResult{}, false
	}
	res := linkResult{Kind: linkKindInvitation, RoomName: a.RoomName, Reply: a.Reply, From: d.members.calledOrKey(inviter)}
	_, offered := d.members.FindOffer(a.Room)
	_, held := d.members.RoomByID(a.Room)
	res.In = !a.Admitted.IsZero() || offered || held
	d.describeAcceptance(&res, a.Room, inviter, now)
	return res, true
}

// describeAcceptance says, on an accepted invitation's result, where this machine's page is, whether
// the machine is hosted, and whether it is the user's default, which joins the room once the inviting
// user lets the user in (D-464, accepting an invitation by link is a pending join), and where the
// session that sent the join command with the invitation stands (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in).
func (d *Daemon) describeAcceptance(res *linkResult, roomID, inviter string, now time.Time) {
	id := d.id
	if d.isTask() || !id.HasUser() {
		return
	}
	res.Session, res.SessionRoom = d.waitingSessionState(roomID, inviter, now)
	res.Keeps = d.members.defaultMachine(id.User) == id.PeerID && !d.members.IsEnclave(roomID)
	// A hosted machine is one whose custody record, which its user's passkey signed as it made the
	// identity, says it is hosted, so that the page says how to bring Claude in on a hosted machine
	// from the first acceptance, before its operator's certificates reach it. Those certificates name
	// the public name its page is served at, so its page is named once they have.
	if id.Chain != nil && (id.Chain.Hosting != nil || (id.Chain.Custody != nil && id.Chain.Custody.Where == CustodyHosted)) {
		res.Hosted = true
		if id.Chain.Hosting == nil {
			return
		}
		if name := id.Chain.Hosting.Machine.PublicName; checkPublicName(name) == nil {
			res.MachinePage = "https://" + name + "/"
			if res.Keeps {
				res.MachinePage += "#" + url.Values{"r": {res.RoomName}}.Encode()
			}
		}
		return
	}
	if hostingStamp(d.homeDirectory()) == "" {
		res.MachinePage = "http://" + addr() + "/"
	}
}

// hostedBy is the domain whose operator keeps the user's rooms, which is the user's own domain, when
// this machine is hosted or the user's default machine is, and "" otherwise. The default joins every
// ordinary room the user is in and keeps its turns (D-443, the user's first machine is their default
// machine, which joins every ordinary room and keeps its turns until the user designates another), so
// the room's turns, the inviting user's among them, reach the operator's server whichever machine
// replied (D-465, a reply link says when the replier's machine is hosted, and the inviting user is
// told before admitting them).
func (d *Daemon) hostedBy() string {
	id := d.id
	if !id.HasUser() || id.Chain == nil {
		return ""
	}
	_, domain, err := splitUserID(id.User)
	if err != nil {
		return ""
	}
	if id.Chain.Hosting != nil || (id.Chain.Custody != nil && id.Chain.Custody.Where == CustodyHosted) {
		return domain
	}
	if def := d.members.defaultMachine(id.User); def != "" && d.members.countingMachines(id.User)[def].Where == CustodyHosted {
		return domain
	}
	return ""
}

// linkHost is what a colleague's confirmed reply said of where their machine runs: the domain hosting
// it, or "" for a machine that is not hosted (D-465).
type linkHost struct {
	HostedBy string `json:"hostedBy,omitempty"`
}

// hostClaims is what each colleague's confirmed reply said of where their machine runs, by user.
func (d *Daemon) hostClaims() map[string]linkHost {
	all := map[string]linkHost{}
	d.readLinkFile(linkHostsFile, &all)
	return all
}

// hostClaim is what the reply of colleague u, confirmed on this machine, said of where their machine
// runs, and whether a reply of theirs is on record at all (D-465).
func (d *Daemon) hostClaim(u string) (string, bool) {
	h, ok := d.hostClaims()[u]
	return h.HostedBy, ok
}

// acceptReply records the colleague as verified by link under the name the invitation gave them,
// puts them on the room's guest list, and sends them the offer.
func (d *Daemon) acceptReply(p linkPayload, now time.Time) (linkResult, error) {
	d.links.mu.Lock()
	defer d.links.mu.Unlock()
	all := d.linkInvitationsLocked(now)
	inv, err := d.findInvitationLocked(all, p, now)
	if err != nil {
		return linkResult{}, err
	}
	peer, endpoint, claimed := parsePairing(p.Peer)
	if err := d.checkReply(inv, peer); err != nil {
		return linkResult{}, err
	}
	if !d.members.Knows(peer) {
		if err := d.members.RecordGiven(d.id, peer, inv.Label, "your invitation link"); err != nil {
			return linkResult{}, err
		}
	} else if d.members.Label(peer) == "" {
		if err := d.members.RecordGiven(d.id, peer, inv.Label, ""); err != nil {
			return linkResult{}, err
		}
	}
	if endpoint != "" {
		if err := d.members.SetPeerEndpoint(peer, endpoint); err != nil {
			return linkResult{}, err
		}
	}
	if err := d.members.MarkVerifiedByLink(peer); err != nil {
		return linkResult{}, err
	}
	if err := d.members.RecordColleague(d.id, peer); err != nil {
		log.Printf("link: the verification of %s was not written to your lists: %v", PeerName(peer), err)
	}
	// What the reply said of where the colleague's machine runs is kept by the colleague, from the
	// latest reply of theirs confirmed here, so that the room's page can say later when no certificate
	// confirms it (D-465).
	hosts := d.hostClaims()
	hosts[peer] = linkHost{HostedBy: p.HostedBy}
	if err := d.writeLinkFile(linkHostsFile, hosts); err != nil {
		log.Printf("link: what %s's reply said of their machine's host was not kept: %v", inv.Label, err)
	}
	if d.members.EventListed(inv.Room) {
		err = d.InviteUser(inv.Room, peer)
	} else {
		err = d.members.Invite(inv.Room, peer)
	}
	if err != nil {
		return linkResult{}, fmt.Errorf("%s is verified, and could not be put on the guest list of %s: %w", inv.Label, inv.RoomName, err)
	}
	if len(inv.Replies) == 0 {
		inv.Replies = append(inv.Replies, linkReply{Peer: peer, Name: claimed, At: now.UTC()})
		all[inv.ID] = inv
		if err := d.writeLinkFile(linkInvitationsFile, all); err != nil {
			log.Printf("link: the reply to the invitation for %s was not kept: %v", inv.Label, err)
		}
	}
	d.inBackground(func() { d.deliverPending(peer) })
	log.Printf("link: added %s to %s by link", inv.Label, inv.RoomName)
	d.notify()
	res := linkResult{Kind: linkKindReply, RoomName: inv.RoomName, Added: d.members.calledOrKey(peer), Hosted: p.HostedBy != "", RoomPage: d.roomPageOf(inv.RoomName)}
	return res, nil
}

// roomPageOf is the address of the page of the room named roomName on the computer that made an
// invitation to it, for a reply's page, which leads there once the reply is confirmed or declined. Only a browser that signed for this machine asks it what to
// ask, and a computer's machine is signed for on its own page at its loopback address, so the
// browser is on that computer. A hosted machine or a cloud session gives none.
func (d *Daemon) roomPageOf(roomName string) string {
	if d.isTask() || hostingStamp(d.homeDirectory()) != "" {
		return ""
	}
	return "http://" + addr() + "/room/" + url.PathEscape(roomName)
}

func (d *Daemon) findInvitationLocked(all map[string]linkInvitation, p linkPayload, now time.Time) (linkInvitation, error) {
	inv, ok := all[p.Invitation]
	switch {
	case !ok && p.Machine != "" && p.Machine != d.id.PeerID:
		return inv, fmt.Errorf("this reply answers an invitation made on your machine %s; open it there", d.machineLabel(p.Machine))
	case !ok:
		return inv, errors.New("this reply answers no invitation this machine made, or one that has expired")
	case inv.Cancelled:
		return inv, errLinkCancelled
	}
	return inv, nil
}

// --- the page's session: a passkey's confirmation through the relay ---

// linkOpenLine is the JSON of a session's first line, "link <json>": the passkey the page
// remembers and the link it opened.
type linkOpenLine struct {
	Credential string `json:"credential"`
	Link       string `json:"link"`
}

// linkOpenAnswer is what the machine answers it: what to ask the opener and the challenge the
// passkey's confirmation names.
type linkOpenAnswer struct {
	User      string  `json:"user"`
	Challenge string  `json:"challenge,omitempty"`
	Ask       linkAsk `json:"ask"`
}

// linkConfirmChallengeTTL is how long a page has to confirm a link once the machine has asked.
const linkConfirmChallengeTTL = 5 * time.Minute

// serveLink answers a session whose first line was "link <json>": the machine says what the page
// asks its opener and gives a challenge, and the session's next line is the confirmation the
// passkey signed, on which the machine acts. A session whose first line was "accepted <json>"
// carries an invitation's acceptance a user's first run signed (D-397).
func (d *Daemon) serveLink(c net.Conn, r *bufio.Reader, rest string) {
	refuse := func(status int, why string) {
		_ = writeViewReply(c, status, "text/plain", []byte(why+"\n"))
	}
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Passkey == "" || d.isTask() {
		refuse(http.StatusNotFound, "this machine acts on no link")
		return
	}
	var open linkOpenLine
	if err := json.Unmarshal([]byte(rest), &open); err != nil {
		refuse(http.StatusBadRequest, "the link does not read")
		return
	}
	if open.Credential != id.Passkey {
		refuse(http.StatusForbidden, "the page names another passkey than this machine's user's")
		return
	}
	p, frag, err := parseLink(open.Link)
	if err != nil {
		refuse(http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now()
	ans := linkOpenAnswer{User: id.User, Ask: d.previewLink(p, now)}
	if ans.Ask.Refused == "" && ans.Ask.Accepted == nil {
		if ans.Challenge, err = d.makePageChallenge(now.Add(linkConfirmChallengeTTL)); err != nil {
			refuse(http.StatusInternalServerError, "this machine could not make a challenge")
			return
		}
	}
	body, _ := json.Marshal(ans)
	if writeViewReply(c, http.StatusOK, "application/json", body) != nil || ans.Ask.Refused != "" || ans.Ask.Accepted != nil {
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(linkConfirmChallengeTTL))
	line, err := readViewLine(r)
	if err != nil {
		return
	}
	var conf LinkConfirm
	if err := json.Unmarshal([]byte(line), &conf); err != nil {
		refuse(http.StatusBadRequest, "the confirmation does not read")
		return
	}
	if err := d.checkLinkConfirm(conf, p.Kind, frag); err != nil {
		refuse(http.StatusForbidden, err.Error())
		return
	}
	res, err := d.actOnLink(p, time.Now())
	if err != nil {
		res.Error = err.Error()
	}
	body, _ = json.Marshal(res)
	_ = writeViewReply(c, http.StatusOK, "application/json", body)
}

// checkLinkConfirm verifies a passkey's confirmation of the link whose fragment is frag, and
// spends its challenge, so that each confirmation acts once. Every check is made before the
// challenge is spent.
func (d *Daemon) checkLinkConfirm(conf LinkConfirm, kind, frag string) error {
	if conf.Scheme != linkConfirmScheme {
		return fmt.Errorf("a link's confirmation is under scheme %d, not %d", conf.Scheme, linkConfirmScheme)
	}
	if conf.Kind != kind || conf.Link != frag {
		return errors.New("the confirmation names another link than the one opened")
	}
	if conf.Assertion == nil || conf.Assertion.FirstRun != nil {
		return errors.New("the confirmation carries no assertion of the passkey's own")
	}
	notWaiting := errors.New("this machine is not waiting for that confirmation; open the link again")
	if !d.pageChallengeUsable(conf.Challenge) {
		return notWaiting
	}
	if err := conf.Assertion.VerifyBy(d.id.User, conf.Hash()); err != nil {
		return fmt.Errorf("the passkey's confirmation does not verify: %w", err)
	}
	if !d.takePageChallenge(conf.Challenge) {
		return notWaiting
	}
	return nil
}

// --- a user's first run that accepts an invitation ---

// linkAcceptedLine is the JSON of a session's first line, "accepted <json>": the link and the
// confirmation of it that a user's first run signed.
type linkAcceptedLine struct {
	Link   string      `json:"link"`
	Record LinkConfirm `json:"record"`
}

// serveLinkAccepted acts on the invitation a user's first run accepted (D-397). It takes the
// acceptance only when the first-run record names the custody record of this machine that a first
// run signed, so that it is the run that made this identity, and only once, so that a copy of it acts on nothing
// later.
func (d *Daemon) serveLinkAccepted(c net.Conn, rest string) {
	refuse := func(why string) {
		_ = writeViewReply(c, http.StatusForbidden, "text/plain", []byte(why+"\n"))
	}
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || d.isTask() {
		refuse("this machine acts on no link")
		return
	}
	var a linkAcceptedLine
	if err := json.Unmarshal([]byte(rest), &a); err != nil {
		refuse("the acceptance does not read")
		return
	}
	res, err := d.takeFirstRunAcceptance(a, time.Now())
	if err != nil {
		res.Error = err.Error()
	}
	body, _ := json.Marshal(res)
	_ = writeViewReply(c, http.StatusOK, "application/json", body)
}

func (d *Daemon) takeFirstRunAcceptance(a linkAcceptedLine, now time.Time) (linkResult, error) {
	p, frag, err := parseLink(a.Link)
	if err != nil {
		return linkResult{}, err
	}
	conf := a.Record
	if p.Kind != linkKindInvitation || conf.Scheme != linkConfirmScheme || conf.Kind != linkKindInvitation || conf.Link != frag || conf.Challenge != "" {
		return linkResult{}, errors.New("the acceptance names another link than the one sent")
	}
	if conf.Assertion == nil || conf.Assertion.FirstRun == nil {
		return linkResult{}, errors.New("the acceptance was not signed with a first run")
	}
	first, ok := d.firstRunCustody()
	if !ok || conf.Assertion.FirstRun.Custody != HashString(first) {
		return linkResult{}, errors.New("the acceptance was signed with a first run other than the one that made your identity")
	}
	if err := conf.Assertion.VerifyIn(d.id.User, conf.Hash(), slotAccepts); err != nil {
		return linkResult{}, fmt.Errorf("the passkey's acceptance does not verify: %w", err)
	}
	h := HashString(conf.Hash())
	d.links.mu.Lock()
	spent := map[string]time.Time{}
	d.readLinkFile(linkSpentFile, &spent)
	if _, done := spent[h]; done {
		d.links.mu.Unlock()
		return linkResult{}, errors.New("this acceptance was taken once already")
	}
	spent[h] = now.UTC()
	err = d.writeLinkFile(linkSpentFile, spent)
	d.links.mu.Unlock()
	if err != nil {
		return linkResult{}, err
	}
	return d.actOnLink(p, now)
}

// firstRunCustody is the hash of this machine's custody record that a first run signed, as this
// machine holds it, which is the record an acceptance signed with that first run names (D-404, an
// invitation link and its reply verify two colleagues over a channel they trust, with no call).
func (d *Daemon) firstRunCustody() ([32]byte, bool) {
	for _, c := range d.members.custodyRecords(d.id.User, d.id.PeerID) {
		if c.Assertion != nil && c.Assertion.FirstRun != nil && c.VerifyFor(d.id.User, d.id.PeerID) == nil {
			return c.Hash(), true
		}
	}
	return [32]byte{}, false
}

// --- the machines page on the computer that runs cogmer ---

type linkRequest struct {
	Link string `json:"link"`
}

type linkInviteRequest struct {
	Room string `json:"room"`
	Name string `json:"name"`
}

type linkInviteResponse struct {
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// handleLinkInvite makes an invitation link for a command or the room's page, on a computer or a
// hosted machine. The link carries this machine's pairing string, so none is made while a
// connection from outside does not reach this machine through its relay, as the command checks
// before it asks (D-089, the reachability warning asks about the advertised address, and travels
// with the pairing string).
func (d *Daemon) handleLinkInvite(w http.ResponseWriter, r *http.Request) {
	var req linkInviteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if d.selfCheck != nil && !d.isTask() {
		if sc := d.currentSelfCheck(r.Context()); !sc.Reached {
			why := "this machine is not attached to a relay"
			if sc.Relay != "" {
				why = "a test connection from outside did not get through the relay at " + sc.Relay + " (" + shortReason(sc.Error) + ")"
			}
			writeJSON(w, linkInviteResponse{Error: "the link tells your colleague's machine where to reach yours, and " + why + ", so colleagues cannot reach it now"})
			return
		}
	}
	u, err := d.makeLinkInvitation(req.Room, req.Name, time.Now())
	if err != nil {
		writeJSON(w, linkInviteResponse{Error: err.Error()})
		return
	}
	writeJSON(w, linkInviteResponse{URL: u})
}

// handleLinkCancel cancels an invitation from the room's page.
func (d *Daemon) handleLinkCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invitation string `json:"invitation"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.cancelLinkInvitation(req.Invitation); err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	d.notify()
	writeJSON(w, identityResult{Status: "cancelled"})
}

// handleLinksWaiting is what the room's page shows of invitations by link.
func (d *Daemon) handleLinksWaiting(w http.ResponseWriter, r *http.Request) {
	made, confirmed := d.linksWaiting(time.Now())
	writeJSON(w, map[string]any{"made": made, "confirmed": confirmed})
}

// machineLabel is the name the user gave one of their machines, or its key's name.
func (d *Daemon) machineLabel(key string) string {
	if c, ok := d.members.countingMachines(d.id.User)[key]; ok {
		return c.Name
	}
	return PeerName(key)
}

// --- the commands ---

// writeLinkInvitation prints an invitation link to r for a colleague the user calls name, with
// what to do with it. The link carries this machine's pairing string, so it is made only when the
// address in it can be reached, as a pairing string is printed only then (D-089, the reachability
// warning asks about the advertised address, and travels with the pairing string).
func writeLinkInvitation(w io.Writer, r Room, name string) {
	if ok, why, _ := checkReachable(AdvertisedEndpoint()); !ok {
		fmt.Fprintf(w, "No invitation link was made: the link tells %s's machine where to reach yours, and %s\n", name, why)
		return
	}
	var res linkInviteResponse
	if err := postLocal("/link/invite", linkInviteRequest{Room: r.RoomID, Name: name}, &res); err != nil {
		fmt.Fprintf(w, "No invitation link was made: the daemon did not answer (%v).\n", err)
		return
	}
	if res.Error != "" {
		fmt.Fprintf(w, "No invitation link was made: %s.\n", strings.TrimSuffix(res.Error, "."))
		return
	}
	fmt.Fprintf(w, "You have no colleague called %s, so here is an invitation link for them to %s.\n", name, r.RoomName)
	fmt.Fprintf(w, "Send it to %s yourself, in a chat or email you already share with them, where you know it is them:\n\n", name)
	fmt.Fprintf(w, "  %s\n\n", res.URL)
	fmt.Fprint(w, linkInvitationNext(name, r.RoomName))
}

// linkInvitationNext is what the room-invite command says after an invitation link of what happens
// next. The inviting user's machine cannot tell whether the colleague will send the invitation's join
// command in a session, which joins by itself once they are let in (D-466, a session whose user sent
// the join with an invitation before being let in joins the room once let in), or the room's join
// command later, so it says what is true either way.
func linkInvitationNext(name, room string) string {
	return fmt.Sprintf("It is no secret, and it admits nobody by itself. When %s opens it they get a reply link to send back\n", name) +
		"the same way. Open their reply, and confirm it only if it reached you from them in that same chat\n" +
		"or email, and they are let in. A session of theirs then joins once they send a message in the\n" +
		commandText(fmt.Sprintf("session where they pasted the invitation's join command, or once they send /cogmer:room-join %s\n", room)) +
		"in a session. The invitation can be answered for 30 days. Someone new to cogmer starts from\n" +
		"the same link.\n"
}

// hostedRoomPage is the address of the room named roomName on the page of a hosted machine of
// user's that counts, the user's default first, or "" when the user has none.
func hostedRoomPage(m *Membership, user, roomName string, now time.Time) string {
	keys := []string{m.defaultMachine(user)}
	for k := range m.countingMachines(user) {
		keys = append(keys, k)
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if link, ok := m.hostedLinkOf(user, k, now); ok {
			return "https://" + link.PublicName + "/#" + url.Values{"r": {roomName}}.Encode()
		}
	}
	return ""
}

// writeCloudLinkAdvice is /cogmer:room-invite in a cloud session given a name no colleague of the
// user's has. The session makes no link, since the colleague's reply has to come back to a machine
// of the user's that keeps the invitation, and a cloud session is none of the user's machines
// (D-230), so it gives the room's address on the page of the user's hosted machine, where the user
// makes the link, or says where else to make it (D-453, a cloud session sends the user to their
// hosted machine's page to invite by link).
func writeCloudLinkAdvice(w io.Writer, m *Membership, user string, r Room, name string) {
	fmt.Fprintf(w, "A cloud session makes no invitation link: %s's reply has to come back to a machine of yours that keeps the invitation.\n", name)
	if page := hostedRoomPage(m, user, r.RoomName, time.Now()); page != "" {
		fmt.Fprintf(w, "Make the link on your hosted machine's page, with Invite a colleague by link in %s there:\n\n  %s\n", r.RoomName, page)
		return
	}
	fmt.Fprintf(w, "Make it on a computer of yours that runs cogmer, with Invite a colleague by link on %s's page there, or with /cogmer:room-invite %s in a session in the room there.\n", r.RoomName, name)
}

// linkPageFor is the address of the page that confirms link for a user of domain: the link's own
// page, /i or /r, among the user's domain's signing pages, where the passkey signs, with the link
// after `#`.
func linkPageFor(domain, link string) (string, error) {
	p, frag, err := parseLink(link)
	if err != nil {
		return "", err
	}
	return signBase(domain) + "/" + p.Kind + "#" + frag, nil
}

// linkPageOpenedBy is linkPageFor with, for an invitation, the machine that opens the page named after
// the link, so that the page asks that machine first when the browser remembers it, and the
// invitation is accepted on the machine where the session that asked to join waits (D-466, a session
// whose user sent the join with an invitation before being let in joins the room once let in). A
// reply's page asks first the machine the reply names, so it is given none.
func linkPageOpenedBy(domain, link, machine string) (string, error) {
	page, err := linkPageFor(domain, link)
	if err != nil || machine == "" || !strings.Contains(page, "/"+linkKindInvitation+"#") {
		return page, err
	}
	return page + "&" + url.Values{"machine": {machine}}.Encode(), nil
}

// runLinkCommand is /cogmer:room-join and /cogmer:peer-pair given an invitation or reply link. It
// records nothing: it opens the link's page on the user's domain in a browser on a computer, and
// prints its address in a cloud task, where the user's passkey confirms it (D-404, an invitation
// link and its reply verify two colleagues over a channel they trust, with no call; D-163, only a
// person's confirmation of a link records a verification, and a refused link records nothing). A session that a
// room's content manipulates can therefore open the page and never confirm what it shows.
func runLinkCommand(link string) {
	runLinkCommandFrom(link, "")
}

// runLinkCommandFrom is runLinkCommand opening the page as linkPageOpenedBy names it for the machine
// machine.
func runLinkCommandFrom(link, machine string) {
	var domain string
	withMembership(func(_ *Membership, id *Identity) { domain = (&Daemon{id: id}).domain() })
	page, err := linkPageOpenedBy(domain, link, machine)
	if err != nil {
		fmt.Printf("Nothing was opened: %s.\n", strings.TrimSuffix(err.Error(), "."))
		os.Exit(1)
	}
	what := "invitation"
	if strings.Contains(page, "/r#") {
		what = "reply"
	}
	if !inCloudContainer() && openInBrowser(page) == nil {
		fmt.Printf("Opened the %s's page in your browser. Nothing is recorded until you confirm it there with your passkey.\n", what)
		fmt.Printf("If no page opened, open this address yourself:\n\n  %s\n", page)
		return
	}
	fmt.Printf("Open this address in a browser where you use your passkey, and confirm the %s there.\n", what)
	fmt.Printf("Nothing is recorded until you do:\n\n  %s\n", page)
}
