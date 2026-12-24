package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Cloud tasks and the user's lists (D-245, a cloud session takes its user's lists only from one
// of the user's machines): the lists a task fetches from one of the user's machines under a header
// that machine signs.

// cloudPasskeys holds the passkey of each machine a cloud test made for a passkey user, so
// that the helpers below sign what the user's passkey signs.
var cloudPasskeys sync.Map

// newCloudUser makes a passkey user on m through the page and keeps its passkey.
func newCloudUser(t *testing.T, m *machine) *softPasskey {
	t.Helper()
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	cloudPasskeys.Store(m, p)
	return p
}

// twoCloudMachines is twoPasskeyMachines with its passkey kept for both machines.
func twoCloudMachines(t *testing.T) (*machine, *machine) {
	t.Helper()
	a, b, p := twoPasskeyMachines(t)
	cloudPasskeys.Store(a, p)
	cloudPasskeys.Store(b, p)
	return a, b
}

// passkeyOf is the passkey a cloud test made for m's user, or nil.
func passkeyOf(m *machine) *softPasskey {
	if p, ok := cloudPasskeys.Load(m); ok {
		return p.(*softPasskey)
	}
	return nil
}

// approvedTask is a task that a's user's passkey has approved for room, or for no room when room is
// empty, and that knows a, at its own address, as its user's one machine (D-386, a cloud task is
// certified by one passkey assertion that also approves it for its first room).
func approvedTask(t *testing.T, a *machine, room string) *machine {
	t.Helper()
	return approvedTaskFrom(t, a, room, pendingTask(t))
}

// approvedTaskFrom is approvedTask for the pending task c.
func approvedTaskFrom(t *testing.T, a *machine, room string, c *machine) *machine {
	t.Helper()
	p := passkeyOf(a)
	if p == nil {
		t.Fatal("the machine's user has no passkey a test kept")
	}
	user := a.d.id.User
	realLookup := taskLookup
	taskLookup = func(*Daemon, string) ([]filedChain, error) {
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	t.Cleanup(func() { taskLookup = realLookup })
	if room != "" {
		c.d.mu.Lock()
		st := c.d.loadTask()
		st.Intent = &taskIntent{Op: "join", Room: room, Done: "joined"}
		_ = c.d.saveTask(st)
		c.d.mu.Unlock()
	}
	rec := taskRecord(t, p, c.d.id.PeerID, time.Now().Add(taskCertTTL), room, "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "the-credential"}, time.Now()); err != nil {
		t.Fatalf("the task did not take its certificate: %v", err)
	}
	m := cloudMachine{Machine: a.d.id.PeerID, Name: a.d.id.MachineID, Endpoint: a.addr}
	c.d.cloud.mu.Lock()
	c.d.cloud.setup.machines = []cloudMachine{m}
	c.d.cloud.mu.Unlock()
	if err := c.d.members.SetMachineEndpoint(m.Machine, user, m.Endpoint); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEachSessionKeyNumbersItsOwnEventsFromOne(t *testing.T) {
	m := newMachine(t)
	if err := m.d.members.RecordRoom("room-a", "misty-canyon", false); err != nil {
		t.Fatal(err)
	}
	for want := int64(1); want <= 3; want++ {
		if got, err := m.d.members.ReserveSequence("room-a", "ed25519:first"); err != nil || got != want {
			t.Fatalf("the first key reserved %d (%v), want %d", got, err, want)
		}
	}
	if got, _ := m.d.members.ReserveSequence("room-a", "ed25519:second"); got != 1 {
		t.Errorf("a new key reserved %d, want 1, so that it leaves no gap behind it", got)
	}
	if got := m.d.members.IssuedSequenceFor("room-a", "ed25519:first"); got != 0 {
		t.Errorf("the count is still the first key's: %d", got)
	}
}

// removeTask has a's user's passkey remove the task c's key, which removes the task as a machine
// is removed (D-387, the user's machines renew a cloud task's certificate for three days at a time,
// and a task none renews pauses its sharing), and keeps the removal on a.
func removeTask(t *testing.T, a, c *machine) {
	t.Helper()
	rem, err := NewRemoval(a.d.id.User, c.d.id.PeerID, true)
	if err != nil {
		t.Fatal(err)
	}
	h := rem.Hash()
	asserted := passkeyOf(a).assert(t, h[:])
	rem.Assertion = &asserted
	raw, _ := json.Marshal(rem)
	if _, _, err := a.d.members.PutIdentityRecord(RecordRemoval, a.d.id.User, raw); err != nil {
		t.Fatal(err)
	}
}

func TestATaskTakesItsUsersListsFromAMachine(t *testing.T) {
	a, b := twoCloudMachines(t)
	carol := testUserID(t)
	if err := a.d.members.Allow(carol, "carol"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.MarkVerified(carol); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.RecordColleague(a.d.id, carol); err != nil {
		t.Fatal(err)
	}
	c := approvedTask(t, a, "")
	if c.d.members.IsVerified(carol) {
		t.Fatal("the task knows carol before it fetched anything")
	}
	// From the machine that holds the change, since the second machine learns of carol
	// only at its next exchange with the first.
	c.use(t)
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatalf("fetching the lists: %v", err)
	}
	if !c.d.members.IsVerified(carol) || c.d.members.Label(carol) != "carol" {
		t.Errorf("the task does not know carol as the user does: verified %v, label %q",
			c.d.members.IsVerified(carol), c.d.members.Label(carol))
	}
	if ep, _ := c.d.members.MachineEndpoint(b.d.id.PeerID); ep != b.addr {
		t.Errorf("the task learned %q as the address of the user's second machine, want %q", ep, b.addr)
	}
	v := c.d.cloudListsView()
	if v == nil || v.From == "" || v.Age == "" {
		t.Errorf("the view says nothing of the lists' age: %+v", v)
	}
	held := c.d.members.listsHeaderHeld(c.d.cloud.header.Machine)
	if held == 0 {
		t.Fatal("the task kept no header version")
	}

	// A header lower than one already taken from that machine is refused.
	first := *c.d.cloud.header
	if first.Machine != a.d.id.PeerID {
		t.Fatalf("the header is signed by %s", first.Machine)
	}
	older := SignListsHeader(a.d.id.private, a.d.id.User, held-1, time.Now())
	if err := c.d.takeLists(selfFetchResponse{Header: older, Chain: *a.d.id.Chain}, a.d.id.PeerID); err == nil {
		t.Error("an older header was taken")
	}
	// A task writes nothing to the user's lists, and a machine of the user takes no change from
	// one.
	if err := c.d.members.writeListChange(c.d.id, "colleague:"+carol+":label", "mallory"); err != nil {
		t.Fatal(err)
	}
	if _, changes, _ := c.d.members.IdentityRecords(c.d.id.User); func() bool {
		for _, ch := range changes {
			if ch.Signer == c.d.id.PeerID {
				return true
			}
		}
		return false
	}() {
		t.Error("the task wrote a change to the user's lists")
	}
	if err := c.d.exchangeWith(a.d.id.PeerID, a.addr); err == nil {
		t.Error("a machine exchanged the user's lists with a task")
	}
}

func TestAMachinesListsVersionRisesOnlyWhenTheListsChange(t *testing.T) {
	a, _ := twoCloudMachines(t)
	v1, err := a.d.members.listsVersion(a.d.id.User)
	if err != nil || v1 == 0 {
		t.Fatalf("version %d, %v", v1, err)
	}
	if v, _ := a.d.members.listsVersion(a.d.id.User); v != v1 {
		t.Errorf("the version rose from %d to %d with nothing changed", v1, v)
	}
	if err := a.d.members.writeListChange(a.d.id, "colleague:"+testUserID(t)+":label", "erin"); err != nil {
		t.Fatal(err)
	}
	if v, _ := a.d.members.listsVersion(a.d.id.User); v != v1+1 {
		t.Errorf("the version is %d after a change, want %d", v, v1+1)
	}
}

func TestTheFetchRouteRefusesAnotherUsersMachineAndARemovedTask(t *testing.T) {
	a, _ := twoCloudMachines(t)

	// Another user's machine, whose chain verifies, is refused.
	e := newMachine(t)
	makePasskeyUser(t, e, newSoftPasskey(t))
	if err := e.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err == nil {
		t.Error("a machine answered another user's machine with its user's lists")
	}

	c := approvedTask(t, a, "")
	target := cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}
	c.use(t)
	if err := c.d.fetchListsFrom(target); err != nil {
		t.Fatalf("the user's own task was refused: %v", err)
	}
	removeTask(t, a, c)
	if err := c.d.fetchListsFrom(target); err == nil {
		t.Error("a machine answered a task its user removed")
	}
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// The frozen header, for the reason vectors_test.go gives: a header a session already
// holds was signed over these bytes.
func TestFrozenListsHeaderStillVerifiesAndHashesAsItDid(t *testing.T) {
	k := testIDKeys(t)
	raw, err := os.ReadFile("testdata/identity_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Keys        struct{ Master, Machine string } `json:"keys"`
		ListsHeader struct {
			Record ListsHeader `json:"record"`
			Hash   string      `json:"hash"`
		} `json:"listsHeader"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	h := v.ListsHeader.Record
	if err := h.VerifyBy(k.machine.pub); err != nil {
		t.Errorf("the frozen lists header no longer verifies: %v; the bytes scheme v1 signs have changed; add a scheme and leave v1 as it was (D-058, signature schemes are kept, never replaced)", err)
	}
	got := h.Hash()
	if hex.EncodeToString(got[:]) != v.ListsHeader.Hash {
		t.Errorf("the frozen lists header hashes to %x, was %s", got, v.ListsHeader.Hash)
	}
	if h != SignListsHeader(k.machine.priv, k.master.id, 12, frozenExpiry) {
		t.Error("signing the frozen header's fields again gives another header")
	}
	var b []byte
	str := func(s string) { b = append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...) }
	str("peer-room/lists-header/v1")
	str(v.Keys.Master)
	str(v.Keys.Machine)
	b = binary.BigEndian.AppendUint64(b, 12)
	str("2026-11-01T00:00:00Z")
	if s := sha256Hex(b); s != v.ListsHeader.Hash {
		t.Error("the frozen header is not a hash of user, machine, version and time under its tag")
	}
	// The check above cannot fail if verification accepts anything.
	h.Version++
	if h.VerifyBy(k.machine.pub) == nil {
		t.Error("an altered frozen header verified")
	}
}

// The log says once that the lists arrived, naming the machine that answered, and is
// quiet at the next fetch that succeeds.
func TestATaskLogsThatItsListsArrivedOnce(t *testing.T) {
	a, _ := twoCloudMachines(t)
	c := approvedTask(t, a, "")
	c.use(t)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	c.d.cloudRound(time.Now())
	if n := strings.Count(buf.String(), "cloud: your lists arrived from "); n != 1 {
		t.Fatalf("the first fetch logged its arrival %d times:\n%s", n, buf.String())
	}
	if !regexp.MustCompile(`your lists arrived from \S`).MatchString(buf.String()) {
		t.Errorf("the line names no machine:\n%s", buf.String())
	}
	buf.Reset()
	c.d.cloudRound(time.Now().Add(time.Hour))
	if strings.Contains(buf.String(), "your lists arrived") {
		t.Errorf("a later fetch that succeeded logged again:\n%s", buf.String())
	}
}

// A task's turns say they came from a cloud task, not from the container's host name, and carry
// the name its user chose, which the task takes from the machine that answers its fetch while its
// own name is the guess a new identity makes from an account that names nobody.
func TestATaskIsNamedACloudTaskAndTakesTheNameItsUserChose(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	if !a.d.id.NameChosen || a.d.id.UserDisplayName != "Ann" {
		t.Fatalf("the user's machine holds the name %q, chosen %v", a.d.id.UserDisplayName, a.d.id.NameChosen)
	}
	pending := pendingTask(t)
	pending.d.mu.Lock()
	guessed := *pending.d.id
	guessed.UserDisplayName, guessed.NameChosen, guessed.MachineID = "Someone", false, "vm"
	pending.d.id = &guessed
	pending.d.mu.Unlock()
	c := approvedTaskFrom(t, a, "", pending)
	if got := c.d.id.MachineID; got != taskName {
		t.Errorf("an approved task's turns name the machine %q, want %q", got, taskName)
	}
	c.use(t)

	// A name the user did not choose is not taken.
	a.d.mu.Lock()
	chosen := a.d.id
	unchosen := *chosen
	unchosen.UserDisplayName, unchosen.NameChosen = "Guessed", false
	a.d.id = &unchosen
	a.d.mu.Unlock()
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatalf("fetching the lists: %v", err)
	}
	if got := c.d.id.UserDisplayName; got != "Someone" || c.d.id.NameChosen {
		t.Errorf("the task took the name %q, chosen %v, from a machine whose name was not chosen", got, c.d.id.NameChosen)
	}

	a.d.mu.Lock()
	a.d.id = chosen
	a.d.mu.Unlock()
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatalf("fetching the lists: %v", err)
	}
	if got := c.d.id.UserDisplayName; got != "Ann" || !c.d.id.NameChosen {
		t.Errorf("the task's name is %q, chosen %v, want the name its user chose", got, c.d.id.NameChosen)
	}
	kept, err := LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if kept.UserDisplayName != "Ann" || !kept.NameChosen || kept.MachineID != taskName {
		t.Errorf("the task kept the name %q, chosen %v, machine %q", kept.UserDisplayName, kept.NameChosen, kept.MachineID)
	}
}
