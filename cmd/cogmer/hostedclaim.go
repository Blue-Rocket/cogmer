package main

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// --- a new hosted machine's first identity (D-360) ---
//
// A hosted machine is made before its user has an identity, and its page is what makes one. The
// operator writes the SHA-256 of a one-time claim token, in hex, to the file `claim` in the
// machine's state directory, and sends the browser that signed up to the page with the token after
// `#`. Until the machine has a user, a session that does not open with that token is refused, and
// one that does reaches only the routes that make an identity with a passkey. Once the identity
// exists the machine deletes the file, so the token makes one identity and no second, and admits
// the page key that the session proved, so the browser that made the identity reads the rooms
// without signing in again.

// claimFile holds the hash of the claim token in the state directory.
const claimFile = "claim"

// maxClaimToken bounds a token a page sends.
const maxClaimToken = 256

func (d *Daemon) claimPath() string { return filepath.Join(d.homeDirectory(), claimFile) }

// pageClaimLine is what a page sends after "claim": the token, the page's address and key, and
// the page key's signature over the session's handshake hash.
type pageClaimLine struct {
	Claim   string `json:"claim"`
	Page    string `json:"page"`
	PageKey string `json:"pageKey"`
	Proof   string `json:"proof"`
}

// claimTokenHash is the hash the operator writes for token.
func claimTokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// claimMatches reports whether token is the one whose hash the operator wrote, on a machine that
// has no user. A machine that has one deletes a claim file it still finds, which a stop between
// making the identity and deleting the file leaves.
func (d *Daemon) claimMatches(token string) bool {
	if d.id.HasUser() {
		_ = os.Remove(d.claimPath())
		return false
	}
	if token == "" || len(token) > maxClaimToken {
		return false
	}
	raw, err := os.ReadFile(d.claimPath())
	if err != nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(string(raw)))
	return len(want) == sha256.Size*2 && subtle.ConstantTimeCompare([]byte(want), []byte(claimTokenHash(token))) == 1
}

// checkPageClaim verifies a claim for the session whose handshake hash is hash.
func (d *Daemon) checkPageClaim(c pageClaimLine, hash [32]byte) error {
	if !isHostedPage(c.Page, d.domain()) {
		return errors.New("the claim names no hosted page")
	}
	key, err := parsePageKey(c.PageKey)
	if err != nil {
		return err
	}
	if err := verifyPageProof(key, hash, c.Proof); err != nil {
		return err
	}
	if !d.claimMatches(c.Claim) {
		return errors.New("that claim is not this machine's, or it was used. Sign in to your hosting account for a new one.")
	}
	return nil
}

// unclaimedRefusal is what a machine with no user answers a session that does not open with a
// claim.
const unclaimedRefusal = "this machine has no user yet, and becomes yours only from the page your hosting account sent you to when you signed up"

// claimMux is the routes a session that holds the claim reaches: making an identity with a
// passkey through the signing page, as the daemon's own page on a computer makes one, or joining
// the identity of a user who has one, with the custody record their passkey signed for this machine
// on the signing page before the machine's page opened (D-439, a user with an identity gets a hosted
// machine through the account service, which hands the machine's page the custody record).
func (d *Daemon) claimMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/identity/passkey/create", sessionAction(d.handlePasskeyCreate))
	mux.HandleFunc("/identity/passkey/created", sessionAction(d.handlePasskeyCreated))
	mux.HandleFunc("/identity/passkey/signed", sessionAction(d.handlePasskeySigned))
	mux.HandleFunc("/identity/passkey/join", sessionAction(d.handleHostedJoin))
	return mux
}

// hostedJoinRequest is what a new hosted machine's page sends to join its user's identity: the
// custody record of this machine's key that the user's passkey signed, which the account service
// handed the page with the claim, the passkey's credential, and the user's machines the signing
// page remembers.
type hostedJoinRequest struct {
	// Custody is signed with its user left empty, and User is the user whose passkey signed it
	// (D-373, the user's passkey attests where each of their machines runs).
	Custody    MachineCustody `json:"custody"`
	User       string         `json:"user"`
	Credential string         `json:"credential"`
	Machines   []string       `json:"machines,omitempty"`
	// Default is the box the account service's add page showed, ticked or not, when the user's
	// default machine is not hosted, and is absent when the page showed none (D-439, a user with an
	// identity gets a hosted machine through the account service, whose add page offers it as the
	// default).
	Default *bool `json:"default,omitempty"`
}

// hostedMachineName is the name a hosted machine carries among its user's machines, as when its
// claim makes the user's first identity (D-360).
const hostedMachineName = "hosted"

// handleHostedJoin has one of the user's machines add this one, as D-398 (a machine is added with
// the user's passkey alone) adds a machine whose page had the passkey sign its custody record. The
// record must be the passkey's word that this machine's own key runs on a computer the user's
// domain hosts, for a passkey user of this machine's domain, so that a page can make this machine
// no one's but the user who signed for it, and never one the user controls.
func (d *Daemon) handleHostedJoin(w http.ResponseWriter, r *http.Request) {
	var req hostedJoinRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if d.id.HasUser() {
		writeJSON(w, identityResult{Error: d.speaksForUser()})
		return
	}
	cust := req.Custody
	user := req.User
	if cust.User != "" {
		writeJSON(w, identityResult{Error: "The record your passkey signed names a user, where a hosted machine's names none."})
		return
	}
	if _, dom, err := splitUserID(user); err != nil || dom != d.domain() || !IsP256ID(user) {
		writeJSON(w, identityResult{Error: "The record your passkey signed is not for a cogmer user of " + d.domain() + "."})
		return
	}
	if cust.Where != CustodyHosted {
		writeJSON(w, identityResult{Error: "The record your passkey signed does not say this machine is hosted, so this machine does not take it."})
		return
	}
	if err := cust.verifyPasskey(user, d.id.PeerID); err != nil {
		writeJSON(w, identityResult{Error: "The record your passkey signed is not for this machine: " + err.Error()})
		return
	}
	// The machine signs a record it is handed only when its serial is the counter's next, so that
	// no page sets a serial the machine has not reached (D-445, a machine's certificate is the
	// custody record its user's passkey signs; D-439, a user with an identity gets a hosted machine
	// through the account service).
	signed, err := d.signHandedCustody(user, cust)
	if err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	var filed []filedChain
	if req.Credential != "" {
		filed, _ = taskLookup(d, req.Credential)
	}
	res := d.joinUser(user, signed, signed.Name, req.Machines, filed)
	if res.Status == "joined" {
		d.recordDefaultBox(req.Default)
	}
	writeJSON(w, res)
}

// recordDefaultBox records in the user's lists, once this machine has joined the identity, the box
// the add page showed: ticked, as a designation of this machine as the default one above the highest
// seen, and unticked, as the user declining it, so that no page proposes it as the default again,
// though the machines page still lets the user designate it (D-439, a user with an identity gets a
// hosted machine through the account service, whose add page offers it as the default; D-443, the
// user's first machine is their default machine until the user designates another; D-228, a user's
// colleagues, verifications, labels and rooms belong to the user). A page that showed no box records
// nothing.
func (d *Daemon) recordDefaultBox(ticked *bool) {
	if ticked == nil {
		return
	}
	id := d.id
	var err error
	if *ticked {
		err = d.members.designateDefault(id, id.PeerID)
	} else {
		err = d.members.writeListChange(id, entryDeclinedDefault+id.PeerID, true)
	}
	if err != nil {
		log.Printf("add: the box the add page showed was not recorded: %v", err)
		return
	}
	d.settleDefault()
	d.notify()
	d.inBackground(d.exchangeSelfLists)
}

// errCustodySerial is a custody record handed to this machine whose serial is not its counter's
// next, with that next serial, so that the page that prepared it can have the passkey sign it again
// with that serial.
type errCustodySerial struct{ got, next uint64 }

func (e errCustodySerial) Error() string {
	if e.got > e.next {
		return fmt.Sprintf("The record carries serial %d, above %d, the next this machine gives, so it does not take it.", e.got, e.next)
	}
	return fmt.Sprintf("The record carries serial %d, and this machine has given that serial already; it takes the record again with serial %d.", e.got, e.next)
}

// signHandedCustody signs, with this machine's key, a custody record of its key that the passkey
// signed and a page or another of the user's machines handed it, once its serial is the next of the
// machine's counter, which it records first with the record's hash (D-445, a machine's certificate
// is the custody record its user's passkey signs). The record it signed last is signed again when it
// is handed again, since that gives no serial anew.
func (d *Daemon) signHandedCustody(user string, c MachineCustody) (MachineCustody, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	again := c.Serial == next.CustodySerial && next.HandedCustody != "" && next.HandedCustody == HashString(c.Hash())
	if want := next.CustodySerial + 1; c.Serial != want && !again {
		return MachineCustody{}, errCustodySerial{got: c.Serial, next: want}
	}
	next.CustodySerial, next.HandedCustody = c.Serial, HashString(c.Hash())
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return MachineCustody{}, err
	}
	d.id = &next
	signed := c.SignedBy(next.private)
	if err := signed.VerifyFor(user, next.PeerID); err != nil {
		return MachineCustody{}, err
	}
	return signed, nil
}

// machineChain is what the account service needs to have the operator certify this machine as
// hosted: the user, the machine's chain, the machine's custody record, by which the account service
// checks that the machine is the user's (D-360, a new hosted machine makes its first identity only
// for the page that holds its claim token; D-445, a machine's certificate is the custody record its
// user's passkey signs, and a user has no shared key), and the passkey's credential in base64url,
// under which the copy at the user's domain files the record.
type machineChain struct {
	User       string          `json:"user"`
	Chain      *Chain          `json:"chain"`
	Custody    *MachineCustody `json:"custody"`
	Credential string          `json:"credential"`
}

func (d *Daemon) machineChain() machineChain {
	id := d.id
	out := machineChain{User: id.User, Chain: id.Chain, Credential: id.Passkey}
	if id.Chain != nil {
		out.Custody = id.Chain.Custody
	}
	return out
}

// claimedResult is what the page is told once the identity exists, which the page sends the
// account service with the claim token.
type claimedResult struct {
	Status string `json:"status"`
	machineChain
}

// hostedChain is what a signed-in page reads at /hosted/chain: the machine's chain, and whether it
// carries its operator's certificates. A page whose machine has none sends the chain to the account
// service, which a page that lost the claim's answer has no other way to do (D-360).
type hostedChain struct {
	Hosted bool `json:"hosted"`
	// NeedsCustody says the chain carries no custody record for this machine's key, and Restored
	// that a re-key is why, so that the page offers the passkey's signature (serveCustody).
	NeedsCustody bool `json:"needsCustody,omitempty"`
	Restored     bool `json:"restored,omitempty"`
	// Address is the email address the operator's file names and whether it is confirmed, which
	// the page shows (D-440).
	Address *addressView `json:"address,omitempty"`
	machineChain
}

func (d *Daemon) handleHostedChain(w http.ResponseWriter, r *http.Request) {
	id := d.id
	if !id.HasUser() {
		http.Error(w, "this machine has no user identity yet", http.StatusNotFound)
		return
	}
	needs := awaitsCustody(id)
	writeJSON(w, hostedChain{Hosted: id.Chain.Hosting != nil, NeedsCustody: needs, Restored: needs && d.restoredAwaiting(),
		Address: d.addressView(time.Now()), machineChain: d.machineChain()})
}

// finishClaim deletes the claim and admits the page key of the session that made the identity,
// and gives what the page is told.
func (d *Daemon) finishClaim(c pageClaimLine) ([]byte, error) {
	if err := os.Remove(d.claimPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("hosted page: the claim was not deleted: %v", err)
	}
	if err := d.admitPageKey(c.PageKey, c.Page); err != nil {
		return nil, err
	}
	return json.Marshal(claimedResult{Status: "created", machineChain: d.machineChain()})
}

// serveClaimConn serves a session that opened with the claim, until the identity exists or the
// connection ends.
func (d *Daemon) serveClaimConn(c net.Conn, r *bufio.Reader, claim pageClaimLine) {
	mux := d.claimMux()
	for {
		_ = c.SetReadDeadline(time.Now().Add(viewIdle))
		req, err := readSessionRequest(r)
		if errors.Is(err, errBadSessionRequest) {
			_ = writeViewReply(c, http.StatusBadRequest, "text/plain", []byte(err.Error()+"\n"))
			return
		}
		if err != nil {
			return
		}
		if d.id.HasUser() {
			_ = writeViewReply(c, http.StatusUnauthorized, "text/plain", []byte("this machine has its user; sign in with your passkey\n"))
			return
		}
		reply := &viewReply{header: http.Header{}, status: http.StatusOK}
		mux.ServeHTTP(reply, req)
		if d.id.HasUser() {
			body, err := d.finishClaim(claim)
			if err != nil {
				_ = writeViewReply(c, http.StatusInternalServerError, "text/plain", []byte(err.Error()+"\n"))
			} else {
				_ = writeViewReply(c, http.StatusOK, "application/json", body)
			}
			return
		}
		mediaType := strings.TrimSpace(strings.SplitN(reply.header.Get("Content-Type"), ";", 2)[0])
		if writeViewReply(c, reply.status, mediaType, reply.body.Bytes()) != nil {
			return
		}
	}
}
