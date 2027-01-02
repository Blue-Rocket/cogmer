package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// --- a hosted user's page and its session with the machine (D-345) ---
//
// A hosted user reads and acts on their rooms from a page at https://<id>.<domain>. The proxy in
// front of the hosted machines relays the page's WebSocket to the daemon's socket at /session, or
// the page dials the machine's key through the relay, and either way the page and the daemon run
// the Noise handshake of D-341 to the X25519 form of the machine key. Reaching the socket or the
// relay gives a connection nothing (D-325): authority comes only from what the page proves inside
// the session.
//
// The page proves it is the user's in one of two ways, on the session's first line:
//
//   - "signin <json>": a record of the user's passkey sign-in, which names this machine, the page,
//     a P-256 key the page made and keeps, and a challenge this machine issued, with the passkey's
//     WebAuthn assertion over the record's hash and the page key's signature over this session's
//     handshake hash. The machine admits the page key.
//   - "key <page key> <proof>": the page key's signature over this session's handshake hash, from
//     a page key the machine admitted.
//
// "challenge" asks for a challenge to sign in with, and gets nothing else. "custody" asks for the
// record of where the machine runs for the passkey to sign, and "custody <json>" hands back what
// the passkey gave, for a machine whose chain carries none, as after `cogmer rekey` (in restored.go),
// and gets nothing else. "room <json>" asks for the
// identifier of the user's room of a name, for a cloud task's page, in roomnamed.go (D-403, a task's
// page that joins a room by its name reads the room's identifier from one of the user's machines
// before the tap), and gets nothing else. "read <request>" is a page
// of the user's served by another machine, which reads one room here with a request that machine
// signed (D-375, in readelsewhere.go). A page that proves
// nothing gets a refusal and the connection ends. A machine with no user yet takes only
// "claim <json>", with the token its operator wrote the hash of, and serves that session nothing
// but the making of an identity (D-360, a new hosted machine makes its first identity only for the
// page that holds its claim token).
//
// After the proof each line is a request, in the lines of D-301: a path is a read, and
// "POST <path> <length>" followed by that many bytes of body is an action. The routes are the
// view's reads and the actions the user takes on the page, and an action must be a POST, as on
// loopback. The session's proof takes the place of the header and the Host and Origin checks of
// D-087, which guard a listener any page in the browser can reach and have nothing to guard here.

const (
	// pageSignInScheme is the scheme of the sign-in record, among the records the signing page
	// shows and has the passkey sign (D-330).
	pageSignInScheme = 5
	// pageSessionLabel separates a page key's signature over a handshake hash from anything
	// else a P-256 key might sign.
	pageSessionLabel = protocolNamespace + "/page-session/v1"
	// pageChallengeTTL bounds how long a challenge waits for the user to sign in with it, which
	// includes a trip to the signing page and back.
	pageChallengeTTL = 10 * time.Minute
	// pageChallengeLabel separates the MAC over a challenge from anything else the secret in
	// pageChallengeKeyFile might be used for.
	pageChallengeLabel = protocolNamespace + "/page-challenge/v1"
	// pageChallengeKeyFile holds the secret this machine makes its challenges under, in a file of
	// its own, which nothing prints or sends.
	pageChallengeKeyFile = "page-challenge.key"
	// pageKeyUnused is how long an admitted page key counts without being used. A page that
	// connects again within it signs in with its key, and one that does not signs in with
	// the passkey again.
	pageKeyUnused = 30 * 24 * time.Hour
	// pageKeysHeld bounds the page keys admitted at once, the least recently used going first.
	pageKeysHeld = 16
	// pageKeyTouchEvery bounds how often a page key's last use is written to disk.
	pageKeyTouchEvery = time.Hour
	// hostedMaxLine is the longest line a page sends, which a sign-in with its assertion fits.
	hostedMaxLine = 16 << 10
	// hostedMaxBody is the largest body of an action.
	hostedMaxBody = 1 << 20
	// pageKeysFile holds the admitted page keys in the state directory.
	pageKeysFile = "page-keys.json"
)

// hostedLabelRe is the <id> of a hosted page's address, https://<id>.<domain>, as the signing page
// reads it (hostedID in web/sign/record.js).
var hostedLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// isHostedPage reports whether addr is a hosted page's address under domain: https://, one label,
// and the domain (D-346, a hosted user's page is at `<id>` under its operator's domain, a name that
// tells nothing of the user, under one wildcard certificate).
func isHostedPage(addr, domain string) bool {
	rest, ok := strings.CutPrefix(addr, "https://")
	if !ok {
		return false
	}
	label, ok := strings.CutSuffix(rest, "."+domain)
	return ok && hostedLabelRe.MatchString(label)
}

// PageSignIn is the record a user's passkey signs to admit a page key on this machine. The signing
// page shows its fields and has the passkey sign its hash, as for every record the passkey signs.
type PageSignIn struct {
	Scheme int `json:"scheme"`
	// User is the user's identifier, the passkey's P-256 key.
	User string `json:"user"`
	// Machine is the machine key the page reached, as a relay address writes it.
	Machine string `json:"machine"`
	// Page is the page's address, https://<id>.<domain>.
	Page string `json:"page"`
	// PageKey is the P-256 key the page made, as its uncompressed point in base64url.
	PageKey string `json:"pageKey"`
	// Challenge is the challenge this machine issued, in base64url.
	Challenge string `json:"challenge"`
}

func (r PageSignIn) signingBytes() []byte {
	var b idBytes
	b.str(protocolNamespace + "/page-sign-in/v5")
	b.num(pageSignInScheme)
	b.str(r.User)
	b.str(r.Machine)
	b.str(r.Page)
	b.str(r.PageKey)
	b.str(r.Challenge)
	return b
}

// Hash is what the passkey signs.
func (r PageSignIn) Hash() [32]byte { return sha256.Sum256(r.signingBytes()) }

// pageSignInLine is what a page sends after "signin".
type pageSignInLine struct {
	Record    PageSignIn `json:"record"`
	Assertion Assertion  `json:"assertion"`
	// Proof is the page key's signature over the handshake hash, as WebCrypto gives it: r and s,
	// 32 bytes each, in base64url.
	Proof string `json:"proof"`
}

// pageKeyRecord is an admitted page key, as page-keys.json holds it.
type pageKeyRecord struct {
	Key   string    `json:"key"`
	Page  string    `json:"page"`
	Added time.Time `json:"added"`
	Used  time.Time `json:"used"`
}

// hostedState is what a hosted daemon, or a cloud session's daemon, holds for its page: the secret it
// makes challenges under, the challenges spent and not yet expired, and the page keys it admitted,
// read from disk once.
type hostedState struct {
	mu           sync.Mutex
	challengeKey []byte
	spent        map[string]time.Time
	keys         []pageKeyRecord
	loaded       bool
	slots        chan struct{}
}

func (d *Daemon) hostedSlots() chan struct{} {
	d.hostedPage.mu.Lock()
	defer d.hostedPage.mu.Unlock()
	if d.hostedPage.slots == nil {
		d.hostedPage.slots = make(chan struct{}, viewMaxConns)
	}
	return d.hostedPage.slots
}

// A challenge is its expiry time, 16 random bytes and a MAC over both under the machine's secret,
// so the machine holds nothing for a challenge it issued and asking for many takes none away. Only
// a challenge a sign-in has spent is held, until it expires, so that each is used once. A challenge
// that commits to a hash carries the whole hash in place of the random bytes (makePageChallengeFor).
const (
	pageChallengeRandom    = 16
	pageChallengeLen       = 8 + pageChallengeRandom + sha256.Size
	pageChallengeCommitLen = 8 + sha256.Size + sha256.Size
)

// pageChallengeKeyLocked reads the secret challenges are made under, making it the first time,
// under h.mu.
func (d *Daemon) pageChallengeKeyLocked() ([]byte, error) {
	h := &d.hostedPage
	if h.challengeKey != nil {
		return h.challengeKey, nil
	}
	path := filepath.Join(d.homeDirectory(), pageChallengeKeyFile)
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := ensureDir(d.homeDirectory()); err != nil {
			return nil, err
		}
		var f *os.File
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		switch {
		case errors.Is(err, os.ErrExist):
			key, err = os.ReadFile(path)
		case err == nil:
			_, err = f.Write(key)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%s is not a key of 32 bytes", pageChallengeKeyFile)
	}
	h.challengeKey = key
	return key, nil
}

func pageChallengeMAC(key, body []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(pageChallengeLabel))
	m.Write(body)
	return m.Sum(nil)
}

// makePageChallenge makes a challenge that expires at expiry.
func (d *Daemon) makePageChallenge(expiry time.Time) (string, error) {
	return d.makePageChallengeFor(expiry, nil)
}

// makePageChallengeFor is makePageChallenge with the whole of commit, a hash, after the expiry,
// where makePageChallenge takes random bytes, so that a passkey's assertion over a record naming the
// challenge also commits to what commit hashes: the confirmation of a reply link commits that way to
// the invitation it adds (admissionChallenge). commit is a hash over a random value of its own, so
// the challenge is as unpredictable as a random one, and it is carried whole, so that finding two
// changes that one challenge commits to is as hard as finding two with one hash.
func (d *Daemon) makePageChallengeFor(expiry time.Time, commit []byte) (string, error) {
	h := &d.hostedPage
	h.mu.Lock()
	defer h.mu.Unlock()
	key, err := d.pageChallengeKeyLocked()
	if err != nil {
		return "", err
	}
	var body []byte
	if commit != nil {
		if len(commit) != sha256.Size {
			return "", errors.New("a challenge commits only to a hash")
		}
		body = binary.BigEndian.AppendUint64(nil, uint64(expiry.Unix()))
		body = append(body, commit...)
	} else {
		body = make([]byte, 8+pageChallengeRandom)
		binary.BigEndian.PutUint64(body, uint64(expiry.Unix()))
		if _, err := rand.Read(body[8:]); err != nil {
			return "", err
		}
	}
	return b64Strict.EncodeToString(append(body, pageChallengeMAC(key, body)...)), nil
}

// issuePageChallenge makes a challenge for a sign-in, good for pageChallengeTTL.
func (d *Daemon) issuePageChallenge() (string, error) {
	return d.makePageChallenge(time.Now().Add(pageChallengeTTL))
}

// pageChallengeExpiryLocked gives the expiry of c when this machine made it and it has not
// expired, under h.mu.
func (d *Daemon) pageChallengeExpiryLocked(c string, now time.Time) (time.Time, bool) {
	raw, err := b64Strict.DecodeString(c)
	if err != nil || (len(raw) != pageChallengeLen && len(raw) != pageChallengeCommitLen) {
		return time.Time{}, false
	}
	key, err := d.pageChallengeKeyLocked()
	if err != nil {
		return time.Time{}, false
	}
	body := raw[:len(raw)-sha256.Size]
	if !hmac.Equal(raw[len(body):], pageChallengeMAC(key, body)) {
		return time.Time{}, false
	}
	expiry := time.Unix(int64(binary.BigEndian.Uint64(body)), 0)
	return expiry, now.Before(expiry)
}

// pageChallengeUsable reports whether c is a challenge this machine made that has neither expired
// nor been spent, and spends nothing.
func (d *Daemon) pageChallengeUsable(c string) bool {
	h := &d.hostedPage
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := d.pageChallengeExpiryLocked(c, time.Now()); !ok {
		return false
	}
	_, spent := h.spent[c]
	return !spent
}

// takePageChallenge reports whether c is a challenge this machine made that has neither expired
// nor been spent, and spends it, so that each is used once.
func (d *Daemon) takePageChallenge(c string) bool {
	h := &d.hostedPage
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	expiry, ok := d.pageChallengeExpiryLocked(c, now)
	if !ok {
		return false
	}
	for k, at := range h.spent {
		if !now.Before(at) {
			delete(h.spent, k)
		}
	}
	if _, spent := h.spent[c]; spent {
		return false
	}
	if h.spent == nil {
		h.spent = map[string]time.Time{}
	}
	h.spent[c] = expiry
	return true
}

func pageKeysPath() string { return filepath.Join(homeDir(), pageKeysFile) }

// loadPageKeys reads the admitted page keys once, under h.mu.
func (h *hostedState) loadPageKeys() {
	if h.loaded {
		return
	}
	h.loaded = true
	raw, err := os.ReadFile(pageKeysPath())
	if err != nil {
		return
	}
	var keys []pageKeyRecord
	if json.Unmarshal(raw, &keys) == nil {
		h.keys = keys
	}
}

// savePageKeys writes the admitted page keys, under h.mu, before anything relies on them.
func (h *hostedState) savePageKeys() error {
	if err := ensureStateDir(); err != nil {
		return err
	}
	buf, err := json.MarshalIndent(h.keys, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(homeDir(), "."+pageKeysFile+"-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(buf); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), pageKeysPath())
}

// pruneLocked drops the page keys unused for pageKeyUnused, under h.mu.
func (h *hostedState) pruneLocked(now time.Time) {
	kept := h.keys[:0]
	for _, k := range h.keys {
		if now.Sub(k.Used) <= pageKeyUnused {
			kept = append(kept, k)
		}
	}
	h.keys = kept
}

// admitPageKey records key as a page key that speaks for the user, and writes it to disk before
// the page is told.
func (d *Daemon) admitPageKey(key, page string) error {
	h := &d.hostedPage
	h.mu.Lock()
	defer h.mu.Unlock()
	h.loadPageKeys()
	now := time.Now().UTC()
	h.pruneLocked(now)
	kept := h.keys[:0]
	for _, k := range h.keys {
		if k.Key != key {
			kept = append(kept, k)
		}
	}
	h.keys = append(kept, pageKeyRecord{Key: key, Page: page, Added: now, Used: now})
	if len(h.keys) > pageKeysHeld {
		sort.Slice(h.keys, func(i, j int) bool { return h.keys[i].Used.After(h.keys[j].Used) })
		h.keys = h.keys[:pageKeysHeld]
	}
	return h.savePageKeys()
}

// pageKeyAdmitted reports whether key is an admitted page key that has been used within
// pageKeyUnused, and records its use.
func (d *Daemon) pageKeyAdmitted(key string) bool {
	h := &d.hostedPage
	h.mu.Lock()
	defer h.mu.Unlock()
	h.loadPageKeys()
	now := time.Now().UTC()
	for i, k := range h.keys {
		if k.Key != key {
			continue
		}
		if now.Sub(k.Used) > pageKeyUnused {
			return false
		}
		if now.Sub(k.Used) > pageKeyTouchEvery {
			h.keys[i].Used = now
			if err := h.savePageKeys(); err != nil {
				log.Printf("hosted page: could not record a page key's use: %v", err)
			}
		}
		return true
	}
	return false
}

// parsePageKey reads a page key: an uncompressed P-256 point in base64url, as WebCrypto exports it.
func parsePageKey(s string) (*ecdsa.PublicKey, error) {
	raw, err := b64Strict.DecodeString(s)
	if err != nil || len(raw) != 65 {
		return nil, errors.New("a page key is an uncompressed P-256 point in base64url")
	}
	return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
}

// pageSessionMessage is what a page key signs to prove it holds the session whose handshake hash
// is hash.
func pageSessionMessage(hash [32]byte) []byte {
	return append([]byte(pageSessionLabel), hash[:]...)
}

// verifyPageProof checks a page key's signature over the handshake hash, as WebCrypto's ECDSA
// with SHA-256 gives it: r and s, 32 bytes each.
func verifyPageProof(key *ecdsa.PublicKey, hash [32]byte, proof string) error {
	sig, err := b64Strict.DecodeString(proof)
	if err != nil || len(sig) != 64 {
		return errors.New("the page's proof is not a P-256 signature")
	}
	digest := sha256.Sum256(pageSessionMessage(hash))
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(key, digest[:], r, s) {
		return errors.New("the page's proof does not verify under its key")
	}
	return nil
}

// ownMachineKey is this machine's key as a relay address and a sign-in record write it.
func (d *Daemon) ownMachineKey() string {
	return relayKey(d.id.private.Public().(ed25519.PublicKey))
}

// checkPageSignIn verifies a sign-in for the session whose handshake hash is hash, and admits the
// page key it names. Every check, the passkey's assertion among them, is made before the challenge
// is spent, so that a sign-in that fails spends nothing and only one that admits a key uses its
// challenge up.
func (d *Daemon) checkPageSignIn(s pageSignInLine, hash [32]byte) error {
	// A machine whose operator's certificate names its public name takes a sign-in only for the page
	// at that name, and one with none yet takes any hosted page's address (D-345).
	return d.checkSignIn(s, hash, func(page string) error {
		if c := d.id.Chain; c != nil && c.Hosting != nil {
			if page != "https://"+c.Hosting.Machine.PublicName {
				return errors.New("the sign-in names a page other than this machine's public name")
			}
		} else if !isHostedPage(page, d.domain()) {
			return errors.New("the sign-in names no hosted page")
		}
		return nil
	})
}

// checkSignIn verifies a sign-in for the session whose handshake hash is hash, with pageOK deciding
// which page address it may name, and admits the page key it names, as checkPageSignIn says.
func (d *Daemon) checkSignIn(s pageSignInLine, hash [32]byte, pageOK func(string) error) error {
	r := s.Record
	if r.Scheme != pageSignInScheme {
		return fmt.Errorf("a sign-in is under scheme %d, not %d", r.Scheme, pageSignInScheme)
	}
	if !IsP256ID(d.id.User) || r.User != d.id.User {
		return errors.New("the sign-in is not for this machine's user")
	}
	if r.Machine != d.ownMachineKey() {
		return errors.New("the sign-in names another machine")
	}
	if err := pageOK(r.Page); err != nil {
		return err
	}
	pageKey, err := parsePageKey(r.PageKey)
	if err != nil {
		return err
	}
	if err := verifyPageProof(pageKey, hash, s.Proof); err != nil {
		return err
	}
	notWaiting := errors.New("this machine is not waiting for that sign-in; sign in again")
	if !d.pageChallengeUsable(r.Challenge) {
		return notWaiting
	}
	if err := s.Assertion.VerifyBy(d.id.User, r.Hash()); err != nil {
		return fmt.Errorf("the passkey's sign-in does not verify: %w", err)
	}
	if !d.takePageChallenge(r.Challenge) {
		return notWaiting
	}
	return d.admitPageKey(r.PageKey, r.Page)
}

// pageChallengeReply is what a page that asks for a challenge is sent: the challenge, and what
// the sign-in record names besides the page's own address and key.
type pageChallengeReply struct {
	Challenge  string `json:"challenge"`
	User       string `json:"user"`
	Machine    string `json:"machine"`
	Credential string `json:"credential,omitempty"`
}

// hostedSignIn reads the session's first line and answers it. It reports whether the session
// is the user's, and gives the claim a session that holds one opened with, on a machine with no
// user yet (D-360).
func (d *Daemon) hostedSignIn(c net.Conn, r *bufio.Reader, hash [32]byte) (*pageClaimLine, bool) {
	_ = c.SetReadDeadline(time.Now().Add(viewIdle))
	line, err := readViewLine(r)
	if err != nil {
		return nil, false
	}
	verb, rest, _ := strings.Cut(line, " ")
	refuse := func(why string) (*pageClaimLine, bool) {
		_ = writeViewReply(c, http.StatusUnauthorized, "text/plain", []byte(why+"\n"))
		return nil, false
	}
	// A machine with no user answers nothing but a claim, so the first page to reach a new machine
	// cannot make it its own.
	if !d.id.HasUser() {
		if verb != "claim" {
			return refuse(unclaimedRefusal)
		}
		var cl pageClaimLine
		if err := json.Unmarshal([]byte(rest), &cl); err != nil {
			return refuse("a claim does not read")
		}
		if err := d.checkPageClaim(cl, hash); err != nil {
			return refuse(err.Error())
		}
		if writeViewReply(c, http.StatusOK, "text/plain", []byte("ok\n")) != nil {
			return nil, false
		}
		return &cl, true
	}
	switch verb {
	case "room":
		// A cloud task's page asks for the identifier of the room its task joins by name (D-403),
		// and the session serves nothing else.
		d.serveRoomNamed(c, rest)
		return nil, false
	case "link":
		// A link's page has the user's passkey confirm an invitation or a reply here (D-404).
		d.serveLink(c, r, rest)
		return nil, false
	case "accepted":
		d.serveLinkAccepted(c, rest)
		return nil, false
	case "custody":
		// A machine whose chain carries no custody record for its key, as after `cogmer rekey`,
		// has the user's passkey sign where it runs (serveCustody, in restored.go), and the session
		// serves nothing else.
		d.serveCustody(c, rest)
		return nil, false
	case "read":
		// A page of the user's served by another machine reads one room here (D-375), and the
		// session serves nothing else, so it ends here once that read is over.
		d.serveRoomRead(c, r, rest, hash)
		return nil, false
	case "challenge":
		if !IsP256ID(d.id.User) {
			return refuse("this machine's user has no passkey to sign in with")
		}
		ch, err := d.issuePageChallenge()
		if err != nil {
			return refuse("this machine could not make a challenge")
		}
		body, _ := json.Marshal(pageChallengeReply{Challenge: ch, User: d.id.User, Machine: d.ownMachineKey(), Credential: d.id.Passkey})
		_ = writeViewReply(c, http.StatusOK, "application/json", body)
		return nil, false
	case "signin":
		var s pageSignInLine
		if err := json.Unmarshal([]byte(rest), &s); err != nil {
			return refuse("a sign-in does not read")
		}
		if err := d.checkPageSignIn(s, hash); err != nil {
			return refuse(err.Error())
		}
	case "key":
		key, proof, _ := strings.Cut(rest, " ")
		pub, err := parsePageKey(key)
		if err != nil {
			return refuse(err.Error())
		}
		if err := verifyPageProof(pub, hash, proof); err != nil {
			return refuse(err.Error())
		}
		if !d.pageKeyAdmitted(key) {
			return refuse("this page is not signed in on this machine; sign in with your passkey")
		}
	default:
		return refuse("this page has to sign in")
	}
	return nil, writeViewReply(c, http.StatusOK, "text/plain", []byte("ok\n")) == nil
}

// sessionAction refuses anything but a POST, which keeps an action out of reach of a read.
func sessionAction(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		next(w, r)
	}
}

// sessionRead refuses anything but a GET.
func sessionRead(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		next(w, r)
	}
}

// noSessionsKey marks a request from a page whose machine runs no sessions.
type noSessionsKey struct{}

// forNoSessions marks each request to next as one from the hosted page, whose machine runs no
// sessions, so that the view says nothing of turns no session there has been given, nor how to join
// the room from one, since the user can do nothing about either there (D-452, the hosted machine's
// page offers what the pages of a user's own computer offer, apart from three kinds of act).
func forNoSessions(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(context.WithValue(r.Context(), noSessionsKey{}, true)))
	}
}

// pageRunsNoSessions says whether r comes from a page whose machine runs no sessions.
func pageRunsNoSessions(r *http.Request) bool {
	v, _ := r.Context().Value(noSessionsKey{}).(bool)
	return v
}

// hostedMux is the routes a signed-in page reaches: the view's reads, polled as the static page
// polls them (D-307, D-308), and the actions the user takes on the page, the user's machines
// among them. A hosted machine runs no sessions, so no hook route is here.
func (d *Daemon) hostedMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", sessionRead(d.health))
	mux.HandleFunc("/snapshot", sessionRead(forNoSessions(d.handleSnapshot)))
	mux.HandleFunc("/rooms", sessionRead(forNoSessions(d.handleRooms)))
	mux.HandleFunc("/image/", sessionRead(d.handleImage))
	mux.HandleFunc("/export", sessionRead(d.handleExport))
	mux.HandleFunc("/names/noticed", sessionAction(d.handleNamesNoticed))
	mux.HandleFunc("/names/name", sessionAction(d.handleNamesName))
	mux.HandleFunc("/names/later", sessionAction(d.handleNamesLater))
	mux.HandleFunc("/room/guests", sessionAction(d.handleGuestChange))
	mux.HandleFunc("/room/ack", sessionAction(d.handleRoomAck))
	mux.HandleFunc("/room/revoke", sessionAction(d.handleRoomRevoke))
	mux.HandleFunc("/room/invite", sessionAction(d.handleRoomInvite))
	mux.HandleFunc("/offer/send", sessionAction(d.handleSendOffer))
	mux.HandleFunc("/hosted/chain", sessionRead(d.handleHostedChain))
	mux.HandleFunc("/room/read", sessionAction(d.handleRoomRead))
	// Invitations by link, made and cancelled on the room's page as on a computer's, whose replies
	// come back to this machine through the link's page (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call).
	mux.HandleFunc("/link/invite", sessionAction(d.handleLinkInvite))
	mux.HandleFunc("/link/cancel", sessionAction(d.handleLinkCancel))
	mux.HandleFunc("/link/waiting", sessionRead(d.handleLinksWaiting))
	// The user's machines, which the page renames, removes and chooses the default among through the
	// handlers a computer's page uses, each record going to the signing page and its signature coming
	// back on this session (D-231, a user's machines are managed from one command that opens the
	// view; D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
	mux.HandleFunc("/identity/state", sessionRead(d.handleHostedMachines))
	mux.HandleFunc("/machines/rename", sessionAction(d.handleMachineRename))
	mux.HandleFunc("/machines/default", sessionAction(d.handleDesignateDefault))
	mux.HandleFunc("/machines/remove", sessionAction(d.handleRemove))
	mux.HandleFunc("/machines/remove/propose", sessionAction(d.handleRemovePropose))
	mux.HandleFunc("/machines/end-session", sessionAction(d.handleEndSession))
	mux.HandleFunc("/identity/passkey/signed", sessionAction(d.handlePasskeySigned))
	return mux
}

// hostedMachinesState is the part of the identity page's state that the hosted page's machines card
// shows: the user as colleagues see them, the user's machines, this one marked as the page's own,
// where the operator of the user's domain departs from cogmer's commitments, and the line that
// installs cogmer on a computer the user adds, as the identity page shows them (D-452, the hosted
// machine's page offers what a computer's pages offer).
type hostedMachinesState struct {
	User        string        `json:"user"`
	UserName    string        `json:"userName"`
	DisplayName string        `json:"displayName,omitempty"`
	Machines    []machineView `json:"machines"`
	// Sessions is every cloud session that speaks for the user, which the card lists with a button
	// that ends it (D-502, a user sees every cloud session that speaks for them and ends any of them
	// with their passkey).
	Sessions  []cloudSessionView `json:"sessions"`
	Domain    string             `json:"domain"`
	Statement string             `json:"statement,omitempty"`
	Install   string             `json:"install,omitempty"`
	// Marketplace is the repository the user's domain publishes cogmer from, which the room's step
	// that adds cogmer to Claude names with a Copy button, and empty when the machine has not read
	// its domain's release document (D-468, each domain publishes the distribution its users install
	// from beside the newest release's version).
	Marketplace string `json:"marketplace,omitempty"`
	// Installer is the address of the install script at the root of Marketplace, which the page
	// checks with it.
	Installer string `json:"installer,omitempty"`
}

// handleHostedMachines answers the hosted page's machines card.
func (d *Daemon) handleHostedMachines(w http.ResponseWriter, r *http.Request) {
	id := d.id
	dist := d.domainDistribution()
	st := hostedMachinesState{User: id.User, UserName: PeerName(id.User), DisplayName: id.UserDisplayName, Machines: d.machineViews(),
		Sessions: d.cloudSessionViews(), Domain: d.domain(), Install: dist.install(), Marketplace: dist.Marketplace, Installer: dist.Installer}
	if id.Chain != nil && id.Chain.Domain != nil {
		st.Statement = id.Chain.Domain.Statement
	}
	writeJSON(w, st)
}

// readSessionRequest reads one request of a signed-in session: a path, which is a read, or
// "POST <path> <length>" and the body.
func readSessionRequest(r *bufio.Reader) (*http.Request, error) {
	line, err := readViewLine(r)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(line, "/") {
		return http.NewRequest(http.MethodGet, line, nil)
	}
	f := strings.Fields(line)
	if len(f) != 3 || f[0] != http.MethodPost || !strings.HasPrefix(f[1], "/") {
		return nil, errBadSessionRequest
	}
	n, err := strconv.Atoi(f[2])
	if err != nil || n < 0 || n > hostedMaxBody {
		return nil, errBadSessionRequest
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, f[1], bytes.NewReader(body))
	if err != nil {
		return nil, errBadSessionRequest
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

var errBadSessionRequest = errors.New("a request is a path, or POST, a path and the body's length")

// serveHostedConn serves one page session whose handshake hash is hash: the sign-in, then the
// page's requests until the connection ends.
func (d *Daemon) serveHostedConn(c net.Conn, hash [32]byte) {
	defer c.Close()
	r := bufio.NewReaderSize(c, hostedMaxLine)
	claim, ok := d.hostedSignIn(c, r, hash)
	if !ok {
		return
	}
	if claim != nil {
		d.serveClaimConn(c, r, *claim)
		return
	}
	mux := d.hostedMux()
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
		reply := &viewReply{header: http.Header{}, status: http.StatusOK}
		mux.ServeHTTP(reply, req)
		if reply.over {
			reply = &viewReply{header: http.Header{"Content-Type": {"text/plain"}}, status: http.StatusRequestEntityTooLarge}
			reply.body.WriteString("the answer is too large for the page\n")
		}
		mediaType := strings.TrimSpace(strings.SplitN(reply.header.Get("Content-Type"), ";", 2)[0])
		if writeViewReply(c, reply.status, mediaType, reply.body.Bytes()) != nil {
			return
		}
	}
}

// serveHostedSlot serves a session when a slot is free, at most viewMaxConns at a time, and
// closes it otherwise.
func (d *Daemon) serveHostedSlot(c net.Conn, hash [32]byte) {
	slots := d.hostedSlots()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
		d.serveHostedConn(c, hash)
	default:
		c.Close()
	}
}

// ServeHostedView serves the page sessions that arrive through the relay on l, whose handshakes
// the relay listener has run.
func (d *Daemon) ServeHostedView(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		nc, ok := c.(*noiseConn)
		if !ok {
			c.Close()
			continue
		}
		go d.serveHostedSlot(nc, nc.hash)
	}
}

// handleHostedSession takes a page's WebSocket at /session on the socket, which the proxy relays
// from https://<id>.<domain>/session, runs the handshake and serves the session. Any origin may
// open it, since the session's proof and not where it came from is what admits a page.
func (d *Daemon) handleHostedSession(w http.ResponseWriter, r *http.Request) {
	if d.pageStatic == nil {
		http.Error(w, socketUnavailable, http.StatusServiceUnavailable)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	nc, err := noiseRespond(ctx, c, d.pageStatic)
	cancel()
	if err != nil {
		c.CloseNow()
		return
	}
	d.serveHostedSlot(nc, nc.(*noiseConn).hash)
}
