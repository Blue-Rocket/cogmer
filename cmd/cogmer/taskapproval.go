package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// --- a cloud task's approval and the approving browser's sign-in, with one assertion ---
//
// The tap that approves a cloud task on its page also signs in the browser that approves it, so the
// first browser of each task taps once (D-460, one passkey tap approves a cloud task and signs in the
// browser that approves it). The passkey signs an approval record, which names by hash the task's
// certificate and a sign-in of the browser, as a first run's record names its records (D-397, a first
// run's records are signed by one passkey assertion over a record that names each of their hashes).
// The certificate keeps its own encoding, and receivers of the task's chain read the approval record
// beside the assertion to check it. The sign-in names no user, since the page does not know the
// user's key before the passkey answers (D-386, a cloud task is certified by one passkey assertion
// that also approves it for its first room): the user is the key the assertion verifies under. Only
// the task's daemon reads the sign-in, so it never travels in the task's chain, and the browser's key
// is not shown to the machines that receive the chain.
//
// A user with no passkey yet signs the approval record with the first run's records: the first-run
// record names the approval record's hash in the task's field, and the assertion carries both.
//
// Each format is a passkey's record under its own scheme and tag. A later format takes a new number,
// and these are never edited, since receivers hold chains that carry the approval record.

const (
	// taskApprovalScheme is the approval record's scheme, under the tag peer-room/task-approval/v17.
	taskApprovalScheme = 17
	// cloudSignInScheme is the scheme of the sign-in an approval record names, under the tag
	// peer-room/cloud-sign-in/v18.
	cloudSignInScheme = 18
	// approvalChallengeSize is the size of the challenge a waiting task keeps for the sign-in.
	approvalChallengeSize = 32
	// approvalChallengeFile holds that challenge in the state directory, in a file of its own, so that
	// no write of what else the task keeps, which reads and writes taskFile whole, puts back a
	// challenge an approval spent.
	approvalChallengeFile = "approval-challenge"
)

// TaskApproval names, by hash, a cloud task's certificate and the sign-in of the browser that
// approves it, which one assertion signs together.
type TaskApproval struct {
	Scheme int    `json:"scheme"`
	Task   string `json:"task"`
	SignIn string `json:"signIn"`
}

func (r TaskApproval) signingBytes() ([]byte, error) {
	if r.Scheme != taskApprovalScheme {
		return nil, unknownScheme("cloud session's approval record", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/task-approval/v17")
	b.num(taskApprovalScheme)
	for _, f := range []struct{ name, value string }{{"session's certificate", r.Task}, {"sign-in", r.SignIn}} {
		raw, err := b64Strict.DecodeString(f.value)
		if err != nil || len(raw) != 32 {
			return nil, fmt.Errorf("the approval record's %s is not a 32-byte hash", f.name)
		}
		b.str(string(raw))
	}
	return b, nil
}

// Hash is the challenge the passkey signs, or the hash a first-run record names in the task's field.
func (r TaskApproval) Hash() [32]byte { return recordHash(r.signingBytes()) }

// signedOver is the approval record's hash once it names hash, a task's certificate, in the task's
// field: every other kind of record is refused, so that the one tap signs nothing but the task's
// certificate and the sign-in the page showed.
func (r TaskApproval) signedOver(hash [32]byte, slot firstRunSlot) ([32]byte, error) {
	if slot != slotTask {
		return [32]byte{}, errors.New("an approval's assertion signs no record of this kind")
	}
	if _, err := r.signingBytes(); err != nil {
		return [32]byte{}, err
	}
	if r.Task != HashString(hash) {
		return [32]byte{}, errors.New("the approval record the passkey signed does not name this session's certificate")
	}
	return r.Hash(), nil
}

// CloudSignIn is a browser's sign-in to a cloud task's page, which an approval record names: the
// task's key, the page's address, the key the browser keeps for the page, and the challenge the task
// gave. It names no user, and counts only through an approval record whose assertion verifies under
// the user's key.
type CloudSignIn struct {
	Scheme    int    `json:"scheme"`
	Session   string `json:"session"`
	Page      string `json:"page"`
	PageKey   string `json:"pageKey"`
	Challenge string `json:"challenge"`
}

func (r CloudSignIn) signingBytes() ([]byte, error) {
	if r.Scheme != cloudSignInScheme {
		return nil, unknownScheme("cloud session page's sign-in", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/cloud-sign-in/v18")
	b.num(cloudSignInScheme)
	b.str(r.Session)
	b.str(r.Page)
	b.str(r.PageKey)
	b.str(r.Challenge)
	return b, nil
}

// Hash is what an approval record names in its sign-in's field.
func (r CloudSignIn) Hash() [32]byte { return recordHash(r.signingBytes()) }

// approvalChallenges serializes the reading and spending of the challenge a waiting task keeps.
var approvalChallenges sync.Mutex

func (d *Daemon) approvalChallengePath() string {
	return filepath.Join(d.homeDirectory(), approvalChallengeFile)
}

// heldApprovalChallenge is the challenge this task keeps, or "" for none, under approvalChallenges.
func (d *Daemon) heldApprovalChallenge() string {
	raw, err := os.ReadFile(d.approvalChallengePath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// approvalChallenge is the challenge this task keeps for the sign-in an approval carries, made the
// first time a page asks and kept across a wake until an approval spends it, so that a user who
// leaves the page to make an identity returns to a challenge the task still holds.
func (d *Daemon) approvalChallenge() (string, error) {
	approvalChallenges.Lock()
	defer approvalChallenges.Unlock()
	if held := d.heldApprovalChallenge(); held != "" {
		return held, nil
	}
	raw := make([]byte, approvalChallengeSize)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	c := b64Strict.EncodeToString(raw)
	if err := ensureDir(d.homeDirectory()); err != nil {
		return "", err
	}
	tmp := d.approvalChallengePath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(c), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, d.approvalChallengePath()); err != nil {
		return "", err
	}
	return c, nil
}

// approvalChallengeHeld reports whether c is the challenge this task keeps, and spends nothing.
func (d *Daemon) approvalChallengeHeld(c string) bool {
	approvalChallenges.Lock()
	defer approvalChallenges.Unlock()
	held := d.heldApprovalChallenge()
	return held != "" && c == held
}

// spendApprovalChallenge reports whether c is the challenge this task keeps, and spends it, so that
// each is used once.
func (d *Daemon) spendApprovalChallenge(c string) bool {
	approvalChallenges.Lock()
	defer approvalChallenges.Unlock()
	held := d.heldApprovalChallenge()
	if held == "" || c != held {
		return false
	}
	return os.Remove(d.approvalChallengePath()) == nil
}

// checkApprovalSignIn checks the sign-in an approval names, for the connection whose handshake hash
// is hash, before the approval is taken: the approval record names this sign-in's hash, the sign-in
// is for this task's key and this domain's cloud page, the browser's key signs the connection's
// handshake, and the challenge is the one this task keeps. The passkey's assertion is checked with the
// task's certificate, and the challenge is spent only once both are taken.
func (d *Daemon) checkApprovalSignIn(rec CloudTask, in *CloudSignIn, proof string, hash [32]byte) error {
	a := rec.Assertion
	if a == nil || a.Approval == nil {
		return errors.New("a sign-in comes only with an approval record that names it")
	}
	if in == nil {
		return errors.New("the approval names a sign-in the page did not send")
	}
	if _, err := in.signingBytes(); err != nil {
		return err
	}
	if a.Approval.SignIn != HashString(in.Hash()) {
		return errors.New("the approval record does not name this sign-in")
	}
	d.mu.Lock()
	self := d.id.PeerID
	d.mu.Unlock()
	if in.Session != self {
		return errors.New("the sign-in is for another session")
	}
	if in.Page != cloudPageAddress(d.domain()) {
		return errors.New("the sign-in names a page other than this session's page")
	}
	pageKey, err := parsePageKey(in.PageKey)
	if err != nil {
		return err
	}
	if err := verifyPageProof(pageKey, hash, proof); err != nil {
		return err
	}
	if !d.approvalChallengeHeld(in.Challenge) {
		return errors.New("this session is not waiting for that sign-in; open the link again")
	}
	return nil
}
