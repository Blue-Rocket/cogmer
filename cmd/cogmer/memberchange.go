package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// --- the user's passkey on every change to who reads a room or whom the user trusts ---
//
// A change to a room's guest list, an enclave acknowledgement, a vouch, and a verification or a
// forgetting on the user's lists counts, on every machine that reads it, only with an assertion of
// its author's passkey that approves that change and no other (D-496, a change to who may read a
// room or whom the user trusts counts only with its author's passkey on it). A machine's key alone
// makes none of them, so whoever copies a machine's key file can write turns as the user and
// cannot let anyone in, put anyone out, or make the user's machines trust anyone.
//
// The assertion is the one the user's tap already makes. An act the user approves on their page
// signs an act approval whose challenge is the hash of the change it approves (memberChange), so
// that the tap approves that change and no other. Confirming a colleague's reply link signs the
// link's confirmation, whose challenge the inviting machine makes from the hash of the invitation
// the reply adds, so that the one tap verifies the colleague and admits them to that room alone. A
// link's confirmation is also the proof that the user verified the colleague the link came from,
// which a vouch and the user's lists carry.

// memberChangeTag is the purpose tag of the bytes a memberChange hashes. A later form takes a new
// tag, and this one is never edited.
const memberChangeTag = protocolNamespace + "/member-change/v1"

// Kinds of a memberChange beside the guest event types it shares a name with.
const changeForget = "forget"

// memberChange is a change to a room's guest list or to the user's colleagues, as the passkey's
// approval of it commits to it: its kind, its author, its room (empty for a forgetting), the user it
// names, what it carries besides (the revocations an invitation lifts, the cutoffs a revocation
// names, the verifications a forgetting undoes) and a random value made on the user's machine before
// the tap, so that two approvals of the same change are two changes.
type memberChange struct {
	Kind    string
	User    string
	Room    string
	Subject string
	Lifts   []string
	Cutoffs map[string]int64
	Forgets []string
	Nonce   string
}

func (c memberChange) bytes() []byte {
	var b idBytes
	b.str(memberChangeTag)
	b.str(c.Kind)
	b.str(c.User)
	b.str(c.Room)
	b.str(c.Subject)
	strs := func(in []string) {
		s := append([]string(nil), in...)
		sort.Strings(s)
		b.num(uint64(len(s)))
		for _, v := range s {
			b.str(v)
		}
	}
	strs(c.Lifts)
	machines := make([]string, 0, len(c.Cutoffs))
	for m := range c.Cutoffs {
		machines = append(machines, m)
	}
	sort.Strings(machines)
	b.num(uint64(len(machines)))
	for _, m := range machines {
		b.str(m)
		b.num(uint64(c.Cutoffs[m]))
	}
	strs(c.Forgets)
	b.str(c.Nonce)
	return b
}

// hash is what an approval of the change names.
func (c memberChange) hash() [32]byte { return sha256.Sum256(c.bytes()) }

// ref is how an invitation names a revocation it lifts, when the revocation carries the passkey's
// approval: the change's hash, the same in every event that carries one approval, so that a copy
// of an approved revocation posted again is lifted by the invitation that lifted the first.
func (c memberChange) ref() string { return HashString(c.hash()) }

// newChangeNonce is a change's random value.
func newChangeNonce() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// actFor is the act an approval names for a change of kind.
func actFor(kind string) string {
	switch kind {
	case GuestInvite:
		return actInvite
	case GuestRevoke:
		return actRevoke
	case GuestAck:
		return actAck
	case changeForget:
		return actForget
	}
	return ""
}

// memberProof is what a change carries to show its author's passkey approved it: the change's
// random value and either the act approval the user's page signed or the confirmation of the reply
// link that admitted the colleague.
type memberProof struct {
	Nonce string       `json:"nonce"`
	Act   *ActApproval `json:"act,omitempty"`
	Link  *LinkConfirm `json:"link,omitempty"`
}

// plainAssertion reports whether a carries the passkey's signature over one record, with no record
// of a first run, a restore or a task's approval around it.
func plainAssertion(a *Assertion) bool {
	return a != nil && a.FirstRun == nil && a.Restore == nil && a.Approval == nil
}

// check verifies that p approves c, whose Nonce it fills in, for c's author.
func (p memberProof) check(c memberChange) error {
	c.Nonce = p.Nonce
	if len(p.Nonce) < 16 {
		return errors.New("the change carries no random value")
	}
	switch {
	case p.Act != nil && p.Link == nil:
		a := *p.Act
		if a.Scheme != actApprovalScheme || !plainAssertion(a.Assertion) {
			return errors.New("the change's approval is not an act approval with the passkey's own signature")
		}
		if a.Act != actFor(c.Kind) || a.User != c.User || a.Room != c.Room || a.Subject != c.Subject {
			return errors.New("the approval names another act, user, room or colleague than the change")
		}
		if a.Challenge != c.ref() {
			return errors.New("the approval approves another change")
		}
		return cachedVerify(a.Hash(), c.User, func() error { return a.Assertion.VerifyBy(c.User, a.Hash()) })
	case p.Link != nil && p.Act == nil:
		l := *p.Link
		if c.Kind != GuestInvite || l.Scheme != linkConfirmScheme || l.Kind != linkKindReply || !plainAssertion(l.Assertion) {
			return errors.New("only an invitation is approved by confirming a reply link")
		}
		if err := linkNames(l, c.Subject); err != nil {
			return err
		}
		// The confirmation names the room of the link it confirms, so it approves an invitation to that
		// room alone, whatever its challenge commits to (D-499, making an invitation link takes the user's
		// passkey, which signs the room the link invites to).
		if l.RoomHash == "" || l.RoomHash != roomCommit(c.Room, l.LinkHash) {
			return errors.New("the reply's confirmation was made for a link to another room")
		}
		if !admissionChallenge(l.Challenge, c) {
			return errors.New("the reply's confirmation admits another colleague, to another room or with other lifts")
		}
		return cachedVerify(l.Hash(), c.User, func() error { return l.Assertion.VerifyBy(c.User, l.Hash()) })
	}
	return errors.New("the change carries no approval of its author's passkey")
}

// linkNames checks that l is the confirmation of a link sent by subject, and, when l carries the
// link's fragment, that the fragment is the link l names.
func linkNames(l LinkConfirm, subject string) error {
	if l.Subject == "" || l.Subject != subject {
		return errors.New("the confirmed link came from someone else")
	}
	if l.Link != "" && !l.namesLink(l.Kind, l.Link) {
		return errors.New("the confirmation names no link")
	}
	return nil
}

// admissionChallenge reports whether challenge, a challenge the inviting machine made for the
// confirmation of a reply link, commits to the invitation c: after its expiry it carries the whole of
// c's hash where another challenge carries random bytes (makePageChallengeFor).
func admissionChallenge(challenge string, c memberChange) bool {
	raw, err := b64Strict.DecodeString(challenge)
	if err != nil || len(raw) != pageChallengeCommitLen {
		return false
	}
	h := c.hash()
	return string(raw[8:8+sha256.Size]) == string(h[:])
}

// verifyVerification checks that conf is user's passkey's confirmation of a link sent by subject,
// which is the record that user verified subject (D-451, a colleague is verified only by an
// invitation link and its reply, each confirmed with a passkey). A first run's tap may have signed an
// invitation's confirmation (D-397).
func verifyVerification(user, subject string, conf *LinkConfirm) error {
	if conf == nil || conf.Scheme != linkConfirmScheme || conf.Assertion == nil || conf.Assertion.Restore != nil || conf.Assertion.Approval != nil {
		return errors.New("no confirmation of a link with the passkey's signature")
	}
	if conf.Kind != linkKindInvitation && conf.Kind != linkKindReply {
		return errors.New("the confirmation names no kind of link")
	}
	if conf.Assertion.FirstRun != nil && (conf.Kind != linkKindInvitation || conf.Challenge != "" || conf.At != 0) {
		return errors.New("only an invitation's acceptance, with no challenge and no time, is signed with a first run")
	}
	if conf.Assertion.FirstRun == nil && conf.At <= 0 {
		return errors.New("the confirmation carries no time from the link's page")
	}
	if subject == user {
		return errors.New("a user does not verify themselves")
	}
	if err := linkNames(*conf, subject); err != nil {
		return err
	}
	h := conf.Hash()
	return cachedVerify(h, user, func() error { return conf.Assertion.VerifyIn(user, h, slotAccepts) })
}

// verificationRef is how a forgetting names a verification it undoes.
func verificationRef(conf *LinkConfirm) string { return HashString(conf.Hash()) }

// verifiedCache remembers which assertions verified, by the record's hash, its user and the
// assertion, since a room's guest list and the user's lists are read again and again and an
// assertion's answer never changes.
var verifiedCache struct {
	mu sync.Mutex
	m  map[string]bool
}

func cachedVerify(h [32]byte, user string, verify func() error) error {
	key := HashString(h) + " " + user
	verifiedCache.mu.Lock()
	ok, seen := verifiedCache.m[key]
	verifiedCache.mu.Unlock()
	if seen {
		if ok {
			return nil
		}
		return errors.New("the passkey's signature does not verify")
	}
	err := verify()
	verifiedCache.mu.Lock()
	if verifiedCache.m == nil || len(verifiedCache.m) > 20000 {
		verifiedCache.m = map[string]bool{}
	}
	// The key names the record and the user but not the assertion, so only a verified assertion is
	// remembered: a bad assertion over a record must not hide a good one over the same record.
	if err == nil {
		verifiedCache.m[key] = true
	}
	verifiedCache.mu.Unlock()
	if err != nil {
		return fmt.Errorf("the passkey's signature does not verify: %w", err)
	}
	return nil
}

// changeApproval is the act approval the passkey signs for c, with the names the page shows.
func changeApproval(c memberChange, roomName, subjectName string, asked bool) ActApproval {
	return ActApproval{Scheme: actApprovalScheme, Act: actFor(c.Kind), User: c.User, Room: c.Room, Subject: c.Subject,
		Challenge: c.ref(), RoomName: roomName, SubjectName: subjectName, Unasked: !asked, At: time.Now().Unix()}.withShown()
}

// bare is p as an event or a list value carries it: without the names the user's page showed beside
// the approval, which are the user's own names for the room and the colleague.
func (p memberProof) bare() memberProof {
	if p.Act != nil {
		a := *p.Act
		a.RoomName, a.SubjectName, a.Host, a.Unasked, a.FromPage, a.Salt = "", "", "", false, false, ""
		p.Act = &a
	}
	return p
}
