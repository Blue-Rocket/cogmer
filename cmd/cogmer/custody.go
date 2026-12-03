package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"
	"unicode"
	"unicode/utf8"
)

// A passkey user's machine counts only with a custody record the user's passkey signed,
// which names the machine key and where it runs: on a computer the user controls, or on a
// computer someone else holds (D-373, the user's passkey attests where each of their
// machines runs). The passkey is the one key no operator holds, so no operator can say a
// machine it holds is one the user controls.

// custodyScheme is the custody record's scheme, among the records a passkey signs, which
// carry their scheme inside what is signed (D-330, a record the passkey signs is a
// WebAuthn assertion over the hash of its fields, its scheme among them).
const custodyScheme = 6

const (
	// CustodyControlled is a machine on a computer the user controls.
	CustodyControlled = "controlled"
	// CustodyHeld is a machine on a computer held by someone the record names.
	CustodyHeld = "held"
	// CustodyCloud is a cloud key, whose sessions run with the model provider of their host:
	// the passkey's word that the user made that cloud key, so that the operator of a hosted
	// machine, which holds the user's shared key, cannot make one that speaks for the user.
	CustodyCloud = "cloud"
)

// maxHolder bounds the name of whoever holds a machine's computer.
const maxHolder = 64

// MachineCustody is the user's word, signed by their passkey, on where one of their
// machines runs.
type MachineCustody struct {
	Scheme    int        `json:"scheme"`
	User      string     `json:"user"`
	Machine   string     `json:"machine"`
	Where     string     `json:"where"`
	Holder    string     `json:"holder,omitempty"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

// NewCustody is the custody record of machine, which carries no assertion: its Hash is
// the challenge the passkey signs.
func NewCustody(user, machine, where, holder string) MachineCustody {
	return MachineCustody{Scheme: custodyScheme, User: user, Machine: machine, Where: where, Holder: holder}
}

func (c MachineCustody) signingBytes() ([]byte, error) {
	if c.Scheme != custodyScheme {
		return nil, unknownScheme("custody record", c.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/machine-custody/v6")
	b.num(custodyScheme)
	b.str(c.User)
	b.str(c.Machine)
	b.str(c.Where)
	b.str(c.Holder)
	return b, nil
}

func (c MachineCustody) Hash() [32]byte { return recordHash(c.signingBytes()) }

// checkHolder refuses a holder that is empty, too long or holds a control character.
func checkHolder(s string) error {
	if s == "" {
		return errors.New("a computer someone else holds needs the name of who holds it")
	}
	if len(s) > maxHolder || !utf8.ValidString(s) {
		return fmt.Errorf("the name of who holds the computer is longer than %d bytes or not text", maxHolder)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return errors.New("the name of who holds the computer holds a control character")
		}
	}
	return nil
}

// checkShape refuses a record whose fields are not one of the two answers.
func (c MachineCustody) checkShape() error {
	switch c.Where {
	case CustodyControlled:
		if c.Holder != "" {
			return errors.New("a computer the user controls names nobody who holds it")
		}
	case CustodyHeld:
		if err := checkHolder(c.Holder); err != nil {
			return err
		}
	case CustodyCloud:
		if c.Holder != "" {
			return errors.New("a cloud key's record names nobody who holds it")
		}
	default:
		return fmt.Errorf("custody %.16q is none of %q, %q and %q", c.Where, CustodyControlled, CustodyHeld, CustodyCloud)
	}
	if _, err := PublicFromPeerID(c.Machine); err != nil {
		return fmt.Errorf("machine key: %w", err)
	}
	if _, _, err := UserKey(c.User); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	return nil
}

// VerifyFor checks that the record is the passkey of user's word on machine.
func (c MachineCustody) VerifyFor(user, machine string) error {
	if c.User != user {
		return errors.New("the custody record is for another user")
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

// Text is the record's answer as the user gave it and as a colleague is shown it.
func (c MachineCustody) Text() string {
	if c.Where == CustodyHeld {
		return "a computer held by " + c.Holder
	}
	if c.Where == CustodyCloud {
		return "a cloud environment of the user's"
	}
	return "a computer the user controls"
}

// checkCustody refuses a live act from a passkey user's machine whose chain carries no
// custody record, as a user without a stamp is refused (D-373, the user's passkey attests
// where each of their machines runs), and a passkey user's cloud key whose chain carries no
// record of the cloud kind, which the passkey signs when the cloud environment is added
// (D-379, a passkey user's cloud key counts only with a record their passkey signs).
func checkCustody(user string, link ChainLink) error {
	// A task's key is certified by the passkey itself, which is its record of where it runs.
	if !IsP256ID(user) || link.Kind == KindTask {
		return nil
	}
	switch {
	case link.Kind == KindCloud && (link.Custody == nil || link.Custody.Where != CustodyCloud):
		return errors.New("the cloud key carries no record, signed by its user's passkey, that the user made it")
	case link.Kind != KindCloud && link.Custody == nil:
		return errors.New("the machine carries no record, signed by its user's passkey, of where it runs")
	case link.Kind != KindCloud && link.Custody.Where == CustodyCloud:
		return errors.New("the machine's record says it is a cloud key")
	}
	return nil
}

// custodyAnswer is the user's answer to where this machine runs, checked: a hosted machine's
// is always the computer its operator holds, named by the operator's domain, which the user
// confirms on the signing page, and any other machine's is the one the page sends, a computer
// the user controls when it sends none.
func (d *Daemon) custodyAnswer(where, holder string) (string, string, string) {
	if d.pageStatic != nil {
		return CustodyHeld, d.domain(), ""
	}
	switch where {
	case "", CustodyControlled:
		return CustodyControlled, "", ""
	case CustodyHeld:
		holder = sanitizeName(holder)
		if err := checkHolder(holder); err != nil {
			return "", "", "Say who holds the computer this machine runs on, such as your employer or the company you rent it from."
		}
		return CustodyHeld, holder, ""
	}
	return "", "", "Say whether this machine runs on a computer you control or on one someone else holds."
}

// handleCustodySign has the passkey sign where this machine runs, for a passkey user's machine
// whose chain carries no custody record, as after it was added from another of the user's
// machines or recovered: the page sends the user to the signing page, which shows the record,
// and the signed record joins this machine's chain (D-373, the user's passkey attests where
// each of their machines runs).
func (d *Daemon) handleCustodySign(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain == nil || id.Chain.Machine.Kind != KindMachine {
		writeJSON(w, passkeyPage{Error: "Only a machine of a user whose identity is a passkey says where it runs."})
		return
	}
	where, holder, problem := d.custodyAnswer(req.Custody, req.Holder)
	if problem != "" {
		writeJSON(w, passkeyPage{Error: problem})
		return
	}
	act := &passkeyAct{created: time.Now(), queue: []any{NewCustody(id.User, id.PeerID, where, holder)}, finish: func(signed []any) (any, error) {
		c := signed[0].(MachineCustody)
		if err := d.setOwnCustody(c); err != nil {
			return nil, err
		}
		d.notify()
		return identityResult{Status: "attested", User: id.User}, nil
	}}
	next, err := d.awaitPasskey(act, id.Passkey)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, next)
}

// setOwnCustody puts a signed custody record of this machine into its chain and identity.json.
func (d *Daemon) setOwnCustody(c MachineCustody) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := c.VerifyFor(d.id.User, d.id.PeerID); err != nil {
		return err
	}
	next := *d.id
	chain := *next.Chain
	chain.Custody = &c
	next.Chain = &chain
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return err
	}
	d.id = &next
	d.tls.reset()
	return nil
}

// uiHeld is one of a colleague's machines that runs on a computer someone else holds, as the
// view shows it.
type uiHeld struct {
	Machine string `json:"machine"`
	Holder  string `json:"holder"`
}

// HeldElsewhere is each current machine of user whose custody record, which this machine
// keeps from the chains it verified, says it runs on a computer someone else holds (D-373,
// the user's passkey attests where each of their machines runs).
func (m *Membership) HeldElsewhere(user string) []uiHeld {
	rows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordCustody)
	if err != nil {
		return nil
	}
	var all []MachineCustody
	for rows.Next() {
		var body string
		var c MachineCustody
		if rows.Scan(&body) == nil && json.Unmarshal([]byte(body), &c) == nil {
			all = append(all, c)
		}
	}
	rows.Close()
	if len(all) == 0 {
		return nil
	}
	st := m.UserState(user, nil)
	var out []uiHeld
	for _, c := range all {
		ms, ok := st.Machines[c.Machine]
		if !ok || !ms.Current || ms.Removed || ms.Disowned || c.Where != CustodyHeld || c.VerifyFor(user, c.Machine) != nil {
			continue
		}
		out = append(out, uiHeld{Machine: ms.Cert.Name, Holder: c.Holder})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Machine < out[j].Machine })
	return out
}
