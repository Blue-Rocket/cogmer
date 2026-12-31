package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// --- cloud tasks: the user's lists from a machine ---
//
// A cloud task's daemon speaks for its user once the user's passkey certifies its key
// (D-386, a cloud task is certified by one passkey assertion that also approves it for its
// first room). It learns its user's colleagues, rooms and machines only by fetching the
// user's records from one of the user's machines, which answers with a header it signs
// (D-245, a cloud session takes its user's lists only from one of the user's machines),
// and asks again every few minutes. No machine that answers leaves the task sharing
// nothing, with nothing shown, while the daemon keeps trying (§3.1, first, do no harm).

// cloudMachine is one of the user's machines as a task or a fetched answer names it:
// its key, the name the user gave it, and where it listens.
type cloudMachine struct {
	Machine  string `json:"machine"`
	Name     string `json:"name,omitempty"`
	Endpoint string `json:"endpoint"`
}

// cloudSetup is what a task knows of the user it speaks for: the user and the user's machines.
type cloudSetup struct {
	user     string
	machines []cloudMachine
}

func (c *cloudSetup) String() string { return "a cloud setup for " + PeerName(c.user) }

// ownMachinesForCloud is each of the user's machines a task can fetch the user's lists from: one
// whose custody record verifies and that no removal names, with an address, this one included.
func (d *Daemon) ownMachinesForCloud() []cloudMachine {
	id := d.id
	var out []cloudMachine
	for key, c := range d.members.countingMachines(id.User) {
		ep := ""
		if key == id.PeerID {
			ep = d.advertised()
		} else {
			ep, _ = d.members.MachineEndpoint(key)
		}
		if ep != "" {
			out = append(out, cloudMachine{Machine: key, Name: c.Name, Endpoint: ep})
		}
	}
	sortCloudMachines(out)
	return out
}

func sortCloudMachines(ms []cloudMachine) {
	for i := 1; i < len(ms); i++ {
		for j := i; j > 0 && ms[j].Machine < ms[j-1].Machine; j-- {
			ms[j], ms[j-1] = ms[j-1], ms[j]
		}
	}
}

// --- the task's daemon ---

const (
	// cloudListsEvery is how often a session asks for its user's lists again, so a
	// removal made after it started reaches it within minutes (D-245).
	cloudListsEvery = 3 * time.Minute
	// cloudListsRetry is how soon a session that reached none of its user's machines
	// tries again.
	cloudListsRetry = 15 * time.Second
)

// cloudSession is what a cloud task's daemon holds beside its identity. The user's machines
// renew the task's certificate (D-387, the user's machines renew a cloud task's certificate
// for three days at a time, and a task none renews pauses its sharing): paused is whether it
// has run out with no renewal, and pauseTold the sessions told so.
type cloudSession struct {
	setup     *cloudSetup
	paused    bool
	pauseTold map[string]bool

	listsEvery, retry time.Duration
	mu                sync.Mutex
	nextFetch         time.Time
	header            *ListsHeader // the last header taken
	from              string       // the name of the machine that signed it
	fromHosted        bool         // whether that machine is the user's hosted machine
	fetchedAt         time.Time
	failingSince      time.Time
	failure           string
	answered          bool // whether any fetch has succeeded since the daemon started
	// refused is whether every machine asked for the lists answered with a refusal, since
	// refusedSince, and told the sessions already told of that refusal (D-253, a cloud
	// session says its turns are not being shared when every machine it asks refuses it).
	refused      bool
	refusedSince time.Time
	told         map[string]bool
	// sentRooms is the rooms the last fetch named, so that a room the task founds or joins is
	// sent at the next round rather than at the next fetch due (D-450, the machine that answers a
	// cloud task's fetch of the user's lists writes the task's rooms onto them).
	sentRooms string
}

// ensureCloudLoop starts the loop that asks for the user's lists, once: when the daemon
// starts as a task its user approved, and when the user approves it.
func (d *Daemon) ensureCloudLoop() {
	d.cloudLoop.Do(func() {
		if !d.noCloudLoop {
			go d.RunCloud(5 * time.Second)
		}
	})
}

// RunCloud notes when the task's certificate runs out and fetches the user's lists on a
// cycle, on a loop of its own and never on a hook's path.
func (d *Daemon) RunCloud(every time.Duration) {
	for {
		d.cloudRound(time.Now())
		time.Sleep(every)
	}
}

// cloudRound is one turn of RunCloud: the task is paused once its certificate has run
// out, and the lists are fetched when they are due.
func (d *Daemon) cloudRound(now time.Time) {
	c := d.cloud
	if c == nil || c.setup.user == "" {
		return
	}
	d.mu.Lock()
	paused := d.taskPaused(now)
	d.mu.Unlock()
	c.mu.Lock()
	if paused && !c.paused {
		log.Printf("cloud: this session's certificate ran out and none of your machines has renewed it, so its sharing is paused and its turns are kept until one does")
	}
	c.paused = paused
	c.mu.Unlock()
	rooms := taskRoomsKey(d.heldTaskRooms())
	c.mu.Lock()
	due := !now.Before(c.nextFetch) || rooms != c.sentRooms
	c.mu.Unlock()
	if !due {
		return
	}
	from, err := d.fetchUserLists()
	c.mu.Lock()
	defer c.mu.Unlock()
	// Taken whether or not the fetch succeeded, so that a failing round is tried again at the
	// rate for a failure.
	c.sentRooms = rooms
	if err != nil {
		var le *listsError
		all := errors.As(err, &le) && le.allRefused
		if all && !c.refused {
			c.refused, c.refusedSince, c.told = true, now, nil
			log.Printf("cloud: every machine of yours refused this session's requests, so its turns are not being shared: %v", err)
		}
		if !all {
			c.refused = false
		}
		if c.failingSince.IsZero() {
			c.failingSince = now
			if !all {
				log.Printf("cloud: none of your machines answered for your lists, so this session waits for one: %v", err)
			}
		}
		c.failure = err.Error()
		c.nextFetch = now.Add(c.retry)
		return
	}
	c.refused = false
	// Said once after a start and once after a failure, so the log shows that the
	// session has its lists and from where, and stays quiet while nothing changes.
	if !c.answered || !c.failingSince.IsZero() {
		log.Printf("cloud: your lists arrived from %s", from)
	}
	c.answered = true
	c.failingSince, c.failure = time.Time{}, ""
	c.nextFetch = now.Add(c.listsEvery)
}

// cloudTargets is where to ask for the user's lists: the machines the task was given, and
// every machine of the user since learned that is certified as a machine and current.
func (d *Daemon) cloudTargets() []cloudMachine {
	s := d.cloud.setup
	seen := map[string]bool{}
	var out []cloudMachine
	add := func(m cloudMachine) {
		if m.Endpoint != "" && !seen[m.Endpoint] {
			seen[m.Endpoint] = true
			out = append(out, m)
		}
	}
	counting := d.members.countingMachines(s.user)
	ms, _ := d.members.UserMachines(s.user)
	for _, m := range ms {
		if c, ok := counting[m.MachineKey]; ok {
			add(cloudMachine{Machine: m.MachineKey, Name: c.Name, Endpoint: m.Endpoint})
		}
	}
	for _, m := range s.machines {
		add(m)
	}
	return out
}

// fetchUserLists asks each of the user's machines in turn until one answers, and
// gives the name of the machine that did.
func (d *Daemon) fetchUserLists() (string, error) {
	var errs []string
	refused := 0
	for _, m := range d.cloudTargets() {
		name := firstNonEmpty(m.Name, PeerName(m.Machine))
		if err := d.fetchListsFrom(m); err != nil {
			d.markPeerUnreachable(m.Endpoint, err)
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			if isRefusal(err) {
				refused++
			}
			continue
		}
		d.markPeerSeen(m.Endpoint)
		return name, nil
	}
	if len(errs) == 0 {
		return "", errors.New("no machine of yours has an address")
	}
	return "", &listsError{msg: strings.Join(errs, "; "), allRefused: refused == len(errs)}
}

// listsError is the failure of a round of asking the user's machines for the lists. It
// says whether every machine answered with a refusal, which is a machine's answer and
// not the silence of one that cannot be reached (D-253).
type listsError struct {
	msg        string
	allRefused bool
}

func (e *listsError) Error() string { return e.msg }

// refusedError is an answer that refuses the asker: a TLS alert the other end sent. A
// machine that does not answer is not one, and nor is a request refused after the
// connection was made, since a stale timestamp or a replay is refused that way as well and
// says nothing of a removal.
type refusedError struct{ err error }

func (e *refusedError) Error() string { return e.err.Error() }
func (e *refusedError) Unwrap() error { return e.err }

func isRefusal(err error) bool {
	var r *refusedError
	return errors.As(err, &r)
}

// selfFetchTag is the purpose tag of a cloud session's request for its user's lists.
const selfFetchTag = protocolNamespace + "/user-lists-fetch/v1"

type selfFetchPayload struct {
	Have []string `json:"have,omitempty"`
	// Rooms are the rooms a cloud task holds, which the answering machine names on the user's
	// lists when the task's chain approves the task for them (D-450, the machine that answers a
	// cloud task's fetch of the lists writes the task's rooms onto them).
	Rooms []taskRoom `json:"rooms,omitempty"`
}

// taskRoom is a room a cloud task holds: its identifier, its name, for an enclave the founding
// that proves it one (D-374, an enclave is a room type fixed at creation), and for an ordinary room
// the colleagues' machines the task syncs with there, which the answering machine writes onto the
// room's entry so that the user's default machine can fetch the room from them (D-450, the machine
// that answers a cloud task's fetch of the lists writes the task's rooms onto them).
type taskRoom struct {
	Room    string           `json:"room"`
	Name    string           `json:"name,omitempty"`
	Enclave *EnclaveFounding `json:"enclave,omitempty"`
	Guests  []guestMachine   `json:"guests,omitempty"`
}

// guestMachine is a colleague's machine that holds a room's turns: its key, the colleague it
// speaks for, and the address it was last known at, empty when it is reached at its domain's relay
// by its key.
type guestMachine struct {
	Machine  string `json:"machine"`
	User     string `json:"user"`
	Endpoint string `json:"endpoint,omitempty"`
}

// maxRoomGuestMachines bounds the colleagues' machines a task reports for a room, and a room's entry
// on the user's lists holds, so that neither grows with the machines a room has seen.
const maxRoomGuestMachines = 8

// maxGuestEndpoint bounds the address of a guest machine on the user's lists.
const maxGuestEndpoint = 512

// cleanGuestMachines is the guest machines of a room held by any user but own, each a machine's key
// that names a user, with no address longer than maxGuestEndpoint, once each, in the order of their
// keys, and at most maxRoomGuestMachines of them, the first of guests winning.
func cleanGuestMachines(own string, guests []guestMachine) []guestMachine {
	seen := map[string]bool{}
	var out []guestMachine
	for _, g := range guests {
		if len(out) == maxRoomGuestMachines {
			break
		}
		if seen[g.Machine] || g.Machine == g.User || g.User == own || CheckUserID(g.User) != nil ||
			len(g.Endpoint) > maxGuestEndpoint {
			continue
		}
		if _, err := PublicFromPeerID(g.Machine); err != nil {
			continue
		}
		seen[g.Machine] = true
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Machine < out[j].Machine })
	return out
}

// guestMachinesOf is the colleagues' machines this machine records as holding a room's turns:
// each of another user's that joined the room or asked for it and was admitted, that counts for
// its user, being certified by a custody record held here and not removed, and, once the room's
// guest list is computed from its events, whose user the list admits. A row that names a colleague
// before their machine has named itself is no machine, and is left out.
func (m *Membership) guestMachinesOf(roomID, own string) []guestMachine {
	rows, err := m.db.Query(`SELECT rm.machine_key, rm.user, COALESCE(mc.endpoint, '') FROM room_machines rm
		LEFT JOIN machines mc ON mc.machine_key = rm.machine_key
		WHERE rm.room_id = ? AND rm.user <> ? AND rm.machine_key <> rm.user ORDER BY rm.machine_key`, roomID, own)
	if err != nil {
		return nil
	}
	var all []guestMachine
	for rows.Next() {
		var g guestMachine
		if rows.Scan(&g.Machine, &g.User, &g.Endpoint) == nil {
			all = append(all, g)
		}
	}
	rows.Close()
	listed := m.EventListed(roomID)
	var out []guestMachine
	for _, g := range all {
		if listed && !m.IsGuest(roomID, g.User) {
			continue
		}
		if !m.UserState(g.User, nil).Current(g.Machine) {
			continue
		}
		out = append(out, g)
	}
	return cleanGuestMachines(own, out)
}

// taskRoomsKey is the identifiers of rooms, each with the keys of its guest machines, which a task
// compares with the last it sent, so that a colleague's machine first syncing with the task reaches
// the lists as soon as a room the task founds or joins does.
func taskRoomsKey(rooms []taskRoom) string {
	ids := make([]string, 0, len(rooms))
	for _, r := range rooms {
		id := r.Room
		for _, g := range r.Guests {
			id += "," + g.Machine
		}
		ids = append(ids, id)
	}
	return strings.Join(uniqueSorted(ids), " ")
}

// heldTaskRooms is each room this task holds, as its fetch of the lists names it. An enclave whose
// founding the task's store does not yet hold is left out, so that no machine takes it for an
// ordinary room.
func (d *Daemon) heldTaskRooms() []taskRoom {
	rooms, err := d.members.Rooms()
	if err != nil {
		return nil
	}
	var out []taskRoom
	for _, r := range rooms {
		t := taskRoom{Room: r.RoomID, Name: r.RoomName}
		if d.members.IsEnclave(r.RoomID) {
			if t.Enclave = d.enclaveFounding(r.RoomID); t.Enclave == nil {
				continue
			}
		} else {
			// An enclave's colleagues are not reported, since the default joins no enclave for
			// being the default (D-443, the user's first machine is their default machine).
			t.Guests = d.members.guestMachinesOf(r.RoomID, d.id.User)
		}
		out = append(out, t)
	}
	return out
}

// selfFetchResponse is a machine's answer: the header it signs, the chain by which it
// speaks for the user, the user's records the asker lacks, and the user's machines
// with their addresses.
type selfFetchResponse struct {
	Header   ListsHeader    `json:"header"`
	Chain    Chain          `json:"chain"`
	Records  []selfRecord   `json:"records,omitempty"`
	Machines []cloudMachine `json:"machines,omitempty"`
	// Renewal is a later expiry for a task's key, signed by the machine that answers, when the
	// task's certificate runs out soon (D-387, the user's machines renew a cloud task's certificate).
	Renewal *TaskRenewal `json:"renewal,omitempty"`
	// DisplayName is the name colleagues see for the user, as the answering machine holds it, and
	// NameChosen whether the user chose it (D-095, whether a name was chosen is recorded, and never
	// inferred). A task takes a chosen one in place of its own guess (takeLists).
	DisplayName string `json:"displayName,omitempty"`
	NameChosen  bool   `json:"nameChosen,omitempty"`
}

// fetchListsFrom asks one machine for the user's lists, and takes its answer only when
// its header verifies, is signed by a machine of the user that is current and not
// removed, and is no older than the last one taken from that machine.
func (d *Daemon) fetchListsFrom(m cloudMachine) error {
	id := d.id
	if !id.HasUser() {
		return errors.New("this session has no identity")
	}
	var p selfFetchPayload
	for _, r := range d.members.storedSelfRecords(id.User) {
		p.Have = append(p.Have, r.Hash)
	}
	if id.Chain.IsTask() {
		p.Rooms = d.heldTaskRooms()
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	chain := *id.Chain
	req := selfListsRequest{
		User: id.User, Signer: id.PeerID, Chain: &chain,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Nonce: base64.RawURLEncoding.EncodeToString(raw),
		Endpoint: d.advertised(), Payload: payload,
	}
	req.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(id.private,
		selfRequestBytes(selfFetchTag, req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload)))
	conf, err := d.clientConfig(id.User)
	if err != nil {
		return err
	}
	// A hosted machine is woken first (D-350, a sender wakes a hosted machine before a
	// request that must reach it, and never before a poll).
	client, err := clientFor(m.Endpoint, d.wakeFor(m.Endpoint, 30*time.Second), conf)
	if err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	resp, err := client.Post(peerURL("/self/fetch"), "application/json", bytes.NewReader(body))
	if err != nil {
		// "remote error" is the other end's TLS alert, which is its refusal of this session's
		// certificate; every other failure is a failure to reach it or to trust it.
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "remote error" {
			return &refusedError{err}
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	var answer selfFetchResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxPeerBody)).Decode(&answer); err != nil {
		return err
	}
	connected := ""
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		if k, ok := resp.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey); ok {
			connected = PeerIDFromPublic(k)
		}
	}
	return d.takeLists(answer, connected)
}

// takeChosenName gives a task the name its user chose, which the machine that answered its fetch
// holds, while the task's own name is the guess a new identity makes from the account it runs
// under, so that its turns carry the user's name. A cloud container's account names nobody, and the
// user chooses their name on their own machine (D-186, a user chooses the name colleagues see when
// the user identity is made), never in a task. It is recorded as chosen, since the user chose it
// (D-095, whether a name was chosen is recorded, and never inferred).
func (d *Daemon) takeChosenName(a selfFetchResponse) {
	name := sanitizeName(a.DisplayName)
	if !a.NameChosen || name == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.id.NameChosen || !d.id.Chain.IsTask() {
		return
	}
	next := *d.id
	next.UserDisplayName, next.NameChosen = name, true
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		log.Printf("cloud: the name you chose was not kept: %v", err)
		return
	}
	d.id = &next
}

// takeLists checks a machine's answer and applies it. connected is the key on the
// other end of the connection, which must be the machine that signed the header.
func (d *Daemon) takeLists(a selfFetchResponse, connected string) error {
	id := d.id
	h := a.Header
	if h.User != id.User {
		return errors.New("the answer is for another user")
	}
	if connected != "" && connected != h.Machine {
		return errors.New("the header is signed by a machine other than the one connected")
	}
	link, err := a.Chain.Verify(id.User, h.Machine)
	if err != nil {
		return fmt.Errorf("the answering machine's chain: %w", err)
	}
	if link.Kind != KindMachine {
		return errors.New("the answer is not from one of the user's machines")
	}
	pub, err := PublicFromPeerID(h.Machine)
	if err != nil {
		return err
	}
	if err := h.VerifyBy(pub); err != nil {
		return fmt.Errorf("the header: %w", err)
	}
	if held := d.members.listsHeaderHeld(h.Machine); h.Version < held {
		return fmt.Errorf("the header is version %d, older than version %d already taken from that machine", h.Version, held)
	}
	for _, r := range a.Records {
		if !knownSelfKind(r.Kind) {
			continue
		}
		if _, _, err := d.keepUserRecord(r.Kind, id.User, r.Body); err != nil {
			log.Printf("cloud: a record of your lists was not kept: %v", err)
		}
	}
	// Checked as a machine checks one of its user's machines, against the records the
	// answer brought with it: a machine removed there answers for nobody.
	if _, err := d.members.UserState(id.User, &a.Chain).Check(a.Chain, h.Machine); err != nil {
		return fmt.Errorf("the answering machine: %w", err)
	}
	if err := d.members.recordListsHeader(h); err != nil {
		return err
	}
	d.takeChosenName(a)
	// The answering machine's chain says where it runs and which operator hosts it, which the
	// session's view of an enclave tells the user (D-371, a hosted user's cloud session in an
	// enclave syncs with the machines the enclave admits).
	if err := d.members.StoreChain(a.Chain); err != nil {
		log.Printf("cloud: the chain of the machine your lists came from was not kept: %v", err)
	}
	certs := d.members.countingMachines(id.User)
	for _, m := range a.Machines {
		if _, ok := certs[m.Machine]; !ok || m.Endpoint == "" {
			continue
		}
		if cur, _ := d.members.MachineEndpoint(m.Machine); cur != m.Endpoint {
			if err := d.members.SetMachineEndpoint(m.Machine, id.User, m.Endpoint); err != nil {
				log.Printf("cloud: could not record where %s listens: %v", firstNonEmpty(m.Name, PeerName(m.Machine)), err)
			}
		}
	}
	if err := d.members.ApplyUserLists(id); err != nil {
		log.Printf("cloud: your lists were not all applied: %v", err)
	}
	if a.Renewal != nil {
		if err := d.takeRenewal(*a.Renewal); err != nil {
			log.Printf("cloud: the renewal %s gave this session was not taken: %v", firstNonEmpty(certs[h.Machine].Name, PeerName(h.Machine)), err)
		}
	}
	c := d.cloud
	c.mu.Lock()
	hh := h
	c.header, c.from, c.fetchedAt = &hh, firstNonEmpty(certs[h.Machine].Name, PeerName(h.Machine)), time.Now()
	c.fromHosted = certs[h.Machine].Where == CustodyHosted
	c.mu.Unlock()
	d.notify()
	return nil
}

// listsView is what the room view says of a cloud session's lists: which machine they
// came from and how old they are, or that none has answered yet.
type listsView struct {
	From string `json:"from,omitempty"`
	// FromHosted says the machine they came from is the user's hosted machine.
	FromHosted bool   `json:"fromHosted,omitempty"`
	Age        string `json:"age,omitempty"`
	Waiting    string `json:"waiting,omitempty"`
	// Refused is whether every machine asked for the lists has refused this session (D-253).
	Refused bool `json:"refused,omitempty"`
}

func (d *Daemon) cloudListsView() *listsView {
	c := d.cloud
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v := &listsView{}
	if c.header != nil {
		v.From, v.FromHosted = c.from, c.fromHosted
		if t, err := time.Parse(time.RFC3339, c.header.Time); err == nil {
			v.Age = roughDuration(time.Since(t))
		}
	}
	if !c.failingSince.IsZero() {
		v.Waiting = roughDuration(time.Since(c.failingSince))
	}
	v.Refused = c.refused
	return v
}

// cloudRefusalNotice tells a cloud session, once for each run of refusals, that every machine
// of its user refused its requests, so that the assistant says so to the user and does not go
// on as if its turns were shared (D-253).
func (d *Daemon) cloudRefusalNotice(session string) string {
	c := d.cloud
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.refused || c.told[session] {
		return ""
	}
	if c.told == nil {
		c.told = map[string]bool{}
	}
	c.told[session] = true
	return "<cogmer-notice>\nEvery machine of the user refused this session's requests, so this session's turns are not being shared." +
		" A session the user removed meets this refusal. Say so to the user.\n</cogmer-notice>\n"
}

// --- the machine's side: answering a task ---

// handleSelfFetch answers a key whose chain leads to this machine's own user with the
// user's records it lacks, the user's machines and their addresses, and a header this
// machine signs (D-245). A key of any other user is refused, as is a machine removed
// in what this machine holds.
func (d *Daemon) handleSelfFetch(w http.ResponseWriter, r *http.Request) {
	id := d.id
	if !id.HasUser() || id.Chain.IsTask() {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var req selfListsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.checkSelfRequest(selfFetchTag, req, r); err != nil {
		log.Printf("lists: refused a fetch from %s — %v", PeerName(req.Signer), err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var p selfFetchPayload
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d.markPeerHeardFrom(req.Signer)
	var renewal *TaskRenewal
	if req.Chain.IsTask() {
		if link, err := d.members.UserState(id.User, req.Chain).Check(*req.Chain, req.Signer); err == nil {
			now := time.Now()
			renewal = d.renewalFor(link, now)
			renewed := ""
			if renewal != nil {
				renewed = renewal.Expires
			}
			// Kept, with the session's certificate, so that the machines page lists the session and says
			// when it last asked here (D-502, a user sees every cloud session that speaks for them and
			// ends any of them with their passkey).
			if err := d.members.StoreChain(*req.Chain); err != nil {
				log.Printf("lists: the certificate of a cloud session of yours was not kept: %v", err)
			}
			if err := d.members.noteTaskAsked(id.User, req.Signer, now, renewed); err != nil {
				log.Printf("lists: when a cloud session of yours asked was not kept: %v", err)
			}
			// Written before the lists are counted, so that the answer carries the change.
			if err := d.recordTaskRooms(*req.Chain, req.Signer, p.Rooms); err != nil {
				log.Printf("lists: the rooms of a cloud session of yours were not all written to your room list: %v", err)
			}
		}
	}
	version, err := d.members.listsVersion(id.User)
	if err != nil {
		http.Error(w, "the lists could not be read", http.StatusInternalServerError)
		return
	}
	have := map[string]bool{}
	for _, h := range p.Have {
		have[h] = true
	}
	out := selfFetchResponse{Header: SignListsHeader(id.private, id.User, version, time.Now()), Chain: *id.Chain}
	for _, rec := range d.members.storedSelfRecords(id.User) {
		if !have[rec.Hash] {
			out.Records = append(out.Records, rec.selfRecord)
		}
	}
	out.Machines = d.ownMachinesForCloud()
	out.Renewal = renewal
	out.DisplayName, out.NameChosen = id.UserDisplayName, id.NameChosen
	writeJSON(w, out)
}

// recordTaskRooms writes onto the user's lists, with this machine's key, each room that the
// chain of signer, a cloud task of this machine's user, approves it for and that the lists do
// not name as joined: the room its passkey's certificate founds or joins, and each room a join
// record names (D-450, the machine that answers a cloud task's fetch of the lists writes the
// task's rooms onto them; D-386, a cloud task is certified by one passkey assertion that also
// approves it for its first room; D-381, a passkey user's cloud session takes part in a room only
// with a record their passkey signs for that session and room). The entry marks the room as
// joined only from the user's cloud sessions and names no machine, since a task is none of the
// user's machines (D-230, a cloud task or a cloud session is never a machine of the user's own),
// so that every machine of the user's that is not a cloud session records an ordinary room as one
// it holds for its structure (D-442, every non-cloud machine of a user holds the structure of the
// user's ordinary rooms). A task whose certificate has run out gets no room written. A room is written only once the task names it among the rooms it holds, so that a
// room whose founding failed is never written, and an enclave only with the founding that proves
// it one. A room the task founds is ordinary, since a task founds no enclave. The task fetches the
// lists at its next round once it founds or joins a room (cloudRound).
// A chain of another user, one that does not verify and one whose key the user removed write
// nothing.
func (d *Daemon) recordTaskRooms(chain Chain, signer string, held []taskRoom) error {
	id := d.id
	if !id.HasUser() || id.Chain.IsTask() {
		return nil
	}
	link, err := d.members.UserState(id.User, &chain).Check(chain, signer)
	if err != nil || link.Kind != KindTask {
		return err
	}
	// A task whose certificate has run out is paused, and gets no room written (D-387, the
	// user's machines renew a cloud task's certificate for three days at a time, and a task none
	// renews pauses its sharing).
	if link.LiveAt(time.Now()) != nil {
		return nil
	}
	holds := map[string]taskRoom{}
	for _, t := range held {
		holds[t.Room] = t
	}
	founded := ""
	if chain.Task.Founds != "" {
		founded = chain.Task.RoomFor(id.User)
	}
	rooms := []string{chain.Task.RoomFor(id.User)}
	for _, j := range chain.Joins {
		rooms = append(rooms, j.Room)
	}
	listed := d.members.lists(id.User).rooms
	wrote := false
	var errs []error
	for _, room := range uniqueSorted(rooms) {
		t, ok := holds[room]
		if !ok {
			continue
		}
		if t.Enclave != nil && (room == founded || !t.Enclave.founds(room)) {
			continue
		}
		v := listed[room]
		name := ""
		if v.Name == "" && t.Name != "" && sanitizeRoomName(t.Name) == t.Name {
			name = t.Name
		}
		// An enclave's entry carries no guest machines, since the default joins no enclave for being
		// the default (D-443, the user's first machine is their default machine).
		var guests []guestMachine
		if v.Enclave == nil && t.Enclave == nil {
			guests = mergeGuestMachines(id.User, t.Guests, v.Guests)
		}
		joined := len(v.Machines) > 0 || v.Cloud
		if joined && name == "" && (v.Enclave != nil || t.Enclave == nil) && sameGuestMachines(guests, v.Guests) {
			continue
		}
		wrote = true
		errs = append(errs, d.members.RecordRoomOnList(id, room, name, func(e *roomEntry) {
			if len(e.Machines) == 0 {
				e.Cloud = true
			}
			e.OfferedBy, e.Endpoint = "", ""
			if e.Enclave == nil && t.Enclave != nil {
				e.Enclave = t.Enclave
			}
			e.Guests = guests
		}))
	}
	if wrote {
		errs = append(errs, d.members.ApplyUserLists(id))
	}
	return errors.Join(errs...)
}

// mergeGuestMachines is the guest machines a room's entry holds once a task reports its own: each
// the task reports, at the address the entry already holds for it when it holds one, so that two
// tasks that know a machine at different addresses do not rewrite the entry in turn, and then each
// the entry held that the task does not report, up to maxRoomGuestMachines, those the task reports
// first. Two tasks in one room thus leave the entry holding the machines of both while they number
// no more than the bound.
func mergeGuestMachines(own string, reported, listed []guestMachine) []guestMachine {
	at := map[string]string{}
	for _, g := range listed {
		at[g.Machine] = g.Endpoint
	}
	all := make([]guestMachine, 0, len(reported)+len(listed))
	for _, g := range cleanGuestMachines(own, reported) {
		if e, ok := at[g.Machine]; ok && e != "" {
			g.Endpoint = e
		}
		all = append(all, g)
	}
	return cleanGuestMachines(own, append(all, listed...))
}

// sameGuestMachines reports whether two lists of guest machines hold the same machines at the same
// addresses in the same order.
func sameGuestMachines(a, b []guestMachine) bool {
	return slices.Equal(a, b)
}

// cloudSchema is membership.db's record of the version of the user's lists: on a
// machine, the counter it signs into each header, with the digest of the records it
// counted, and on a cloud session, the highest version taken from each machine.
const cloudSchema = `
CREATE TABLE IF NOT EXISTS lists_version (
  user    TEXT PRIMARY KEY,
  version INTEGER NOT NULL,
  digest  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS lists_headers (
  machine TEXT PRIMARY KEY,
  version INTEGER NOT NULL,
  time    TEXT NOT NULL
);
`

// listsVersion is the version of user's lists this machine holds: one more than the
// last whenever the records held have changed since it was counted, recorded before it
// is signed into any header, so that a restart never signs a lower version for lists
// that changed (the pattern "persist anything before publishing it").
func (m *Membership) listsVersion(user string) (uint64, error) {
	sum := sha256.New()
	for _, r := range m.storedSelfRecords(user) {
		sum.Write([]byte(r.Hash))
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	tx, err := m.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var version uint64
	var held string
	err = tx.QueryRow(`SELECT version, digest FROM lists_version WHERE user = ?`, user).Scan(&version, &held)
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	if err == nil && held == digest {
		return version, nil
	}
	version++
	if _, err := tx.Exec(`INSERT INTO lists_version (user, version, digest) VALUES (?,?,?)
		ON CONFLICT(user) DO UPDATE SET version = excluded.version, digest = excluded.digest`, user, version, digest); err != nil {
		return 0, err
	}
	return version, tx.Commit()
}

// listsHeaderHeld is the highest header version a cloud session has taken from
// machine, 0 for none.
func (m *Membership) listsHeaderHeld(machine string) uint64 {
	var v uint64
	_ = m.db.QueryRow(`SELECT version FROM lists_headers WHERE machine = ?`, machine).Scan(&v)
	return v
}

// recordListsHeader keeps the version of a header taken, never lowering it.
func (m *Membership) recordListsHeader(h ListsHeader) error {
	_, err := m.db.Exec(`INSERT INTO lists_headers (machine, version, time) VALUES (?,?,?)
		ON CONFLICT(machine) DO UPDATE SET version = excluded.version, time = excluded.time
		WHERE excluded.version >= lists_headers.version`, h.Machine, h.Version, h.Time)
	return err
}
