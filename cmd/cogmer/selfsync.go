package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// --- the exchange of records between a user's own machines (D-222, D-228) ---
//
// Any two of a user's machines exchange the user's identity records, the changes to the user's
// copied lists among them, and where each of the user's machines listens.
// Each machine sends every record to each of the user's other machines until that
// machine has acknowledged it, and a record is acknowledged by the answer to the
// request that carried it (D-222, a machine tells every machine it knows of each
// machine it adds, until each has acknowledged). The records only accumulate and
// sign themselves, so any order of arrival settles on the same lists.
//
// A request is signed by the machine that sends it, carries its chain, and travels
// over a connection pinned to that machine's key, like a sync request (D-044, sync
// requests are signed; D-101, peer connections are TLS pinned), and is answered only
// for a machine of this machine's own user whose custody record verifies and that is not
// removed.

// selfListsTag is the purpose tag of a request to exchange a user's records, so its
// signature can be taken for no other request.
const selfListsTag = protocolNamespace + "/user-lists/v1"

// selfRecord is one identity record as it travels: its kind and its JSON.
type selfRecord struct {
	Kind string          `json:"kind"`
	Body json.RawMessage `json:"body"`
}

// machineAddr is where one of the user's machines was last known to listen.
type machineAddr struct {
	Machine  string `json:"machine"`
	Endpoint string `json:"endpoint"`
}

// selfListsPayload is what each side sends: the records the other has not
// acknowledged, the hashes of every record the sender holds, so the answer carries
// only what the sender lacks, and the user's machines with their addresses.
type selfListsPayload struct {
	Records  []selfRecord  `json:"records,omitempty"`
	Have     []string      `json:"have,omitempty"`
	Machines []machineAddr `json:"machines,omitempty"`
}

type selfListsRequest struct {
	User      string          `json:"user"`
	Signer    string          `json:"signer"`
	Chain     *Chain          `json:"chain"`
	Timestamp string          `json:"timestamp"`
	Nonce     string          `json:"nonce"`
	Endpoint  string          `json:"endpoint,omitempty"`
	Payload   json.RawMessage `json:"payload"`
	Signature string          `json:"signature"`
}

// selfListsBytes is what a request's signature covers: the fields that say who asks
// and where it listens, and the hash of the payload, length-prefixed behind the tag.
func selfListsBytes(user, signer, ts, nonce, endpoint string, payload []byte) []byte {
	return selfRequestBytes(selfListsTag, user, signer, ts, nonce, endpoint, payload)
}

// selfRequestBytes is selfListsBytes under the purpose tag of the route the request
// is for, so that a request signed for one route is taken by no other.
func selfRequestBytes(tag, user, signer, ts, nonce, endpoint string, payload []byte) []byte {
	sum := sha256.Sum256(payload)
	var b []byte
	put := func(s string) {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	put(tag)
	put(user)
	put(signer)
	put(ts)
	put(nonce)
	put(endpoint)
	put(string(sum[:]))
	return b
}

// selfRecordKinds are the kinds of record a user's machines exchange: the custody records of the
// user's machines, the removal notices, the changes to the copied lists and the passkey's
// certificates of the user's cloud sessions, so that each machine's page lists every cloud session
// that reached any of them (D-502, a user sees every cloud session that speaks for them and ends any
// of them with their passkey).
var selfRecordKinds = []string{RecordCustody, RecordRemoval, RecordList, RecordCloudTask}

// storedRecord is a record with the hash it is stored under.
type storedRecord struct {
	Hash string
	selfRecord
}

func (m *Membership) storedSelfRecords(user string) []storedRecord {
	rows, err := m.db.Query(`SELECT hash, kind, body FROM identity_records WHERE user = ? AND kind IN (?,?,?,?) ORDER BY hash`,
		user, selfRecordKinds[0], selfRecordKinds[1], selfRecordKinds[2], selfRecordKinds[3])
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []storedRecord
	for rows.Next() {
		var r storedRecord
		var body string
		if rows.Scan(&r.Hash, &r.Kind, &body) == nil {
			r.Body = json.RawMessage(body)
			out = append(out, r)
		}
	}
	return out
}

// selfRecords is every record of user that the user's machines exchange.
func (m *Membership) selfRecords(user string) []selfRecord {
	var out []selfRecord
	for _, r := range m.storedSelfRecords(user) {
		out = append(out, r.selfRecord)
	}
	return out
}

// ownMachineAddrs is where each of the user's machines that counts listens, this one included.
func (d *Daemon) ownMachineAddrs() []machineAddr {
	out := []machineAddr{{Machine: d.id.PeerID, Endpoint: d.advertised()}}
	counting := d.members.countingMachines(d.id.User)
	ms, _ := d.members.UserMachines(d.id.User)
	for _, m := range ms {
		_, counts := counting[m.MachineKey]
		if m.MachineKey != d.id.PeerID && m.Endpoint != "" && counts {
			out = append(out, machineAddr{Machine: m.MachineKey, Endpoint: m.Endpoint})
		}
	}
	return out
}

// recordMachineAddrs keeps the addresses that another of the user's machines sent of the user's
// machines that count here, a custody record of each verifying and no removal naming it (D-445, a
// machine's certificate is the custody record its user's passkey signs, and a user has no shared
// key). An address is kept for a machine this machine has none for, since the sender's knowledge is
// no fresher than this machine's own (D-108, pairing is not how an address is updated).
func (d *Daemon) recordMachineAddrs(addrs []machineAddr) {
	counting := d.members.countingMachines(d.id.User)
	for _, a := range addrs {
		if _, counts := counting[a.Machine]; a.Machine == d.id.PeerID || a.Endpoint == "" || !counts {
			continue
		}
		if _, err := PublicFromPeerID(a.Machine); err != nil {
			continue
		}
		if cur, _ := d.members.MachineEndpoint(a.Machine); cur != "" {
			continue
		}
		if err := d.members.SetMachineEndpoint(a.Machine, d.id.User, a.Endpoint); err != nil {
			log.Printf("lists: could not record where %s listens: %v", PeerName(a.Machine), err)
		}
	}
}

// ingestSelfRecords keeps the records another of the user's machines sent and makes
// this machine follow them: its own chain when it signed a new custody record at another
// machine's request, and its tables when the lists changed.
func (d *Daemon) ingestSelfRecords(p selfListsPayload) {
	user := d.id.User
	// Custody records and removals are kept, and each new removal applied to the user's lists,
	// before the changes to the lists that came with them, so that a change of a removed machine
	// that arrives with its removal is not carried (D-458, a removed machine's changes to the
	// user's lists are signed again by the user's other machines).
	var lists []selfRecord
	for _, r := range p.Records {
		if r.Kind == RecordList {
			lists = append(lists, r)
			continue
		}
		if !knownSelfKind(r.Kind) {
			continue
		}
		if _, _, err := d.members.PutIdentityRecord(r.Kind, user, r.Body); err != nil {
			log.Printf("lists: a record was not kept: %v", err)
		}
	}
	if err := d.members.applyRemovals(d.id); err != nil {
		log.Printf("lists: a removal was not applied to the user's lists: %v", err)
	}
	for _, r := range lists {
		if _, _, err := d.members.PutIdentityRecord(r.Kind, user, r.Body); err != nil {
			log.Printf("lists: a record was not kept: %v", err)
		}
	}
	d.recordMachineAddrs(p.Machines)
	d.refreshOwnChain()
	if err := d.members.ApplyUserLists(d.id); err != nil {
		log.Printf("lists: the user's lists were not all applied: %v", err)
	}
	d.settleDefault()
	if len(p.Records) > 0 {
		d.notify()
	}
}

func knownSelfKind(k string) bool {
	for _, s := range selfRecordKinds {
		if s == k {
			return true
		}
	}
	return false
}

// handleSelfLists answers another of the user's machines: it keeps what was sent,
// and answers with the records the sender does not hold.
func (d *Daemon) handleSelfLists(w http.ResponseWriter, r *http.Request) {
	if !d.id.HasUser() {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var req selfListsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.checkSelfListsRequest(req, r); err != nil {
		log.Printf("lists: refused a request from %s — %v", PeerName(req.Signer), err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var p selfListsPayload
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Endpoint != "" {
		if err := d.members.RecordMachineAddress(req.Signer, d.id.User, req.Endpoint); err != nil {
			log.Printf("lists: could not record where %s listens: %v", PeerName(req.Signer), err)
		}
	}
	d.markPeerHeardFrom(req.Signer)
	d.ingestSelfRecords(p)
	have := map[string]bool{}
	for _, h := range p.Have {
		have[h] = true
	}
	var out selfListsPayload
	for _, rec := range d.members.storedSelfRecords(d.id.User) {
		if !have[rec.Hash] {
			out.Records = append(out.Records, rec.selfRecord)
		}
	}
	out.Machines = d.ownMachineAddrs()
	writeJSON(w, out)
}

// checkSelfListsRequest establishes that a machine of this machine's own user, on
// the other end of the pinned connection, sent the request now.
func (d *Daemon) checkSelfListsRequest(req selfListsRequest, r *http.Request) error {
	// A cloud session takes the user's lists from the user's machines and gives them
	// none, so it fetches over its own route and never exchanges here (D-245, a cloud
	// session takes its user's lists only from one of the user's machines).
	if req.Chain.IsTask() {
		return errors.New("a cloud session fetches the user's lists and does not exchange them")
	}
	return d.checkSelfRequest(selfListsTag, req, r)
}

// checkSelfRequest establishes that a key whose chain leads to this machine's own
// user, on the other end of the pinned connection, signed the request under tag now.
func (d *Daemon) checkSelfRequest(tag string, req selfListsRequest, r *http.Request) error {
	if req.User != d.id.User || req.Chain == nil {
		return errors.New("not a machine of this machine's user")
	}
	pub, err := PublicFromPeerID(req.Signer)
	if err != nil {
		return err
	}
	sig, err := base64.RawURLEncoding.DecodeString(req.Signature)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, selfRequestBytes(tag, req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload), sig) {
		return errors.New("signature does not match the machine presenting it")
	}
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		if k, ok := r.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey); !ok || PeerIDFromPublic(k) != req.Signer {
			return errors.New("the request is signed by a machine other than the one connected")
		}
	}
	// A task whose certificate has run out asks for the lists and is renewed (D-387, the user's machines renew a cloud task's certificate).
	if _, err := d.members.checkLiveChainFor(req.User, req.Signer, *req.Chain, time.Now(), tag == selfFetchTag); err != nil {
		return err
	}
	t, err := time.Parse(time.RFC3339Nano, req.Timestamp)
	if err != nil {
		return err
	}
	if age := time.Since(t); age > authTolerance || age < -authTolerance {
		return errors.New("stale")
	}
	if !d.replay.admit(req.Nonce, time.Now().UTC()) {
		return errors.New("replayed")
	}
	return nil
}

// exchangeSelfLists exchanges records with each of the user's other machines this
// machine has an address for. A machine that does not answer is tried at the next
// round, and its records stay unacknowledged until it does.
func (d *Daemon) exchangeSelfLists() {
	// A cloud session fetches the user's lists instead (D-245).
	if !d.id.HasUser() || d.id.Chain.IsTask() {
		return
	}
	ms, err := d.members.UserMachines(d.id.User)
	if err != nil {
		return
	}
	counting := d.members.countingMachines(d.id.User)
	for _, m := range ms {
		// Only a machine whose custody record verifies, and that no removal names, is a machine of
		// the user to send the user's records to.
		if m.MachineKey == d.id.PeerID || m.Endpoint == "" {
			continue
		}
		if _, ok := counting[m.MachineKey]; !ok {
			continue
		}
		if err := d.exchangeWith(m.MachineKey, m.Endpoint); err != nil {
			d.markPeerUnreachable(m.Endpoint, err)
			continue
		}
		d.markPeerSeen(m.Endpoint)
	}
	// A rename that got no answer is sent again once the exchange has had the chance to bring the
	// renamed machine's record, which settles it (D-447, a machine renamed from another machine's
	// page signs its new custody record at that machine's signed request). It is sent apart from
	// the exchange, since waking a hosted machine can hold a request for a minute.
	d.inBackground(d.resendRenames)
}

// exchangeWith sends one machine the records it has not acknowledged, and keeps what
// it answers with.
func (d *Daemon) exchangeWith(machine, addr string) error {
	id := d.id
	recs := d.members.storedSelfRecords(id.User)
	d.flows.mu.Lock()
	acked := d.flows.acked[machine]
	d.flows.mu.Unlock()
	var p selfListsPayload
	var sent []string
	for _, r := range recs {
		p.Have = append(p.Have, r.Hash)
		if !acked[r.Hash] {
			p.Records = append(p.Records, r.selfRecord)
			sent = append(sent, r.Hash)
		}
	}
	p.Machines = d.ownMachineAddrs()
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
		selfListsBytes(req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload)))
	conf, err := d.clientConfig(id.User)
	if err != nil {
		return err
	}
	// A hosted machine is woken only for an exchange that carries what it has not
	// acknowledged, since an exchange that carries nothing new is a poll of the user's
	// lists (D-350, a sender wakes a hosted machine before a request that must reach it,
	// and never before a poll).
	timeout := 15 * time.Second
	if len(sent) > 0 {
		timeout = d.wakeFor(addr, timeout)
	}
	client, err := clientFor(addr, timeout, conf)
	if err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	resp, err := client.Post(peerURL("/self/lists"), "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	var answer selfListsPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&answer); err != nil {
		return err
	}
	d.flows.mu.Lock()
	if d.flows.acked == nil {
		d.flows.acked = map[string]map[string]bool{}
	}
	if d.flows.acked[machine] == nil {
		d.flows.acked[machine] = map[string]bool{}
	}
	for _, h := range sent {
		d.flows.acked[machine][h] = true
	}
	d.flows.mu.Unlock()
	d.ingestSelfRecords(answer)
	return nil
}

// RunSelfLists exchanges records with the user's other machines on a slow cycle. A
// change reaches them at the next round with nothing for the user to do (D-228).
func (d *Daemon) RunSelfLists(every time.Duration) {
	for {
		d.exchangeSelfLists()
		time.Sleep(every)
	}
}

// settleDefault has this machine take itself as the user's default while the lists hold no
// designation of a machine that counts, and sign again a designation of itself that another
// machine made (D-443, the user's first machine is their default machine until the user designates
// another). The default then keeps every ordinary room it holds only for its structure, and every
// machine and cloud session records the default as one of each ordinary room's machines (D-103, an address belongs to a machine and is stored in one place).
func (d *Daemon) settleDefault() {
	if err := d.members.settleDefault(d.id); err != nil {
		log.Printf("lists: the default machine was not settled: %v", err)
	}
	if err := d.members.keepAsDefault(d.id); err != nil {
		log.Printf("lists: the rooms were not all kept on the default machine: %v", err)
	}
	if err := d.members.recordDefaultInRooms(d.id); err != nil {
		log.Printf("lists: the default machine was not recorded in every room: %v", err)
	}
	// An offer the lists brought, of a room whose invitation the user accepted by link here, is kept
	// as the default keeps every ordinary room (D-464, accepting an invitation by link is a pending
	// join).
	d.keepAcceptedOffers()
}
