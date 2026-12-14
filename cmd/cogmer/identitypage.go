package main

import (
	"bytes"
	"crypto/ed25519"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"sync"
	"time"
)

// --- the identity page: where a user identity is made, recovered and given machines ---
//
// The user identity is made in a page the daemon serves, the first time the user does
// something that needs it (D-230, a user identity is made in the daemon's page the
// first time the user needs one). The page is where the user sends their passkey to sign:
// a command's arguments and output pass through the model, and the page does not.
//
// Every route below is guarded
// (D-087, the local API requires a header that a web page cannot send), since each
// either writes the identity or reads what only the user's own page should.

//go:embed identity.html
var identityPageSrc string

// selfFlows holds the identity page's work in progress.
type selfFlows struct {
	mu sync.Mutex
	// passkey is each act waiting for the passkey to sign its next record, by that
	// record's hash; passkeyCreate is an identity waiting for its passkey to be made,
	// and passkeyUser the user that passkey is, once it is made.
	passkey       map[string]*passkeyAct
	passkeyCreate *pendingPasskeyCreate
	passkeyUser   string
	// passkeyRecover is a recovery waiting for the passkey to say which it is.
	passkeyRecover *pendingRecover
	// custody is the custody record a hosted page's "custody" line was given to sign, which the
	// line that carries the passkey's assertion signs (serveCustody).
	custody *MachineCustody
	// acked is, for each of the user's other machines, the hashes of the records it
	// has acknowledged, so a record is sent to each until it has (D-222, a machine
	// sends its list to every machine it knows until each has acknowledged). It is in
	// memory, so a restarted daemon sends everything once more.
	acked map[string]map[string]bool
}

func (d *Daemon) advertised() string {
	if d.advertise != "" {
		return d.advertise
	}
	return AdvertisedEndpoint()
}

func (d *Daemon) homeDirectory() string {
	if d.home != "" {
		return d.home
	}
	return homeDir()
}

func (d *Daemon) selfLocalRoutes(mux *http.ServeMux) {
	// The page itself is a GET a person navigated to, and holds nothing until its
	// script asks the guarded routes below.
	mux.HandleFunc("/identity", d.handleIdentityPage)
	mux.HandleFunc("/identity/state", guardLocal(d.handleIdentityState))
	// A command typed before the identity exists, which the daemon runs once it is made (D-394).
	mux.HandleFunc("/identity/pending", guardLocal(d.handlePendingCommand))
	mux.HandleFunc("/machines/rename", guardLocal(d.handleMachineRename))
	// Removing a machine (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
	mux.HandleFunc("/machines/retire/ask", guardLocal(d.handleRetireAsk))
	mux.HandleFunc("/machines/remove/propose", guardLocal(d.handleRemovePropose))
	mux.HandleFunc("/machines/remove", guardLocal(d.handleRemove))
	mux.HandleFunc("/machines/newkey/preview", guardLocal(d.handleNewKeyPreview))
	mux.HandleFunc("/identity/passkey/create", guardLocal(d.handlePasskeyCreate))
	mux.HandleFunc("/identity/custody", guardLocal(d.handleCustodySign))
	mux.HandleFunc("/identity/passkey/created", guardLocal(d.handlePasskeyCreated))
	mux.HandleFunc("/identity/passkey/joined", guardLocal(d.handlePasskeyJoined))
	mux.HandleFunc("/identity/passkey/signed", guardLocal(d.handlePasskeySigned))
	mux.HandleFunc("/identity/passkey/recover", guardLocal(d.handlePasskeyRecover))
	mux.HandleFunc("/identity/passkey/identified", guardLocal(d.handlePasskeyIdentified))
	mux.HandleFunc("/machines/newkey/passkey", guardLocal(d.handlePasskeyNewKey))
}

func (d *Daemon) selfPeerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/self/join", d.handleSelfJoin)
	mux.HandleFunc("/self/custody", d.handleSelfCustody)
	mux.HandleFunc("/self/lists", d.handleSelfLists)
	mux.HandleFunc("/self/fetch", d.handleSelfFetch)
	mux.HandleFunc("/self/retire", d.handleSelfRetire)
}

func (d *Daemon) handleIdentityPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", identityPagePolicy)
	_, _ = w.Write([]byte(identityPageSrc))
}

// identityPagePolicy lets the identity page load a font only from this daemon, which serves the
// brand's typefaces at /font/ (D-430, the passkey pages load their typefaces from their own origin),
// and lets no page show it in a frame.
const identityPagePolicy = "font-src 'self'; " + framedByNone

// --- what the page shows ---

type machineView struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
	Serial  uint64 `json:"serial"`
	// Kind is "machine", the one kind of key the shared key certifies.
	Kind string `json:"kind"`
	Self bool   `json:"self,omitempty"`
	// Current is false for a machine not certified under the user's current shared
	// key, which is suspended until it is certified again (D-234).
	Current bool `json:"current"`
	// Reach is "reachable", "not reachable", "not tried" or "checking", as this
	// machine last found it.
	Reach  string `json:"reach,omitempty"`
	Trying string `json:"trying,omitempty"`
}

type identityState struct {
	HasUser     bool   `json:"hasUser"`
	User        string `json:"user,omitempty"`
	UserName    string `json:"userName,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	Hostname    string `json:"hostname"`
	Machine     string `json:"machine"`
	// Domain is the domain whose signing page the page sends the user to, which is the
	// user's once a passkey user exists (D-368, a user's identifier names the domain their
	// passkey belongs to).
	Domain     string `json:"domain"`
	CanCertify bool   `json:"canCertify"`
	// Kind is the kind of computer this machine is, as the page names it to the user, such as
	// "Mac", and empty in a cloud session, on a hosted machine and on a system it does not name.
	Kind string `json:"kind,omitempty"`
	// WakeHost and RelayHost are the hosts this machine asks to start a colleague's hosted
	// machine, which the page names among those that see this machine's network address: the
	// wake host of an operator at this machine's domain, and the relay that passes the request on
	// for an operator at another (D-408, a daemon reaches a machine on another domain through its
	// own domain's relay, which forwards to that domain's relay).
	WakeHost  string `json:"wakeHost"`
	RelayHost string `json:"relayHost"`
	// Install is the line that installs cogmer on another computer from the repository this
	// machine's plugin is published from, and empty when the plugin named none (D-437, the
	// machines page gives the line that installs the plugin from its own distribution repository).
	Install string `json:"install,omitempty"`
	// OfferHosted is true when the page offers a hosted machine, at AccountPage, the account service
	// of the user's domain: for a passkey user none of whose machines is hosted, on a machine that is
	// not a cloud session, of a domain whose hosting service says it offers hosting (D-287, a user with
	// a computer of their own can also have a machine hosted).
	OfferHosted bool `json:"offerHosted,omitempty"`
	// HostedWaitlist says the domain's waitlist is on, so that the button puts the user on it.
	HostedWaitlist bool   `json:"hostedWaitlist,omitempty"`
	AccountPage    string `json:"accountPage,omitempty"`
	// Passkey is true for a user whose master key is a passkey (D-309, a user's master
	// key is a passkey for their domain's site), whose page signs on the signing page.
	Passkey bool `json:"passkey,omitempty"`
	// Suspended is true for a passkey's user when this machine is not certified under the
	// current shared key, as after a recovery whose key lost to another of one length,
	// and the page offers to sign a new key on the current one (D-309).
	Suspended bool `json:"suspended,omitempty"`
	// Cloud is true in a cloud session, whose page adds, removes and certifies nothing.
	Cloud    bool          `json:"cloud,omitempty"`
	Machines []machineView `json:"machines,omitempty"`
	// NeedsCustody is true for a passkey user's machine whose chain carries no custody
	// record, which colleagues refuse until the passkey signs one, as after this machine was
	// added from another or recovered (D-373, the user's passkey attests where each of their
	// machines runs).
	NeedsCustody bool `json:"needsCustody,omitempty"`
	// Restored is true for a machine `cogmer rekey` gave a new key after a restore, while it needs
	// the custody record, so that the page says why it asks (D-367, a machine restored from a copy
	// taken while it ran is given a new key).
	Restored bool `json:"restored,omitempty"`
	// Statement is where the operator of the user's own domain departs from cogmer's
	// commitments, which the user's colleagues are shown too (D-380). It is empty for an
	// operator that departs from none.
	Statement string `json:"statement,omitempty"`
	// Pending is the command typed before the identity existed, which runs once it is made
	// (D-394), and what it printed once it has run.
	Pending *pendingCommandView `json:"pending,omitempty"`
	// Next is where the user stands in the steps the page shows once the identity is made, and
	// the one name the step shows (D-429).
	Next *nextStepView `json:"next,omitempty"`
}

// nextStepView is the step the identity page shows open once the identity is made, from this
// machine's rooms, its invitations by link and its rooms' guests and machines: "room" before any
// room, "invite" with a room and nobody invited, "reply" while an invitation by link awaits its
// reply, "joining" once a colleague is on a room's guest list, and "together" once a machine of a
// colleague has joined a room (D-429, with no command waiting, the identity page shows the next
// step of making a room, inviting a colleague and letting them in). Name is whom the invitation is
// for, or the colleague, as the user sees them. It says nothing else about the rooms, so that the
// page is given only what it shows.
type nextStepView struct {
	Step string `json:"step"`
	Name string `json:"name,omitempty"`
}

// distributionVar names the repository the plugin is published from, which the plugin sets from
// its distribution.txt (D-393, a release is published as the one commit of a distribution
// repository), so that a staging plugin's page names the staging repository.
const distributionVar = "COGMER_DISTRIBUTION"

// distributionRepo is a GitHub repository written as owner/name.
var distributionRepo = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)

// installLine is the line that runs the install script published at the root of repo (D-427, the
// install script is published at the root of the distribution repository with each release), or
// "" when repo is not a repository's name.
func installLine(repo string) string {
	if !distributionRepo.MatchString(repo) {
		return ""
	}
	return "curl -fsSL https://raw.githubusercontent.com/" + repo + "/main/install.sh | sh"
}

// machineKind names the kind of computer a machine on the system goos is, for the identity page's
// heading, and "" for a machine that is not on a computer its user sits at, a cloud session's or
// a hosted one, and for a system it does not name, which the page calls "this computer".
func machineKind(goos string, elsewhere bool) string {
	if elsewhere {
		return ""
	}
	switch goos {
	case "darwin":
		return "Mac"
	case "windows":
		return "Windows PC"
	case "linux":
		return "Linux machine"
	}
	return ""
}

func hostname() string {
	h, _ := os.Hostname()
	return sanitizeName(h)
}

func (d *Daemon) handleIdentityState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.identityState())
}

func (d *Daemon) identityState() identityState {
	id := d.id
	st := identityState{Hostname: hostname(), Machine: id.PeerID, Domain: d.domain(), Cloud: d.isTask()}
	st.Kind = machineKind(runtime.GOOS, st.Cloud || hostingStamp(d.homeDirectory()) != "")
	st.WakeHost, st.RelayHost = wakeHostOf(d.fetchDomain()), relayHostOf(relayBaseURL(d.fetchDomain()))
	st.Install = installLine(os.Getenv(distributionVar))
	if !st.Cloud {
		st.Pending = d.pendingView()
	}
	if !id.HasUser() {
		return st
	}
	_, _, have, _ := loadSharedKeyIn(d.homeDirectory())
	st.HasUser, st.User, st.UserName, st.DisplayName, st.CanCertify = true, id.User, PeerName(id.User), id.UserDisplayName, have
	st.Passkey = IsP256ID(id.User)
	if !st.Cloud {
		next := d.identitySteps(time.Now())
		st.Next = &next
	}
	if st.Passkey {
		if ms, ok := d.members.UserState(id.User, nil).Machines[id.PeerID]; !ok || !ms.Current {
			st.Suspended = true
		}
	}
	if d.offersHosted(st) {
		st.OfferHosted, st.AccountPage, st.HostedWaitlist = true, accountPage(d.domain()), d.hostingWaitlist.Load()
	}
	st.Machines = d.machineViews()
	st.NeedsCustody = st.Passkey && !st.Cloud && awaitsCustody(id)
	st.Restored = st.NeedsCustody && d.restoredAwaiting()
	if id.Chain != nil && id.Chain.Domain != nil {
		st.Statement = id.Chain.Domain.Statement
	}
	return st
}

// identitySteps is where this machine's user stands in making a room, inviting a colleague and letting
// them in. A colleague counts once their user is on the guest list of one of this machine's rooms,
// whether a link or pairing put them there, and has joined once a machine of theirs has, which this
// machine records when that machine's request for the room passes admission (D-103, a room's sync
// targets are the machines from which a session has joined it).
func (d *Daemon) identitySteps(now time.Time) nextStepView {
	rooms, err := d.members.Rooms()
	if err != nil || len(rooms) == 0 {
		return nextStepView{Step: "room"}
	}
	own := map[string]bool{d.id.User: true, d.id.PeerID: true}
	var admitted string
	for _, r := range rooms {
		for _, u := range d.members.RoomMachineUsers(r.RoomID) {
			if !own[u] {
				return nextStepView{Step: "together", Name: d.members.shownAs([]string{u})[u]}
			}
		}
		if admitted == "" {
			guests, _ := d.members.Guests(r.RoomID)
			for _, g := range guests {
				if !own[g] {
					admitted = g
					break
				}
			}
		}
	}
	if admitted != "" {
		return nextStepView{Step: "joining", Name: d.members.shownAs([]string{admitted})[admitted]}
	}
	if made, _ := d.linksWaiting(now); len(made) > 0 {
		sort.Slice(made, func(i, j int) bool { return made[i].Invitation < made[j].Invitation })
		return nextStepView{Step: "reply", Name: made[0].For}
	}
	return nextStepView{Step: "invite"}
}

// machineViews is the user's machines as this machine knows them, by serial, with
// whether each can be reached from here (D-231, a user's machines are managed from
// one command that opens the view).
func (d *Daemon) machineViews() []machineView {
	id := d.id
	certs, current := d.members.displayCerts(id.User)
	var out []machineView
	for key, c := range certs {
		v := machineView{Machine: key, Name: d.members.machineName(id.User, key, c.Name), Serial: c.Serial, Kind: c.Kind, Self: key == id.PeerID, Current: current[key]}
		if !v.Self && c.Kind == KindMachine {
			v.Reach = "not tried"
			if ep, _ := d.members.MachineEndpoint(key); ep != "" {
				p := d.statusOf([]string{ep})[0]
				switch {
				case p.Online:
					v.Reach = "reachable"
				case p.Trying != "":
					v.Reach, v.Trying = "not reachable", p.Trying
				default:
					v.Reach = p.Since
				}
			}
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Serial != out[j].Serial {
			return out[i].Serial < out[j].Serial
		}
		return out[i].Machine < out[j].Machine
	})
	return out
}

// displayCerts is, for each machine of user not removed, the certificate Resolve
// settles on, whose name and serial are shown and carried; Resolve takes the
// highest serial under a version, so the latest renaming is the name (D-231,
// renaming a machine certifies it again under its key with the new name). current
// says which machines are certified under the user's current shared key.
func (m *Membership) displayCerts(user string) (map[string]MachineCert, map[string]bool) {
	out, current := map[string]MachineCert{}, map[string]bool{}
	rs, _, err := m.IdentityRecords(user)
	if err != nil {
		return out, current
	}
	for k, ms := range Resolve(user, rs).Machines {
		if !ms.Removed {
			out[k], current[k] = ms.Cert, ms.Current
		}
	}
	return out, current
}

// highestSerial is the highest serial any certificate of user's this machine holds
// carries, valid or not, so the next is one more (design 3, a serial is one more than
// the highest the issuing machine knows for the user).
func (m *Membership) highestSerial(user string) uint64 {
	rs, _, _ := m.IdentityRecords(user)
	var top uint64
	for _, c := range rs.Machines {
		if c.Serial > top {
			top = c.Serial
		}
	}
	return top
}

// --- creating a user: the phrase, its confirmation, and the first machine ---

// createRequest is the name colleagues will see and this machine's name, asked for
// before a passkey is made.
type createRequest struct {
	DisplayName string `json:"displayName"`
	MachineName string `json:"machineName"`
}

type identityResult struct {
	Status string `json:"status,omitempty"`
	User   string `json:"user,omitempty"`
	Error  string `json:"error,omitempty"`
}

// cloudNoPhrase is the page's answer, in a cloud task, to anything that would make an identity
// or add a machine, since a task speaks for its user only once the user's passkey approves it
// (D-386, a cloud task is certified by one passkey assertion that also approves it for its first
// room).
const cloudNoPhrase = "This is a cloud task, which speaks for you once you approve it with your passkey on the link a cogmer command prints there, and never makes an identity."

// becomeUser makes this machine one of user's: the shared key in shared.key, the
// chain in identity.json and membership.db, and the daemon presenting the chain from
// its next handshake. It is the last step of creating a user, adding a machine and
// recovering.
func (d *Daemon) becomeUser(user, display string, chain Chain, shared ed25519.PrivateKey, version uint64) error {
	d.withStamp(&chain)
	// The record of where this machine runs is the passkey's word on its key, whatever shared key
	// certifies it, so a new chain of the same user keeps it (D-373, the user's passkey attests where
	// each of their machines runs).
	if cur := d.id.Chain; chain.Custody == nil && cur != nil && cur.Custody != nil && d.id.User == user && cur.Custody.Machine == d.id.PeerID {
		c := *cur.Custody
		chain.Custody = &c
	}
	if _, err := chain.Verify(user, d.id.PeerID); err != nil {
		return fmt.Errorf("the certificates made for this machine do not verify: %w", err)
	}
	home := d.homeDirectory()
	if err := saveSharedKeyIn(home, shared, version); err != nil {
		return err
	}
	if err := d.members.StoreChain(chain); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	next.User, next.Chain = user, &chain
	if display != "" {
		next.UserDisplayName, next.NameChosen = display, true
	}
	// A turn carries the machine's name as the user gave it (D-233, every turn carries
	// the name of the machine it came from).
	next.MachineID = chain.MachineName()
	if err := saveIdentityIn(home, &next); err != nil {
		return err
	}
	// A hosted machine's new chain carries its operator's certificates, which are kept
	// beside identity.json and never in it (D-357).
	attachHosting(&next, home)
	attachDomainCert(&next, home)
	d.hostingStamp = hostingStamp(home)
	d.id = &next
	d.tls.reset()
	// A command typed before the identity existed runs now, once the lock this holds is let go
	// (D-394, a command typed on a computer before the identity exists runs once the identity is
	// made).
	if !d.isTask() {
		go d.completePendingCommand()
	}
	return nil
}

// storeOwnChain keeps this machine's own chain with its user's records. Creating a
// user, adding a machine and recovering keep it in becomeUser; this is for a daemon
// starting with a chain already in identity.json.
func (d *Daemon) storeOwnChain() {
	// The hosting file is read again whenever the chain is kept, so that it carries the
	// operator's newest certificates (D-357, a hosted machine is marked by a certificate
	// from its operator's key).
	d.reloadHosting(true)
	if !d.id.HasUser() {
		return
	}
	if err := d.members.StoreChain(*d.id.Chain); err != nil {
		log.Printf("identity: this machine's own certificates were not kept: %v", err)
	}
}

// chainFromRecords is the chain the user's records in members give the key machine: its
// winning certificate and the winning shared-key certificate of that certificate's
// version, which verify together. A renaming and a restored machine's new key take their
// chain from it.
func chainFromRecords(members *Membership, user, machine string) (Chain, bool) {
	certs, _ := members.displayCerts(user)
	cert, ok := certs[machine]
	if !ok {
		return Chain{}, false
	}
	rs, _, _ := members.IdentityRecords(user)
	st := Resolve(user, rs)
	for _, c := range rs.Shared {
		if c.Version == cert.SharedVersion && c.SharedKey == st.SharedKeys[c.Version] {
			chain := Chain{Shared: c, Machine: cert}
			if _, err := chain.Verify(user, machine); err != nil {
				return Chain{}, false
			}
			return chain, true
		}
	}
	return Chain{}, false
}

// saveIdentityIn writes identity.json into dir. The private key is never in it.
func saveIdentityIn(dir string, id *Identity) error {
	buf, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return err
	}
	if err := ensureDir(dir); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "identity.json"), buf, 0o600)
}

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// --- renaming a machine ---

type renameRequest struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
}

// handleMachineRename has the user's passkey sign a new custody record of one of the user's
// machines, under its key, with the new name and the next serial of that machine's counter, which
// that machine signs as well (D-445, a machine's certificate is the custody record its user's
// passkey signs; D-231, a user's machines are managed from one command that opens the view). The
// page is sent to the signing page, and once the passkey signs, the renamed machine signs the
// record and takes it into its chain, and its turns carry the new name from then (D-233, every turn
// carries the name of the machine it came from).
func (d *Daemon) handleMachineRename(w http.ResponseWriter, r *http.Request) {
	var req renameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	name := sanitizeName(req.Name)
	if name == "" {
		writeJSON(w, passkeyPage{Error: "Give the machine a name."})
		return
	}
	page, err := d.startRename(req.Machine, name)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, page)
}

// startRename builds the custody record that renames machine and has the act wait for the
// passkey's signature: this machine's own record takes the next serial of its counter and its
// signature now, and another machine's takes serial, or one more than the highest serial this
// machine holds for it, and that machine's signature once the passkey has signed.
func (d *Daemon) startRename(machine, name string) (passkeyPage, error) {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain.IsTask() {
		return passkeyPage{}, errors.New("Only a machine of a user whose identity is a passkey renames a machine.")
	}
	certs, _ := d.members.displayCerts(id.User)
	if c, ok := certs[machine]; !ok || c.Kind != KindMachine {
		return passkeyPage{}, errors.New("That is not one of your machines.")
	}
	held, ok := d.members.custodyOf(id.User, machine)
	if !ok {
		return passkeyPage{}, errors.New("This machine holds no record your passkey signed of where that machine runs, so it cannot rename it.")
	}
	var rec MachineCustody
	if machine == id.PeerID {
		var err error
		if rec, err = d.ownCustody(id.User, name, held.Where); err != nil {
			return passkeyPage{}, err
		}
	} else {
		rec = NewCustody(id.User, machine, name, held.Serial+1, held.Where)
	}
	act := &passkeyAct{created: time.Now(), queue: []any{rec}, finish: func(signed []any) (any, error) {
		return d.finishRename(signed[0].(MachineCustody))
	}}
	return d.awaitPasskey(act, id.Passkey)
}

// finishRename takes a renaming custody record the passkey signed: this machine's own into its
// chain, and another machine's to that machine, to sign and take. A machine that has given the
// record's serial already answers with its next, and the page is sent to have the passkey sign the
// record again with that serial (D-445, a machine's certificate is the custody record its user's
// passkey signs).
func (d *Daemon) finishRename(c MachineCustody) (any, error) {
	if c.Machine == d.id.PeerID {
		if err := d.setOwnCustody(c); err != nil {
			return nil, err
		}
		d.custodySigned()
		return identityResult{Status: "renamed"}, nil
	}
	signed, err := d.askToSignCustody(c)
	var lower errCustodySerial
	if errors.As(err, &lower) && lower.got < lower.next {
		again := NewCustody(c.User, c.Machine, c.Name, lower.next, c.Where)
		act := &passkeyAct{created: time.Now(), queue: []any{again}, finish: func(signed []any) (any, error) {
			return d.finishRename(signed[0].(MachineCustody))
		}}
		return d.awaitPasskey(act, d.id.Passkey)
	}
	if err != nil {
		return nil, fmt.Errorf("The machine did not take its new name: %v", err)
	}
	body, err := json.Marshal(signed)
	if err != nil {
		return nil, err
	}
	if _, _, err := d.members.PutIdentityRecord(RecordCustody, d.id.User, body); err != nil {
		return nil, err
	}
	d.notify()
	return identityResult{Status: "renamed"}, nil
}

// custodyOf is the custody record of machine that counts among those this machine keeps for user:
// of those that verify, the one with the highest serial, then the lowest hash (D-224, a conflict
// between identity records goes to the higher serial, then to the lowest hash).
func (m *Membership) custodyOf(user, machine string) (MachineCustody, bool) {
	var best MachineCustody
	found := false
	for _, c := range m.custodyRecords(user, machine) {
		if c.VerifyFor(user, machine) != nil {
			continue
		}
		h, bh := c.Hash(), best.Hash()
		if !found || c.Serial > best.Serial || (c.Serial == best.Serial && bytes.Compare(h[:], bh[:]) < 0) {
			best, found = c, true
		}
	}
	return best, found
}

// machineName is the name machine carries among user's machines: the one its custody record that
// counts gives it, or else fallback, the name its certificate gives it.
func (m *Membership) machineName(user, machine, fallback string) string {
	if c, ok := m.custodyOf(user, machine); ok {
		return c.Name
	}
	return fallback
}

// certifyMachine signs a certificate for one of the user's machines with this
// machine's shared key, and keeps it with the user's records.
func (d *Daemon) certifyMachine(machine, name string) error {
	id := d.id
	if !id.HasUser() {
		return errors.New("this machine speaks for no user")
	}
	kind := KindMachine
	if certs, _ := d.members.displayCerts(id.User); certs[machine].Kind != "" {
		kind = certs[machine].Kind
	}
	_, err := certifyMachineIn(d.homeDirectory(), d.members, id.User, machine, name, kind)
	return err
}

// certifyMachineIn signs a certificate for machine, one of user's machines, under name
// and kind and the next serial, with the shared key held in the state directory dir,
// and keeps it with the user's records in members. A renaming, an addition and a
// restored machine's new key (D-367, a machine restored from a copy taken while it ran
// is given a new key, and its old key is retired with every event it signed still
// counting) all certify through it.
func certifyMachineIn(dir string, members *Membership, user, machine, name, kind string) (MachineCert, error) {
	pub, err := PublicFromPeerID(machine)
	if err != nil {
		return MachineCert{}, err
	}
	shared, version, ok, err := loadSharedKeyIn(dir)
	if err != nil {
		return MachineCert{}, err
	}
	if !ok {
		return MachineCert{}, errors.New("this machine holds no shared key, so it cannot certify a machine")
	}
	cert := CertifyMachine(shared, user, version, pub, kind, name, members.highestSerial(user)+1)
	body, err := json.Marshal(cert)
	if err != nil {
		return MachineCert{}, err
	}
	if _, _, err := members.PutIdentityRecord(RecordMachine, user, body); err != nil {
		return MachineCert{}, err
	}
	return cert, nil
}

// refreshOwnChain takes as this machine's chain the certificate its user's records
// now give it, when that is not the chain it presents: after a renaming, or a
// certification under a newer shared key made on another of the user's machines.
func (d *Daemon) refreshOwnChain() {
	id := d.id
	if !id.HasUser() {
		return
	}
	chain, ok := chainFromRecords(d.members, id.User, id.PeerID)
	if !ok || chain.Machine.Hash() == id.Chain.Machine.Hash() {
		return
	}
	// The custody record names the machine key, not the certificate, so it holds for the
	// machine's new certificate (D-373, the user's passkey attests where each of their
	// machines runs).
	if chain.Custody == nil && id.Chain != nil && id.Chain.Custody != nil && id.Chain.Custody.Machine == chain.Machine.Machine {
		chain.Custody = id.Chain.Custody
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	next.Chain = &chain
	next.MachineID = chain.MachineName()
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return
	}
	d.id = &next
	d.tls.reset()
}

// userHasHosted reports whether one of this machine's user's machines, this one among them, runs on
// a computer the user's domain hosts, as the custody record the user's passkey signed for it says
// (D-373, the user's passkey attests where each of their machines runs).
func (d *Daemon) userHasHosted() bool {
	id := d.id
	if !id.HasUser() {
		return false
	}
	if id.Chain != nil && (id.Chain.Hosting != nil || (id.Chain.Custody != nil && id.Chain.Custody.Where == CustodyHosted)) {
		return true
	}
	return len(d.members.HostedMachines(id.User)) > 0
}
