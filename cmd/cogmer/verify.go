package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Verification is a thing both people do, not a thing one does to the other.
//
// Each side runs `cogmer verify <peer>`; each daemon holds a session until
// the other appears. Nothing arrives unsolicited, so this adds no inbound surface
// and no prompt anyone can be trained to dismiss. Whether a peer may ever make
// something appear on another machine unasked is undecided, and verification does
// not depend on the answer, by construction rather than by a rule someone has to
// remember.
//
// It is a separate act from joining, and from admission. Admission decides whether
// a peer may enter a room; this decides whether the key on file is the key the
// person you know actually holds. They answer different questions and are recorded
// separately.

const verifyTimeout = 90 * time.Second

type verifySession struct {
	peerID string
	nonce  []byte
	commit []byte

	mu          sync.Mutex
	theirCommit []byte
	theirNonce  []byte
	created     time.Time
}

type verifyMessage struct {
	Step      string `json:"step"` // "commit" or "reveal"
	PeerID    string `json:"peerId"`
	Payload   string `json:"payload"` // base64url: the commitment, or the nonce
	Signature string `json:"signature"`
	// Signer and Chain are present from a machine that speaks for a user: PeerID
	// names the user, whose identifier the two words are computed over, and the
	// machine's own key signs, with the chain tying that key to the user (D-048,
	// each machine proves its presence with its own key and its chain ties the key
	// to the identifier the words name).
	Signer string `json:"signer,omitempty"`
	Chain  *Chain `json:"chain,omitempty"`
}

// signedVerifyMessage is this machine's step: as the user it speaks for, signed by
// its own key with its chain beside, or as its own key when it has no user.
func (d *Daemon) signedVerifyMessage(step string, payload []byte) verifyMessage {
	msg := verifyMessage{
		Step: step, PeerID: d.id.Peer(),
		Payload:   base64.RawURLEncoding.EncodeToString(payload),
		Signature: base64.RawURLEncoding.EncodeToString(signVerify(d.id.private, step, d.id.Peer(), payload)),
	}
	if d.id.HasUser() {
		c := *d.id.Chain
		msg.Signer, msg.Chain = d.id.PeerID, &c
	}
	return msg
}

// checkVerifyMessage checks a step's signature. Without a chain it is the peer's own
// key that signs, as it always was. With one, the machine key signs over the user's
// identifier, and the chain must tie that key to the user and the machine must be
// neither removed nor suspended (D-220, a removal names the last event of a machine
// that counts; D-234, a suspended machine is refused). The verification is the
// user's, so whichever machine of theirs answers, it is the user who is verified.
func (d *Daemon) checkVerifyMessage(msg verifyMessage, payload, sig []byte) error {
	if msg.Chain == nil {
		if !checkVerify(msg.PeerID, msg.Step, payload, sig) {
			return errors.New("signature does not match the peer id presenting it")
		}
		return nil
	}
	pub, err := PublicFromPeerID(msg.Signer)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, verifyBytes(msg.Step, msg.PeerID, payload), sig) {
		return errors.New("signature does not match the machine presenting it")
	}
	if _, err := d.members.checkLiveChain(msg.PeerID, msg.Signer, *msg.Chain, time.Now()); err != nil {
		return fmt.Errorf("%s does not speak for %s: %w", PeerName(msg.Signer), PeerName(msg.PeerID), err)
	}
	return nil
}

// startVerify opens a session for a peer, replacing any earlier one. A second
// attempt should begin afresh rather than continue a half-finished exchange: a
// nonce reused across attempts is a nonce an attacker has already seen.
func (d *Daemon) startVerify(peerID string) (*verifySession, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	s := &verifySession{
		peerID: peerID, nonce: nonce,
		commit: sasCommitment(d.id.Peer(), nonce), created: time.Now(),
	}
	d.verifyMu.Lock()
	if d.verifying == nil {
		d.verifying = map[string]*verifySession{}
	}
	d.verifying[peerID] = s
	d.verifyMu.Unlock()
	return s, nil
}

func (d *Daemon) verifySessionFor(peerID string) (*verifySession, bool) {
	d.verifyMu.Lock()
	defer d.verifyMu.Unlock()
	s, ok := d.verifying[peerID]
	if ok && time.Since(s.created) > verifyTimeout {
		delete(d.verifying, peerID)
		return nil, false
	}
	return s, ok
}

func (d *Daemon) endVerify(peerID string) {
	d.verifyMu.Lock()
	delete(d.verifying, peerID)
	d.verifyMu.Unlock()
}

// handleVerify answers a peer's step in the exchange.
//
// A session must already exist, which is what keeps this from being an inbound
// channel: a peer whose user has not asked to verify gets "not expecting" and
// nothing is displayed to anyone. The caller must also be a peer this machine
// knows -- verification confirms a key already on file, and there is no key to
// confirm for a stranger.
func (d *Daemon) handleVerify(w http.ResponseWriter, r *http.Request) {
	var msg verifyMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&msg); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	payload, err := base64.RawURLEncoding.DecodeString(msg.Payload)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	sig, err := base64.RawURLEncoding.DecodeString(msg.Signature)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.checkVerifyMessage(msg, payload, sig); err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	// An identity made from a recovery phrase verifies only a passkey identity (D-372).
	if phrasePairingRefusal(d.id, msg.PeerID) != "" {
		http.Error(w, "this machine's identity only moves to a passkey identity", http.StatusForbidden)
		return
	}
	// The machine that signed is the machine on the other end of this pinned
	// connection, so a step cannot be relayed from another connection (D-048, each
	// machine proves its presence over a connection pinned to its key).
	if msg.Chain != nil && r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		if pub, ok := r.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey); !ok || PeerIDFromPublic(pub) != msg.Signer {
			http.Error(w, "the step is signed by a machine other than the one connected", http.StatusUnauthorized)
			return
		}
	}
	// Two ways of not being ready, and both are ordinary rather than wrong.
	//
	// 409 rather than 401 for "I do not know you": two people pair within seconds
	// of each other, so whoever types first always arrives before the other has
	// recorded them. Answering 401 made that a hard failure, which meant the first
	// person to type always lost. Found on a two-machine run, where the ordering is
	// real rather than arranged.
	//
	// 401 is now reserved for a signature that does not verify, which is the only
	// answer here that waiting cannot fix.
	if !d.members.Knows(msg.PeerID) {
		http.Error(w, "not a peer this machine knows yet", http.StatusConflict)
		return
	}
	s, ok := d.verifySessionFor(msg.PeerID)
	if !ok {
		http.Error(w, "not expecting a verification", http.StatusConflict)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	switch msg.Step {
	case "commit":
		s.theirCommit = payload
		reply(w, d, s, "commit", s.commit)
	case "reveal":
		// The commitment must have arrived first and must open. Accepting a reveal
		// from a peer that never committed would let it choose its nonce after
		// seeing ours, which is the whole of the attack this protocol prevents.
		if s.theirCommit == nil {
			http.Error(w, "reveal before commit", http.StatusBadRequest)
			return
		}
		if !sasOpens(s.theirCommit, msg.PeerID, payload) {
			http.Error(w, "revealed nonce does not open the commitment", http.StatusBadRequest)
			return
		}
		s.theirNonce = payload
		reply(w, d, s, "reveal", s.nonce)
	default:
		http.Error(w, "unknown step", http.StatusBadRequest)
	}
}

func reply(w http.ResponseWriter, d *Daemon, s *verifySession, step string, payload []byte) {
	writeJSON(w, d.signedVerifyMessage(step, payload))
}

// verifyTargets is where to look for ONE named peer, and deliberately not
// everywhere this machine could dial.
//
// Verification was handed syncTargets(), which is every address the daemon knows.
// Two things were wrong with that. Most of those addresses cannot answer: since
// D-103 put every address in known_peers, each one belongs to a key that is not
// the key being verified, and clientConfig(peerID) refuses exactly that. So the
// sweep spent a dial and a timeout on peers that were never candidates.
//
// The other is the reason this is worth a function. Verifying with one colleague
// opened a connection to every colleague, which makes a private act -- two people
// on a call, comparing two words -- visible to everybody else on the list, every
// time. Nothing about pairing with Alice is Bob's business.
//
// It also cost §4 its alarm. §4 says that reaching an unexpected key while
// verifying a named peer is worth telling somebody about, and that could not be
// said while a wrong key was the ORDINARY outcome of most dials. Against one
// address recorded for one peer it is once again the exception it is described as.
//
// COGMER_PEERS stays in the list because those addresses name no peer: they
// are configured for this machine, so one of them may be the peer we want and
// nothing but dialling can tell. Everything else is somebody else's address.
//
// A colleague is a user who may have several machines, each with an address, and
// the exchange runs with whichever of them answers, since each is certified to the
// user asked for (D-052, the two-word comparison is its own act, run by both users at once).
func (d *Daemon) verifyTargets(peerID string) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range append(d.members.PeerEndpointsOf(peerID), peerList()...) {
		if a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

// RunVerification drives the exchange to a string of words, or to an error.
//
// Commit, commit, reveal, reveal -- in that order, and the order IS the security.
// Both nonces are fixed before either is known, so a relaying attacker must choose
// what he shows each side while blind to what the other will show.
// Both sides run this at once, and only ONE of them needs to drive.
//
// Each side starts a session and then does two things in the same loop: tries to
// drive the exchange outward, and watches whether the other side has already
// driven it inward. Whichever completes first yields the words.
//
// Driving from both ends looks symmetric and is not: the side that finishes tears
// its session down, so a peer that started a moment later finds nothing to talk to
// and waits until it times out. That is not a rare race -- it is what happens
// whenever two people type a few seconds apart, which is always.
//
// Commit, commit, reveal, reveal -- in that order, and the order IS the security.
// Both nonces are fixed before either is known, so a relaying attacker must choose
// what he shows each side while blind to what the other will show.
func (d *Daemon) RunVerification(peerID string, addrs []string) (string, error) {
	s, err := d.startVerify(peerID)
	if err != nil {
		return "", err
	}
	defer d.endVerify(peerID)

	deadline := time.Now().Add(verifyTimeout)

	for {
		// Inbound: the other side ran the whole exchange against this session, so
		// the nonce it revealed is already here and nothing further is needed.
		s.mu.Lock()
		theirs := s.theirNonce
		s.mu.Unlock()
		if theirs != nil {
			return SAS(d.id.Peer(), s.nonce, peerID, theirs), nil
		}

		// Outbound: one round against each address we know of, keeping the one that
		// answers signed by the identity we asked for. A reply from a different peer
		// is a wrong peer, not a wrong address, and verifyStep refuses it.
		var lastErr error
		for _, addr := range addrs {
			// The strongest form of the pin: this dial is for one named peer, so
			// reaching a different key at that address is refused outright.
			conf, cerr := d.clientConfig(peerID)
			if cerr != nil {
				return "", cerr
			}
			// A hosted machine is woken first (D-350, a sender wakes a hosted machine
			// before a request that must reach it, and never before a poll).
			client, err := clientFor(addr, d.wakeFor(addr, 10*time.Second), conf)
			if err != nil {
				lastErr = err
				continue
			}
			theirCommit, err := d.verifyStep(client, addr, peerID, "commit", s.commit)
			if err != nil {
				lastErr = err
				continue
			}
			theirNonce, err := d.verifyStep(client, addr, peerID, "reveal", s.nonce)
			if err != nil {
				// The same tolerance the commit step above has, and for a reason
				// that only shows up under load: the other side can finish
				// between our two calls and discard its session, so our reveal
				// arrives at a daemon no longer expecting one. It has already
				// sent us its own reveal by then, and the inbound check at the
				// top of the loop finds it. Returning here instead made one side
				// fail while the other succeeded (D-102).
				lastErr = err
				continue
			}
			if !sasOpens(theirCommit, peerID, theirNonce) {
				// The peer revealed something other than what it committed to.
				// That is not a mismatch to read aloud -- it is a protocol
				// violation, and the only thing that does it is an attempt to
				// choose a nonce after seeing ours.
				return "", errors.New("the peer's revealed nonce does not match what it committed to; " +
					"this is not a network fault and must not be retried")
			}
			return SAS(d.id.Peer(), s.nonce, peerID, theirNonce), nil
		}
		if lastErr != nil && !errors.Is(lastErr, errPeerNotReady) && !isReachErr(lastErr) {
			return "", lastErr
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%s did not run /cogmer:peer-pair within %s",
				d.members.ShownAs(peerID), verifyTimeout)
		}
		time.Sleep(time.Second)
	}
}

var errPeerNotReady = errors.New("peer is not expecting a verification")

// isReachErr distinguishes "that address is not answering" from a refusal, so a
// candidate list containing dead addresses does not abort the attempt.
func isReachErr(err error) bool {
	var ue *url.Error
	return errors.As(err, &ue)
}

func (d *Daemon) verifyStep(client *http.Client, addr, expect, step string, payload []byte) ([]byte, error) {
	body, _ := json.Marshal(d.signedVerifyMessage(step, payload))
	resp, err := client.Post(peerURL("/verify"), "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return nil, errPeerNotReady
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("verification refused: %s", resp.Status)
	}
	var msg verifyMessage
	if err := json.NewDecoder(resp.Body).Decode(&msg); err != nil {
		return nil, err
	}
	out, err := base64.RawURLEncoding.DecodeString(msg.Payload)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(msg.Signature)
	if err != nil {
		return nil, err
	}
	if msg.PeerID != expect {
		return nil, fmt.Errorf("that address answered as %s, not %s", PeerName(msg.PeerID), PeerName(expect))
	}
	if err := d.checkVerifyMessage(msg, out, sig); err != nil {
		return nil, fmt.Errorf("the peer's reply is not signed by the key it claims: %w", err)
	}
	return out, nil
}

// --- the local side: a person asks for a verification, and answers it ---

type verifyStartRequest struct {
	Peer string `json:"peer"`
	// PairID lets the view name a pairing rather than a peer. The page never
	// carries an identifier it could start an exchange with on its own: it holds a
	// link, and the daemon decides what that link means (D-180).
	PairID string `json:"pairId,omitempty"`
}

type verifyStartResponse struct {
	Peer  string `json:"peer"`
	Name  string `json:"name"`
	Words string `json:"words"`
	// Disclosure is where the operator of the peer's domain departs from cogmer's
	// commitments, shown beside the words before the user compares them (D-380).
	Disclosure *disclosure `json:"disclosure,omitempty"`
	Error      string      `json:"error,omitempty"`
}

type verifyConfirmRequest struct {
	Peer    string `json:"peer"`
	PairID  string `json:"pairId,omitempty"`
	Matched bool   `json:"matched"`
}

// peerFromRequest resolves whichever of the two a caller used. The CLI names a
// peer; the view names a pairing.
func (d *Daemon) peerFromRequest(peer, pairID string) (string, bool) {
	if pairID != "" {
		return d.peerForPairing(pairID)
	}
	return peer, peer != ""
}

// handleVerifyStart runs the exchange for a peer named by this machine's own user.
// It is on the LOCAL routes, not the peer routes: nobody else may cause a
// verification to begin here.
func (d *Daemon) handleVerifyStart(w http.ResponseWriter, r *http.Request) {
	var req verifyStartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	peer, ok := d.peerFromRequest(req.Peer, req.PairID)
	if !ok {
		writeJSON(w, verifyStartResponse{Error: "this pairing link has expired. Start a new one with /cogmer:peer-pair."})
		return
	}
	req.Peer = peer
	if refusal := phrasePairingRefusal(d.id, req.Peer); refusal != "" {
		writeJSON(w, verifyStartResponse{Error: strings.TrimSuffix(refusal, "\n")})
		return
	}
	if !d.members.Knows(req.Peer) {
		writeJSON(w, verifyStartResponse{Error: fmt.Sprintf(
			"%s is not a peer this machine knows; /cogmer:peer-pair with their pairing string records one",
			PeerName(req.Peer))})
		return
	}
	words, err := d.RunVerification(req.Peer, d.verifyTargets(req.Peer))
	if err != nil {
		writeJSON(w, verifyStartResponse{Error: err.Error()})
		return
	}
	writeJSON(w, verifyStartResponse{Peer: req.Peer, Name: PeerName(req.Peer), Words: words, Disclosure: d.disclosureOf(req.Peer)})
}

// handleVerifyConfirm records the answer a person gave.
//
// Only a match is recorded. A mismatch deliberately stores nothing: there is no
// "failed verification" state worth keeping, because the useful response is to
// stop and say what was seen, and a stored failure invites a UI that offers to
// retry -- which is precisely what must not be offered.
func (d *Daemon) handleVerifyConfirm(w http.ResponseWriter, r *http.Request) {
	var req verifyConfirmRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	peer, ok := d.peerFromRequest(req.Peer, req.PairID)
	if !ok {
		http.Error(w, "this pairing link has expired", http.StatusBadRequest)
		return
	}
	req.Peer = peer
	// A flow with two interactions has to say what an unfinished second one means,
	// and the three endings here are genuinely different (D-184). Abandoned leaves
	// the named, unverified row, which exchanges nothing and can be resumed. Matched
	// records the verification. Differed keeps a key never verified recorded, with no
	// name and marked as mismatched, on every machine of the user's, since nothing about
	// it was ever established -- leaving the attacker's key behind wearing a colleague's
	// name obstructed pairing with the real one, and forgetting it would forget that it
	// stood in for them.
	if !req.Matched {
		if !d.members.IsVerified(peer) {
			if err := d.members.markMismatched(peer); err != nil {
				log.Printf("verify: could not take back the name of %s after a mismatch: %v", PeerName(peer), err)
			} else if err := d.members.RecordColleague(d.id, peer); err != nil {
				log.Printf("verify: the name taken back from %s was not written to your lists: %v", PeerName(peer), err)
			}
		}
		// The fingerprint travels with the refusal because the view has to show it:
		// a mismatch is evidence to be read out on the call, and this is the only
		// place it becomes visible (§25). It marks nothing on its own (D-055).
		writeJSON(w, map[string]string{
			"status":      "not recorded",
			"fingerprint": Fingerprint(req.Peer),
		})
		return
	}
	if err := d.members.MarkVerified(req.Peer); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Whatever this peer was admitted to before they could be told about it goes
	// now (D-106). Backgrounded: delivering is a network act and the person who
	// just compared two words is waiting on this response.
	d.inBackground(func() { d.deliverPending(req.Peer) })

	// The colleague, verified, belongs to the user, so the change goes to the user's
	// other machines (D-228, a colleague verified from one machine is verified from
	// all of them).
	if err := d.members.RecordColleague(d.id, req.Peer); err != nil {
		log.Printf("verify: the verification of %s was not written to your lists: %v", PeerName(req.Peer), err)
	}
	// The pairing page says which of the colleague's machines run on a computer someone else
	// holds, as their passkey attested, since those computers keep what is shared with them
	// (D-373, the user's passkey attests where each of their machines runs).
	writeJSON(w, map[string]any{"status": "verified", "name": d.members.Label(req.Peer), "hosted": d.members.HostedMachines(req.Peer)})
}
