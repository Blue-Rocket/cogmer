package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// --- a cloud task with no cloud value: its key certified by the user's passkey ---
//
// A cloud session that holds no cloud value is a task. Its daemon signs with its own key, which
// the user's passkey certifies on the page the task's link opens, by a record that also approves
// the task for the room the command that printed the link creates or joins, so that one tap of the
// passkey makes the task speak for the user in that room (D-386, a cloud task with no cloud value
// is certified by one passkey assertion that also approves it for its first room). The user's
// machines renew the certificate whenever the task fetches the user's lists from one of them
// (D-387, the user's machines renew a cloud task's certificate for three days at a time, and a task
// none renews pauses its sharing).

const (
	// cloudTaskScheme is the task record's scheme among the records a passkey signs, which carry
	// their scheme inside what is signed (D-330, a record the passkey signs is a WebAuthn assertion
	// over the hash of its fields, its scheme among them).
	cloudTaskScheme = 8
	// taskRenewalScheme is the scheme of a renewal a shared key signs. A later format takes a new
	// number, and this one is never edited, since receivers hold chains that carry it.
	taskRenewalScheme = 1
	// KindTask is the kind a verified chain gives a task's key. No machine certificate carries it,
	// since no shared key certifies a task's key without the passkey's record.
	KindTask = "task"
	// taskCertTTL is how long the passkey's record and each renewal certify a task's key for.
	taskCertTTL = 72 * time.Hour
	// taskRenewWhen is how far ahead of now a task's certificate has to run for a machine to give
	// it no renewal, so that a machine renews a task about every two hours.
	taskRenewWhen = taskCertTTL - 2*time.Hour
	// taskRenewSpan is how long after the passkey's record runs out a renewal may run to, so that
	// a key copied out of a task stops speaking for the user within that time without anybody
	// removing it.
	taskRenewSpan = 30 * 24 * time.Hour
	// taskNonceSize is the size of the nonce a task names a room it founds by.
	taskNonceSize = 16
)

// CloudTask is the user's passkey's word that the task's key speaks for them until Expires, and
// takes part in one room: the room Room names, or the room the task founds with the nonce Founds,
// whose identifier every receiver computes from the user and the nonce as the room's founding event
// does. The record names no user, since a page that has not signed for this browser before does not
// know the user's key before the passkey answers, and the assertion verifies under one key only.
type CloudTask struct {
	Scheme    int        `json:"scheme"`
	Session   string     `json:"session"`
	Expires   string     `json:"expires"`
	Room      string     `json:"room,omitempty"`
	Founds    string     `json:"founds,omitempty"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

func (t CloudTask) signingBytes() ([]byte, error) {
	if t.Scheme != cloudTaskScheme {
		return nil, unknownScheme("cloud task's certificate", t.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/cloud-task/v8")
	b.num(cloudTaskScheme)
	b.str(t.Session)
	b.str(t.Expires)
	b.str(t.Room)
	b.str(t.Founds)
	return b, nil
}

func (t CloudTask) Hash() [32]byte { return recordHash(t.signingBytes()) }

// checkShape refuses a record whose key, expiry or room is not one a record can carry.
func (t CloudTask) checkShape() error {
	if _, err := PublicFromPeerID(t.Session); err != nil {
		return fmt.Errorf("task key: %w", err)
	}
	if _, err := time.Parse(time.RFC3339, t.Expires); err != nil {
		return errors.New("the task's certificate carries an expiry that does not parse")
	}
	if t.Room != "" && t.Founds != "" {
		return errors.New("the task's certificate names a room and a room it founds")
	}
	if len(t.Room) > maxJoinRoom || strings.IndexFunc(t.Room, unicode.IsControl) >= 0 {
		return fmt.Errorf("the room is longer than %d bytes or holds a control character", maxJoinRoom)
	}
	if t.Founds != "" {
		raw, err := base64.RawURLEncoding.DecodeString(t.Founds)
		if err != nil || len(raw) != taskNonceSize {
			return errors.New("the room the task founds is named by a nonce that does not decode")
		}
	}
	return nil
}

// VerifyFor checks that the record is user's passkey's word on the task key session.
func (t CloudTask) VerifyFor(user, session string) error {
	if t.Session != session {
		return errors.New("the task's certificate is for another key")
	}
	if err := t.checkShape(); err != nil {
		return err
	}
	if t.Assertion == nil {
		return errors.New("the task's certificate carries no signature of the user's passkey")
	}
	if err := t.Assertion.VerifyIn(user, t.Hash(), slotTask); err != nil {
		return fmt.Errorf("the user's passkey: %w", err)
	}
	return nil
}

// RoomFor is the identifier of the room the record approves the task for, as user's.
func (t CloudTask) RoomFor(user string) string {
	if t.Founds != "" {
		raw, err := base64.RawURLEncoding.DecodeString(t.Founds)
		if err != nil {
			return ""
		}
		return RoomIDFor(user, raw)
	}
	return t.Room
}

// TaskRenewal is a shared key's word that a task's key, which the passkey certified, speaks for
// the user until Expires.
type TaskRenewal struct {
	Scheme        int    `json:"scheme"`
	User          string `json:"user"`
	SharedVersion uint64 `json:"sharedVersion"`
	Session       string `json:"session"`
	Expires       string `json:"expires"`
	Signature     string `json:"signature"`
}

// RenewTask is the renewal of the task key session until expires, signed by the shared key of
// version.
func RenewTask(shared ed25519.PrivateKey, user string, version uint64, session string, expires time.Time) TaskRenewal {
	r := TaskRenewal{Scheme: taskRenewalScheme, User: user, SharedVersion: version, Session: session,
		Expires: expires.UTC().Format(time.RFC3339)}
	msg, _ := r.signingBytes()
	r.Signature = signID(shared, msg)
	return r
}

func (r TaskRenewal) signingBytes() ([]byte, error) {
	if r.Scheme != taskRenewalScheme {
		return nil, unknownScheme("cloud task's renewal", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/task-renewal/v1")
	b.num(taskRenewalScheme)
	b.str(r.User)
	b.num(r.SharedVersion)
	b.str(r.Session)
	b.str(r.Expires)
	return b, nil
}

// verifyTask is Chain.Verify for a task's chain: the passkey's record certifies signer, a renewal
// the chain's shared key signed extends it, and the join records name signer.
func (c Chain) verifyTask(user, signer string) (ChainLink, error) {
	t := c.Task
	if c.TaskUser != user {
		return ChainLink{}, errors.New("a task's chain is for another user")
	}
	if c.Machine != (MachineCert{}) || c.Session != nil || c.Hosting != nil || c.Custody != nil ||
		len(c.Handovers)+len(c.EarlierJoins) > 0 {
		return ChainLink{}, errors.New("a task's chain carries a record only a machine or a cloud key's session carries")
	}
	if err := t.VerifyFor(user, signer); err != nil {
		return ChainLink{}, err
	}
	link := ChainLink{User: user, Kind: KindTask, Machine: signer, Name: "cloud task", Signer: signer,
		Expires: t.Expires, TaskExpires: t.Expires}
	if r := c.Renewal; r != nil {
		s := c.Shared
		if s.User != user {
			return ChainLink{}, errors.New("a task's renewal comes with a shared-key certificate of another user")
		}
		if err := s.Verify(); err != nil {
			return ChainLink{}, fmt.Errorf("shared-key certificate: %w", err)
		}
		msg, err := r.signingBytes()
		if err != nil {
			return ChainLink{}, err
		}
		if r.User != user || r.Session != signer || r.SharedVersion != s.Version {
			return ChainLink{}, errors.New("a task's renewal names another user, key or shared version than its chain")
		}
		sharedPub, _ := PublicFromPeerID(s.SharedKey)
		if err := checkID(sharedPub, msg, r.Signature, "the shared key"); err != nil {
			return ChainLink{}, fmt.Errorf("a task's renewal: %w", err)
		}
		until, err1 := time.Parse(time.RFC3339, r.Expires)
		first, err2 := time.Parse(time.RFC3339, t.Expires)
		if err1 != nil || err2 != nil {
			return ChainLink{}, errors.New("a task's renewal carries an expiry that does not parse")
		}
		if until.After(first.Add(taskRenewSpan)) {
			return ChainLink{}, errors.New("a task's renewal runs past the time a renewal may run to after the passkey's certificate")
		}
		if until.After(first) {
			link.Expires = r.Expires
		}
		link.SharedVersion = s.Version
	} else if c.Shared != (SharedKeyCert{}) {
		return ChainLink{}, errors.New("a task's chain carries a shared-key certificate with no renewal")
	}
	if c.Stamp != nil {
		if err := c.Stamp.VerifyFor(user); err != nil {
			return ChainLink{}, fmt.Errorf("stamp: %w", err)
		}
		link.Stamped = true
	}
	if link.Signer != signer {
		return ChainLink{}, fmt.Errorf("chain ends at %.24s, not at the key that signed", link.Signer)
	}
	for _, j := range c.Joins {
		if err := j.VerifyFor(user, signer); err != nil {
			return ChainLink{}, fmt.Errorf("join record: %w", err)
		}
	}
	return link, nil
}

// taskJoined reports whether a task's chain approves it for room.
func (c *Chain) taskJoined(user, room string) bool {
	if c != nil && c.Grant != nil {
		return c.Grant.names(room)
	}
	return c != nil && c.Task != nil && c.Task.RoomFor(user) == room
}

// CountsTask reports whether the event with this sequence in room, signed by the task key signer,
// counts: every one does until a removal of the key, and after it those up to its cutoff in room.
func (s *UserState) CountsTask(signer, room string, sequence int64) bool {
	for _, r := range s.Removals {
		if r.Machine != signer {
			continue
		}
		for _, c := range r.Cutoffs {
			if c.Room == room && sequence <= c.Sequence {
				return true
			}
		}
		return false
	}
	return true
}

// --- the task's daemon ---

// taskFile keeps what a task needs across a wake: the user's machines the page named and the
// command the user's approval completes.
const taskFile = "task.json"

// taskIntent is the command whose approval the task asked for, which the daemon completes once
// the passkey has certified the task: a room created or joined, and the session bound to it.
type taskIntent struct {
	Op      string   `json:"op"`
	Args    []string `json:"args,omitempty"`
	Session string   `json:"session,omitempty"`
	Host    string   `json:"host,omitempty"`
	// Founds is the nonce of the room a create founds, and Room the identifier of a room joined
	// from an invitation, either of which the passkey's record names.
	Founds string `json:"founds,omitempty"`
	Room   string `json:"room,omitempty"`
	// RoomName is the room's name as the command gave it, which the page shows.
	RoomName string `json:"roomName,omitempty"`
	// Approved is the identifier of the room a join by name was approved for, which the page found
	// on one of the user's machines before the tap and the passkey's record names (D-403, a task's
	// page that joins a room by its name reads the room's identifier from one of the user's machines
	// before the tap).
	Approved string `json:"approved,omitempty"`
	Done     string `json:"done,omitempty"`
	Failed   string `json:"failed,omitempty"`
}

type taskState struct {
	Machines []cloudMachine `json:"machines,omitempty"`
	Intent   *taskIntent    `json:"intent,omitempty"`
}

func (d *Daemon) taskPath() string { return filepath.Join(d.homeDirectory(), taskFile) }

func (d *Daemon) loadTask() taskState {
	var st taskState
	if raw, err := os.ReadFile(d.taskPath()); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	return st
}

func (d *Daemon) saveTask(st taskState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := d.taskPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.taskPath())
}

// isTask reports whether this daemon is a cloud task's, certified or waiting to be.
func (d *Daemon) isTask() bool { return d.cloud != nil && d.cloud.task }

// startTask makes this daemon a cloud task's: in a cloud container, with no cloud value, and
// speaking for no user or for one through a task's chain. Its own key is the task's key, so the
// link its commands print stays the same after every wake.
func (d *Daemon) startTask() {
	if d.id.HasUser() && !d.id.Chain.IsTask() {
		return
	}
	d.cloudEnv = true
	setup := &cloudSetup{user: d.id.User, displayName: d.id.UserDisplayName}
	if d.id.HasUser() {
		setup.stamp = d.id.Chain.Stamp
		setup.machines = d.loadTask().Machines
	}
	d.cloud = &cloudSession{task: true, setup: setup, listsEvery: cloudListsEvery, retry: cloudListsRetry}
	if d.id.HasUser() {
		log.Printf("cloud: this task speaks for %s with a key its passkey certified, until %s", PeerName(d.id.User), d.taskExpires())
	} else {
		log.Printf("cloud: this task holds no cloud value, so it waits for its user to approve it with their passkey on the link a command prints")
	}
}

// taskExpires is when the task's certificate runs out, renewal included, or "" for none.
func (d *Daemon) taskExpires() string {
	id := d.id
	if !id.HasUser() || !id.Chain.IsTask() {
		return ""
	}
	link, err := id.Chain.Verify(id.User, id.PeerID)
	if err != nil {
		return ""
	}
	return link.Expires
}

// taskPaused reports whether the task's certificate has run out with no renewal, so that no
// machine connects to it or answers it and its turns wait in its own store.
func (d *Daemon) taskPaused(now time.Time) bool {
	exp, err := time.Parse(time.RFC3339, d.taskExpires())
	return err == nil && !now.Before(exp)
}

// --- the page's side ---

// taskAsk is what the task's page is told: whether the task speaks for a user and until when, and,
// while it waits for the passkey or has run out, the record for the passkey to sign.
type taskAsk struct {
	User       string     `json:"user,omitempty"`
	Expires    string     `json:"expires,omitempty"`
	Paused     bool       `json:"paused,omitempty"`
	Record     *CloudTask `json:"record,omitempty"`
	Op         string     `json:"op,omitempty"`
	RoomName   string     `json:"roomName,omitempty"`
	Done       string     `json:"done,omitempty"`
	Failed     string     `json:"failed,omitempty"`
	Credential string     `json:"credential,omitempty"`
}

// handleTaskAsk answers the page with the record it asks the passkey to sign: the task's key, an
// expiry three days from now, and the room the command named. A task that speaks for its user and
// has not run out asks for nothing.
func (d *Daemon) handleTaskAsk(w http.ResponseWriter, r *http.Request) {
	d.answerTaskAsk(w, true)
}

// answerTaskAsk is handleTaskAsk for a page told everything when full holds. Otherwise the page is
// told no command's outcome, and a task that speaks for its user and has not run out names only its
// user and the passkey's credential, which the sign-in's challenge names to any connection, so that
// a user's page can say the task speaks for someone else; a connection that holds only the link's
// token reads nothing of the task's rooms (D-422, a cloud session's page reads nothing until the
// user's passkey signs in that browser).
func (d *Daemon) answerTaskAsk(w http.ResponseWriter, full bool) {
	if !d.isTask() {
		http.Error(w, "this session is not a cloud task waiting for its user's passkey", http.StatusNotFound)
		return
	}
	d.mu.Lock()
	id := d.id
	ask := taskAsk{User: id.User, Expires: d.taskExpires(), Credential: id.Passkey}
	ask.Paused = id.HasUser() && d.taskPaused(time.Now())
	d.mu.Unlock()
	st := d.loadTask()
	if in := st.Intent; in != nil {
		ask.Op, ask.RoomName, ask.Done, ask.Failed = in.Op, in.RoomName, in.Done, in.Failed
	}
	if !id.HasUser() || ask.Paused {
		rec := CloudTask{Scheme: cloudTaskScheme, Session: id.PeerID,
			Expires: time.Now().Add(taskCertTTL).UTC().Format(time.RFC3339)}
		if in := st.Intent; in != nil && !id.HasUser() {
			rec.Room, rec.Founds = in.Room, in.Founds
		}
		ask.Record = &rec
	}
	if !full {
		ask.Done, ask.Failed = "", ""
		if ask.Record == nil {
			ask = taskAsk{User: ask.User, Credential: ask.Credential}
		}
	}
	writeJSON(w, ask)
}

// taskSigned is what the page sends: the record the passkey signed, the credential that answered,
// the user this browser last signed as, if it knows, and the user's machines it knows of.
type taskSigned struct {
	Record     CloudTask `json:"record"`
	Credential string    `json:"credential"`
	User       string    `json:"user,omitempty"`
	Machines   []string  `json:"machines,omitempty"`
}

// handleTaskSigned takes the record the page's passkey signed, the one write besides a join record
// that the page's port takes, and makes the task speak for the user whose passkey signed it.
func (d *Daemon) handleTaskSigned(w http.ResponseWriter, r *http.Request) {
	var s taskSigned
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&s); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	user, err := d.takeTaskRecord(s, time.Now())
	if err != nil {
		http.Error(w, "the task did not take the record: "+err.Error(), http.StatusBadRequest)
		return
	}
	d.notify()
	writeJSON(w, map[string]string{"user": user})
}

// taskLookup finds the chains the user's domain keeps under a passkey's credential, which a test
// replaces.
var taskLookup = func(d *Daemon, credential string) ([]filedChain, error) {
	return newHTTPDirectory(chainsURL(d.domain())).Lookup(credential)
}

// takeTaskRecord makes the task speak for the user whose passkey signed s, once that record
// verifies for this task's key and is the first, or a later one of the same user's. The user is the
// one the page names or one of those the user's domain keeps a chain of under the credential, whose
// key the assertion verifies under. It returns the user.
func (d *Daemon) takeTaskRecord(s taskSigned, now time.Time) (string, error) {
	if !d.isTask() {
		return "", errors.New("only a cloud task with no cloud value takes a passkey's certificate")
	}
	rec := s.Record
	d.mu.Lock()
	id := d.id
	d.mu.Unlock()
	st := d.loadTask()
	byName := false
	if !id.HasUser() {
		want := CloudTask{}
		if st.Intent != nil {
			want.Room, want.Founds = st.Intent.Room, st.Intent.Founds
		}
		// A join by a room's name names no room in what the task asks, and the page names the one it
		// found on one of the user's machines, which the user saw before the tap (D-403).
		byName = st.Intent != nil && st.Intent.Op == "join" && want.Room == "" && rec.Founds == "" && rec.Room != ""
		if byName && (len(rec.Room) > maxJoinRoom || strings.IndexFunc(rec.Room, unicode.IsControl) >= 0) {
			return "", errors.New("the record names no room identifier")
		}
		if !byName && (rec.Room != want.Room || rec.Founds != want.Founds) {
			return "", errors.New("the record names another room than the one this task asked for")
		}
	} else if rec.Room != "" || rec.Founds != "" {
		return "", errors.New("a task that speaks for its user takes a new certificate that names no room")
	}
	if exp, err := time.Parse(time.RFC3339, rec.Expires); err != nil || exp.After(now.Add(taskCertTTL+time.Hour)) || !exp.After(now) {
		return "", errors.New("the record's expiry is not within three days from now")
	}
	candidates := []string{}
	if id.HasUser() {
		candidates = append(candidates, id.User)
	} else if s.User != "" {
		candidates = append(candidates, s.User)
	}
	var filed []filedChain
	if s.Credential != "" {
		filed, _ = taskLookup(d, s.Credential)
	}
	if !id.HasUser() {
		for _, f := range filed {
			candidates = append(candidates, f.User)
		}
	}
	user := ""
	for _, c := range candidates {
		if !IsP256ID(c) {
			continue
		}
		if _, dom, err := splitUserID(c); err != nil || dom != d.domain() {
			continue
		}
		if rec.VerifyFor(c, id.PeerID) == nil {
			user = c
			break
		}
	}
	if user == "" {
		if id.HasUser() {
			return "", errors.New("the record is not signed by the passkey of the user this task speaks for")
		}
		return "", errors.New("no user of this domain whose passkey signed the record is known; the page names none, and the domain's copy of chains holds none under the passkey")
	}
	chain := Chain{Task: &rec, TaskUser: user}
	if id.HasUser() {
		chain.Stamp, chain.Joins = id.Chain.Stamp, id.Chain.Joins
	}
	var machines []cloudMachine
	for _, f := range filed {
		if f.User != user {
			continue
		}
		if chain.Stamp == nil && f.Stamp != nil && f.Stamp.VerifyFor(user) == nil {
			chain.Stamp = f.Stamp
		}
		for _, h := range f.Hosting {
			if hl, err := h.Verify(user, h.Machine.Machine); err == nil {
				_ = d.members.StoreHosting(user, h)
				machines = append(machines, d.taskMachine(h.Machine.Machine, hl.Domain))
			}
		}
		// Every machine of the user files its own certificate with the copy, so a task approved from
		// a browser that never signed for the user's computer reaches it (D-402).
		for _, m := range f.machineKeys() {
			machines = append(machines, d.taskMachine(m, ""))
		}
	}
	for _, m := range s.Machines {
		if _, err := PublicFromPeerID(m); err == nil {
			machines = append(machines, d.taskMachine(m, ""))
		}
	}
	if _, err := chain.Verify(user, id.PeerID); err != nil {
		return "", fmt.Errorf("the task's chain does not verify: %w", err)
	}
	d.mu.Lock()
	next := *d.id
	next.User, next.Chain = user, &chain
	if s.Credential != "" {
		next.Passkey = s.Credential
	}
	if next.MachineID == "" {
		next.MachineID = "cloud task"
	}
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		d.mu.Unlock()
		return "", err
	}
	if err := d.members.StoreChain(chain); err != nil {
		log.Printf("cloud: the task's chain was not kept: %v", err)
	}
	d.id = &next
	d.tls.reset()
	c := d.cloud
	c.mu.Lock()
	c.setup.user, c.setup.stamp = user, chain.Stamp
	c.paused, c.pauseTold = false, nil
	c.mu.Unlock()
	d.mu.Unlock()

	known := map[string]bool{}
	for _, m := range st.Machines {
		known[m.Machine] = true
	}
	for _, m := range machines {
		if !known[m.Machine] {
			known[m.Machine] = true
			st.Machines = append(st.Machines, m)
		}
	}
	c.mu.Lock()
	c.setup.machines = st.Machines
	c.nextFetch = time.Time{}
	c.mu.Unlock()
	if byName {
		st.Intent.Approved = rec.Room
	}
	for _, m := range st.Machines {
		_ = d.members.SetMachineEndpoint(m.Machine, user, m.Endpoint)
	}
	if err := d.saveTask(st); err != nil {
		log.Printf("cloud: what the task needs across a wake was not kept: %v", err)
	}
	log.Printf("cloud: this task speaks for %s with a key its passkey certified until %s", PeerName(user), rec.Expires)
	d.ensureCloudLoop()
	go d.completeIntent()
	return user, nil
}

// taskMachine is one of the user's machines at the relay of the user's domain, where every machine
// of a passkey user registers (D-342, a machine is reached through its domain's relay or at a hosted machine's certified public name).
func (d *Daemon) taskMachine(key, name string) cloudMachine {
	pub, _ := PublicFromPeerID(key)
	return cloudMachine{Machine: key, Name: name, Endpoint: relayEndpoint(pub, d.domain())}
}

// runTaskCommand runs a command of this program for the session the intent names, as the user's
// command would have run it, and gives what it printed. A test replaces it.
var runTaskCommand = func(in taskIntent, env []string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(exe, append([]string{in.Op}, in.Args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// completeIntent runs the command the user's approval completes, once: a create founds the room
// the passkey's record names and binds the session to it, and a join joins it. A join by a room's
// name waits for the user's lists, since only they name the room.
func (d *Daemon) completeIntent() {
	st := d.loadTask()
	in := st.Intent
	if in == nil || in.Done != "" || in.Failed != "" || in.Op == "start" {
		return
	}
	if in.Op == "join" && in.Room == "" {
		// A join by name, approved for a room or not, joins from the user's room list.
		deadline := time.Now().Add(3 * time.Minute)
		for !d.cloudListsArrived() {
			if time.Now().After(deadline) {
				in.Failed = "none of your machines answered with your rooms, so run the join again once one is awake"
				_ = d.saveTask(st)
				return
			}
			time.Sleep(2 * time.Second)
		}
	}
	env := []string{"COGMER_HOST=" + firstNonEmpty(in.Host, "claude")}
	if h, ok := hostByName(in.Host); ok && h.SessionEnv() != "" && in.Session != "" {
		env = append(env, h.SessionEnv()+"="+in.Session)
	}
	if in.Founds != "" {
		env = append(env, taskNonceVar+"="+in.Founds)
	}
	if in.Approved != "" {
		env = append(env, taskRoomVar+"="+in.Approved)
	}
	out, err := runTaskCommand(*in, env)
	st = d.loadTask()
	if st.Intent == nil {
		return
	}
	if err != nil {
		st.Intent.Failed = strings.TrimSpace(out)
		log.Printf("cloud: the %s the user approved did not complete: %v: %s", in.Op, err, strings.TrimSpace(out))
	} else {
		st.Intent.Done = strings.TrimSpace(out)
		log.Printf("cloud: the %s the user approved completed", in.Op)
	}
	_ = d.saveTask(st)
	d.notify()
}

// cloudListsArrived reports whether a machine of the user has answered with the lists.
func (d *Daemon) cloudListsArrived() bool {
	c := d.cloud
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.answered
}

// taskRoomVar carries the identifier of the room a join by name was approved for to the command the
// daemon runs, which joins the room of that name only when it is that room (D-403).
const taskRoomVar = "COGMER_TASK_ROOM"

// taskNonceVar carries the nonce of the room a task's approved create founds to the command the
// daemon runs, so that the room is the one the passkey's record names.
const taskNonceVar = "COGMER_TASK_FOUNDS"

// --- the command's side ---

// taskIntentRequest is what a command sends the task's daemon: the command, and its session.
type taskIntentRequest struct {
	Intent taskIntent `json:"intent"`
}

type taskIntentResponse struct {
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
	// Token is the user's token's name, when one of the user's machines certified the task with it
	// and the command runs with nobody there to approve it (D-399).
	Token string `json:"token,omitempty"`
	// Waking is set when the user's machines are still being presented the token, such as a hosted
	// machine that is starting, when the command can wait no longer.
	Waking bool `json:"waking,omitempty"`
}

// tokenIntentWait is how long a command's request waits for the user's machines to certify the task
// with its token, inside the command's own wait of taskAskWait.
var tokenIntentWait = 10 * time.Second

// handleTaskIntent keeps the command a task with no user asks its user to approve, and answers
// with the link to the task's page. A create is given the nonce of the room it will found, which
// the passkey's record names.
func (d *Daemon) handleTaskIntent(w http.ResponseWriter, r *http.Request) {
	var req taskIntentRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !d.isTask() || d.id.HasUser() {
		writeJSON(w, taskIntentResponse{Error: "this session is not a cloud task waiting for its user's approval"})
		return
	}
	in := req.Intent
	in.Done, in.Failed, in.Founds = "", "", ""
	if in.Op == "create" {
		nonce := make([]byte, taskNonceSize)
		if _, err := rand.Read(nonce); err != nil {
			writeJSON(w, taskIntentResponse{Error: err.Error()})
			return
		}
		in.Founds, in.Room = base64.RawURLEncoding.EncodeToString(nonce), ""
	}
	if in.Room != "" && (len(in.Room) > maxJoinRoom || strings.IndexFunc(in.Room, unicode.IsControl) >= 0) {
		in.Room = ""
	}
	st := d.loadTask()
	st.Intent = &in
	if err := d.saveTask(st); err != nil {
		writeJSON(w, taskIntentResponse{Error: err.Error()})
		return
	}
	// A task that holds its user's token is certified by one of the user's machines and runs the
	// command with nobody there to approve it (D-399).
	// A hosted machine that has to be woken first can take longer to answer than the command waits,
	// and the task then goes on presenting the token after the command has ended.
	if v, key := readTokenPlugins(syncedPluginsRoot()); v != nil && in.Op != "create" {
		done := make(chan error, 1)
		go func() {
			_, err := d.takeToken(v, key, time.Now())
			if err != nil {
				log.Printf("cloud: %v", err)
			}
			done <- err
		}()
		name := firstNonEmpty(v.Grant.Name, "your token")
		select {
		case err := <-done:
			if err == nil {
				writeJSON(w, taskIntentResponse{Token: name})
				return
			}
		case <-time.After(tokenIntentWait):
			writeJSON(w, taskIntentResponse{Token: name, Waking: true})
			return
		}
	}
	if d.viewKey == "" {
		writeJSON(w, taskIntentResponse{Error: "the task has not reached the relay of " + d.domain() + " yet"})
		return
	}
	writeJSON(w, taskIntentResponse{URL: cloudPageURL(d.domain(), d.viewKey, d.viewToken(), "")})
}

// taskPausedNotice tells a task's session once, at a prompt, that its sharing is paused because its
// certificate has run out and none of its user's machines has renewed it, with the link where the
// user approves it again (D-387, the user's machines renew a cloud task's certificate).
func (d *Daemon) taskPausedNotice(session string) string {
	c := d.cloud
	if c == nil || !c.task || !d.id.HasUser() || !d.taskPaused(time.Now()) || d.viewKey == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pauseTold[session] {
		return ""
	}
	if c.pauseTold == nil {
		c.pauseTold = map[string]bool{}
	}
	c.pauseTold[session] = true
	return "<cogmer-notice>\nSharing from this task is paused: the user's approval of it ran out at " + d.taskExpires() +
		", and none of the user's machines has renewed it since. Its turns are kept and are shared once one of the user's machines answers," +
		" or once the user approves the task again with their passkey at this link: " +
		cloudPageURL(d.domain(), d.viewKey, d.viewToken(), "") + " Say so to the user.\n</cogmer-notice>\n"
}

// --- a machine's side: renewing a task ---

// renewalFor is a renewal this machine gives a task of its own user whose certificate runs out
// within taskRenewWhen, certifying it for taskCertTTL from now, or for as long as a renewal may run
// after the passkey's certificate, or nil.
func (d *Daemon) renewalFor(link ChainLink, now time.Time) *TaskRenewal {
	if link.Kind != KindTask {
		return nil
	}
	exp, err := time.Parse(time.RFC3339, link.Expires)
	first, err2 := time.Parse(time.RFC3339, link.TaskExpires)
	if err != nil || err2 != nil || exp.After(now.Add(taskRenewWhen)) {
		return nil
	}
	until := now.Add(taskCertTTL)
	if last := first.Add(taskRenewSpan); until.After(last) {
		until = last
	}
	if !until.After(exp) {
		return nil
	}
	shared, version, ok, err := loadSharedKeyIn(d.homeDirectory())
	if err != nil || !ok {
		return nil
	}
	defer zero(shared)
	if version != d.id.Chain.Shared.Version {
		return nil
	}
	r := RenewTask(shared, d.id.User, version, link.Signer, until)
	return &r
}

// takeRenewal puts a renewal a machine of the user gave, with the shared-key certificate of the
// key that signed it, into the task's chain, once the chain verifies with it and it runs later than
// the one the chain holds.
func (d *Daemon) takeRenewal(r TaskRenewal, shared SharedKeyCert) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := d.id
	if !id.HasUser() || !id.Chain.IsTask() {
		return errors.New("only a task takes a renewal")
	}
	before, err := id.Chain.Verify(id.User, id.PeerID)
	if err != nil {
		return err
	}
	chain := *id.Chain
	chain.Renewal, chain.Shared = &r, shared
	after, err := chain.Verify(id.User, id.PeerID)
	if err != nil {
		return err
	}
	if after.Expires <= before.Expires {
		return nil
	}
	next := *id
	next.Chain = &chain
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return err
	}
	if err := d.members.StoreChain(chain); err != nil {
		return err
	}
	d.id = &next
	d.tls.reset()
	if c := d.cloud; c != nil {
		c.mu.Lock()
		if c.paused {
			log.Printf("cloud: a machine of yours renewed this task until %s, so its sharing goes on and its kept turns are shared", after.Expires)
		}
		c.paused, c.pauseTold = false, nil
		c.mu.Unlock()
	}
	return nil
}

// storedTask is a task's certificate as a machine keeps it, with the user it verified for.
type storedTask struct {
	User string    `json:"user"`
	Task CloudTask `json:"task"`
}

// taskKeys is each task key of user that a passkey certificate this machine keeps, or extra
// carries, verifies for (D-386, a cloud task with no cloud value is certified by one passkey
// assertion that also approves it for its first room).
func (m *Membership) taskKeys(user string, extra *Chain) map[string]bool {
	out := map[string]bool{}
	if extra != nil && extra.Task != nil && extra.TaskUser == user && extra.Task.VerifyFor(user, extra.Task.Session) == nil {
		out[extra.Task.Session] = true
	}
	if extra != nil && extra.Grant != nil && extra.Vouch != nil && extra.TaskUser == user && extra.Grant.VerifyFor(user) == nil {
		if _, err := extra.Vouch.verifyUnder(*extra.Grant, extra.Vouch.Session); err == nil {
			out[extra.Vouch.Session] = true
		}
	}
	if tokenRows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordTokenTask); err == nil {
		for tokenRows.Next() {
			var body string
			var k storedTokenTask
			if tokenRows.Scan(&body) != nil || json.Unmarshal([]byte(body), &k) != nil || k.User != user || k.Grant.VerifyFor(user) != nil {
				continue
			}
			if _, err := k.Vouch.verifyUnder(k.Grant, k.Vouch.Session); err == nil {
				out[k.Vouch.Session] = true
			}
		}
		tokenRows.Close()
	}
	rows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordCloudTask)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var body string
		var k storedTask
		if rows.Scan(&body) != nil || json.Unmarshal([]byte(body), &k) != nil || out[k.Task.Session] {
			continue
		}
		if k.User == user && k.Task.VerifyFor(user, k.Task.Session) == nil {
			out[k.Task.Session] = true
		}
	}
	return out
}
