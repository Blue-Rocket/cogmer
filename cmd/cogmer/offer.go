package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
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

// --- an invitation delivered over the channel pairing established (D-105) ---
//
// A host admits a guest by writing a guest-list row, which is the admission and is
// the host's judgment alone. This carries the news of it, so that forming a room
// costs one command rather than a command plus a string pasted into a chat window.
//
// Delivering an offer admits nobody. The row already exists on the host's side;
// this only says so. Joining stays the guest's own act, and reading the room still
// waits on verification (D-054). An offer arriving is data being stored, never a
// turn being taken, so §3.7 is untouched.

// Namespaced like every other signing tag, and arbitrary on purpose: nothing
// cryptographic may depend on the product's name (D-069).
const offerTag = protocolNamespace + "/offer/v1"

type offerRequest struct {
	Protocol  int    `json:"protocol"`
	PeerID    string `json:"peerId"` // the host, who is doing the admitting
	RoomID    string `json:"roomId"`
	RoomName  string `json:"roomName"`
	Endpoint  string `json:"endpoint"` // where the host listens
	Timestamp string `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
	// Present from a host machine that speaks for a user: PeerID is the user, the
	// machine key signs, and the chain ties the one to the other (D-219, a user is a
	// master key that certifies each of their machines).
	Signer string `json:"signer,omitempty"`
	Chain  *Chain `json:"chain,omitempty"`
	// Enclave is an enclave's founding, which hashes to RoomID only for the room it founded,
	// so the invited user is told before joining that the room is an enclave and which
	// operators it allows (D-371). An offer of an ordinary room carries none.
	Enclave *EnclaveFounding `json:"enclave,omitempty"`
}

// EnclaveFounding is what proves a room an enclave: its founder, the founding's random
// value and the domains it allows to hold its machines, which together hash to the room's
// identifier (D-374, an enclave is a room type fixed at creation).
type EnclaveFounding struct {
	Founder    string   `json:"founder"`
	Nonce      []byte   `json:"nonce"`
	Custodians []string `json:"custodians,omitempty"`
}

// founds reports whether f founds the enclave room. A founding whose custodians are not domains
// founds nothing, as a guest event naming them is refused, since the custodians are printed into
// what the user and their model read, and a founder chooses them.
func (f *EnclaveFounding) founds(room string) bool {
	return f != nil && checkCustodianList(f.Custodians) == nil && founds(f.Founder, f.Nonce, true, f.Custodians, room)
}

// offerBytes is a signing scheme of its own rather than a reuse of the sync one.
// Two messages that mean different things must not be interchangeable under one
// signature, or a captured offer could be replayed as something else (D-042,
// every signature carries a purpose tag).
func offerBytes(peerID, roomID, roomName, endpoint, ts, nonce string) []byte {
	var b strings.Builder
	put := func(s string) {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(s)))
		b.Write(n[:])
		b.WriteString(s)
	}
	put(offerTag)
	put(peerID)
	put(roomID)
	put(roomName)
	put(endpoint)
	put(ts)
	put(nonce)
	return []byte(b.String())
}

func (d *Daemon) signOffer(r Room, endpoint string) (offerRequest, error) {
	if !d.id.HasUser() {
		return offerRequest{}, errors.New("this machine has no user identity, so no machine would take its offer")
	}
	if d.id.private == nil {
		return offerRequest{}, errors.New("no private key: this peer cannot prove who it is")
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return offerRequest{}, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	o := offerRequest{
		Protocol: wireVersion, PeerID: d.id.Peer(),
		RoomID: r.RoomID, RoomName: r.RoomName, Endpoint: endpoint,
		Timestamp: ts, Nonce: nonce,
		Signature: base64.RawURLEncoding.EncodeToString(
			ed25519.Sign(d.id.private, offerBytes(d.id.Peer(), r.RoomID, r.RoomName, endpoint, ts, nonce))),
	}
	c := *d.id.Chain
	o.Signer, o.Chain = d.id.PeerID, &c
	if g := d.guestList(r.RoomID); g != nil && g.Enclave {
		o.Enclave = d.enclaveFounding(r.RoomID)
	}
	return o, nil
}

// enclaveFounding is the counted founding of the enclave roomID, from the guest events this
// machine's store holds, or nil when it holds none that founds it.
func (d *Daemon) enclaveFounding(roomID string) *EnclaveFounding {
	store, err := d.storeFor(roomID)
	if err != nil {
		return nil
	}
	g, _, err := d.resolveRoomGuests(store, roomID)
	if err != nil || g == nil || !g.Founding.founds(roomID) {
		return nil
	}
	return g.Founding
}

// handleOffer receives an invitation. It stores it, and records nothing else of a room the user has
// not agreed to join. The user agreed to join a room whose invitation they accepted by link on this
// machine, which this machine joins and keeps with no session when it is the user's default
// (keepAcceptedOffer), and a room this machine's sessions are in and its user was expelled from,
// which resumeOnOffer syncs again, since joining it was agreed to before the revocation. No session
// joins either way.
func (d *Daemon) handleOffer(w http.ResponseWriter, r *http.Request) {
	var req offerRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !speaks(req.Protocol) {
		http.Error(w, "unsupported protocol", http.StatusBadRequest)
		return
	}
	// The key that signed is the host machine's, which must speak for the user the offer
	// names under its chain and not be removed (D-220, a removal is a notice, and each room's
	// cutoff is an event the user's machines post). An offer with no chain is from a machine that
	// speaks for no passkey user, and is refused (D-370, a passkey user counts only with a
	// stamp from cogmer's stamp service).
	if req.Chain == nil {
		http.Error(w, "the offer carries no chain to a user, so it speaks for no passkey user", http.StatusForbidden)
		return
	}
	signer := req.Signer
	if _, err := d.members.checkLiveChain(req.PeerID, req.Signer, *req.Chain, time.Now()); err != nil {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	if err := refuseColleagueWithoutPasskey(req.PeerID); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	pub, err := PublicFromPeerID(signer)
	if err != nil || connectedAs(r, signer) != nil {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	sig, err := base64.RawURLEncoding.DecodeString(req.Signature)
	if err != nil || !ed25519.Verify(pub,
		offerBytes(req.PeerID, req.RoomID, req.RoomName, req.Endpoint, req.Timestamp, req.Nonce), sig) {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	t, err := time.Parse(time.RFC3339Nano, req.Timestamp)
	if err != nil {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	if age := time.Since(t); age > authTolerance || age < -authTolerance {
		http.Error(w, "stale", http.StatusUnauthorized)
		return
	}
	// An enclave's founding is taken only when it hashes to the room offered, so no host can
	// make an ordinary room look like an enclave, or an enclave allow other operators.
	if req.Enclave != nil && !req.Enclave.founds(req.RoomID) {
		http.Error(w, "the enclave's founding does not found the room offered", http.StatusBadRequest)
		return
	}
	if !d.replay.admit(req.Nonce, time.Now().UTC()) {
		http.Error(w, "replayed", http.StatusUnauthorized)
		return
	}
	// The name is stored, copied to the user's lists and printed into prompts, so one
	// NewRoomName could not have made is refused (D-134, a room's name is generated
	// from two word lists, never chosen).
	if _, ok := receivedRoomName(req.RoomName); !ok {
		http.Error(w, "the room's name is not one cogmer generates", http.StatusBadRequest)
		return
	}
	// The identifier names the file of the room's store once the room is kept or joined, so one in
	// any form a room's identifier cannot have is refused.
	if !isRoomID(req.RoomID) {
		http.Error(w, "the room's identifier is not one a room can have", http.StatusBadRequest)
		return
	}
	// Only from somebody this machine has verified. A host withholds until then
	// (D-105, an invitation is delivered to a paired guest as an offer over the paired channel), so an offer arriving early is either an older build or a peer
	// ignoring the rule — and accepting it would produce the silent room the
	// withholding exists to prevent.
	if !d.members.IsVerified(req.PeerID) {
		http.Error(w, "not verified", http.StatusForbidden)
		return
	}
	// A room this machine's user was expelled from, offered again by a guest still on
	// its list, is synced and served again rather than offered, since its sessions
	// never left it and kept capturing (D-241).
	if d.resumeOnOffer(req) {
		log.Printf("OFFER %s from %s — you were invited back, and this machine syncs the room again",
			req.RoomName, PeerName(req.PeerID))
		// An invitation the user accepted by link from the guest who invited them back is let in now,
		// as one to a room not held is below (D-464, accepting an invitation by link is a pending join).
		d.markAdmitted(req.RoomID, req.PeerID, time.Now())
		d.notify()
		writeJSON(w, map[string]string{"status": "resumed"})
		return
	}
	if err := d.members.RecordOffer(Offer{
		RoomID: req.RoomID, RoomName: req.RoomName, Host: req.PeerID, Endpoint: req.Endpoint, Enclave: req.Enclave,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// An offered room enters the user's room list as offered, so a session on any of
	// the user's machines can join it by name (D-105).
	if _, joined := d.members.RoomByID(req.RoomID); !joined {
		if err := d.members.RecordRoomOnList(d.id, req.RoomID, req.RoomName, func(v *roomEntry) {
			if len(v.Machines) == 0 {
				v.OfferedBy, v.Endpoint, v.Enclave = req.PeerID, req.Endpoint, req.Enclave
			}
		}); err != nil {
			log.Printf("offer: %s was not written to your room list: %v", req.RoomName, err)
		}
	}
	log.Print(offerLogLine(d.members, req.RoomName, req.PeerID))
	// An invitation the user accepted by link on this machine is let in now, and the user's default
	// machine joins the room and keeps its turns with no session here (D-464, accepting an
	// invitation by link is a pending join).
	now := time.Now()
	d.markAdmitted(req.RoomID, req.PeerID, now)
	d.keepAcceptedOffer(Offer{RoomID: req.RoomID, RoomName: req.RoomName, Host: req.PeerID, Endpoint: req.Endpoint, Enclave: req.Enclave}, now)
	d.notify()
	writeJSON(w, map[string]string{"status": "offered"})
}

// deliverOffer tells one peer about one room. Returns an error the caller can act
// on, because a host that cannot reach a guest must be told at the time and handed
// the string instead.
//
// A guest is a user, and the offer goes to every machine of theirs this machine has
// an address for (D-105, an invitation is delivered to a paired guest as an offer). It
// is delivered when one of them takes it, and the error of the last that did not is
// returned when none did.
func (d *Daemon) deliverOffer(peerID string, r Room) error {
	addrs := d.members.PeerEndpointsOf(peerID)
	if len(addrs) == 0 {
		return fmt.Errorf("no address recorded for %s", PeerName(peerID))
	}
	delivered := false
	var lastErr error
	for _, addr := range addrs {
		if err := d.deliverOfferTo(peerID, addr, r); err != nil {
			lastErr = err
			continue
		}
		delivered = true
	}
	if delivered {
		return nil
	}
	return lastErr
}

func (d *Daemon) deliverOfferTo(peerID, addr string, r Room) error {
	req, err := d.signOffer(r, AdvertisedEndpoint())
	if err != nil {
		return err
	}
	conf, err := d.clientConfig(peerID)
	if err != nil {
		return err
	}
	// A hosted guest's machine is woken first, and the offer is sent again while it
	// starts (D-350, a sender wakes a hosted machine before a request that must reach it,
	// and never before a poll).
	timeout := d.wakeFor(addr, 10*time.Second)
	client, err := clientFor(addr, timeout, conf)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(req)
	var resp *http.Response
	err = whileStarting(timeout != 10*time.Second, func() error {
		var perr error
		resp, perr = client.Post(peerURL("/offer"), "application/json", bytes.NewReader(body))
		return perr
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<12))
		return fmt.Errorf("%s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	return nil
}

// deliverPending sends whatever was waiting for a peer, which is every room they
// have been admitted to. Called when a verification completes: the sequence a host
// expects — invite, then verify — produces the room at the end of it rather than a
// silent one in the middle (D-105, an invitation is delivered to a paired guest as an offer over the paired channel).
func (d *Daemon) deliverPending(peerID string) {
	for _, r := range d.members.RoomsAdmitting(peerID) {
		if err := d.deliverOffer(peerID, r); err != nil {
			log.Printf("offer: could not tell %s about %s (%v); they can still be sent the invitation line",
				PeerName(peerID), r.RoomName, err)
		}
	}
}

type sendOfferRequest struct {
	Peer   string `json:"peer"`
	RoomID string `json:"roomId"`
}

type sendOfferResponse struct {
	Delivered bool   `json:"delivered"`
	Error     string `json:"error,omitempty"`
}

// handleSendOffer lets a typed command ask the daemon to deliver, because the
// daemon is what holds the tunnel and the peer certificates. A failure is returned
// rather than logged: the host must be told at the time so they can invite again once the
// guest is online (D-105).
func (d *Daemon) handleSendOffer(w http.ResponseWriter, r *http.Request) {
	var req sendOfferRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// No machine invites a colleague who is not a passkey user (D-372).
	if err := refuseColleagueWithoutPasskey(req.Peer); err != nil {
		writeJSON(w, sendOfferResponse{Error: "That colleague is not a passkey user, and only a passkey user takes part in a room, so nothing was changed."})
		return
	}
	room, ok := d.members.RoomByID(req.RoomID)
	if !ok {
		writeJSON(w, sendOfferResponse{Error: "no such room"})
		return
	}
	if err := d.deliverOffer(req.Peer, room); err != nil {
		writeJSON(w, sendOfferResponse{Error: err.Error()})
		return
	}
	writeJSON(w, sendOfferResponse{Delivered: true})
}

// offerLogLine is the daemon log's line for a room offered to this machine's user. It names the
// colleague as the user knows them (D-316, a colleague the user has not named is shown by their claim
// with the end of their key), and gives the command in the form of each host, since the daemon serves
// sessions of both and the log is read outside any one of them.
func offerLogLine(m *Membership, room, host string) string {
	return fmt.Sprintf("OFFER %s from %s — accept it in a session with /cogmer:room-join %s in Claude Code, or $cogmer room-join %s in Codex",
		room, m.ShownAs(host), room, room)
}
