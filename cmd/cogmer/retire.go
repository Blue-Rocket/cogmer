package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// --- a removed machine erasing its key (D-252, a removed machine the user holds is asked to erase its key when it next answers) ---
//
// A removal goes ahead at once. When the user says the machine they removed is in their hands,
// the machine whose page made the removal then asks the removed machine to erase its private key,
// each time it tries the machine, until the machine acknowledges, at the intervals and for at most
// the week of failed attempts that bound a record (D-268, a record is owed to no removed machine
// and for no more than a week of failed attempts). The request is signed by the asking machine's
// key and carries the notice that removes the receiver, so that only the user's passkey can have a
// machine erase its key. Whether or when the machine answers changes neither the notice nor any
// cutoff.
//
// A machine that removes itself is asked nothing: it erases its key once its notice is filed with
// the domain's copy of chains and delivered (eraseOnceDelivered).
//
// A cloud session whose page made the removal is never one of the user's machines that counts, so a
// removed machine would refuse its request. It hands the notice and the user's answer to the user's
// default machine instead, which asks in its place (handOffErasure; D-443, the user's first machine
// is their default machine until the user designates another; D-230, a machine of the user's own is
// a computer or a hosted machine and never a cloud session).

// selfRetireTag is the purpose tag of a request to erase a machine's key, so that its
// signature can be taken for no other request.
const selfRetireTag = protocolNamespace + "/retire/v1"

// retirePayload names the machine the request is for, which the machine that receives it checks
// is itself, and carries the notice that removes it.
type retirePayload struct {
	Machine string  `json:"machine"`
	Notice  Removal `json:"notice"`
}

type retireAnswer struct {
	Status string `json:"status"`
}

// retireAskTimeout is how long the asking machine waits for one attempt to be answered.
const retireAskTimeout = 10 * time.Second

// handleSelfRetire answers another of the user's machines that asks this one to erase its key.
// It takes the request only from one of the user's machines that counts, and only with a notice
// the user's passkey signed that removes this machine.
func (d *Daemon) handleSelfRetire(w http.ResponseWriter, r *http.Request) {
	if !d.id.HasUser() || d.isTask() {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var req selfListsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.checkRetireRequest(req, r); err != nil {
		log.Printf("retire: refused a request from %s — %v", PeerName(req.Signer), err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var p retirePayload
	if json.Unmarshal(req.Payload, &p) != nil || p.Machine != d.id.PeerID {
		http.Error(w, "the request names another machine", http.StatusBadRequest)
		return
	}
	if err := d.removesThisMachine(p.Notice); err != nil {
		log.Printf("retire: refused a request from %s — %v", PeerName(req.Signer), err)
		http.Error(w, "the request carries no notice that removes this machine", http.StatusBadRequest)
		return
	}
	d.retireSelf(req.Signer)
	writeJSON(w, retireAnswer{Status: "erased"})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	d.endAfterErasure()
}

// removesThisMachine checks that n is a notice the passkey of this machine's user signed that
// removes this machine. A retirement is not such a notice, since it retires a key a restored
// machine no longer holds.
func (d *Daemon) removesThisMachine(n Removal) error {
	if n.User != d.id.User || n.Machine != d.id.PeerID {
		return errors.New("the notice removes another machine")
	}
	if n.Retires() {
		return errors.New("the notice is a retirement")
	}
	return n.Verify()
}

// endAfterErasure ends the daemon once this machine has erased its key, since the process holds
// the key in memory until it ends.
func (d *Daemon) endAfterErasure() {
	if d.afterRetire != nil {
		d.afterRetire()
		return
	}
	// A test that has not said what happens next must not end its own process.
	if inTestBinary() {
		return
	}
	go func() {
		time.Sleep(time.Second)
		os.Exit(0)
	}()
}

// checkRetireRequest establishes that a machine of this machine's own user that counts, and is
// not this machine, signed the request now. A cloud session is never one of the user's machines
// that counts (D-230, a machine of the user's own is a computer or a hosted machine and never a
// cloud session), and is refused by name.
func (d *Daemon) checkRetireRequest(req selfListsRequest, r *http.Request) error {
	if req.Chain.IsTask() {
		return errors.New("a cloud session does not ask a machine to erase its key")
	}
	if req.Signer == d.id.PeerID {
		return errors.New("a machine does not ask itself")
	}
	return d.checkSelfRequest(selfRetireTag, req, r)
}

// retireSelf erases this machine's private key and identity.json, which names its user. It keeps
// the rest of the state directory, its room databases included, for the user to delete or keep.
func (d *Daemon) retireSelf(askedBy string) {
	home := d.homeDirectory()
	for _, f := range []string{filepath.Join(home, "identity.key"), filepath.Join(home, "identity.json")} {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			log.Printf("retire: could not erase %s: %v", filepath.Base(f), err)
		}
	}
	log.Printf("retire: erased this machine's keys at the request of %s", PeerName(askedBy))
}

// eraseClientConfig is the client configuration that dials machine, a removed machine, to ask
// it to erase its key. It is the one connection that accepts a removed key: this machine dials
// it, pinned to that key alone, and the connection carries only the request and its answer
// (D-252; D-101, peer connections are TLS pinned to a key this machine has recorded).
func (d *Daemon) eraseClientConfig(machine string) (*tls.Config, error) {
	cert, err := d.tls.certificate(d.id)
	if err != nil {
		return nil, err
	}
	trust := pinTrust{self: d.id.User, knows: func(k string) bool { return k == machine },
		live: func(user, signer string, c Chain) error {
			if signer != machine {
				return errors.New("the machine answering is not the one asked to erase its key")
			}
			_, err := c.Verify(user, signer)
			return err
		}}
	return &tls.Config{
		Certificates:          []tls.Certificate{cert},
		MinVersion:            tls.VersionTLS13,
		InsecureSkipVerify:    true,
		VerifyPeerCertificate: pinnedVerifier(trust, machine),
	}, nil
}

// askToRetire asks machine, which notice removes, to erase its key, and returns nil only when it
// answered that it had.
func (d *Daemon) askToRetire(machine string, notice Removal) error {
	id := d.id
	if !id.HasUser() || id.Chain.IsTask() {
		return errors.New("a cloud session does not ask a machine to erase its key")
	}
	addr, _ := d.members.MachineEndpoint(machine)
	if addr == "" {
		return errors.New("this machine does not know where it listens")
	}
	payload, err := json.Marshal(retirePayload{Machine: machine, Notice: notice})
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
		selfRequestBytes(selfRetireTag, req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload)))
	conf, err := d.eraseClientConfig(machine)
	if err != nil {
		return err
	}
	// A hosted machine is woken first, and asked again while it starts (D-350, a sender
	// wakes a hosted machine before a request that must reach it, and never before a poll).
	timeout := d.wakeFor(addr, retireAskTimeout)
	client, err := clientFor(addr, timeout, conf)
	if err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	var resp *http.Response
	err = whileStarting(timeout != retireAskTimeout, func() error {
		var perr error
		resp, perr = client.Post(peerURL("/self/retire"), "application/json", bytes.NewReader(body))
		return perr
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	var ans retireAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<10)).Decode(&ans); err != nil {
		return err
	}
	if ans.Status != "erased" {
		return fmt.Errorf("it answered %q, not that it had erased its key", ans.Status)
	}
	return nil
}

// --- what is owed ---

// eraseSchema is membership.db's record of each removed machine this machine asks to erase its
// key, by the hex hash of the notice that removes it, kept so that a restart asks again what it
// had not finished.
const eraseSchema = `
CREATE TABLE IF NOT EXISTS erase_asks (
  machine  TEXT PRIMARY KEY,
  notice   TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  next_try TEXT NOT NULL DEFAULT ''
);`

// oweErasure records that machine, which the notice whose hex hash is notice removes, is to be
// asked to erase its key.
func (m *Membership) oweErasure(machine, notice string) error {
	_, err := m.db.Exec(`INSERT OR REPLACE INTO erase_asks (machine, notice) VALUES (?, ?)`, machine, notice)
	return err
}

type owedErasure struct {
	Machine, Notice string
	Attempts        int
}

// dueErasures is each request due now that has not gone the week of failed attempts.
func (m *Membership) dueErasures(now time.Time) ([]owedErasure, error) {
	rows, err := m.db.Query(`SELECT machine, notice, attempts FROM erase_asks
		WHERE attempts < ? AND (next_try = '' OR next_try <= ?) ORDER BY machine`,
		pushAttemptLimit, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []owedErasure
	for rows.Next() {
		var e owedErasure
		if err := rows.Scan(&e.Machine, &e.Notice, &e.Attempts); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (m *Membership) erasureDone(machine string) error {
	_, err := m.db.Exec(`DELETE FROM erase_asks WHERE machine = ?`, machine)
	return err
}

func (m *Membership) erasureFailed(e owedErasure, now time.Time) error {
	_, err := m.db.Exec(`UPDATE erase_asks SET attempts = ?, next_try = ? WHERE machine = ?`,
		e.Attempts+1, now.Add(propagationBackoff(e.Attempts+1)).UTC().Format(time.RFC3339Nano), e.Machine)
	return err
}

// askErasures makes one pass over the requests owed, and returns how many were acknowledged. A
// cloud session hands each to the user's default machine, which acknowledges once it owes the
// request itself.
func (d *Daemon) askErasures(now time.Time) int {
	due, err := d.members.dueErasures(now)
	if err != nil {
		return 0
	}
	done := 0
	for _, e := range due {
		var notice Removal
		var h [32]byte
		b, err := hex.DecodeString(e.Notice)
		if err == nil && len(b) == 32 {
			copy(h[:], b)
			_, body, ok, _ := d.members.IdentityRecordByHash(h)
			if !ok || json.Unmarshal(body, &notice) != nil {
				err = errors.New("the notice is not held")
			}
		}
		if err == nil {
			if d.id.Chain.IsTask() {
				err = d.handOffErasure(notice)
			} else {
				err = d.askToRetire(e.Machine, notice)
			}
		}
		if err == nil {
			done++
			_ = d.members.erasureDone(e.Machine)
			if d.id.Chain.IsTask() {
				log.Printf("retire: the default machine asks %s to erase its key", PeerName(e.Machine))
			} else {
				log.Printf("retire: %s erased its key", PeerName(e.Machine))
			}
			continue
		}
		if e.Attempts%5 == 0 {
			log.Printf("retire: %s has not erased its key yet (attempt %d): %v", PeerName(e.Machine), e.Attempts+1, err)
		}
		_ = d.members.erasureFailed(e, now)
	}
	return done
}

// --- a cloud session's hand-off to the default machine ---

// eraseHandOffTag is the purpose tag of a cloud session's hand-off of an erasure to the user's
// default machine, so that its signature can be taken for no other request.
const eraseHandOffTag = protocolNamespace + "/erase-handoff/v1"

// eraseHandOff carries the notice the cloud session's page made and the user's answer that the
// machine is in their hands, which the notice does not record, since it says the same of a machine
// that was wiped (D-220, a removal is a notice, and each room's cutoff is an event the user's
// machines post).
type eraseHandOff struct {
	Notice Removal `json:"notice"`
	Answer string  `json:"answer"`
}

// handOffErasure sends the user's default machine the notice that removes a machine the user said
// is in their hands, signed by this cloud session's key, waking the default first when it is hosted
// (D-350, a sender wakes a hosted machine before a request that must reach it, and never before a
// poll), and returns nil once the default answers that it owes the request.
func (d *Daemon) handOffErasure(notice Removal) error {
	id := d.id
	if !id.HasUser() || !id.Chain.IsTask() {
		return errors.New("only a cloud session hands an erasure to the default machine")
	}
	def := d.members.defaultMachine(id.User)
	if def == "" {
		return errors.New("this session knows no default machine of its user")
	}
	addr, _ := d.members.MachineEndpoint(def)
	if addr == "" {
		return errors.New("this session does not know where the default machine listens")
	}
	payload, err := json.Marshal(eraseHandOff{Notice: notice, Answer: removeHeld})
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
		selfRequestBytes(eraseHandOffTag, req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload)))
	conf, err := d.clientConfig(id.User)
	if err != nil {
		return err
	}
	timeout := d.wakeFor(addr, retireAskTimeout)
	client, err := clientFor(addr, timeout, conf)
	if err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	var resp *http.Response
	err = whileStarting(timeout != retireAskTimeout, func() error {
		var perr error
		resp, perr = client.Post(peerURL("/self/erase"), "application/json", bytes.NewReader(body))
		return perr
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	var ans retireAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<10)).Decode(&ans); err != nil {
		return err
	}
	if ans.Status != "owed" {
		return fmt.Errorf("the default machine answered %q, not that it would ask", ans.Status)
	}
	return nil
}

// handleEraseHandOff takes a cloud session's hand-off of an erasure: only from a task key of this
// machine's own user that counts, with a notice the user's passkey signed that is not a retirement,
// says that nobody other than the user could use the machine, and names a machine other than this
// one and other than the default, unless it also names the next default, and with the user's answer that the machine is in their hands. This machine
// keeps the notice, owes the request as for a removal its own page made, and asks at once (D-252, a
// removed machine the user holds is asked to erase its key when it next answers).
func (d *Daemon) handleEraseHandOff(w http.ResponseWriter, r *http.Request) {
	id := d.id
	if !id.HasUser() || d.isTask() || id.Chain.IsTask() {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var req selfListsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.checkEraseHandOff(req, r); err != nil {
		log.Printf("retire: refused a hand-off from %s — %v", PeerName(req.Signer), err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var p eraseHandOff
	if json.Unmarshal(req.Payload, &p) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	n := p.Notice
	err := func() error {
		switch {
		case p.Answer != removeHeld:
			return errors.New("the user did not say the machine is in their hands")
		case n.User != id.User:
			return errors.New("the notice is of another user")
		case n.Retires():
			return errors.New("the notice is a retirement")
		case n.OthersCanUse:
			return errors.New("the notice says someone other than the user could use the machine")
		case n.Machine == id.PeerID:
			return errors.New("the notice removes this machine")
		case n.Machine == d.members.defaultMachine(id.User) && n.NextDefault == "":
			// A notice that removes the default names the machine that takes its place, which
			// is the default the session hands the erasure to (D-443).
			return errors.New("the notice removes the default machine and names none in its place")
		}
		return n.Verify()
	}()
	if err == nil {
		var raw []byte
		if raw, err = json.Marshal(n); err == nil {
			_, _, err = d.members.PutIdentityRecord(RecordRemoval, id.User, raw)
		}
	}
	if err != nil {
		log.Printf("retire: refused a hand-off from %s — %v", PeerName(req.Signer), err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h := n.Hash()
	if err := d.members.oweErasure(n.Machine, hex.EncodeToString(h[:])); err != nil {
		http.Error(w, "the request could not be recorded", http.StatusInternalServerError)
		return
	}
	log.Printf("retire: %s handed over asking %s to erase its key", PeerName(req.Signer), PeerName(n.Machine))
	d.settleDefault()
	d.inBackground(func() { d.askErasures(time.Now()) })
	writeJSON(w, retireAnswer{Status: "owed"})
}

// checkEraseHandOff establishes that a cloud task of this machine's own user that counts signed
// the hand-off now. A machine of the user's asks a removed machine itself, so only a task hands
// an erasure over.
func (d *Daemon) checkEraseHandOff(req selfListsRequest, r *http.Request) error {
	if req.Chain == nil || !req.Chain.IsTask() {
		return errors.New("only a cloud session hands an erasure to the default machine")
	}
	return d.checkSelfRequest(eraseHandOffTag, req, r)
}

// eraseOnceDelivered erases this machine's key and ends its daemon once it has removed itself and
// its notice is filed and delivered: taken by the domain's copy of chains (D-402, every machine's
// custody record is filed with the domain's copy of chains) and acknowledged by every colleague and
// each of the user's other machines it is owed to, or given up on for any of them after the week of
// failed attempts (D-252, a removed machine the user holds is asked to erase its key when it next
// answers; D-268, a record is owed to no removed machine and for no more than a week of failed
// attempts). Each of those is a row of identity_push for the notice. Until then it keeps the key,
// which each delivery to a machine needs. It reports whether it erased the key.
func (d *Daemon) eraseOnceDelivered() bool {
	id := d.id
	own := id.RemovedItself
	if !id.HasUser() || id.Chain.IsTask() || own == "" {
		return false
	}
	var owed int
	if err := d.members.db.QueryRow(`SELECT COUNT(*) FROM identity_push WHERE hash = ? AND acked_at IS NULL AND attempts < ?`,
		own, pushAttemptLimit).Scan(&owed); err != nil || owed > 0 {
		return false
	}
	d.retireSelf("itself")
	d.endAfterErasure()
	return true
}
