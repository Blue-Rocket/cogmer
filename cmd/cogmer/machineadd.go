package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

// --- adding a machine with the passkey alone (D-398) ---
//
// A new machine's page sends the user to the signing page, where the user's passkey, if they have
// one, signs the custody record of the new machine's key (D-373, the user's passkey attests where
// each of their machines runs). The new machine then dials one of the user's machines, presenting in
// its TLS certificate that record in place of a chain, and the machine it reaches, finding its own
// user's passkey behind the record, certifies the new machine with the shared key and sends it, over
// the same pinned connection, the shared key, the user's machines with their addresses and every
// record of the user, the copied lists among them (D-228). A user with no passkey makes one on the
// same visit to the signing page instead (D-397).

// joinWithin bounds how long the new machine spends reaching the user's machines.
const joinWithin = 45 * time.Second

// machineDelivery is what the adding machine sends the machine it added: the user,
// the name colleagues see, the shared key and its version, the new machine's chain,
// every record of the user, and where each of the user's machines listens (D-398).
type machineDelivery struct {
	User          string        `json:"user"`
	DisplayName   string        `json:"displayName"`
	SharedVersion uint64        `json:"sharedVersion"`
	SharedKey     string        `json:"sharedKey"`
	Chain         Chain         `json:"chain"`
	Records       []selfRecord  `json:"records"`
	Machines      []machineAddr `json:"machines"`
	// Passkey is the credential of the user's passkey, which the machine added keeps
	// so that it asks the browser for that passkey alone.
	Passkey string `json:"passkey,omitempty"`
}

// acceptDelivery makes this machine one of the user's from what the adding machine
// sent: the chain must certify this machine's own key for the user whose machine ran
// the exchange, and the shared key must be the one the chain names.
func (d *Daemon) acceptDelivery(del machineDelivery, adderUser string) error {
	if del.User == "" || del.User != adderUser {
		return errors.New("the delivery is for a user other than the one whose machine ran the exchange")
	}
	if _, err := del.Chain.Verify(del.User, d.id.PeerID); err != nil {
		return fmt.Errorf("the certificate for this machine does not verify: %w", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(del.SharedKey)
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return errors.New("the shared key is not an Ed25519 private key")
	}
	shared := ed25519.PrivateKey(raw)
	if PeerIDFromPublic(shared.Public().(ed25519.PublicKey)) != del.Chain.Shared.SharedKey || del.SharedVersion != del.Chain.Shared.Version {
		return errors.New("the shared key is not the one the certificate names")
	}
	for _, rec := range del.Records {
		if _, _, err := d.members.PutIdentityRecord(rec.Kind, del.User, rec.Body); err != nil {
			log.Printf("add: a record of the user was not kept: %v", err)
		}
	}
	if err := d.becomeUser(del.User, sanitizeName(del.DisplayName), del.Chain, shared, del.SharedVersion); err == nil && del.Passkey != "" {
		err = d.setPasskey(del.Passkey)
	}
	if err != nil {
		return err
	}
	d.recordMachineAddrs(del.Machines)
	if err := d.members.ApplyUserLists(d.id); err != nil {
		log.Printf("add: the user's lists were not all applied: %v", err)
	}
	d.notify()
	return nil
}

// joinRequest is what the new machine asks of one of the user's machines: the name it is to carry,
// and where it listens, which the connection is pinned to its key whatever the address. The custody
// record that admits it is in its TLS certificate.
type joinRequest struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint,omitempty"`
}

// handleSelfJoin answers a new machine whose certificate carries a custody record that this
// machine's own user's passkey signed for the certificate's key: it certifies the machine with the
// shared key and sends it what it needs (D-398). A key the user's records remove, retire or disown is
// refused, and so is a suspended machine that presents a custody record this machine already holds,
// since only a record the passkey signed again shows that the user asked for it back.
func (d *Daemon) handleSelfJoin(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	cert := r.TLS.PeerCertificates[0]
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	machine := PeerIDFromPublic(pub)
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) {
		http.Error(w, "this machine adds no machine: its user has no passkey", http.StatusForbidden)
		return
	}
	cust, err := certJoining(cert)
	if err != nil || cust == nil {
		http.Error(w, "the new machine presents no custody record", http.StatusUnauthorized)
		return
	}
	if err := cust.VerifyFor(id.User, machine); err != nil {
		http.Error(w, "the custody record is not this user's passkey's word on this key: "+err.Error(), http.StatusForbidden)
		return
	}
	var req joinRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	name := sanitizeName(req.Name)
	if name == "" {
		http.Error(w, "the new machine gave no name", http.StatusBadRequest)
		return
	}
	if why := d.joinRefusal(machine, *cust); why != "" {
		http.Error(w, why, http.StatusForbidden)
		return
	}
	del, err := d.deliveryFor(machine, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The record the passkey signed is kept as one from the new machine's chain would be, so that
	// this machine knows at once where the new one runs.
	if body, err := json.Marshal(cust); err == nil {
		if _, _, err := d.members.PutIdentityRecord(RecordCustody, d.id.User, body); err != nil {
			log.Printf("add: the record of where %s runs was not kept: %v", name, err)
		}
	}
	if req.Endpoint != "" {
		if err := d.members.SetMachineEndpoint(machine, d.id.User, req.Endpoint); err != nil {
			log.Printf("add: could not record where %s listens: %v", name, err)
		}
	}
	log.Printf("add: %s joined as %s with its user's passkey", PeerName(machine), name)
	d.notify()
	writeJSON(w, del)
}

// joinRefusal says why a machine that presents cust may not join, or is empty when it may.
func (d *Daemon) joinRefusal(machine string, cust MachineCustody) string {
	st := d.members.UserState(d.id.User, nil)
	ms, known := st.Machines[machine]
	switch {
	case !known:
		return ""
	case ms.Removed || ms.Retired || ms.Disowned:
		return "this machine was removed from the user's machines, and joins again only as a new machine"
	case ms.Current:
		return "this machine is already one of the user's"
	}
	for _, held := range d.members.custodyRecords(d.id.User, machine) {
		if held.Assertion != nil && cust.Assertion != nil && held.Assertion.Signature == cust.Assertion.Signature {
			return "this machine is suspended, and joins again only with a record the user's passkey signs again"
		}
	}
	return ""
}

// custodyRecords is every custody record of machine that this machine keeps for user.
func (m *Membership) custodyRecords(user, machine string) []MachineCustody {
	rows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordCustody)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []MachineCustody
	for rows.Next() {
		var body string
		var c MachineCustody
		if rows.Scan(&body) == nil && json.Unmarshal([]byte(body), &c) == nil && c.Machine == machine {
			out = append(out, c)
		}
	}
	return out
}

// joinEndpoint is where the new machine dials one of the user's machines: where this machine has
// recorded it listens, or the relay of the user's domain, where every machine of a passkey user
// registers by its key (D-342, a machine is reached through its domain's relay or at a hosted
// machine's certified public name). A test replaces it.
var joinEndpoint = func(d *Daemon, machine string) string {
	if e, _ := d.members.MachineEndpoint(machine); e != "" {
		return e
	}
	pub, err := PublicFromPeerID(machine)
	if err != nil {
		return ""
	}
	return relayEndpoint(pub, d.domain())
}

// joinThrough asks one of the user's machines, at endpoint, to add this machine under name,
// presenting cust, and gives what it sent. When hosted names the machine's public name, the
// machine is woken first (D-350, a sender wakes a hosted machine before a request that must
// reach it), since this machine holds none of its user's records to find the name in.
func (d *Daemon) joinThrough(machine, endpoint, name string, cust MachineCustody, hosted *HostedLink) (machineDelivery, error) {
	conf, err := d.joiningClientConfig(machine, cust)
	if err != nil {
		return machineDelivery{}, err
	}
	timeout, woken := 20*time.Second, false
	if hosted != nil && wakeOn() {
		d.sendWakeFor(*hosted)
		timeout, woken = wakeStartTimeout, true
	}
	client, err := clientFor(endpoint, timeout, conf)
	if err != nil {
		return machineDelivery{}, err
	}
	body, _ := json.Marshal(joinRequest{Name: name, Endpoint: d.advertised()})
	var resp *http.Response
	err = whileStarting(woken, func() error {
		var err error
		resp, err = client.Post(peerURL("/self/join"), "application/json", bytes.NewReader(body))
		return err
	})
	if err != nil {
		return machineDelivery{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<12))
		return machineDelivery{}, fmt.Errorf("%s", bytes.TrimSpace(text))
	}
	var del machineDelivery
	return del, json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&del)
}

// joinedRequest is what the signing page hands back when the user's passkey signed this machine's
// custody record: the assertion, the credential, the user this browser remembers, if it does, and
// the user's machines it remembers.
type joinedRequest struct {
	passkeySigned
	User     string   `json:"user,omitempty"`
	Machines []string `json:"machines,omitempty"`
}

// handlePasskeyJoined takes the passkey's signature of this machine's custody record, finds the user
// whose passkey made it, and has one of the user's machines add this one (D-398). The user is the one
// the page names or one the domain's copy of chains files under the credential, whose key the
// signature verifies under, and the machines asked are the ones the page remembers and the machines
// the copy files, hosted or not (D-402, every machine's certificate and custody record is filed with
// the domain's copy of chains).
func (d *Daemon) handlePasskeyJoined(w http.ResponseWriter, r *http.Request) {
	var req joinedRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d.flows.mu.Lock()
	pc := d.flows.passkeyCreate
	d.flows.mu.Unlock()
	if pc == nil || time.Since(pc.created) > passkeyTTL || d.id.HasUser() {
		writeJSON(w, identityResult{Error: "Nothing here was waiting for your passkey. Start again from this page."})
		return
	}
	machineKey := PeerIDFromPublic(pc.machinePriv.Public().(ed25519.PublicKey))
	var filed []filedChain
	if req.Credential != "" {
		filed, _ = taskLookup(d, req.Credential)
	}
	candidates := []string{}
	if req.User != "" {
		candidates = append(candidates, req.User)
	}
	for _, f := range filed {
		candidates = append(candidates, f.User)
	}
	var cust MachineCustody
	user := ""
	for _, c := range candidates {
		if _, dom, err := splitUserID(c); err != nil || dom != d.domain() || !IsP256ID(c) {
			continue
		}
		signed, err := signedCustody(NewCustody(c, machineKey, pc.machine, pc.serial, pc.where), req.passkeySigned, c, nil, pc.machinePriv)
		if err == nil {
			cust, user = signed, c
			break
		}
	}
	if user == "" {
		writeJSON(w, identityResult{Error: "Your passkey signed, but no cogmer user of " + d.domain() + " whose passkey it is is known: the signing page remembers none, and the domain's copy of signed keys holds none under that passkey."})
		return
	}
	res := d.joinUser(user, cust, pc.machine, req.Machines, filed)
	if res.Status == "joined" {
		d.flows.mu.Lock()
		d.flows.passkeyCreate = nil
		d.flows.mu.Unlock()
	}
	writeJSON(w, res)
}

// joinUser has one of user's machines add this one under name, presenting cust, the custody record
// of this machine's key that the user's passkey signed: the machines asked are those the page names
// and those the domain's copy of chains files for user under the passkey's credential, hosted or
// not (D-402, every machine's certificate and custody record is filed with the domain's copy of
// chains). It gives what the page is told: "joined" once a machine added this one, and "unanswered",
// with why, when none did.
func (d *Daemon) joinUser(user string, cust MachineCustody, name string, pageMachines []string, filed []filedChain) identityResult {
	machineKey := d.id.PeerID
	machines := []string{}
	seen := map[string]bool{}
	// hosted is the public name of each machine the copy files a hosted machine's certificates
	// for that this machine would accept now, which it is woken at.
	hosted := map[string]HostedLink{}
	add := func(m string) {
		if _, err := PublicFromPeerID(m); err == nil && !seen[m] && m != machineKey {
			seen[m] = true
			machines = append(machines, m)
		}
	}
	for _, m := range pageMachines {
		add(m)
	}
	for _, f := range filed {
		if f.User != user {
			continue
		}
		for _, h := range f.Hosting {
			if link, err := h.Verify(user, h.Machine.Machine); err == nil {
				add(h.Machine.Machine)
				if link.LiveAt(time.Now()) == nil && d.members.checkOperator(&link) == nil {
					hosted[h.Machine.Machine] = link
				}
			}
		}
		for _, m := range f.machineKeys() {
			add(m)
		}
	}
	deadline := time.Now().Add(joinWithin)
	var reasons []string
	for _, m := range machines {
		if time.Now().After(deadline) {
			break
		}
		endpoint := joinEndpoint(d, m)
		if endpoint == "" {
			continue
		}
		var link *HostedLink
		if l, ok := hosted[m]; ok {
			link = &l
		}
		del, err := d.joinThrough(m, endpoint, name, cust, link)
		if err != nil {
			reasons = append(reasons, PeerName(m)+": "+err.Error())
			continue
		}
		del.Chain.Custody = &cust
		if err := d.acceptDelivery(del, user); err != nil {
			reasons = append(reasons, PeerName(m)+": "+err.Error())
			continue
		}
		if err := d.members.SetMachineEndpoint(m, user, endpoint); err != nil {
			log.Printf("add: could not record where %s listens: %v", PeerName(m), err)
		}
		d.publishChain()
		return identityResult{Status: "joined", User: user}
	}
	msg := "None of your machines answered, so this machine was not added. Open cogmer on one of them, or wait for your hosted machine to start, and try again."
	if len(machines) == 0 {
		msg = "This browser remembers none of your machines, and " + d.domain() + " names none, so this machine has none to ask. Continue with your passkey from a browser where you used cogmer before, or recover with your passkey if you have lost every machine."
	}
	if len(reasons) > 0 {
		log.Printf("add: no machine of %s added this one: %v", PeerName(user), reasons)
	}
	return identityResult{Status: "unanswered", User: user, Error: msg}
}

// deliveryFor certifies the new machine and gathers what it is sent.
func (d *Daemon) deliveryFor(machine, name string) (machineDelivery, error) {
	id := d.id
	if err := d.certifyMachine(machine, name); err != nil {
		return machineDelivery{}, err
	}
	shared, version, _, err := loadSharedKeyIn(d.homeDirectory())
	if err != nil {
		return machineDelivery{}, err
	}
	certs, _ := d.members.displayCerts(id.User)
	cert, ok := certs[machine]
	if !ok {
		return machineDelivery{}, errors.New("the certificate made for the new machine was not kept")
	}
	rs, _, _ := d.members.IdentityRecords(id.User)
	var sharedCert *SharedKeyCert
	for i, c := range rs.Shared {
		if c.Version == version && c.SharedKey == PeerIDFromPublic(shared.Public().(ed25519.PublicKey)) {
			sharedCert = &rs.Shared[i]
		}
	}
	if sharedCert == nil {
		return machineDelivery{}, errors.New("this machine holds no certificate for its own shared key")
	}
	return machineDelivery{
		User: id.User, DisplayName: id.UserDisplayName, Passkey: id.Passkey,
		SharedVersion: version, SharedKey: base64.RawURLEncoding.EncodeToString(shared),
		Chain:    Chain{Shared: *sharedCert, Machine: cert, Stamp: id.Chain.Stamp},
		Records:  d.members.selfRecords(id.User),
		Machines: d.ownMachineAddrs(),
	}, nil
}
