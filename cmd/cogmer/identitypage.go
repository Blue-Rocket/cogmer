package main

import (
	"crypto/ed25519"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// --- the identity page: where a user identity is made, recovered and given machines ---
//
// The user identity is made in a page the daemon serves, the first time the user does
// something that needs it (D-230, a user identity is made in the daemon's page the
// first time the user needs one). The page is the one place the recovery phrase is
// shown or typed (D-223, the recovery phrase is typed only into the daemon's browser
// page): a command's arguments and output pass through the model, and the page does
// not.
//
// So the phrase and the master key are held here only while a request needs them.
// The phrase is shown once, in the response to the request that drew it, and never
// written to a log, a file, an error or any other response; the master key is derived
// while a request runs and zeroed before it returns. Every route below is guarded
// (D-087, the local API requires a header that a web page cannot send), since each
// either writes the identity or reads what only the user's own page should.

//go:embed identity.html
var identityPageSrc string

// selfFlows holds the identity page's work in progress.
type selfFlows struct {
	mu   sync.Mutex
	join *pendingJoin
	adds map[string]*pendingAdd
	// passkey is each act waiting for the passkey to sign its next record, by that
	// record's hash; passkeyCreate is an identity waiting for its passkey to be made,
	// and passkeyUser the user that passkey is, once it is made.
	passkey       map[string]*passkeyAct
	passkeyCreate *pendingPasskeyCreate
	passkeyUser   string
	// passkeyRecover is a recovery waiting for the passkey to say which it is.
	passkeyRecover *pendingRecover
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
	mux.HandleFunc("/identity/recover", guardLocal(d.handleIdentityRecover))
	mux.HandleFunc("/identity/join/start", guardLocal(d.handleJoinStart))
	mux.HandleFunc("/identity/join/status", guardLocal(d.handleJoinStatus))
	mux.HandleFunc("/identity/join/confirm", guardLocal(d.handleJoinConfirm))
	mux.HandleFunc("/machines/add/start", guardLocal(d.handleAddStart))
	mux.HandleFunc("/machines/add/confirm", guardLocal(d.handleAddConfirm))
	mux.HandleFunc("/machines/rename", guardLocal(d.handleMachineRename))
	// Adding a cloud environment, whose value is shown only in this route's response
	// (D-246, a cloud environment is added from the machines page).
	mux.HandleFunc("/machines/cloud/add", guardLocal(d.handleCloudAdd))
	// Removing a machine, and certifying a new shared key with the phrase typed into
	// the page (D-220; D-223, the recovery phrase is typed only into the daemon's
	// browser page).
	mux.HandleFunc("/machines/retire/ask", guardLocal(d.handleRetireAsk))
	mux.HandleFunc("/machines/remove/propose", guardLocal(d.handleRemovePropose))
	mux.HandleFunc("/machines/remove", guardLocal(d.handleRemove))
	mux.HandleFunc("/machines/newkey/preview", guardLocal(d.handleNewKeyPreview))
	mux.HandleFunc("/machines/newkey", guardLocal(d.handleNewKey))
	mux.HandleFunc("/identity/passkey/create", guardLocal(d.handlePasskeyCreate))
	mux.HandleFunc("/identity/custody", guardLocal(d.handleCustodySign))
	mux.HandleFunc("/identity/passkey/created", guardLocal(d.handlePasskeyCreated))
	mux.HandleFunc("/identity/passkey/signed", guardLocal(d.handlePasskeySigned))
	mux.HandleFunc("/identity/passkey/recover", guardLocal(d.handlePasskeyRecover))
	mux.HandleFunc("/identity/passkey/identified", guardLocal(d.handlePasskeyIdentified))
	mux.HandleFunc("/identity/move/start", guardLocal(d.handleMoveStart))
	mux.HandleFunc("/identity/move/finish", guardLocal(d.handleMoveFinish))
	mux.HandleFunc("/identity/move/afresh", guardLocal(d.handleMoveFinish))
	mux.HandleFunc("/machines/newkey/passkey", guardLocal(d.handlePasskeyNewKey))
}

func (d *Daemon) selfPeerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/self/add", d.handleMachineAdd)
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
	_, _ = w.Write([]byte(identityPageSrc))
}

// --- what the page shows ---

type machineView struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
	Serial  uint64 `json:"serial"`
	// Kind is "machine", or "cloud" for a cloud environment's key (D-246).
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
	// Move is how a move to a passkey stands, for a user whose identity came from a
	// recovery phrase (D-331).
	Move *moveState `json:"move,omitempty"`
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
	// Statement is where the operator of the user's own domain departs from cogmer's
	// commitments, which the user's colleagues are shown too (D-380). It is empty for an
	// operator that departs from none.
	Statement string `json:"statement,omitempty"`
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
	st := identityState{Hostname: hostname(), Machine: id.PeerID, Domain: d.domain(), Cloud: d.isCloudSession()}
	if !id.HasUser() {
		return st
	}
	_, _, have, _ := loadSharedKeyIn(d.homeDirectory())
	st.HasUser, st.User, st.UserName, st.DisplayName, st.CanCertify = true, id.User, PeerName(id.User), id.UserDisplayName, have
	st.Passkey = IsP256ID(id.User)
	if st.Passkey {
		if ms, ok := d.members.UserState(id.User, nil).Machines[id.PeerID]; !ok || !ms.Current {
			st.Suspended = true
		}
	}
	st.Move = d.moveView()
	st.Machines = d.machineViews()
	st.NeedsCustody = st.Passkey && !st.Cloud && id.Chain != nil && id.Chain.Machine.Kind == KindMachine && id.Chain.Custody == nil
	if id.Chain != nil && id.Chain.Domain != nil {
		st.Statement = id.Chain.Domain.Statement
	}
	return st
}

// machineViews is the user's machines as this machine knows them, by serial, with
// whether each can be reached from here (D-231, a user's machines are managed from
// one command that opens the view).
func (d *Daemon) machineViews() []machineView {
	id := d.id
	certs, current := d.members.displayCerts(id.User)
	var out []machineView
	for key, c := range certs {
		v := machineView{Machine: key, Name: c.Name, Serial: c.Serial, Kind: c.Kind, Self: key == id.PeerID, Current: current[key]}
		// A cloud key listens nowhere, since each of its sessions has a key of its own.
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
	// Custody and Holder are the user's answer to where this machine runs, which the
	// passkey signs (D-373, the user's passkey attests where each of their machines runs):
	// "controlled", the default, or "held" with who holds the computer.
	Custody string `json:"custody,omitempty"`
	Holder  string `json:"holder,omitempty"`
}

type identityResult struct {
	Status string `json:"status,omitempty"`
	User   string `json:"user,omitempty"`
	Error  string `json:"error,omitempty"`
}

// cloudNoPhrase is the page's answer, in a cloud session, to anything that would take
// or show the recovery phrase or make an identity, since a cloud session's container
// is not a place the user controls (D-223) and its identity comes from its cloud value
// (D-246).
const cloudNoPhrase = "This is a cloud session, which never takes your recovery phrase and takes its identity from the cloud value in its environment."

// becomeUser makes this machine one of user's: the shared key in shared.key, the
// chain in identity.json and membership.db, and the daemon presenting the chain from
// its next handshake. It is the last step of creating a user, adding a machine and
// recovering.
func (d *Daemon) becomeUser(user, display string, chain Chain, shared ed25519.PrivateKey, version uint64) error {
	d.withStamp(&chain)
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
	next.MachineID = chain.Machine.Name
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
	// The rooms this machine joined before it had a user identity are carried into it,
	// so that upgrading costs no room (D-243, a room from before user identities takes
	// one guest list, founded by the users whose machines wrote its turns).
	d.carryRooms()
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

// --- recovering from the phrase ---

type recoverRequest struct {
	Phrase      string `json:"phrase"`
	DisplayName string `json:"displayName"`
	MachineName string `json:"machineName"`
}

// handleIdentityRecover takes the phrase, derives the master key, certifies a new
// shared key one version above the highest this machine can learn of, certifies this
// machine under it, and drops the master key (D-223; D-234, a machine not certified
// under the current shared key is suspended until it is certified again). A machine
// that holds no record of the user has learned of no version, and takes 2, since the
// user's first machine took 1. Every machine not certified again is suspended by the
// rule Resolve already applies, so recovery names none of them.
func (d *Daemon) handleIdentityRecover(w http.ResponseWriter, r *http.Request) {
	var req recoverRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if d.isCloudSession() {
		req.Phrase = ""
		writeJSON(w, identityResult{Error: cloudNoPhrase})
		return
	}
	p, err := ParsePhrase(req.Phrase)
	req.Phrase = ""
	if err != nil {
		writeJSON(w, identityResult{Error: "The phrase does not read: " + err.Error() + "."})
		return
	}
	defer func() { p = Phrase{} }()
	user := p.UserID()
	id := d.id
	if id.HasUser() && id.User != user {
		writeJSON(w, identityResult{Error: "This machine already speaks for a different user, and the phrase is not theirs."})
		return
	}
	display := sanitizeName(req.DisplayName)
	if id.HasUser() {
		display = firstNonEmpty(display, id.UserDisplayName)
	}
	machine := sanitizeName(req.MachineName)
	if machine == "" && id.HasUser() {
		machine = id.Chain.Machine.Name
	}
	if display == "" {
		writeJSON(w, identityResult{Error: "Give the name your colleagues will see."})
		return
	}
	if machine == "" {
		writeJSON(w, identityResult{Error: "Give this machine a name."})
		return
	}
	rs, _, _ := d.members.IdentityRecords(user)
	version := uint64(2)
	for _, c := range rs.Shared {
		if c.Version < maxSharedVersion && c.Version+1 > version {
			version = c.Version + 1
		}
	}
	master := p.MasterKey()
	defer zero(master)
	sharedPub, shared, err := ed25519.GenerateKey(nil)
	if err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	chain := Chain{
		Shared: CertifySharedKey(master, version, sharedPub),
		Machine: CertifyMachine(shared, user, version, id.private.Public().(ed25519.PublicKey), KindMachine,
			machine, d.members.highestSerial(user)+1),
	}
	zero(master)
	if err := d.becomeUser(user, display, chain, shared, version); err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	writeJSON(w, identityResult{Status: "recovered", User: user})
}

// --- renaming a machine ---

type renameRequest struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
}

// handleMachineRename certifies a machine of the user again, under its key and the
// current shared key, with a new name and the next serial (D-231). The renamed
// machine takes the certificate as its own chain when it next exchanges lists with
// this one, and its turns carry the new name from then (D-233).
func (d *Daemon) handleMachineRename(w http.ResponseWriter, r *http.Request) {
	var req renameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	name := sanitizeName(req.Name)
	if name == "" {
		writeJSON(w, identityResult{Error: "Give the machine a name."})
		return
	}
	if err := d.certifyMachine(req.Machine, name); err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	d.refreshOwnChain()
	writeJSON(w, identityResult{Status: "renamed"})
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
	next.MachineID = chain.Machine.Name
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return
	}
	d.id = &next
	d.tls.reset()
}
