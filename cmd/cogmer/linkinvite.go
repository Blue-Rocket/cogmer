package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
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
// invitation, the inviting machine, when it was made and the user's passkey's approval of making it
// (LinkInvite); the reply names the colleague's pairing string and copies the rest of the invitation,
// its approval included, so that the page that confirms the reply admits the colleague only to the
// room the user's passkey named (D-499, making an invitation link takes the user's passkey, which signs
// the room the link invites to).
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
	// peer-room/link-confirm/v25. A later format takes a new number, and this one is never
	// edited.
	linkConfirmScheme = 25

	// linkInviteScheme is the passkey's record that approves making an invitation link, under the tag
	// peer-room/link-invite/v24. A later format takes a new number, and this one is never edited.
	linkInviteScheme = 24

	// linkClockSkew is how far from this machine's clock the time a link's page put on a
	// confirmation may be when the machine acts on it.
	linkClockSkew = time.Hour

	linkKindInvitation = "i"
	linkKindReply      = "r"

	// linkInvitationTTL is how long an invitation can be opened and answered.
	linkInvitationTTL = 30 * 24 * time.Hour
	// linkInvitationOld is the age past which confirming a reply says how old the invitation is.
	linkInvitationOld = 7 * 24 * time.Hour

	linkInvitationsFile = "link-invitations.json"
	linkAwaitingFile    = "link-awaiting.json"
	linkSpentFile       = "link-first-run.json"
	// linkHostsFile is where each colleague's confirmed reply showed their machine runs, by the
	// colleague's user, kept for as long as the colleague is (D-506).
	linkHostsFile = "link-hosts.json"

	// maxLinkPayload bounds a link's fragment, which carries two keys, an address, names, the
	// passkey's approval of the invitation and, in a reply, the records of where the replier's machine
	// runs.
	maxLinkPayload = 8192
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
	// Runs is, in an invitation and in a reply, the records that say where the machine keeping the
	// sender's copy of the room runs, which whoever opens the link verifies and shows as one line
	// before anything accepts the invitation or admits the colleague (D-506, a colleague is shown where
	// a newcomer's machine runs before admitting them; D-469, an invitation link says when the inviting
	// user's machine is hosted, and the colleague is told before accepting).
	Runs *linkRuns `json:"w,omitempty"`
	// Shown and Approval are, in an invitation and in a reply, which copies them, the digest of what
	// the signing page showed beside the invitation's record and the assertion the inviting user's
	// passkey made over that record, as its authenticator data, client data and signature, so that
	// whoever reads the link can check that the inviting user's passkey named this room by this name
	// (D-499, making an invitation link takes the user's passkey, which signs the room the link invites
	// to). An array rather than an object, so that no key read regardless of case reads differently on
	// the link's page.
	Shown    string   `json:"s,omitempty"`
	Approval []string `json:"a,omitempty"`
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
var linkKeys = map[string]bool{"k": true, "p": true, "r": true, "n": true, "i": true, "m": true, "t": true, "w": true, "s": true, "a": true}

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
		if _, ok := receivedRoomName(p.RoomName); !ok || !isRoomID(p.Room) {
			return p, "", errors.New("the reply names no room; ask for a reply to a new invitation")
		}
	default:
		return p, "", errors.New("that is not a cogmer invitation or reply link")
	}
	// Every link carries the inviting user's passkey's approval of the invitation, which a reply
	// copies, and a link made before invitations took the passkey carries none.
	if p.Shown == "" || len(p.Approval) != 3 || p.Made <= 0 {
		if p.Kind == linkKindReply {
			return p, "", errors.New("this reply answers an invitation your passkey did not approve; make a new invitation and ask for a reply to it")
		}
		return p, "", errors.New("this invitation carries no approval of its sender's passkey; ask whoever sent it for a new one")
	}
	return p, frag, nil
}

// LinkConfirm is the record a user's passkey signs to confirm a link it opened: the link's kind, the
// user who sent it, the hash of its fragment, the challenge of the machine that acts on it, which
// is empty only when the confirmation rides a user's first run (D-397, a first run's records are
// signed by one passkey assertion over a record that names each of their hashes), and the time the
// link's page put on it from its own clock, so that a forgetting of the colleague undoes every
// confirmation of them made before it, one a copied machine key kept unseen among them (D-498, a colleague is verified on the user's lists while a verification the passkey confirmed stands that no forgetting undoes). A first run's acceptance carries no time, since it comes before anything
// the identity it makes could forget. It commits to the room the link names, by a hash of the room's
// identifier with the link's hash, so that a machine that judges an invitation the confirmation
// approves checks that it is to that room, whatever challenge the page signed, and a vouch that
// carries the record into another room names no room there (D-497). The fragment itself
// is not signed, so that the record proves the verification without the link, which names the room it
// invited to and its sender's address: a vouch and an invitation event carry the record without it
// (D-497, the user's tap that makes a change to who reads a room is the approval the change carries).
type LinkConfirm struct {
	Scheme  int    `json:"scheme"`
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	// LinkHash is the SHA-256 of the link's fragment, in base64url.
	LinkHash string `json:"linkHash"`
	// RoomHash commits to the room the link names: roomCommit of its identifier and LinkHash.
	RoomHash  string `json:"roomHash"`
	Challenge string `json:"challenge,omitempty"`
	// At is when the link's page says the passkey confirmed the link, in Unix seconds, and 0 on a
	// first run's acceptance.
	At int64 `json:"at,omitempty"`
	// Link is the link's fragment, which the machine that acts on the link checks against LinkHash and
	// Subject, and which nothing a room holds carries.
	Link      string     `json:"link,omitempty"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

// newLinkConfirm is the record that confirms the link whose fragment is frag, of kind, with the
// acting machine's challenge, with the link's sender and hash read from the fragment and, when it has
// a challenge, the time now, as the link's page puts it on.
func newLinkConfirm(kind, frag, challenge string) LinkConfirm {
	r := LinkConfirm{Scheme: linkConfirmScheme, Kind: kind, LinkHash: linkHashOf(frag), Challenge: challenge, Link: frag}
	if challenge != "" {
		r.At = time.Now().Unix()
	}
	if p, _, err := parseLink(frag); err == nil {
		r.Subject, _, _ = parsePairing(p.Peer)
		r.RoomHash = roomCommit(p.Room, r.LinkHash)
	}
	return r
}

// roomCommit is how a link's confirmation names the room the link names: a hash of the room's
// identifier with the link's hash, which only a holder of the identifier can check.
func roomCommit(room, linkHash string) string {
	var b idBytes
	b.str(protocolNamespace + "/link-confirm-room/v25")
	b.str(room)
	b.str(linkHash)
	return HashString(sha256.Sum256(b))
}

// linkHashOf is how a confirmation names a link's fragment.
func linkHashOf(frag string) string { return HashString(sha256.Sum256([]byte(frag))) }

// withoutLink is r as a room or the user's lists carry it: without the link's fragment.
func (r LinkConfirm) withoutLink() *LinkConfirm {
	r.Link = ""
	return &r
}

// namesLink reports whether r confirms the link whose fragment is frag, of kind.
func (r LinkConfirm) namesLink(kind, frag string) bool {
	want := newLinkConfirm(kind, frag, r.Challenge)
	return r.Scheme == linkConfirmScheme && r.Kind == kind && want.Subject != "" && r.Subject == want.Subject && r.LinkHash == want.LinkHash &&
		r.RoomHash == want.RoomHash
}

func (r LinkConfirm) signingBytes() ([]byte, error) {
	if r.Scheme != linkConfirmScheme {
		return nil, unknownScheme("link confirmation", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/link-confirm/v25")
	b.num(linkConfirmScheme)
	b.str(r.Kind)
	b.str(r.Subject)
	b.str(r.LinkHash)
	b.str(r.RoomHash)
	b.str(r.Challenge)
	b.num(uint64(r.At))
	return b, nil
}

// Hash is what the passkey signs.
func (r LinkConfirm) Hash() [32]byte { return recordHash(r.signingBytes()) }

// LinkInvite is the record the user's passkey signs to make an invitation link: the user, the room the
// link invites to by its identifier and by its name, the invitation's random value and when the
// invitation was made (D-499, making an invitation link takes the user's passkey, which signs the room
// the link invites to). The link carries what it signs, and a reply copies it, so that the page that
// confirms the reply checks the room against what the user's passkey named, whatever machine answers
// the page. Label, Theirs, Unasked, FromPage, ByWords and Typed are what the signing page shows beside the record:
// the name the user calls the colleague, whether a colleague chose the room's name, and whether the user typed the command, asked in their own words, did not ask, or a click on a
// page did. They are signed only
// through Shown, a digest of them with Salt, so that whoever hands the signing page the record cannot
// change what it shows and keep the hash, and the link carries the digest and none of them.
type LinkInvite struct {
	Scheme     int        `json:"scheme"`
	User       string     `json:"user"`
	Room       string     `json:"room"`
	RoomName   string     `json:"roomName"`
	Invitation string     `json:"invitation"`
	At         int64      `json:"at"`
	Shown      string     `json:"shown"`
	Assertion  *Assertion `json:"assertion,omitempty"`
	Label      string     `json:"label,omitempty"`
	Theirs     bool       `json:"theirs,omitempty"`
	Unasked    bool       `json:"unasked,omitempty"`
	FromPage   bool       `json:"fromPage,omitempty"`
	// ByWords says the user's message asked for the invitation in their own words and the user did not
	// type the command, so that the page says the assistant ran it.
	ByWords bool `json:"byWords,omitempty"`
	// Typed says the user typed the command that asked for the invitation.
	Typed bool   `json:"typed,omitempty"`
	Salt  string `json:"salt,omitempty"`
}

// shownDigest is the digest of what the signing page shows beside r, with r's salt, which the page
// computes itself from what it shows.
func (r LinkInvite) shownDigest() string {
	var b idBytes
	b.str(protocolNamespace + "/link-invite-shown/v24")
	b.str(r.Salt)
	b.str(r.Label)
	for _, v := range []bool{r.Theirs, r.Unasked, r.FromPage, r.ByWords, r.Typed} {
		if v {
			b.num(1)
		} else {
			b.num(0)
		}
	}
	return HashString(sha256.Sum256(b))
}

func (r LinkInvite) signingBytes() ([]byte, error) {
	if r.Scheme != linkInviteScheme {
		return nil, unknownScheme("invitation approval", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/link-invite/v24")
	b.num(linkInviteScheme)
	b.str(r.User)
	b.str(r.Room)
	b.str(r.RoomName)
	b.str(r.Invitation)
	b.num(uint64(r.At))
	b.str(r.Shown)
	return b, nil
}

// Hash is what the passkey signs.
func (r LinkInvite) Hash() [32]byte { return recordHash(r.signingBytes()) }

// invitationRecord is the record the inviting user's passkey signed to make the invitation p names or,
// for a reply, answers, as the link carries it, with user as the inviting user.
func invitationRecord(user string, p linkPayload) LinkInvite {
	return LinkInvite{Scheme: linkInviteScheme, User: user, Room: p.Room, RoomName: p.RoomName, Invitation: p.Invitation, At: p.Made, Shown: p.Shown}
}

// approvedBy refuses a link whose invitation the passkey of user, the inviting user, did not approve
// for the room and the room's name the link gives.
func (p linkPayload) approvedBy(user string) error {
	if len(p.Approval) != 3 {
		return errors.New("the link carries no approval of the invitation")
	}
	a := Assertion{AuthenticatorData: p.Approval[0], ClientDataJSON: p.Approval[1], Signature: p.Approval[2]}
	return a.VerifyBy(user, invitationRecord(user, p).Hash())
}

// --- what each side keeps ---

// linkInvitation is an invitation this machine made, kept until it expires.
type linkInvitation struct {
	ID       string    `json:"id"`
	Room     string    `json:"room"`
	RoomName string    `json:"roomName"`
	Label    string    `json:"label"`
	Made     time.Time `json:"made"`
	// Shown is the digest of what the signing page showed beside the invitation's record, which the
	// passkey's approval signs, so that a reply is checked against the record the passkey signed.
	Shown string `json:"shown,omitempty"`
	// Salt, Theirs, Unasked, FromPage, ByWords and Typed are, with Label, what the signing page showed beside the
	// record, from which a reply's page can check that a record this machine gives it is the one the
	// passkey signed, and name its room as the user approved it.
	Salt     string `json:"salt,omitempty"`
	Theirs   bool   `json:"theirs,omitempty"`
	Unasked  bool   `json:"unasked,omitempty"`
	FromPage bool   `json:"fromPage,omitempty"`
	ByWords  bool   `json:"byWords,omitempty"`
	Typed    bool   `json:"typed,omitempty"`
	// Unapproved is an invitation whose record went to the signing page, which shows the link itself
	// once the passkey signs, and whose approval this machine has not seen yet: it waits for no reply
	// on the room's page, and a reply that carries its approval, or the signing page's answer, approves
	// it.
	Unapproved bool        `json:"unapproved,omitempty"`
	Cancelled  bool        `json:"cancelled,omitempty"`
	Replies    []linkReply `json:"replies,omitempty"`
}

// record is the record the passkey signed, or was sent to sign, to make inv, with what the signing
// page showed beside it, for user.
func (inv linkInvitation) record(user string) LinkInvite {
	return LinkInvite{Scheme: linkInviteScheme, User: user, Room: inv.Room, RoomName: inv.RoomName, Invitation: inv.ID, At: inv.Made.Unix(),
		Shown: inv.Shown, Label: inv.Label, Theirs: inv.Theirs, Unasked: inv.Unasked, FromPage: inv.FromPage,
		ByWords: inv.ByWords, Typed: inv.Typed, Salt: inv.Salt}
}

// invitationOf is what this machine keeps of the invitation rec makes.
func invitationOf(rec LinkInvite) linkInvitation {
	return linkInvitation{ID: rec.Invitation, Room: rec.Room, RoomName: rec.RoomName, Label: rec.Label, Made: time.Unix(rec.At, 0).UTC(), Shown: rec.Shown,
		Salt: rec.Salt, Theirs: rec.Theirs, Unasked: rec.Unasked, FromPage: rec.FromPage, ByWords: rec.ByWords, Typed: rec.Typed}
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
	// PriorVouch names the inviting user's vouch for this machine's user that counted in the room
	// when the user accepted, if one did, so that only a vouch made since says the reply was
	// confirmed.
	PriorVouch string `json:"priorVouch,omitempty"`
	// Runs is what the invitation carried of where the inviting user's machine runs, so that the user's
	// pages say it again once the inviting user lets them in (D-506, a colleague is shown where a
	// newcomer's machine runs before admitting them).
	Runs *linkRuns `json:"runs,omitempty"`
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
func (inv linkInvitation) awaitsReply() bool {
	return !inv.Cancelled && !inv.Unapproved && len(inv.Replies) == 0
}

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

// prepareLinkInvite is the record the user's passkey signs to make an invitation to roomID for a
// colleague the user calls label, prepared before the tap, with what the signing page shows beside it:
// unasked when the user's own message did not ask for it, and fromPage when a click on a page did (D-499,
// making an invitation link takes the user's passkey, which signs the room the link invites to). Only a
// machine whose user is a passkey user's, and which is in the room, makes one, since the reply has to
// reach a machine that can put the colleague on the room's guest list.
func (d *Daemon) prepareLinkInvite(roomID, label string, unasked, fromPage bool, now time.Time) (LinkInvite, error) {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || d.isTask() {
		return LinkInvite{}, errors.New("only a machine of a user whose identity is a passkey makes an invitation link")
	}
	label = sanitizeName(label)
	if label == "" {
		return LinkInvite{}, errors.New("say what you call the colleague the invitation is for")
	}
	if err := d.linkLabelFree(label, roomID, fromPage); err != nil {
		return LinkInvite{}, err
	}
	room, ok := d.members.RoomByID(roomID)
	if !ok {
		return LinkInvite{}, errors.New("this machine holds no such room")
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return LinkInvite{}, err
	}
	rec := LinkInvite{Scheme: linkInviteScheme, User: id.User, Room: room.RoomID, RoomName: room.RoomName,
		Invitation: base64.RawURLEncoding.EncodeToString(raw), At: now.Unix(), Label: label,
		Theirs: !d.foundedHere(room.RoomID), Unasked: unasked, FromPage: fromPage, Salt: randomActValue()}
	rec.Shown = rec.shownDigest()
	return rec, nil
}

// linkLabelFree refuses a name the user already calls a colleague by, whom they invite with no link.
// A colleague in the room already is said to be there, since there is nothing to invite them to. For
// one who is not, a click on a page is told that no link is needed, since the page invites them with
// no link (handleRoomInvite), and a command is told the command.
func (d *Daemon) linkLabelFree(label, roomID string, fromPage bool) error {
	if err := d.members.NameFree(label, ""); err != nil {
		var taken *NameTakenError
		if errors.As(err, &taken) && d.userInRoom(roomID, taken.Existing) {
			room := "this room"
			if r, ok := d.members.RoomByID(roomID); ok && r.RoomName != "" {
				room = r.RoomName
			}
			return fmt.Errorf("%s is already in %s, so there is nothing to invite them to. To invite someone else, give them another name", label, room)
		}
		if errors.As(err, &taken) && fromPage {
			return fmt.Errorf("you already call a colleague %s, so they need no link. To invite someone new, give them another name", label)
		}
		if errors.As(err, &taken) {
			return fmt.Errorf("you already call a colleague %s; to invite them, which needs no link, run %s", label, inEachHost("room-invite "+label))
		}
		return err
	}
	return nil
}

// userInRoom reports whether user is in roomID: on its guest list, or one of its founders.
func (d *Daemon) userInRoom(roomID, user string) bool {
	if user == "" || roomID == "" {
		return false
	}
	if on, _ := d.guestList(roomID).admits(user); on {
		return true
	}
	store, err := d.storeFor(roomID)
	if err != nil {
		return false
	}
	return d.foundersOf(store, roomID)[user]
}

// foundedHere reports whether this machine's user founded the room, and so chose its name, which the
// signing page then shows as it is rather than quoted as a colleague's choice.
func (d *Daemon) foundedHere(roomID string) bool {
	store, err := d.storeFor(roomID)
	if err != nil {
		return false
	}
	return d.foundersOf(store, roomID)[d.id.User]
}

// makeSignedLinkInvitation makes the invitation that rec, signed by the user's passkey, approves, and
// gives its link, which carries what the passkey signed so that the reply's page checks the room
// against it (D-499, making an invitation link takes the user's passkey, which signs the room the link
// invites to). An approval makes one invitation, once.
func (d *Daemon) makeSignedLinkInvitation(rec LinkInvite) (string, error) {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || d.isTask() {
		return "", errors.New("only a machine of a user whose identity is a passkey makes an invitation link")
	}
	if rec.Scheme != linkInviteScheme || rec.User != id.User || rec.Assertion == nil || rec.Shown != rec.shownDigest() {
		return "", errors.New("the passkey approved no invitation this machine prepared")
	}
	if err := rec.Assertion.VerifyBy(id.User, rec.Hash()); err != nil {
		return "", fmt.Errorf("the passkey's approval of the invitation does not verify: %w", err)
	}
	// The invitation can be answered for a while from when the record says it was made, so a record
	// dated far from this machine's clock makes none.
	if at := time.Unix(rec.At, 0); at.Before(time.Now().Add(-linkClockSkew)) || at.After(time.Now().Add(linkClockSkew)) {
		return "", errors.New("the invitation's time is far from this machine's clock")
	}
	if err := d.linkLabelFree(rec.Label, rec.Room, rec.FromPage); err != nil {
		return "", err
	}
	room, ok := d.members.RoomByID(rec.Room)
	if !ok || room.RoomName != rec.RoomName {
		return "", errors.New("this machine holds no such room")
	}
	inv := invitationOf(rec)
	d.links.mu.Lock()
	all := d.linkInvitationsLocked(time.Now())
	// An invitation whose link the signing page showed is kept before the tap, unapproved, and its
	// approval coming back approves it; any other made already is made once.
	if had, done := all[inv.ID]; done && !(had.Unapproved && had.record(id.User).Hash() == rec.Hash()) {
		d.links.mu.Unlock()
		return "", errors.New("this invitation was made once already")
	} else if done {
		inv = had
		inv.Unapproved = false
	}
	all[inv.ID] = inv
	err := d.writeLinkFile(linkInvitationsFile, all)
	d.links.mu.Unlock()
	if err != nil {
		return "", err
	}
	a := rec.Assertion
	p := linkPayload{Kind: linkKindInvitation, Peer: pairingString(id.Peer(), d.advertised(), chosenName(id)),
		Room: room.RoomID, RoomName: room.RoomName, Invitation: inv.ID, Machine: id.PeerID, Made: rec.At, Runs: d.ownRuns(),
		Shown: rec.Shown, Approval: []string{a.AuthenticatorData, a.ClientDataJSON, a.Signature}}
	log.Printf("link: an invitation to %s for %s", room.RoomName, rec.Label)
	d.notify()
	return linkURL(d.domain(), p), nil
}

// keepUnapprovedInvitation keeps the invitation rec makes before the passkey signs it, for an
// invitation whose link the signing page shows itself once the passkey signs, as it does for a request
// the user typed, so that a reply carrying the approval finds the invitation here whether or not the
// user comes back from the signing page.
func (d *Daemon) keepUnapprovedInvitation(rec LinkInvite) error {
	inv := invitationOf(rec)
	inv.Unapproved = true
	d.links.mu.Lock()
	defer d.links.mu.Unlock()
	all := d.linkInvitationsLocked(time.Now())
	if _, done := all[inv.ID]; done {
		return errors.New("this invitation was made once already")
	}
	all[inv.ID] = inv
	return d.writeLinkFile(linkInvitationsFile, all)
}

// linkTemplate is what an invitation link carries besides what the passkey signs: the user's pairing
// string, this machine and the records of where the machine keeping the user's rooms runs, which the
// signing page joins to the record it shows and the passkey's approval to show the link itself.
func (d *Daemon) linkTemplate() string {
	raw, _ := json.Marshal(linkPayload{Kind: linkKindInvitation, Peer: pairingString(d.id.Peer(), d.advertised(), chosenName(d.id)),
		Machine: d.id.PeerID, Runs: d.ownRuns()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// awaitLinkInvite has rec wait for the user's passkey on the signing page, and gives what the page
// sends the user there with. Once the passkey signs, the invitation is made and its link shown on the
// page the signing page brings the user back to.
func (d *Daemon) awaitLinkInvite(rec LinkInvite) (passkeyPage, error) {
	act := &passkeyAct{created: time.Now(), queue: []any{rec}, finish: func(signed []any) (any, error) {
		return d.finishLinkInvite(signed[0].(LinkInvite))
	}}
	return d.awaitPasskey(act, d.id.Passkey)
}

// finishLinkInvite makes the invitation the passkey approved, and says what the user's page shows: the
// link, and what to do with it.
func (d *Daemon) finishLinkInvite(signed LinkInvite) (any, error) {
	defer d.notify()
	if why := d.unreachableForLinks(context.Background()); why != "" {
		return nil, fmt.Errorf("No invitation link was made: %s.", why)
	}
	u, err := d.makeSignedLinkInvitation(signed)
	if err != nil {
		return nil, fmt.Errorf("No invitation link was made: %v", err)
	}
	return actResult{Status: "act", Link: u, For: signed.Label, Done: "Send this link to " + signed.Label + " yourself, in a chat or email you already share with them, where you know it is them. " +
		"It admits nobody by itself: once they reply, you confirm their reply with your passkey."}, nil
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
	// Unconfirmed is an invitation this machine made whose link the signing page showed, and whose
	// passkey approval this machine has not seen, as for one made from a session: the link exists only
	// if the user confirmed it there, and it can be cancelled either way.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
}

// linksWaiting is each invitation this machine made that no reply has answered and nobody
// cancelled, and each the user confirmed whose room has not been offered or joined.
func (d *Daemon) linksWaiting(now time.Time) (made, confirmed []linkWaiting) {
	d.links.mu.Lock()
	invs := d.linkInvitationsLocked(now)
	awaits := d.linkAwaitingLocked(now)
	d.links.mu.Unlock()
	for _, inv := range invs {
		// An invitation the signing page made the link for is listed too, so that one made from a
		// session shows on the room's page and can be cancelled there, whether or not the user came
		// back from the signing page.
		if inv.awaitsReply() || (inv.Unapproved && !inv.Cancelled && len(inv.Replies) == 0) {
			made = append(made, linkWaiting{Invitation: inv.ID, Room: inv.Room, RoomName: inv.RoomName, For: inv.Label, Unconfirmed: inv.Unapproved})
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
	// Approved is, for a reply that answers an invitation this machine made but names it otherwise, the
	// record the user's passkey signed for that invitation, with what the signing page showed beside it,
	// which the reply's page checks against the approval the reply carries before it names the room the
	// user approved.
	Approved *LinkInvite `json:"approved,omitempty"`
	// Host is, for a link the user can confirm, the one line that says where the sender's machine runs,
	// which the page shows before the passkey's tap (D-506, a colleague is shown where a newcomer's
	// machine runs before admitting them).
	Host string `json:"host,omitempty"`
	// Done is, for a reply the user confirmed already, that there is nothing more to confirm, which the
	// page says under a heading of its own in place of asking again.
	Done bool `json:"done,omitempty"`
}

// errLinkMismatch is a reply that names an invitation this machine made otherwise than the user's
// passkey approved it.
var errLinkMismatch = errors.New("this reply does not match the invitation it answers")

// nobodyAdded is the heading of a reply's page that adds nobody.
const nobodyAdded = "Nobody was added"

// mismatchText is what a reply's page says of a reply that answers the user's own invitation to the
// room named roomShown but names it otherwise: what to do, and what it may mean if it happens again.
func mismatchText(roomShown string) string {
	return "This reply doesn’t match the invitation you made for " + roomShown + ". Make a new invitation from that room’s page and send it again. " +
		"If this happens again, one of your machines may be in someone else’s hands: check your machines on your cogmer page."
}

// roomShown is a room's name as a passkey's page shows it, quoted, so that a name a colleague chose reads
// as a name and every route names a room alike.
func roomShown(name string) string {
	return pageQuoted(name)
}

// pageQuoted is a name a person chose as the pages a person reads quote it, between curly quotation
// marks, the room's name and a colleague's alike. Text given to a model quotes a name otherwise
// (quotedName).
func pageQuoted(name string) string {
	return "\u201c" + name + "\u201d"
}

// sentence is an error's text as a page shows it: capitalized, ending with a full stop.
func sentence(err error) string {
	s := strings.TrimSpace(err.Error())
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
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
		a.Ask = "Nothing was accepted"
		a.Refused = sentence(err)
		var st *errInvitationStanding
		if errors.As(err, &st) {
			a.Ask = st.heading
		}
		return a
	}
	switch st := d.standingIn(p.Room, inviter); {
	case st.Removed:
		a.Notes = append(a.Notes, removedNotes(st, p.RoomName, from)...)
	case st.In:
		a.Notes = append(a.Notes, fmt.Sprintf("You are already in %s. Accepting means turns keep passing between you and %s whoever else leaves. It may also have been meant for someone else.", p.RoomName, from))
	case st.CutOff:
		a.Notes = append(a.Notes, fmt.Sprintf("You are still in %s, but new turns no longer pass between you and the room. Once %s lets you in with your reply, they pass again, and sessions of yours in %s carry on there.", p.RoomName, from, p.RoomName))
	}
	if d.members.Knows(inviter) {
		if l := d.members.Label(inviter); l != "" && claimed != "" && l != claimed {
			a.Notes = append(a.Notes, fmt.Sprintf("You call the colleague with this key %s, and the invitation says they call themselves %s.", l, claimed))
		}
	}
	// Where the inviting user's machine runs is said before anything accepts the invitation, in one line
	// from the records the invitation carries, which this machine verifies first (D-469, an invitation
	// link says when the inviting user's machine is hosted, and the colleague is told before accepting;
	// D-506, a colleague is shown where a newcomer's machine runs before admitting them).
	a.Host, _, _ = d.members.hostLine(inviter, p.Runs, now)
	// The signing page says before this answer to confirm only an invitation that reached the user from
	// the colleague (web/sign/link.js), so the note says only what confirming does.
	a.Notes = append(a.Notes, "Accepting this invitation confirms that it reached you from "+from+", and gives you a reply to send back the same way.")
	return a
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
		a.Ask = nobodyAdded
		a.Refused = fmt.Sprintf("You cancelled the invitation to %s that this reply from %s answers. %s’s page can’t tell, so let them know yourself. "+
			"To add them after all, make a new invitation for them with Invite a colleague by link on the room’s page, and send it to them.",
			roomShown(inv.RoomName), inv.Label, inv.Label)
		return a
	case errors.Is(err, errLinkMismatch):
		// The page checks the record against the approval the reply carries before it names the room.
		d.placeRoom(&a, inv.RoomName, now)
		a.Ask = nobodyAdded
		a.Refused = mismatchText(roomShown(inv.RoomName))
		rec := inv.record(d.id.User)
		a.Approved = &rec
		return a
	case err != nil:
		a.Refused = sentence(err)
		a.Ask = nobodyAdded
		return a
	}
	d.placeRoom(&a, inv.RoomName, now)
	a.Ask = fmt.Sprintf("Add %s to %s?", inv.Label, inv.RoomName)
	// A reply the user confirmed already is not asked again: its page says the colleague was added.
	for _, r := range inv.Replies {
		if r.Peer == peer {
			a.Ask, a.Done = "Nothing to confirm", true
			a.Refused = fmt.Sprintf("You added %s to %s with this reply %s ago, so there is nothing more to do here.", inv.Label, roomShown(inv.RoomName), roughDuration(now.Sub(r.At)))
			return a
		}
	}
	if err := d.checkReply(inv, peer); err != nil {
		a.Ask = nobodyAdded
		a.Refused = sentence(err)
		return a
	}
	// The signing page says before this answer to confirm only a reply that reached the user from the
	// colleague invited, in the chat or email the invitation went to (web/sign/link.js), so the note
	// says only whom the invitation was for and when.
	// Where the colleague's machine runs is said before the passkey's tap, in one line, from the records
	// the reply carries, which this machine verifies first (D-506, a colleague is shown where a
	// newcomer's machine runs before admitting them).
	a.Host, _, _ = d.members.hostLine(peer, p.Runs, now)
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

// roomStanding is how this machine's user stands in a room an invitation names, from the room's guest list
// as this machine holds it: a guest now, or removed, and by whom, or neither. In is a guest who
// reaches colleagues there, which a guest cut off by a broken chain does not, and Member is one who also
// verified the invitation's sender already, for whom an invitation adds nothing.
type roomStanding struct {
	In bool
	// CutOff is a user the room's list still admits whose turns no longer pass to and from the room.
	CutOff    bool
	Member    bool
	Removed   bool
	RemovedBy string
	// Held is what the removed user wrote in the room that the removal leaves out, which reaches the
	// room if the invitation lets the user back in.
	Held heldTurns
	// Sessions is how many sessions on this machine are still in the room the user was removed from,
	// each of which shares again with no join if the invitation lets the user back in (D-241).
	Sessions int
}

// standingIn is this machine's user's standing in roomID, for an invitation from inviter.
func (d *Daemon) standingIn(roomID, inviter string) roomStanding {
	if !d.id.HasUser() {
		return roomStanding{}
	}
	g := d.guestList(roomID)
	on, ever := g.admits(d.id.User)
	st := roomStanding{Removed: ever && !on}
	if on {
		trust := d.trustIn(roomID)
		st.In = !d.cutOffIn(roomID, trust, d.brokenView(roomID, trust))
		st.CutOff = !st.In
		st.Member = st.In && d.members.IsVerified(inviter)
	}
	if st.Removed {
		if store, err := d.storeFor(roomID); err == nil {
			// The removal named is the latest that stands, one no let-back-in lifted, from the room's
			// counted changes, which the cached list does not hold. The remover is named as the room's
			// page names them to this user, by the name the user gave them, else the name they are
			// known by in the room, and never by a key when a name exists.
			if resolved, _, err := d.resolveRoomGuests(store, roomID); err == nil {
				for _, c := range resolved.Standing(d.id.User) {
					st.RemovedBy = d.members.ShownAs(c.Author)
				}
			}
			st.Held = heldSinceRemoval(store, roomID, d.id.User, g.Cutoffs[d.id.User])
		}
		st.Sessions = len(d.members.SessionIDsInRoom(roomID))
	}
	return st
}

// removedNotes is what an invitation to a room its opener was removed from says before they accept it:
// who removed them, that only the inviter's confirmation puts them back, and, when they wrote turns in the
// room while removed, that accepting shares those turns, with their number, so that nothing they took to
// be private reaches the room unannounced (D-241, an expelled user is told, through the refusal that carries the revocation).
func removedNotes(st roomStanding, roomName, from string) []string {
	by := "A colleague"
	if st.RemovedBy != "" {
		by = st.RemovedBy
	}
	notes := []string{fmt.Sprintf("%s removed you from %s. This invitation puts you back only if %s confirms the reply you send; if you are not sure they mean to, ask them in a chat or email you already share before you accept.", by, roomName, from)}
	if st.Held.any() {
		notes = append(notes, fmt.Sprintf("Accepting also shares with %s the %s you wrote there while removed, once %s lets you back in.", roomName, st.Held.words(), from))
	}
	// A session of the user's still in the room shares again once they are let back in, with no join,
	// so the page never sends them to bring in a session that is already there (D-241).
	switch {
	case st.Sessions == 1:
		notes = append(notes, fmt.Sprintf("Your session still in %s shares with it again once %s lets you back in, with no need to join.", roomName, from))
	case st.Sessions > 1:
		notes = append(notes, fmt.Sprintf("Your %d sessions still in %s share with it again once %s lets you back in, with no need to join.", st.Sessions, roomName, from))
	}
	return notes
}

// errInvitationStanding is an invitation its opener's standing in the room makes nothing to accept: they
// are in the room already and verified its sender. Its heading is what the page says in place of asking.
type errInvitationStanding struct{ heading, why string }

func (e *errInvitationStanding) Error() string { return e.why }

// invitationStanding refuses an invitation to a room this machine's user is in already, having verified
// its sender, which there is nothing to accept. An invitation to a room the user was removed from is
// accepted with a note, since whether it puts them back is the inviter's to decide when they confirm the
// reply, and the time a removal says it was made is the remover's word, which nothing checks, so it
// decides nothing here.
func (d *Daemon) invitationStanding(p linkPayload, from string) error {
	inviter, _, _ := parsePairing(p.Peer)
	return standingRefusal(d.standingIn(p.Room, inviter), p, from)
}

// standingRefusal is invitationStanding for a user whose standing in the invitation's room is st.
func standingRefusal(st roomStanding, p linkPayload, from string) error {
	if st.Member {
		return &errInvitationStanding{heading: "You are already in " + p.RoomName,
			why: fmt.Sprintf("You are already a member of %s, so there is nothing to accept. If %s sent this invitation to you, let them know you are already in; it may have been meant for someone else.", p.RoomName, from)}
	}
	return nil
}

// checkInvitation refuses an invitation the opener cannot confirm.
func (d *Daemon) checkInvitation(p linkPayload, now time.Time) error {
	inviter, _, claimed := parsePairing(p.Peer)
	if d.id.HasUser() && inviter == d.id.User {
		return errors.New("this invitation is your own; send it to the colleague it is for")
	}
	if err := d.invitationStanding(p, firstNonEmpty(claimed, PeerName(inviter))); err != nil {
		return err
	}
	if p.Made != 0 && now.Sub(time.Unix(p.Made, 0)) > linkInvitationTTL {
		return errLinkExpired
	}
	// The reply copies the invitation's approval, which the inviting user's page checks, so an
	// invitation whose sender's passkey did not approve it gives no reply (D-499, making an invitation
	// link takes the user's passkey, which signs the room the link invites to).
	if err := p.approvedBy(inviter); err != nil {
		return errors.New("ask whoever sent this invitation to send you a new one")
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
	case !d.answersInvitation(p, inv):
		return inv, errLinkMismatch
	}
	return inv, nil
}

// answersInvitation reports whether the reply p copies the invitation inv as this machine's user's
// passkey approved it: its room by identifier and name, when it was made and what the signing page
// showed, under an approval that verifies, so that a reply that names the room under another name adds
// nobody (D-499, making an invitation link takes the user's passkey, which signs the room the link
// invites to).
//
// It also checks that the reply names this machine, which made the invitation, as the invitation did. A
// changed machine key gains nobody anything, since the key only chooses which machine the reply's page
// asks first, but a reply that differs from the invitation it answers in any part its sender copied is
// refused, so that a reply changed on the way reads as changed.
func (d *Daemon) answersInvitation(p linkPayload, inv linkInvitation) bool {
	return p.Machine == d.id.PeerID && p.Room == inv.Room && p.RoomName == inv.RoomName && p.Made == inv.Made.Unix() && inv.Shown != "" && p.Shown == inv.Shown &&
		p.approvedBy(d.id.User) == nil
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
	// RoomOnHosted is, for a reply confirmed on a hosted machine, the room's place on that machine's
	// page when its operator's certificate names the page, which the reply's page opens the room at.
	RoomOnHosted string `json:"roomOnHosted,omitempty"`
	// Session is, for a confirmed invitation, where the session on this machine that sent the join
	// command with it stands: waiting to be let in, joined, or in another room, which SessionRoom
	// names, so that it joins none (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in). It is empty when no
	// session here sent it.
	Session     string `json:"session,omitempty"`
	SessionRoom string `json:"sessionRoom,omitempty"`
	// StillIn says, for a confirmed invitation, that the room's guest list still admits the user, as it
	// does one cut off from the room, so that sessions of theirs there carry on, with nothing to join.
	StillIn bool `json:"stillIn,omitempty"`
	// Resumes is, for a confirmed invitation, how many sessions on this machine are in the room, as the
	// sessions of a user removed from it still are, each of which shares with the room again, with no
	// join, once the inviting user lets the user back in (D-241, an expelled user is told, through the
	// refusal that carries the revocation).
	Resumes int `json:"resumes,omitempty"`
	// Back says, for a confirmed reply, that letting the colleague in lifts a removal of theirs, so
	// that the page says their sessions still in the room share again by themselves (D-241).
	Back  bool   `json:"back,omitempty"`
	Error string `json:"error,omitempty"`
}

// actOnConfirmed records what the user's confirmation of p means, conf being the confirmation their
// passkey signed, which the user's lists keep as the record that the user verified the link's sender,
// and admission, for a reply, the invitation the confirmation's challenge commits to (D-496, a change
// to who may read a room or whom the user trusts counts only with its author's passkey on it). Only a
// machine whose user is a passkey user's acts on a link, since the lists it writes are copied to the
// user's other machines.
func (d *Daemon) actOnConfirmed(p linkPayload, now time.Time, conf *LinkConfirm, admission *memberChange) (linkResult, error) {
	if !d.id.HasUser() || !IsP256ID(d.id.User) || d.isTask() {
		return linkResult{}, errors.New("only one of your machines acts on a link; open it in the browser where your passkey is, or on the computer that runs cogmer")
	}
	if p.Kind == linkKindInvitation {
		return d.acceptInvitation(p, now, conf)
	}
	return d.acceptReply(p, now, conf, admission)
}

// admissionFor is the invitation the confirmation of the reply p adds, which the challenge the page
// is given commits to, so that the passkey's one tap verifies the colleague and admits them to the
// invitation's room alone (D-496). It reports false for a room whose list is not kept as events, and
// for an invitation this machine cannot make, which the confirmation then reports.
func (d *Daemon) admissionFor(p linkPayload, now time.Time) (*memberChange, bool) {
	inv, err := d.findInvitation(p, now)
	if err != nil || !d.members.EventListed(inv.Room) {
		return nil, false
	}
	peer, _, _ := parsePairing(p.Peer)
	c, err := d.prepareChange(GuestInvite, inv.Room, peer)
	if err != nil {
		return nil, false
	}
	return &c, true
}

// acceptInvitation records the inviting user as a colleague verified by link, the room as awaiting
// the reply, and gives the reply.
func (d *Daemon) acceptInvitation(p linkPayload, now time.Time, conf *LinkConfirm) (linkResult, error) {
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
	if err := d.members.RecordVerification(d.id, inviter, conf); err != nil {
		return linkResult{}, err
	}
	// The reply names the invitation's room, so that the inviting user's page asks to add the colleague
	// to that room, read from the link, whatever a machine answering the page says (D-497).
	// It copies the invitation's approval too, so that the page checks the room's name against what the
	// inviting user's passkey signed (D-499, making an invitation link takes the user's passkey, which
	// signs the room the link invites to).
	reply := linkURL(inviterDomain, linkPayload{Kind: linkKindReply, Peer: pairingString(d.id.Peer(), d.advertised(), chosenName(d.id)),
		Room: p.Room, RoomName: p.RoomName, Invitation: p.Invitation, Machine: p.Machine, Runs: d.ownRuns(),
		Made: p.Made, Shown: p.Shown, Approval: p.Approval})
	d.links.mu.Lock()
	all := d.linkAwaitingLocked(now)
	all[p.Invitation] = linkAwaiting{ID: p.Invitation, Room: p.Room, RoomName: p.RoomName, Inviter: inviter, Reply: reply, Made: now.UTC(),
		PriorVouch: d.vouchBy(p.Room, inviter, ""), Runs: p.Runs}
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
	res := linkResult{Kind: linkKindInvitation, RoomName: a.RoomName, Reply: d.currentReply(a), From: d.members.calledOrKey(inviter)}
	// The user is let in by this invitation only once its inviter has confirmed the reply, which their
	// machine says by offering the room or by vouching for the user in it. A room the user holds
	// already, as one who came in through another guest does, says nothing of the reply, so the page
	// goes on giving the reply to send until the inviter has opened it (D-404, an invitation link and
	// its reply verify two colleagues over a channel they trust).
	_, _, in := letInWith(d.members, waitingJoin{Room: a.Room, RoomName: a.RoomName, Inviter: inviter}, !a.Admitted.IsZero())
	res.In = in || d.vouchBy(a.Room, inviter, a.PriorVouch) != ""
	// A user the room's list says was removed is not in, whatever an earlier offer of the room says.
	if d.standingIn(a.Room, inviter).Removed {
		res.In = false
	}
	d.describeAcceptance(&res, a.Room, inviter, now)
	return res, true
}

// currentReply is the reply a's page gives, carrying where this machine's user's copy of the room runs
// as this machine knows it now, so that a reply made before a new hosted machine's operator certified it
// is given again with the certificates once they have reached the machine (D-506, a colleague is shown
// where a newcomer's machine runs before admitting them). Either reply admits the user, since both name
// the same invitation and the same key.
func (d *Daemon) currentReply(a linkAwaiting) string {
	r, _, err := parseLink(a.Reply)
	if err != nil {
		return a.Reply
	}
	_, domain, err := splitUserID(a.Inviter)
	if err != nil {
		return a.Reply
	}
	r.Runs = d.ownRuns()
	return linkURL(domain, r)
}

// vouchBy names a vouch of inviter's for this machine's user that counts in the room, other than
// the one prior names, or "" when there is none. Inviter's machine posts one once their user
// verified this machine's user (D-470, a room accepts the people its verified members verified).
func (d *Daemon) vouchBy(room, inviter, prior string) string {
	if !d.id.HasUser() || !d.members.EventListed(room) {
		return ""
	}
	for _, v := range d.members.countingVouches(room, d.members.cachedVouches(room)) {
		if v.Voucher != inviter || v.Subject != d.id.User {
			continue
		}
		if key := fmt.Sprintf("%s:%d", v.Machine, v.Sequence); key != prior {
			return key
		}
	}
	return ""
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
	res.StillIn, _ = d.guestList(roomID).admits(id.User)
	res.Resumes = len(d.members.SessionIDsInRoom(roomID))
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

// linkHost is where a colleague's confirmed reply showed their machine runs: the domain hosting it, or
// "" for a machine the line did not show as hosted (D-506).
type linkHost struct {
	HostedBy string `json:"hostedBy,omitempty"`
	// Certified says the reply carried the operator's certificates of the machine, which verified,
	// so that nothing is left to confirm.
	Certified bool `json:"certified,omitempty"`
}

// hostClaims is where each colleague's confirmed reply showed their machine runs, by user.
func (d *Daemon) hostClaims() map[string]linkHost {
	all := map[string]linkHost{}
	d.readLinkFile(linkHostsFile, &all)
	return all
}

// hostClaim is where the reply of colleague u, confirmed on this machine, showed their machine runs,
// and whether a reply of theirs is on record at all (D-506).
func (d *Daemon) hostClaim(u string) (string, bool) {
	h, ok := d.hostClaims()[u]
	return h.HostedBy, ok
}

// acceptReply records the colleague as verified by link under the name the invitation gave them,
// puts them on the room's guest list, and sends them the offer.
func (d *Daemon) acceptReply(p linkPayload, now time.Time, conf *LinkConfirm, admission *memberChange) (linkResult, error) {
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
	if err := d.members.RecordVerification(d.id, peer, conf); err != nil {
		return linkResult{}, err
	}
	// Where the reply's records say the colleague's machine runs is kept by the colleague, from the
	// latest reply of theirs confirmed here, so that the room's page can say later when no certificate
	// confirms a machine the colleague's passkey alone said is hosted, and the operator's certificates
	// the reply carried are kept as a chain's are (D-506).
	// A reply whose line is "Host unknown" and that names no domain leaves nothing on record, so that
	// the pages say what is true whichever way the colleague's machine runs.
	line, hostedBy, pair := d.members.hostLine(peer, p.Runs, now)
	if pair != nil {
		if err := d.members.StoreHosting(peer, *pair); err != nil {
			log.Printf("link: the operator's certificates %s's reply carried were not kept: %v", inv.Label, err)
		}
	}
	hosts := d.hostClaims()
	if line == hostUnknown && hostedBy == "" {
		delete(hosts, peer)
	} else {
		hosts[peer] = linkHost{HostedBy: hostedBy, Certified: pair != nil}
	}
	if err := d.writeLinkFile(linkHostsFile, hosts); err != nil {
		log.Printf("link: what %s's reply said of their machine's host was not kept: %v", inv.Label, err)
	}
	if d.members.EventListed(inv.Room) {
		// The invitation carries the confirmation, whose challenge commits to it (D-496).
		switch {
		case admission == nil || admission.Room != inv.Room || admission.Subject != peer:
			err = errors.New("the confirmation was made for no invitation to this room; open the reply again")
		default:
			_, err = d.appendApproved(*admission, memberProof{Nonce: admission.Nonce, Link: conf.withoutLink()})
		}
	} else {
		err = d.members.Invite(inv.Room, peer)
	}
	if err != nil {
		return linkResult{}, fmt.Errorf("%s is verified, and could not be let in to %s: %w", inv.Label, inv.RoomName, err)
	}
	if len(inv.Replies) == 0 {
		inv.Replies = append(inv.Replies, linkReply{Peer: peer, Name: claimed, At: now.UTC()})
		// The reply carried the passkey's approval, which answersInvitation checked.
		inv.Unapproved = false
		all[inv.ID] = inv
		if err := d.writeLinkFile(linkInvitationsFile, all); err != nil {
			log.Printf("link: the reply to the invitation for %s was not kept: %v", inv.Label, err)
		}
	}
	d.inBackground(func() { d.deliverPending(peer) })
	log.Printf("link: added %s to %s by link", inv.Label, inv.RoomName)
	d.notify()
	res := linkResult{Kind: linkKindReply, RoomName: inv.RoomName, Added: d.members.calledOrKey(peer), Hosted: hostedBy != "", RoomPage: d.roomPageOf(inv.RoomName),
		Back: admission != nil && len(admission.Lifts) > 0}
	if !d.isTask() && hostingStamp(d.homeDirectory()) != "" && d.id.HasUser() {
		res.RoomOnHosted = hostedRoomPage(d.members, d.id.User, inv.RoomName, now)
	}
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
	case !d.answersInvitation(p, inv):
		return inv, errLinkMismatch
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
	// Admission is, for a reply, what of the invitation its confirmation adds the link does not name:
	// the revocations it lifts and its random value. The page computes the invitation from these, the
	// user and the room and colleague the link names, and signs only a challenge that commits to it, so
	// that a machine answering the page cannot have the tap admit the colleague anywhere else (D-497).
	Admission *linkAdmission `json:"admission,omitempty"`
}

// linkAdmission is the part of a reply's invitation the machine gives the page.
type linkAdmission struct {
	Lifts []string `json:"lifts"`
	Nonce string   `json:"nonce"`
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
	var admission *memberChange
	if ans.Ask.Refused == "" && ans.Ask.Accepted == nil {
		var commit []byte
		if p.Kind == linkKindReply {
			if c, ok := d.admissionFor(p, now); ok {
				admission = c
				h := c.hash()
				commit = h[:]
				ans.Admission = &linkAdmission{Lifts: append([]string{}, c.Lifts...), Nonce: c.Nonce}
			}
		}
		if ans.Challenge, err = d.makePageChallengeFor(now.Add(linkConfirmChallengeTTL), commit); err != nil {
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
	res, err := d.actOnConfirmed(p, time.Now(), &conf, admission)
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
	if !conf.namesLink(kind, frag) {
		return errors.New("the confirmation names another link than the one opened")
	}
	if conf.Assertion == nil || conf.Assertion.FirstRun != nil {
		return errors.New("the confirmation carries no assertion of the passkey's own")
	}
	if err := confirmedNear(conf, time.Now()); err != nil {
		return err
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

// confirmedNear refuses a confirmation whose page put on it a time further from now than
// linkClockSkew, so that a verification this machine records is ordered against the user's
// forgettings by a time near when the passkey made it (D-498).
func confirmedNear(conf LinkConfirm, now time.Time) error {
	at := time.Unix(conf.At, 0)
	if conf.At <= 0 || at.After(now.Add(linkClockSkew)) || at.Before(now.Add(-linkClockSkew)) {
		return errors.New("the time the link's page put on the confirmation is far from this machine's clock; check the clock of the computer you confirmed it on")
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
	if p.Kind != linkKindInvitation || !conf.namesLink(linkKindInvitation, frag) || conf.Challenge != "" {
		return linkResult{}, errors.New("the acceptance names another link than the one sent")
	}
	if conf.Assertion == nil || conf.Assertion.FirstRun == nil {
		return linkResult{}, errors.New("the acceptance was not signed with a first run")
	}
	if conf.At != 0 {
		return linkResult{}, errors.New("the acceptance carries a time, which only a confirmation on a link's page does")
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
	return d.actOnConfirmed(p, now, &conf, nil)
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
	// Session and Names are the session a command ran from and the names it checked the user's
	// message against, which the computer's own address requires of a command (D-479).
	Session string   `json:"session,omitempty"`
	Names   []string `json:"names,omitempty"`
}

type linkInviteResponse struct {
	Error string `json:"error,omitempty"`
	// SignURL is the signing page's address with the invitation's record for the user's passkey, which
	// makes the link, shown once the signing page brings the user back (D-499, making an invitation link
	// takes the user's passkey, which signs the room the link invites to).
	SignURL string `json:"signUrl,omitempty"`
	// Known is the key of the colleague the user already calls the name a page asked a link for, who is
	// not in the room, and whom the page invites with no link instead (D-478, an act that changes who
	// may read a room or whom the user knows completes only on the user's passkey).
	Known string `json:"known,omitempty"`
}

// knownOutsideRoom is the key of the colleague the user already calls name, when that colleague is not
// in the room roomID, or "".
func (d *Daemon) knownOutsideRoom(roomID, name string) string {
	var taken *NameTakenError
	if err := d.members.NameFree(sanitizeName(name), ""); !errors.As(err, &taken) {
		return ""
	}
	if d.userInRoom(roomID, taken.Existing) || !d.members.Knows(taken.Existing) {
		return ""
	}
	return taken.Existing
}

// knownColleagueAnswer is what a page's request for a link is told when the name is a colleague's whom
// the user already knows and the room does not hold: the colleague's key, which the page invites by,
// and words for a page that does not.
func knownColleagueAnswer(name, key string) linkInviteResponse {
	return linkInviteResponse{Known: key, Error: fmt.Sprintf("you already call a colleague %s, so they need no link", sanitizeName(name))}
}

// handleRoomInvite puts the invitation of a colleague the user already knows, whom the room's page
// names, to the user's passkey, as the command's invitation of a known colleague is (D-478, an act that
// changes who may read a room or whom the user knows completes only on the user's passkey or a
// colleague's own act), on a computer's page and on a hosted page alike (D-452, the hosted machine's
// page offers what the pages of a user's own computer offer).
func (d *Daemon) handleRoomInvite(w http.ResponseWriter, r *http.Request) {
	d.roomPageAct(w, r, actInvite, func(room Room, user string) string {
		switch {
		case user == d.id.User:
			return "You are in " + room.RoomName + " already."
		case !d.members.Knows(user):
			return "You do not know that colleague, so they are invited by link."
		case d.userInRoom(room.RoomID, user):
			return d.knownOnPage(room.RoomID, user) + " is in " + room.RoomName + " already."
		case refuseColleagueWithoutPasskey(user) != nil:
			return "That colleague is not a passkey user, and only a passkey user takes part in a room."
		}
		return ""
	})
}

// handleLinkInvite is a click on a hosted machine's room page that invites a colleague by link. The
// link carries this machine's pairing string, so none is made while a connection from outside does not
// reach this machine through its relay (D-089, the reachability warning asks about the advertised
// address, and travels with the pairing string). The click is not the approval: the page is given the
// signing page's address, to which it adds where to come back, and the user's passkey makes the link
// there, as any program using the signed-in page could make the click (D-499, making an invitation link
// takes the user's passkey, which signs the room the link invites to).
func (d *Daemon) handleLinkInvite(w http.ResponseWriter, r *http.Request) {
	var req linkInviteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if room, err := d.members.FindRoom(req.Room); err == nil {
		if key := d.knownOutsideRoom(room.RoomID, req.Name); key != "" {
			writeJSON(w, knownColleagueAnswer(req.Name, key))
			return
		}
	}
	if why := d.unreachableForLinks(r.Context()); why != "" {
		writeJSON(w, linkInviteResponse{Error: why})
		return
	}
	rec, err := d.prepareLinkInvite(req.Room, req.Name, false, true, time.Now())
	if err != nil {
		writeJSON(w, linkInviteResponse{Error: err.Error()})
		return
	}
	page, err := d.awaitLinkInvite(rec)
	if err != nil {
		writeJSON(w, linkInviteResponse{Error: err.Error()})
		return
	}
	writeJSON(w, linkInviteResponse{SignURL: d.signURL(page, "")})
}

// unreachableForLinks says why no invitation link can be made now, or is "" when one can: the link
// tells a colleague's machine where to reach this one, so none is made while a connection from outside
// does not get through this machine's relay.
func (d *Daemon) unreachableForLinks(ctx context.Context) string {
	if d.selfCheck == nil || d.isTask() {
		return ""
	}
	sc := d.currentSelfCheck(ctx)
	if sc.Reached {
		return ""
	}
	why := "this machine is not attached to a relay"
	if sc.Relay != "" {
		why = "a test connection from outside did not get through the relay at " + sc.Relay + " (" + shortReason(sc.Error) + ")"
	}
	return "the link tells your colleague's machine where to reach yours, and " + why + ", so colleagues cannot reach it now"
}

// handleLocalLinkInvite is handleLinkInvite on the computer's own address, which any program running
// as the user can reach as a command or the page does. Every link is made by the user's passkey (D-499,
// making an invitation link takes the user's passkey, which signs the room the link invites to). A
// command's request whose turn's message asked for it is given the signing page's address, which the
// command opens, and the passkey's tap there makes the link, shown on the identity page the signing
// page brings the user back to; a command's request no message asked for makes nothing, and the
// command puts a card on the user's page instead (D-482, a request the user's message did not make is
// put to the user as a question whose safe answer is the easier one). A request from no session is a
// click on the page, which waits as a card until the user's passkey approves it, the same tap making
// the link.
func (d *Daemon) handleLocalLinkInvite(w http.ResponseWriter, r *http.Request) {
	var req linkInviteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	room, err := d.members.FindRoom(req.Room)
	if err != nil {
		writeJSON(w, linkInviteResponse{Error: err.Error()})
		return
	}
	name := sanitizeName(req.Name)
	if name == "" {
		writeJSON(w, linkInviteResponse{Error: "give the colleague you are inviting a name"})
		return
	}
	if req.Session == "" {
		if key := d.knownOutsideRoom(room.RoomID, name); key != "" {
			writeJSON(w, knownColleagueAnswer(name, key))
			return
		}
	}
	asked := actRequest{Act: actInvite, Session: req.Session, RoomID: room.RoomID, Operand: name, Names: req.Names}
	byWords := false
	if req.Session != "" {
		// The command's own check spent the message for this act before it asked, and a message makes
		// one link.
		msg, ok := d.askedMessage(req.Session, actInvite, req.Names)
		byWords = msg.Command == ""
		ok = ok && d.namesFit(asked) && d.roomFits(asked) && d.members.spentFor(req.Session, msg.ID, actInvite)
		if !(ok && d.useLinkMessage(req.Session, msg.ID)) {
			writeJSON(w, linkInviteResponse{Error: "the message the command is answering did not ask for it"})
			return
		}
	}
	if why := d.unreachableForLinks(r.Context()); why != "" {
		writeJSON(w, linkInviteResponse{Error: why})
		return
	}
	if req.Session != "" {
		rec, err := d.prepareLinkInvite(room.RoomID, name, false, false, time.Now())
		if err != nil {
			writeJSON(w, linkInviteResponse{Error: err.Error()})
			return
		}
		// A request the user made in their own words, which the assistant ran, says so on the signing
		// page, so that the user knows they did not type it.
		rec.ByWords, rec.Typed = byWords, !byWords
		rec.Shown = rec.shownDigest()
		// The user typed the request in a session, so no page of theirs is open, and the signing page
		// shows the link itself once the passkey signs, from the record and what else the link carries.
		if err := d.keepUnapprovedInvitation(rec); err != nil {
			writeJSON(w, linkInviteResponse{Error: err.Error()})
			return
		}
		page, err := d.awaitLinkInvite(rec)
		if err != nil {
			writeJSON(w, linkInviteResponse{Error: err.Error()})
			return
		}
		// The signing page shows the link, and its button goes back to the room's page, which takes the
		// passkey's answer and lists the invitation with its Cancel.
		writeJSON(w, linkInviteResponse{SignURL: d.signURL(page, "http://"+addr()+d.actPagePath(room.RoomID)) + "&" + url.Values{"link": {d.linkTemplate()}}.Encode()})
		return
	}
	sign, err := d.pageActSignURL(actRequest{Act: actInvite, RoomID: room.RoomID, Operand: name})
	if err != nil {
		writeJSON(w, linkInviteResponse{Error: err.Error()})
		return
	}
	writeJSON(w, linkInviteResponse{SignURL: sign})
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

// writeLinkInvitation has the user's passkey make an invitation link to r for a colleague the user
// calls name: it opens the signing page, where the tap makes the link, which the page the user comes
// back to shows (D-499, making an invitation link takes the user's passkey, which signs the room the
// link invites to). The link carries this machine's pairing string, so it is made only when the address
// in it can be reached, as a pairing string is printed only then (D-089, the reachability warning asks
// about the advertised address, and travels with the pairing string).
func writeLinkInvitation(w io.Writer, r Room, name string, names []string) {
	if ok, why, _ := checkReachable(AdvertisedEndpoint()); !ok {
		fmt.Fprintf(w, "No invitation link was made: the link tells %s's machine where to reach yours, and %s\n", name, why)
		return
	}
	var res linkInviteResponse
	if err := postLocal("/link/invite", linkInviteRequest{Room: r.RoomID, Name: name, Session: sessionID(), Names: names}, &res); err != nil {
		fmt.Fprintf(w, "No invitation link was made: the daemon did not answer (%v).\n", err)
		return
	}
	if res.Error != "" || res.SignURL == "" {
		fmt.Fprintf(w, "No invitation link was made: %s.\n", strings.TrimSuffix(firstNonEmpty(res.Error, "the daemon gave no page for your passkey"), "."))
		return
	}
	fmt.Fprintf(w, "You have no colleague called %s, so your passkey makes an invitation link for them to %s.\n", name, r.RoomName)
	if !inCloudContainer() && openInBrowser(res.SignURL) == nil {
		fmt.Fprint(w, "Confirm it with your passkey on the page that opened in your browser, which then shows the link.\n")
		fmt.Fprintf(w, "If no page opened, open this address yourself:\n\n  %s\n\n", res.SignURL)
		fmt.Fprint(w, signAddressPrivate)
	} else {
		fmt.Fprintf(w, "Open this address in your browser and confirm it with your passkey, and the page then shows the link:\n\n  %s\n\n", res.SignURL)
	}
	fmt.Fprintf(w, "Send the link to %s yourself, in a chat or email you already share with them, where you know it is them.\n", name)
	fmt.Fprint(w, linkInvitationNext(name, r.RoomName))
}

// signAddressPrivate is what a command that opened a signing page says to the model of the page's
// address, since a session's replies are shared with its room: the address is its user's alone, and
// the page is already open, so a reply that repeats it shows it to every colleague for nothing.
const signAddressPrivate = "That address is for your user alone, and the page is open in their browser. Your replies are shared\n" +
	"with the room, so do not repeat the address in a reply unless your user says no page opened.\n\n"

// linkInvitationNext is what the room-invite command says after an invitation link of what happens
// next. The inviting user's machine cannot tell whether the colleague will send the invitation's join
// command in a session, which joins by itself once they are let in (D-466, a session whose user sent
// the join with an invitation before being let in joins the room once let in), or the room's join
// command later, so it says what is true either way.
func linkInvitationNext(name, room string) string {
	return fmt.Sprintf("It is no secret, and it admits nobody by itself. When %s opens it they get a reply link to send back\n", name) +
		"the same way. Open their reply, and confirm it only if it reached you from them in that same chat\n" +
		"or email, and they are let in. A session of theirs then joins once they send a message in the\n" +
		fmt.Sprintf("session where they pasted the invitation's join command, or once they send /cogmer:room-join %s\n", room) +
		fmt.Sprintf("in a Claude Code session or $cogmer room-join %s in Codex. The invitation can be answered for\n", room) +
		"30 days. " +
		"Someone new to cogmer starts from the same link.\n"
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
// prints its address in a cloud task, where the user's passkey confirms it (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call). A session that a
// room's content manipulates can therefore open the page and never confirm what it shows.
func runLinkCommand(link string) {
	runLinkCommandFrom(link, "")
}

// replyHostLine is, for a reply link, the line its page shows before the passkey's tap of where the
// colleague's machine runs, which the command prints so that a session tells its user too (D-506, a
// colleague is shown where a newcomer's machine runs before admitting them), and "" for any other link.
func (m *Membership) replyHostLine(link string, now time.Time) string {
	p, _, err := parseLink(link)
	if err != nil || p.Kind != linkKindReply {
		return ""
	}
	peer, _, _ := parsePairing(p.Peer)
	line, _, _ := m.hostLine(peer, p.Runs, now)
	return line
}

// runLinkCommandFrom is runLinkCommand opening the page as linkPageOpenedBy names it for the machine
// machine.
func runLinkCommandFrom(link, machine string) {
	var domain string
	var host string
	withMembership(func(m *Membership, id *Identity) {
		domain = (&Daemon{id: id}).domain()
		host = m.replyHostLine(link, time.Now())
	})
	page, err := linkPageOpenedBy(domain, link, machine)
	if err != nil {
		fmt.Printf("Nothing was opened: %s.\n", strings.TrimSuffix(err.Error(), "."))
		os.Exit(1)
	}
	what := "invitation"
	if strings.Contains(page, "/r#") {
		what = "reply"
	}
	if host != "" {
		fmt.Printf("Their machine: %s.\n", host)
	}
	if !inCloudContainer() && openInBrowser(page) == nil {
		fmt.Printf("Opened the %s's page in your browser. Nothing is recorded until you confirm it there with your passkey.\n", what)
		fmt.Printf("If no page opened, open this address yourself:\n\n  %s\n", page)
		return
	}
	fmt.Printf("Open this address in a browser where you use your passkey, and confirm the %s there.\n", what)
	fmt.Printf("Nothing is recorded until you do:\n\n  %s\n", page)
}
