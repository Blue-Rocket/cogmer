package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
)

// A passkey user's machine counts only with a custody record the user's passkey signed,
// which names the machine key, the name the user gave it, a serial and where it runs: on a
// computer the user controls, or on one their domain's operator hosts (D-373, the user's
// passkey attests where each of their machines runs). The passkey is the one key no operator
// holds, so no operator can say a machine it hosts is one the user controls. The record
// counts only with the signature of the machine key it names as well, over the same hash, so
// that a hostile script on the signing page can make a record that counts only for a key it
// holds (D-445, a machine's certificate is the custody record its user's passkey signs).

// custodyScheme is the custody record's scheme, among the records a passkey signs, which
// carry their scheme inside what is signed (D-330, a record the passkey signs is a
// WebAuthn assertion over the hash of its fields, its scheme among them).
const custodyScheme = 14

const (
	// CustodyControlled is a machine on a computer the user controls.
	CustodyControlled = "controlled"
	// CustodyHosted is a machine on a computer the operator of the user's own domain hosts,
	// which the record need not name, since an operator hosts only its own domain's users
	// (D-357, a hosted machine is marked by a certificate from its operator's key).
	CustodyHosted = "hosted"
)

// MachineCustody is the user's word, signed by their passkey, on one of their machines: its
// key, its name, where it runs and the serial that orders it among the machine's records
// (D-224, a conflict between identity records goes to the higher serial, then to the lowest
// hash). Signature is the machine key's signature over the record's hash, and Assertion the
// passkey's.
//
// User is empty in the record of a machine added with the passkey alone, which the signing page
// has the passkey sign before it knows whose passkey answers: its user is the passkey whose key
// verifies its assertion, which whatever carries the record names beside it, as a chain does in
// Chain.User (D-373, the user's passkey attests where each of their machines runs; D-330, a record
// the passkey signs is a WebAuthn assertion over the hash of its fields, its scheme among them).
type MachineCustody struct {
	Scheme    int        `json:"scheme"`
	User      string     `json:"user"`
	Machine   string     `json:"machine"`
	Name      string     `json:"name"`
	Serial    uint64     `json:"serial"`
	Where     string     `json:"where"`
	Signature string     `json:"signature,omitempty"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

// NewCustody is the custody record of machine, which carries no signature: its Hash is
// the challenge the passkey signs and what the machine key signs.
func NewCustody(user, machine, name string, serial uint64, where string) MachineCustody {
	return MachineCustody{Scheme: custodyScheme, User: user, Machine: machine, Name: name, Serial: serial, Where: where}
}

func (c MachineCustody) signingBytes() ([]byte, error) {
	if c.Scheme != custodyScheme {
		return nil, unknownScheme("custody record", c.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/machine-custody/v14")
	b.num(custodyScheme)
	b.str(c.User)
	b.str(c.Machine)
	b.str(c.Name)
	b.num(c.Serial)
	b.str(c.Where)
	return b, nil
}

func (c MachineCustody) Hash() [32]byte { return recordHash(c.signingBytes()) }

// SignedBy is the record with the machine key priv's signature over its hash. The caller
// has recorded the record's serial in its counter first (takeCustodySerial).
func (c MachineCustody) SignedBy(priv ed25519.PrivateKey) MachineCustody {
	h := c.Hash()
	c.Signature = signID(priv, h[:])
	return c
}

// checkShape refuses a record whose answer is not one of the two, or that names no machine
// name or serial.
func (c MachineCustody) checkShape() error {
	switch c.Where {
	case CustodyControlled, CustodyHosted:
	default:
		return fmt.Errorf("custody %.16q is neither %q nor %q", c.Where, CustodyControlled, CustodyHosted)
	}
	if _, err := PublicFromPeerID(c.Machine); err != nil {
		return fmt.Errorf("machine key: %w", err)
	}
	if c.User != "" {
		if _, _, err := UserKey(c.User); err != nil {
			return fmt.Errorf("user: %w", err)
		}
	}
	if c.Name == "" || sanitizeName(c.Name) != c.Name {
		return fmt.Errorf("the machine's name %.64q is empty or not one a user can give", c.Name)
	}
	if c.Serial == 0 {
		return errors.New("the custody record's serial is 0; serials start at 1")
	}
	return nil
}

// verifyPasskey checks that the record is the passkey of user's word on machine, whether or not
// the machine has signed it yet, as a rename prepared for another machine is before that machine
// signs it. A record that names no user is user's when user's passkey made its assertion.
func (c MachineCustody) verifyPasskey(user, machine string) error {
	if _, err := c.signingBytes(); err != nil {
		return err
	}
	if c.User != "" && c.User != user {
		return errors.New("the custody record is for another user")
	}
	if _, _, err := UserKey(user); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	if c.Machine != machine {
		return errors.New("the custody record is for another machine")
	}
	if err := c.checkShape(); err != nil {
		return err
	}
	if c.Assertion == nil {
		return errors.New("the custody record carries no signature of the user's passkey")
	}
	if err := c.Assertion.VerifyIn(user, c.Hash(), slotCustody); err != nil {
		return fmt.Errorf("the user's passkey: %w", err)
	}
	return nil
}

// VerifyFor checks that the record is the passkey of user's word on machine, signed by the
// machine key it names as well (D-445, a machine's certificate is the custody record its user's
// passkey signs).
func (c MachineCustody) VerifyFor(user, machine string) error {
	if err := c.verifyPasskey(user, machine); err != nil {
		return err
	}
	if c.Signature == "" {
		return errors.New("the custody record carries no signature of the machine it names")
	}
	pub, _ := PublicFromPeerID(c.Machine)
	h := c.Hash()
	if err := checkID(pub, h[:], c.Signature, "the machine the custody record names"); err != nil {
		return fmt.Errorf("the machine's own signature: %w", err)
	}
	return nil
}

// Text is the record's answer as the user gave it and as a colleague is shown it, for the record of
// user's machine.
func (c MachineCustody) Text(user string) string {
	if c.Where == CustodyHosted {
		if _, domain, err := splitUserID(user); err == nil {
			return "a computer hosted by " + domain
		}
		return "a computer hosted by the user's domain"
	}
	return "a computer the user controls"
}

// custodyAnswer is where this machine runs, which its passkey signs: a computer the operator of
// its user's domain hosts, for a machine that serves its user's page on its operator's socket,
// and a computer the user controls for any other.
func (d *Daemon) custodyAnswer() string {
	if d.pageStatic != nil {
		return CustodyHosted
	}
	return CustodyControlled
}

// takeCustodySerial records in identity.json the next serial of this machine's custody records,
// one more than the highest it has recorded, and gives it, so that the counter holds every serial
// before a record that carries it is signed (D-445, a machine's certificate is the custody record
// its user's passkey signs).
func (d *Daemon) takeCustodySerial() (uint64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	next.CustodySerial++
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return 0, err
	}
	d.id = &next
	return next.CustodySerial, nil
}

// ownCustody is a custody record of this machine's key for user, under name and where, with the
// next serial of this machine's counter, signed by this machine's key.
func (d *Daemon) ownCustody(user, name, where string) (MachineCustody, error) {
	serial, err := d.takeCustodySerial()
	if err != nil {
		return MachineCustody{}, err
	}
	return NewCustody(user, d.id.PeerID, name, serial, where).SignedBy(d.id.private), nil
}

// ownName is the name this machine carries among its user's machines: the one its own custody
// record gives it, or else the one identity.json keeps, as for a machine given a new key.
func (id *Identity) ownName() string {
	if c := id.Chain; c != nil && c.Custody != nil && c.Custody.Machine == id.PeerID {
		return c.Custody.Name
	}
	return sanitizeName(id.MachineID)
}

// handleCustodySign has the passkey sign this machine's custody record, for a passkey user's
// machine whose chain carries none, as after it was given a new key: the page sends
// the user to the signing page, which shows the record, and the signed record joins this machine's
// chain (D-373, the user's passkey attests where each of their machines runs). The machine builds
// the record with the next serial of its counter and signs it first (D-445, a machine's
// certificate is the custody record its user's passkey signs).
func (d *Daemon) handleCustodySign(w http.ResponseWriter, r *http.Request) {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain == nil || id.Chain.IsTask() {
		writeJSON(w, passkeyPage{Error: "Only a machine of a user whose identity is a passkey says where it runs."})
		return
	}
	rec, err := d.ownCustody(id.User, id.ownName(), d.custodyAnswer())
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	// A machine given a new key has the same assertion retire its old key (D-367, a machine restored
	// from a copy taken while it ran is given a new key, and its old key is retired with every event
	// it signed still counting; D-397).
	var queued any = rec
	if ret, ok := d.retirementFor(); ok {
		queued = restorePair{Custody: rec, Retirement: ret}
	}
	act := &passkeyAct{created: time.Now(), queue: []any{queued}, finish: func(signed []any) (any, error) {
		var err error
		switch s := signed[0].(type) {
		case restorePair:
			err = d.keepRestore(s)
		case MachineCustody:
			err = d.setOwnCustody(s)
		}
		if err != nil {
			return nil, err
		}
		d.custodySigned()
		return identityResult{Status: "attested", User: id.User}, nil
	}}
	next, err := d.awaitPasskey(act, id.Passkey)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, next)
}

// setOwnCustody puts a signed custody record of this machine into its chain, identity.json and
// the user's records, and takes the name it gives. A record with a lower serial than the one the
// chain carries is refused, since the higher serial wins (D-224, a conflict between identity
// records goes to the higher serial, then to the lowest hash).
func (d *Daemon) setOwnCustody(c MachineCustody) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := c.VerifyFor(d.id.User, d.id.PeerID); err != nil {
		return err
	}
	if cur := d.id.Chain.Custody; cur != nil && cur.Machine == c.Machine && cur.Serial > c.Serial {
		return fmt.Errorf("this machine's custody record has serial %d, above the %d of the record signed", cur.Serial, c.Serial)
	}
	if body, err := json.Marshal(c); err == nil {
		if _, _, err := d.members.PutIdentityRecord(RecordCustody, d.id.User, body); err != nil {
			return err
		}
	}
	next := *d.id
	chain := next.Chain.withCustody(next.User, c)
	next.Chain = &chain
	next.MachineID = c.Name
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return err
	}
	d.id = &next
	d.tls.reset()
	return nil
}

// uiHostedMachine is one of a user's machines that runs on a computer the operator of their
// domain hosts, as the view shows it.
type uiHostedMachine struct {
	Machine string `json:"machine"`
	Domain  string `json:"domain"`
}

// HostedMachines is each machine of user that counts whose custody record that prevails says it
// runs on a computer the operator of the user's domain hosts (D-373, the user's passkey attests where
// each of their machines runs).
func (m *Membership) HostedMachines(user string) []uiHostedMachine {
	_, domain, err := splitUserID(user)
	if err != nil {
		return nil
	}
	var out []uiHostedMachine
	for _, c := range m.countingMachines(user) {
		if c.Where == CustodyHosted {
			out = append(out, uiHostedMachine{Machine: c.Name, Domain: domain})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Machine < out[j].Machine })
	return out
}

// --- a renaming made on another of the user's machines ---

// selfCustodyTag is the purpose tag of a request that a machine sign a custody record of its own
// key that the user's passkey signed on another machine's page, so that its signature can be taken
// for no other request.
const selfCustodyTag = protocolNamespace + "/custody-sign/v1"

// custodyPayload is the record the request hands the machine, which the passkey signed.
type custodyPayload struct {
	Custody MachineCustody `json:"custody"`
}

// custodySignAnswer is the machine's answer: the record with its own signature, or the next serial
// of its counter when the record's serial is one it has given (D-445, a machine's certificate is the
// custody record its user's passkey signs).
type custodySignAnswer struct {
	Custody *MachineCustody `json:"custody,omitempty"`
	Next    uint64          `json:"next,omitempty"`
}

// custodyAskTimeout is how long the renaming machine waits for the other to answer.
const custodyAskTimeout = 10 * time.Second

// handleSelfCustody answers another of the user's machines that hands this one a custody record of
// its own key that the user's passkey signed, as a rename made on that machine's page is (D-445, a
// machine's certificate is the custody record its user's passkey signs). This machine signs it only
// when it says where this machine runs as this machine says it, and its serial is the next of this
// machine's counter; a record with a serial it has given is answered with the next, and one with a
// higher serial is refused.
func (d *Daemon) handleSelfCustody(w http.ResponseWriter, r *http.Request) {
	if !d.id.HasUser() || d.isTask() {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var req selfListsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Chain.IsTask() || req.Signer == d.id.PeerID {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	if err := d.checkSelfRequest(selfCustodyTag, req, r); err != nil {
		log.Printf("custody: refused a request from %s — %v", PeerName(req.Signer), err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var p custodyPayload
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	c := p.Custody
	if err := c.verifyPasskey(d.id.User, d.id.PeerID); err != nil {
		http.Error(w, "the record is not this user's passkey's word on this machine: "+err.Error(), http.StatusForbidden)
		return
	}
	// The machine takes only the answer it gives itself, so that no page puts another before the
	// user (D-420, a hosted page has the passkey sign its machine's custody record).
	if c.Where != d.custodyAnswer() {
		http.Error(w, "the record says this machine runs where it does not", http.StatusForbidden)
		return
	}
	signed, err := d.signHandedCustody(d.id.User, c)
	var serial errCustodySerial
	if errors.As(err, &serial) && serial.got < serial.next {
		writeJSON(w, custodySignAnswer{Next: serial.next})
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err := d.setOwnCustody(signed); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("custody: took the name %s, which %s asked for", signed.Name, PeerName(req.Signer))
	d.custodySigned()
	writeJSON(w, custodySignAnswer{Custody: &signed})
}

// errNoCustodyAnswer is a request to sign a custody record that got no answer: the machine was
// not reached, or it was and its answer was lost, so that it may carry the record already.
type errNoCustodyAnswer struct{ err error }

func (e errNoCustodyAnswer) Error() string { return "no answer: " + e.err.Error() }
func (e errNoCustodyAnswer) Unwrap() error { return e.err }

// askToSignCustody hands c, a custody record of another of the user's machines that the passkey
// signed, to that machine, and gives the record with that machine's signature, an
// errCustodySerial when the machine answered with the next serial of its counter, or an
// errNoCustodyAnswer when no answer arrived.
func (d *Daemon) askToSignCustody(c MachineCustody) (MachineCustody, error) {
	id := d.id
	addr, _ := d.members.MachineEndpoint(c.Machine)
	if addr == "" {
		return MachineCustody{}, errors.New("this machine does not know where it listens")
	}
	payload, err := json.Marshal(custodyPayload{Custody: c})
	if err != nil {
		return MachineCustody{}, err
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return MachineCustody{}, err
	}
	chain := *id.Chain
	req := selfListsRequest{
		User: id.User, Signer: id.PeerID, Chain: &chain,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Nonce: base64.RawURLEncoding.EncodeToString(raw),
		Endpoint: d.advertised(), Payload: payload,
	}
	req.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(id.private,
		selfRequestBytes(selfCustodyTag, req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload)))
	conf, err := d.clientConfig(id.User)
	if err != nil {
		return MachineCustody{}, err
	}
	// A hosted machine is woken first, and asked again while it starts (D-350, a sender wakes a
	// hosted machine before a request that must reach it, and never before a poll).
	timeout := d.wakeFor(addr, custodyAskTimeout)
	client, err := clientFor(addr, timeout, conf)
	if err != nil {
		return MachineCustody{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return MachineCustody{}, err
	}
	var resp *http.Response
	err = whileStarting(timeout != custodyAskTimeout, func() error {
		var perr error
		resp, perr = client.Post(peerURL("/self/custody"), "application/json", bytes.NewReader(body))
		return perr
	})
	if err != nil {
		return MachineCustody{}, errNoCustodyAnswer{err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return MachineCustody{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	var ans custodySignAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&ans); err != nil {
		return MachineCustody{}, errNoCustodyAnswer{err}
	}
	if ans.Custody == nil {
		if ans.Next > c.Serial {
			return MachineCustody{}, errCustodySerial{got: c.Serial, next: ans.Next}
		}
		return MachineCustody{}, errors.New("it answered with neither the record nor a serial above the record's")
	}
	signed := *ans.Custody
	if signed.Hash() != c.Hash() {
		return MachineCustody{}, errors.New("it answered with a record other than the one it was handed")
	}
	if err := signed.VerifyFor(id.User, c.Machine); err != nil {
		return MachineCustody{}, err
	}
	return signed, nil
}
