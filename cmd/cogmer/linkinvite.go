package main

import (
	"bufio"
	"crypto/ed25519"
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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// --- invitation links and their replies ---
//
// A user invites a colleague they have not paired with by sending a link over a channel the two
// already trust, such as a chat they share, and the invitation completes only when the colleague
// sends a reply link back over that channel (D-404, an invitation link and its reply verify two
// colleagues over a channel they trust, with no call). Both links carry everything after `#`, so
// the domain's server never receives it, and none of it is a secret: the invitation names the
// inviting user's pairing string, the room's identifier and name, a random value naming the
// invitation, the inviting machine and when it was made; the reply names the colleague's pairing
// string, the invitation's value and the inviting machine.
//
// Opening a link acts on it only once its opener confirms it: on the link's page with their
// passkey, which signs a record naming the link and a challenge from the opener's machine
// (LinkConfirm), on the machines page of the computer that runs cogmer with a button, or by
// sending the command the page fills in. The colleague's confirmation records the inviting user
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
}

// linkURL is the link to the page that opens payload on domain: /i for an invitation and /r for
// a reply, with the payload after `#`.
func linkURL(domain string, p linkPayload) string {
	raw, _ := json.Marshal(p)
	return "https://" + domain + "/" + p.Kind + "#" + base64.RawURLEncoding.EncodeToString(raw)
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

// parseLink reads a link's fragment and checks what each field can be checked for here.
func parseLink(s string) (linkPayload, string, error) {
	frag := linkFragment(s)
	var p linkPayload
	if frag == "" || len(frag) > maxLinkPayload {
		return p, "", errors.New("that is not a cogmer invitation or reply link")
	}
	raw, err := base64.RawURLEncoding.DecodeString(frag)
	if err != nil || json.Unmarshal(raw, &p) != nil {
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
		if _, ok := receivedRoomName(p.RoomName); !ok || p.Room == "" || len(p.Room) > maxJoinRoom {
			return p, "", errors.New("the invitation names no room cogmer made")
		}
	case linkKindReply:
	default:
		return p, "", errors.New("that is not a cogmer invitation or reply link")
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
	all := map[string]linkInvitation{}
	d.readLinkFile(linkInvitationsFile, &all)
	for id, inv := range all {
		if now.Sub(inv.Made) > linkInvitationTTL {
			delete(all, id)
		}
	}
	return all
}

func (d *Daemon) linkAwaitingLocked(now time.Time) map[string]linkAwaiting {
	all := map[string]linkAwaiting{}
	d.readLinkFile(linkAwaitingFile, &all)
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
	if !id.HasUser() || !IsP256ID(id.User) || d.isCloudSession() {
		return "", errors.New("only a machine of a user whose identity is a passkey makes an invitation link")
	}
	label = sanitizeName(label)
	if label == "" {
		return "", errors.New("say what you call the colleague the invitation is for")
	}
	if err := d.members.NameFree(label, ""); err != nil {
		var taken *NameTakenError
		if errors.As(err, &taken) {
			return "", fmt.Errorf("you already call a colleague %s; to invite them, run /cogmer:room-invite %s, which needs no link", label, label)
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
		Room: room.RoomID, RoomName: room.RoomName, Invitation: inv.ID, Machine: id.PeerID, Made: now.Unix()}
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
		if !inv.Cancelled && len(inv.Replies) == 0 {
			made = append(made, linkWaiting{Invitation: inv.ID, Room: inv.Room, RoomName: inv.RoomName, For: inv.Label})
		}
	}
	offered := map[string]bool{}
	for _, o := range d.members.Offers() {
		offered[o.RoomID] = true
	}
	for _, a := range awaits {
		if _, joined := d.members.RoomByID(a.Room); joined || offered[a.Room] {
			continue
		}
		confirmed = append(confirmed, linkWaiting{Invitation: a.ID, Room: a.Room, RoomName: a.RoomName,
			From: d.members.calledOrKey(a.Inviter), Reply: a.Reply})
	}
	return made, confirmed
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
}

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
	if err := d.checkInvitation(p, now); err != nil {
		a.Refused = err.Error()
		return a
	}
	if d.members.Knows(inviter) {
		if l := d.members.Label(inviter); l != "" && claimed != "" && l != claimed {
			a.Notes = append(a.Notes, fmt.Sprintf("You call the colleague with this key %s, and the invitation says they call themselves %s.", l, claimed))
		}
	}
	a.Notes = append(a.Notes, "Confirm only an invitation that reached you from "+from+", in a chat or email you share with them. Confirming records them as a colleague you verified by link, and gives you a reply to send back the same way.")
	return a
}

func (d *Daemon) previewReply(p linkPayload, now time.Time) linkAsk {
	peer, _, claimed := parsePairing(p.Peer)
	a := linkAsk{Kind: linkKindReply}
	inv, err := d.findInvitation(p, now)
	if err != nil {
		a.Refused = err.Error()
		a.Ask = "Add " + firstNonEmpty(claimed, PeerName(peer)) + "?"
		return a
	}
	a.RoomName = inv.RoomName
	a.Ask = fmt.Sprintf("Add %s to %s?", inv.Label, inv.RoomName)
	if err := d.checkReply(inv, peer); err != nil {
		a.Refused = err.Error()
		return a
	}
	a.Notes = append(a.Notes, fmt.Sprintf("You made this invitation for %s %s ago. Confirm only if this reply reached you from %s, in the chat or email you sent the invitation to.",
		inv.Label, roughDuration(now.Sub(inv.Made)), inv.Label))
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
		return fmt.Errorf("you already have a colleague called %s with another key. A new key cannot be told from somebody else's sent in %s's name, so a link never replaces one: to take a new key for %s, forget the old one and compare the two words with %s on a call", name, name, name, name)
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
		return inv, errors.New("you cancelled the invitation this reply answers")
	}
	return inv, nil
}

// checkReply refuses a reply the inviting user cannot confirm: their own key, a second key after
// a reply was confirmed, or a key that differs from a colleague's of the invitation's name.
func (d *Daemon) checkReply(inv linkInvitation, peer string) error {
	if peer == d.id.User {
		return errors.New("this reply is your own")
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
	From  string `json:"from,omitempty"`
	Error string `json:"error,omitempty"`
}

// actOnLink records what the user's confirmation of p means. Only a machine whose user is a
// passkey user's acts on a link, since the lists it writes are copied to the user's other machines.
func (d *Daemon) actOnLink(p linkPayload, now time.Time) (linkResult, error) {
	if !d.id.HasUser() || !IsP256ID(d.id.User) || d.isCloudSession() {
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
		Invitation: p.Invitation, Machine: p.Machine})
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
	return linkResult{Kind: linkKindInvitation, RoomName: p.RoomName, Reply: reply, From: d.members.calledOrKey(inviter)}, nil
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
	return linkResult{Kind: linkKindReply, RoomName: inv.RoomName, Added: d.members.calledOrKey(peer)}, nil
}

func (d *Daemon) findInvitationLocked(all map[string]linkInvitation, p linkPayload, now time.Time) (linkInvitation, error) {
	inv, ok := all[p.Invitation]
	switch {
	case !ok && p.Machine != "" && p.Machine != d.id.PeerID:
		return inv, fmt.Errorf("this reply answers an invitation made on your machine %s; open it there", d.machineLabel(p.Machine))
	case !ok:
		return inv, errors.New("this reply answers no invitation this machine made, or one that has expired")
	case inv.Cancelled:
		return inv, errors.New("you cancelled the invitation this reply answers")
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
	if !id.HasUser() || !IsP256ID(id.User) || id.Passkey == "" || d.isCloudSession() {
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
	if ans.Ask.Refused == "" {
		if ans.Challenge, err = d.makePageChallenge(now.Add(linkConfirmChallengeTTL)); err != nil {
			refuse(http.StatusInternalServerError, "this machine could not make a challenge")
			return
		}
	}
	body, _ := json.Marshal(ans)
	if writeViewReply(c, http.StatusOK, "application/json", body) != nil || ans.Ask.Refused != "" {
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
// acceptance only when the first-run record names this user's first shared-key certificate, so
// that it is the run that made this identity, and only once, so that a copy of it acts on nothing
// later.
func (d *Daemon) serveLinkAccepted(c net.Conn, rest string) {
	refuse := func(why string) {
		_ = writeViewReply(c, http.StatusForbidden, "text/plain", []byte(why+"\n"))
	}
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || d.isCloudSession() {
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
	first, ok := d.firstSharedHash()
	if !ok || conf.Assertion.FirstRun.Shared != HashString(first) {
		return linkResult{}, errors.New("the acceptance was signed with a first run other than the one that made your identity")
	}
	if err := conf.Assertion.VerifyBy(d.id.User, conf.Hash()); err != nil {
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

// firstSharedHash is the hash of the user's first shared-key certificate, as this machine holds it.
func (d *Daemon) firstSharedHash() ([32]byte, bool) {
	rs, _, err := d.members.IdentityRecords(d.id.User)
	if err != nil {
		return [32]byte{}, false
	}
	for _, c := range rs.Shared {
		if c.Version == 1 {
			return c.Hash(), true
		}
	}
	return [32]byte{}, false
}

// --- the machines page on the computer that runs cogmer ---

type linkRequest struct {
	Link string `json:"link"`
}

// handleLinkPreview tells the machines page what to ask about the link it was opened with.
func (d *Daemon) handleLinkPreview(w http.ResponseWriter, r *http.Request) {
	var req linkRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p, _, err := parseLink(req.Link)
	if err != nil {
		writeJSON(w, linkAsk{Refused: err.Error()})
		return
	}
	if !d.id.HasUser() || !IsP256ID(d.id.User) || d.isCloudSession() {
		writeJSON(w, linkAsk{Kind: p.Kind, Refused: "this machine has no identity of a passkey user yet; run /cogmer:start here first"})
		return
	}
	writeJSON(w, d.previewLink(p, time.Now()))
}

// handleLinkAccept acts on a link a person confirmed with the button of the machines page, or
// that a command they sent gave, with the authority of whoever is signed in to this computer,
// as every pairing, join and invitation made here does.
func (d *Daemon) handleLinkAccept(w http.ResponseWriter, r *http.Request) {
	var req linkRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p, _, err := parseLink(req.Link)
	if err == nil && d.isCloudSession() {
		var res linkResult
		if res, err = d.forwardLink(req.Link); err == nil {
			writeJSON(w, res)
			return
		}
	} else if err == nil {
		var res linkResult
		res, err = d.actOnLink(p, time.Now())
		if err == nil {
			writeJSON(w, res)
			return
		}
	}
	writeJSON(w, linkResult{Error: err.Error()})
}

type linkInviteRequest struct {
	Room string `json:"room"`
	Name string `json:"name"`
}

type linkInviteResponse struct {
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// handleLinkInvite makes an invitation link for a command or the room's page.
func (d *Daemon) handleLinkInvite(w http.ResponseWriter, r *http.Request) {
	var req linkInviteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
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

// linkPagePolicy is the machines page's link page's policy: its own script, and no framing, so
// that no other page can press its button.
const linkPagePolicy = "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// handleLinkPage serves the page that a link's page on the domain sends an opener at this computer
// to, with the link after `#`, where a button confirms it.
func (d *Daemon) handleLinkPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", linkPagePolicy)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(linkPageHTML)
}

func handleLinkScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(linkPageScript)
}

// machineLabel is the name the user gave one of their machines, or its key's name.
func (d *Daemon) machineLabel(key string) string {
	certs, _ := d.members.displayCerts(d.id.User)
	if c, ok := certs[key]; ok && c.Name != "" {
		return c.Name
	}
	return PeerName(key)
}

//go:embed link.html
var linkPageHTML []byte

//go:embed link.js
var linkPageScript []byte

// --- a cloud session's command, sent to one of the user's machines ---

// selfLinkTag is the purpose tag of a cloud session's request that one of its user's machines act
// on a link the session's command was given.
const selfLinkTag = protocolNamespace + "/user-link/v1"

type selfLinkPayload struct {
	Link string `json:"link"`
}

// forwardLink has one of the user's machines act on a link a command in this cloud session was
// given, since a cloud session writes nothing to the user's lists (D-245, a cloud session takes its
// user's lists only from one of the user's machines). The command the user sent is the
// confirmation, as it is on a computer.
func (d *Daemon) forwardLink(link string) (linkResult, error) {
	id := d.id
	if !id.HasUser() || id.private == nil || !id.Chain.IsSession() || d.cloud == nil {
		return linkResult{}, errors.New("this session speaks for nobody yet")
	}
	payload, err := json.Marshal(selfLinkPayload{Link: link})
	if err != nil {
		return linkResult{}, err
	}
	conf, err := d.clientConfig(id.User)
	if err != nil {
		return linkResult{}, err
	}
	var errs []string
	for _, m := range d.cloudTargets() {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return linkResult{}, err
		}
		chain := *id.Chain
		req := selfListsRequest{
			User: id.User, Signer: id.PeerID, Chain: &chain,
			Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Nonce: base64.RawURLEncoding.EncodeToString(raw),
			Endpoint: d.advertised(), Payload: payload,
		}
		req.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(id.private, selfRequestBytes(selfLinkTag, req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload)))
		client, err := clientFor(m.Endpoint, d.wakeFor(m.Endpoint, 30*time.Second), conf)
		if err != nil {
			continue
		}
		body, _ := json.Marshal(req)
		resp, err := client.Post(peerURL("/self/link"), "application/json", strings.NewReader(string(body)))
		name := firstNonEmpty(m.Name, PeerName(m.Machine))
		if err != nil {
			errs = append(errs, name+": "+err.Error())
			continue
		}
		var res linkResult
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&res)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || err != nil {
			errs = append(errs, name+": "+resp.Status)
			continue
		}
		if res.Error != "" {
			return res, errors.New(res.Error)
		}
		return res, nil
	}
	if len(errs) == 0 {
		return linkResult{}, errors.New("this session knows none of your machines to send the link to yet")
	}
	return linkResult{}, fmt.Errorf("none of your machines took the link: %s", strings.Join(errs, "; "))
}

// handleSelfLink acts on a link a cloud session of this machine's own user sends, whose command
// the user typed.
func (d *Daemon) handleSelfLink(w http.ResponseWriter, r *http.Request) {
	id := d.id
	if !id.HasUser() || id.Chain.IsSession() {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var req selfListsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.checkSelfRequest(selfLinkTag, req, r); err != nil || req.Chain == nil || !req.Chain.IsSession() {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var p selfLinkPayload
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	link, _, err := parseLink(p.Link)
	var res linkResult
	if err == nil {
		res, err = d.actOnLink(link, time.Now())
	}
	if err != nil {
		res.Error = err.Error()
	}
	writeJSON(w, res)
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
	fmt.Fprintf(w, "You have not paired with anyone you call %s, so here is an invitation link for them to %s.\n", name, r.RoomName)
	fmt.Fprintf(w, "Send it to %s yourself, in a chat or email you already share with them, where you know it is them:\n\n", name)
	fmt.Fprintf(w, "  %s\n\n", res.URL)
	fmt.Fprintf(w, "It is no secret, and it admits nobody by itself. When %s opens it they get a reply link to send back\n", name)
	fmt.Fprintln(w, "the same way; open their reply, check it came from them, and they join the room. The invitation")
	fmt.Fprintln(w, "can be answered for 30 days. Someone new to cogmer starts from the same link.")
}

// runLinkCommand acts on an invitation or reply link given to /cogmer:room-join or
// /cogmer:peer-pair, which is the user's confirmation of it: on a computer the daemon records it,
// and in a cloud session the daemon sends it to one of the user's machines.
func runLinkCommand(link string) {
	withMembership(func(m *Membership, id *Identity) {
		if !id.HasUser() && !userIdentityGateOff() {
			// A command typed before the identity exists runs again as `cogmer link` once the
			// identity is made or the task approved (D-388; D-394).
			if needsUserIdentityFor(id, taskIntent{Op: "link", Args: []string{link}}) {
				return
			}
		}
		var res linkResult
		if err := postLocal("/link/accept", linkRequest{Link: link}, &res); err != nil {
			log.Fatalf("the daemon did not answer: %v", err)
		}
		if res.Error != "" {
			fmt.Printf("Nothing was recorded: %s.\n", strings.TrimSuffix(res.Error, "."))
			os.Exit(1)
		}
		if res.Kind == linkKindInvitation {
			fmt.Printf("Recorded %s as a colleague you verified by their link. Send this reply back to them the way\n", res.From)
			fmt.Printf("their invitation reached you, in the same chat or email:\n\n  %s\n\n", res.Reply)
			fmt.Printf(commandText("Once they open it, %s is offered to you, and /cogmer:room-join %s joins it.\n"), res.RoomName, res.RoomName)
			return
		}
		fmt.Printf("%s is a colleague you verified by link and is on the guest list of %s. The invitation goes to\n", res.Added, res.RoomName)
		fmt.Println("their machines now, and they join when they choose.")
	})
}
