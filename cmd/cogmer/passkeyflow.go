package main

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"
)

// The daemon's half of the round trip through the signing page (D-309, a user's master
// key is a passkey for their domain's site). The daemon's page sends the user to the
// signing page with a record, the signing page shows it and has the passkey sign its
// hash, and sends the user back to the daemon's page with the assertion, which the page
// posts here. The daemon chooses every record, and a record it did not make waits for
// nothing here, so an assertion over anything else is refused.

// passkeyTTL bounds how long a record waits for the passkey to sign it.
const passkeyTTL = 30 * time.Minute

// passkeyAct is an act's records waiting for the passkey, one at a time, and what the
// daemon does once all of them are signed.
type passkeyAct struct {
	created time.Time
	// queue is the records still to sign, the first being the one on the page now.
	queue []any
	// signed is the records signed so far, in the order they were made.
	signed []any
	finish func(signed []any) (any, error)
}

// pendingPasskeyCreate is an identity waiting for its passkey to be made.
type pendingPasskeyCreate struct {
	created          time.Time
	display, machine string
	// where is where the machine runs, which the passkey signs after the first certificate
	// (D-373, the user's passkey attests where each of their machines runs).
	where string
	// shared and machinePriv are the first shared key and the machine's key, made before the
	// passkey so that the signing page can be sent the records it signs, with only the user
	// left for it to fill in, and make the passkey and sign them in one visit (D-309).
	shared, machinePriv ed25519.PrivateKey
	// serial is the serial of the machine's counter that its custody record carries, recorded
	// before the record goes to the signing page (D-445, a machine's certificate is the custody
	// record its user's passkey signs).
	serial uint64
}

// startPasskeyCreate makes the first shared key and the machine's key of an identity about to
// be made, and gives what the page sends the user to the signing page with: the records the
// passkey signs once it is made, the first certificate and the machine's custody record, each
// with its user left empty for the signing page to fill in from the new passkey's key.
func (d *Daemon) startPasskeyCreate(pc *pendingPasskeyCreate) (passkeyPage, error) {
	sharedPub, shared, err := ed25519.GenerateKey(nil)
	if err != nil {
		return passkeyPage{}, err
	}
	// A new user takes this machine's key.
	machinePriv := d.id.private
	serial, err := d.takeCustodySerial()
	if err != nil {
		return passkeyPage{}, err
	}
	pc.created, pc.shared, pc.machinePriv, pc.serial = time.Now(), shared, machinePriv, serial
	machineKey := PeerIDFromPublic(machinePriv.Public().(ed25519.PublicKey))
	d.flows.mu.Lock()
	d.flows.passkeyCreate = pc
	d.flows.mu.Unlock()
	return passkeyPage{Status: "create", Create: pc.display, Templates: []any{
		NewPasskeySharedCert("", nil, nil, sharedPub), NewCustody("", machineKey, pc.machine, serial, pc.where),
	}}, nil
}

// passkeyPage is what the daemon's page needs to send the user to the signing page for
// one record: the record, the certificate it disowns when it disowns one, and the
// passkey's credential, so that the browser offers that passkey alone.
type passkeyPage struct {
	Status     string `json:"status,omitempty"`
	Record     any    `json:"record,omitempty"`
	Disowned   any    `json:"disowned,omitempty"`
	Credential string `json:"credential,omitempty"`
	Create     string `json:"create,omitempty"` // the passkey's name, when one is to be made
	// Templates are the records the passkey signs as soon as it is made, with the user for the
	// signing page to fill in (D-309).
	Templates []any `json:"templates,omitempty"`
	// Retires is the retirement of a restored machine's old key, which the passkey signs with the
	// custody record in Record, over the restore record the signing page builds from the two
	// (D-397).
	Retires *Removal `json:"retires,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// restorePair is the custody record of a restored machine's new key and the retirement of its
// old key, which one passkey assertion signs over the restore record that names both (D-367, a
// machine restored from a copy taken while it ran is given a new key, and its old key is retired
// with every event it signed still counting; D-397, a first run's records are signed by one
// passkey assertion over a record that names each of their hashes).
type restorePair struct {
	Custody    MachineCustody
	Retirement Removal
}

// record is the restore record that names the pair's two hashes.
func (p restorePair) record() RestoreRecord {
	return RestoreRecord{Scheme: restoreScheme, Custody: HashString(p.Custody.Hash()), Retires: HashString(p.Retirement.Hash())}
}

// signed is the pair with the assertion a gave over its restore record, once the assertion
// verifies for user over both records. The custody record carries the machine's own signature
// already, since the machine signs it when it builds it.
func (p restorePair) signed(a Assertion, user string) (restorePair, error) {
	rec := p.record()
	a.FirstRun, a.Restore = nil, &rec
	c, r := p.Custody, p.Retirement
	ca, ra := a, a
	c.Assertion, r.Assertion = &ca, &ra
	if r.User != user || c.User != user {
		return p, errors.New("the records waiting are for another user")
	}
	if err := c.VerifyFor(user, c.Machine); err != nil {
		return p, fmt.Errorf("The passkey's signature on where this machine runs was refused: %v.", err)
	}
	if err := r.Verify(); err != nil {
		return p, fmt.Errorf("The passkey's signature on the retirement of this machine's old key was refused: %v.", err)
	}
	return restorePair{Custody: c, Retirement: r}, nil
}

func recordChallenge(rec any) (string, error) {
	switch r := rec.(type) {
	case restorePair:
		return HashString(r.record().Hash()), nil
	case SharedKeyCert:
		return HashString(r.Hash()), nil
	case Removal:
		return HashString(r.Hash()), nil
	case MachineCustody:
		return HashString(r.Hash()), nil
	}
	return "", fmt.Errorf("%T is not a record a passkey signs", rec)
}

// awaitPasskey has the act wait for its first record's signature, and gives the page
// what it sends the user to the signing page with.
func (d *Daemon) awaitPasskey(act *passkeyAct, credential string) (passkeyPage, error) {
	ch, err := recordChallenge(act.queue[0])
	if err != nil {
		return passkeyPage{}, err
	}
	d.flows.mu.Lock()
	if d.flows.passkey == nil {
		d.flows.passkey = map[string]*passkeyAct{}
	}
	for k, v := range d.flows.passkey {
		if time.Since(v.created) > passkeyTTL {
			delete(d.flows.passkey, k)
		}
	}
	d.flows.passkey[ch] = act
	d.flows.mu.Unlock()
	req := passkeyPage{Status: "sign", Record: act.queue[0], Credential: credential}
	if p, ok := act.queue[0].(restorePair); ok {
		req.Record, req.Retires = p.Custody, &p.Retirement
	}
	if c, ok := act.queue[0].(SharedKeyCert); ok && c.Disowns != "" {
		if first, ok := d.ownSharedCert(c.Disowns); ok {
			req.Disowned = first
		}
	}
	return req, nil
}

// ownSharedCert is the user's shared-key certificate whose hash is h, as this machine
// holds it.
func (d *Daemon) ownSharedCert(h string) (SharedKeyCert, bool) {
	rs, _, err := d.members.IdentityRecords(d.id.User)
	if err != nil {
		return SharedKeyCert{}, false
	}
	for _, c := range rs.Shared {
		if HashString(c.Hash()) == h {
			return c, true
		}
	}
	return SharedKeyCert{}, false
}

// passkeySigned is what the signing page hands back, as the daemon's page posts it.
type passkeySigned struct {
	Credential        string `json:"id"`
	AuthenticatorData string `json:"authenticatorData"`
	ClientDataJSON    string `json:"clientDataJSON"`
	Signature         string `json:"signature"`
}

// takeAssertion verifies an assertion over the record waiting for it, and gives the act
// with that record signed. The act stops waiting under that record's hash either way.
func (d *Daemon) takeAssertion(req passkeySigned, user string) (*passkeyAct, error) {
	cdj, err := b64Strict.DecodeString(req.ClientDataJSON)
	if err != nil {
		return nil, errors.New("the signing page's answer does not read")
	}
	var cd clientData
	if err := json.Unmarshal(cdj, &cd); err != nil {
		return nil, errors.New("the signing page's answer does not read")
	}
	d.flows.mu.Lock()
	act, ok := d.flows.passkey[cd.Challenge]
	delete(d.flows.passkey, cd.Challenge)
	d.flows.mu.Unlock()
	if !ok || time.Since(act.created) > passkeyTTL {
		return nil, errors.New("Nothing here was waiting for that signature. Start again from this page.")
	}
	a := &Assertion{AuthenticatorData: req.AuthenticatorData, ClientDataJSON: req.ClientDataJSON, Signature: req.Signature}
	rec := act.queue[0]
	switch r := rec.(type) {
	case SharedKeyCert:
		r.Assertion = a
		if r.User != user {
			return nil, errors.New("the record waiting is for another user")
		}
		if err := r.Verify(); err != nil {
			return nil, fmt.Errorf("The passkey's signature was refused: %v. If your device offered more than one cogmer passkey, choose the one you made cogmer with.", err)
		}
		rec = r
	case Removal:
		r.Assertion = a
		if err := r.Verify(); err != nil {
			return nil, fmt.Errorf("The passkey's signature was refused: %v.", err)
		}
		rec = r
	case restorePair:
		p, err := r.signed(*a, user)
		if err != nil {
			return nil, err
		}
		rec = p
	case MachineCustody:
		r.Assertion = a
		if r.User != user {
			return nil, errors.New("the record waiting is for another user")
		}
		// A record of another machine waits for that machine's own signature, which it gives once
		// the passkey has signed (D-445, a machine's certificate is the custody record its user's
		// passkey signs).
		if err := r.verifyPasskey(user, r.Machine); err != nil {
			return nil, fmt.Errorf("The passkey's signature was refused: %v.", err)
		}
		rec = r
	}
	act.queue = act.queue[1:]
	act.signed = append(act.signed, rec)
	return act, nil
}

// handlePasskeySigned takes what the signing page handed back. The act's next record
// goes to the signing page in turn, and once the last is signed the act is done.
func (d *Daemon) handlePasskeySigned(w http.ResponseWriter, r *http.Request) {
	var req passkeySigned
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// A passkey being made, for a new user, a recovery or a move, signs for the user it
	// is; any other act signs for this machine's user.
	user := d.id.User
	d.flows.mu.Lock()
	if d.flows.passkeyUser != "" {
		user = d.flows.passkeyUser
	}
	d.flows.mu.Unlock()
	act, err := d.takeAssertion(req, user)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	if len(act.queue) > 0 {
		next, err := d.awaitPasskey(act, req.Credential)
		if err != nil {
			writeJSON(w, passkeyPage{Error: err.Error()})
			return
		}
		writeJSON(w, next)
		return
	}
	res, err := act.finish(act.signed)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, res)
}

// handlePasskeyCreate starts a user identity made with a passkey: the page sends the
// user to the signing page to make the passkey, which hands back its public key.
func (d *Daemon) handlePasskeyCreate(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if d.isTask() {
		writeJSON(w, passkeyPage{Error: cloudNoPhrase})
		return
	}
	if d.id.HasUser() {
		writeJSON(w, passkeyPage{Error: d.speaksForUser()})
		return
	}
	// The name colleagues see may be left for the signing page, which asks it only of a user who
	// says they are new to cogmer (D-426, the signing page asks whether the user is new to cogmer
	// before it asks for a passkey), and hands it back with the passkey it names.
	display, machine := sanitizeName(req.DisplayName), sanitizeName(req.MachineName)
	if machine == "" {
		writeJSON(w, passkeyPage{Error: "Give this machine a name."})
		return
	}
	// A user is made only under a domain cogmer's root has certified (D-356, the root
	// certifies an operator's domain and key for a period).
	if _, err := d.certifiedDomain(r.Context()); err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	page, err := d.startPasskeyCreate(&pendingPasskeyCreate{display: display, machine: machine, where: d.custodyAnswer()})
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, page)
}

// passkeyCreated is the passkey's credential and public key, as the signing page hands
// them back, with its one assertion over the first-run record that names the first
// certificate and the custody record it was sent (D-397, a first run's records are signed by
// one passkey assertion over a record that names each of their hashes), and the hash of the
// cloud task's certificate the same assertion approves, when the first run started from a
// task's page.
type passkeyCreated struct {
	Credential string          `json:"id"`
	PublicKey  string          `json:"publicKey"`
	Signed     []passkeySigned `json:"signed"`
	Task       string          `json:"task,omitempty"`
	// Accepts is the hash of the acceptance of an invitation link the same assertion signs, when
	// the user opened one before they had an identity (D-404).
	Accepts string `json:"accepts,omitempty"`
	// Name is the name colleagues will see, when the signing page asked it of a user new to cogmer
	// rather than the page that sent the user there.
	Name string `json:"name,omitempty"`
}

// handlePasskeyCreated takes the passkey the signing page made, makes shared key 1
// and its certificate, and sends the user to sign it: the identity is made when the
// passkey signs its first certificate (D-309).
func (d *Daemon) handlePasskeyCreated(w http.ResponseWriter, r *http.Request) {
	var req passkeyCreated
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d.flows.mu.Lock()
	pc := d.flows.passkeyCreate
	d.flows.mu.Unlock()
	if pc == nil || time.Since(pc.created) > passkeyTTL || d.id.HasUser() {
		writeJSON(w, passkeyPage{Error: "Nothing here was waiting for a passkey. Start again from this page."})
		return
	}
	display := pc.display
	if display == "" {
		display = sanitizeName(req.Name)
	}
	if display == "" {
		writeJSON(w, passkeyPage{Error: "The signing page handed back no name for your colleagues to see. Start again from this page."})
		return
	}
	user, err := userFromSPKI(req.PublicKey, d.domain())
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	if _, err := b64Strict.DecodeString(req.Credential); err != nil || req.Credential == "" {
		writeJSON(w, passkeyPage{Error: "The signing page handed back no passkey."})
		return
	}
	shared, machinePriv := pc.shared, pc.machinePriv
	cert := NewPasskeySharedCert(user, nil, nil, shared.Public().(ed25519.PublicKey))
	credential := req.Credential
	machineKey := PeerIDFromPublic(machinePriv.Public().(ed25519.PublicKey))
	cust := NewCustody(user, machineKey, pc.machine, pc.serial, pc.where)
	// The signing page made the passkey and signed both records with one assertion in the same
	// visit, so the identity is made here once it verifies, for the user the new passkey's key is.
	if len(req.Signed) != 1 {
		writeJSON(w, passkeyPage{Error: "The signing page handed back the passkey without signing your first key and where this machine runs. Start again from this page."})
		return
	}
	fr := FirstRun{Scheme: firstRunScheme, Shared: HashString(cert.Hash()), Custody: HashString(cust.Hash()), Task: req.Task, Accepts: req.Accepts}
	if cert, err = signedCert(cert, req.Signed[0], user, &fr); err == nil {
		cust, err = signedCustody(cust, req.Signed[0], user, &fr, machinePriv)
	}
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	// The new user counts with colleagues only with a stamp from cogmer's stamp service, which
	// stamps a user only while the user's domain is certified (D-370, a passkey user counts
	// only with a stamp from cogmer's stamp service, which stamps only for a domain the root
	// certifies).
	stamp, err := requestStamp(r.Context(), user)
	if err != nil {
		writeJSON(w, passkeyPage{Error: "cogmer's stamp service did not stamp this new user, so colleagues would not accept it: " + err.Error()})
		return
	}
	c := cert
	chain := Chain{Shared: c,
		Machine: CertifyMachine(shared, user, 1, machinePriv.Public().(ed25519.PublicKey), KindMachine, pc.machine, 1),
		Stamp:   &stamp, Custody: &cust}
	d.flows.mu.Lock()
	d.flows.passkeyCreate, d.flows.passkeyUser = nil, ""
	d.flows.mu.Unlock()
	d.members.markKeyNotice(user, c.Hash(), "made")
	if err := d.becomeUser(user, display, chain, shared, 1); err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	if err := d.setPasskey(credential); err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	d.publishChain()
	log.Printf("identity: made user %.24s with a passkey", user)
	d.notify()
	writeJSON(w, identityResult{Status: "created", User: user})
}

// signedCert is the first certificate with the assertion the signing page gave over the first-run
// record fr, or over the certificate itself when fr is nil, once the assertion verifies for user.
func signedCert(c SharedKeyCert, s passkeySigned, user string, fr *FirstRun) (SharedKeyCert, error) {
	c.Assertion = &Assertion{AuthenticatorData: s.AuthenticatorData, ClientDataJSON: s.ClientDataJSON, Signature: s.Signature, FirstRun: fr}
	if c.User != user {
		return c, errors.New("the record signed is for another user")
	}
	if err := c.Verify(); err != nil {
		return c, fmt.Errorf("The passkey's signature on your first key was refused: %v.", err)
	}
	return c, nil
}

// signedCustody is the machine's custody record with the assertion the signing page gave over the
// first-run record fr, or over the record itself when fr is nil, once the assertion verifies for
// user, and then with the signature of priv, the machine's key, which signs only once the passkey
// has (D-397, a first run's records are signed by one passkey assertion over a record that names
// each of their hashes; D-445, a machine's certificate is the custody record its user's passkey
// signs).
func signedCustody(c MachineCustody, s passkeySigned, user string, fr *FirstRun, priv ed25519.PrivateKey) (MachineCustody, error) {
	c.Assertion = &Assertion{AuthenticatorData: s.AuthenticatorData, ClientDataJSON: s.ClientDataJSON, Signature: s.Signature, FirstRun: fr}
	if err := c.verifyPasskey(user, c.Machine); err != nil {
		return c, fmt.Errorf("The passkey's signature on where this machine runs was refused: %v.", err)
	}
	c = c.SignedBy(priv)
	if err := c.VerifyFor(user, c.Machine); err != nil {
		return c, fmt.Errorf("This machine's signature on where it runs was refused: %v.", err)
	}
	return c, nil
}

// userFromSPKI is the user identifier of the public key a browser returned for a new
// passkey of domain, which is P-256 or refused.
func userFromSPKI(s, domain string) (string, error) {
	raw, err := b64Strict.DecodeString(s)
	if err != nil {
		return "", errors.New("the signing page handed back no public key")
	}
	pk, err := x509.ParsePKIXPublicKey(raw)
	if err != nil {
		return "", errors.New("the passkey's public key does not read")
	}
	ec, ok := pk.(*ecdsa.PublicKey)
	if !ok {
		return "", errors.New("the passkey's key is not on P-256")
	}
	return UserIDFromPublic(ec, domain)
}

// setPasskey records the passkey's credential in identity.json, so that the signing
// page asks the browser for that passkey alone.
func (d *Daemon) setPasskey(credential string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	next.Passkey = credential
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return err
	}
	d.id = &next
	return nil
}

// passkeyNewKeyRequest is the machines page's request for a new shared key that the
// passkey certifies, with the version of the first key the user did not make, after
// the last one they did: the new certificate disowns that key and every one after it
// (D-314, a user can disown a shared key they did not make). 0 disowns nothing.
type passkeyNewKeyRequest struct {
	newKeyRequest
	DisownFrom uint64 `json:"disownFrom"`
}

// handlePasskeyNewKey makes a new shared key for a passkey's user and sends the user to
// sign its certificate, which follows the current one.
func (d *Daemon) handlePasskeyNewKey(w http.ResponseWriter, r *http.Request) {
	var req passkeyNewKeyRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) {
		writeJSON(w, passkeyPage{Error: "This machine's user has no passkey."})
		return
	}
	plan, err := d.planNewKey(req.Machines)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	cur, ok := plan.st.SharedCerts[plan.st.Current]
	if !ok {
		writeJSON(w, passkeyPage{Error: "This machine holds no shared-key certificate of yours to follow."})
		return
	}
	cert := SharedKeyCert{Scheme: passkeySharedScheme, User: id.User, Version: plan.version,
		SharedKey: PeerIDFromPublic(plan.shared.Public().(ed25519.PublicKey)), Previous: HashString(cur)}
	if req.DisownFrom > 0 {
		first, ok := plan.st.SharedCerts[req.DisownFrom]
		if !ok || req.DisownFrom > plan.st.Current {
			writeJSON(w, passkeyPage{Error: fmt.Sprintf("You have no key of version %d to disown.", req.DisownFrom)})
			return
		}
		cert.Disowns = HashString(first)
	}
	act := &passkeyAct{created: time.Now(), queue: []any{cert}, finish: func(signed []any) (any, error) {
		res, err := d.finishNewKey(plan, signed[0].(SharedKeyCert))
		if err == nil {
			d.publishChain()
		}
		return res, err
	}}
	next, err := d.awaitPasskey(act, id.Passkey)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, next)
}
