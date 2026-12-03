package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// --- the stamp that shows a user was made under a certified domain ---
//
// cogmer's stamp service holds an Ed25519 stamp key that the root certifies, and stamps a new
// passkey user only while the user's domain has an operator certificate the root signed that
// counts and is not revoked, and stamps again a user it stamped before whatever that certificate
// says by then. A stamp is the stamp key's signature over the user's domain and the
// SHA-256 of the user's identifier, so the service learns neither the identifier nor anything
// the user does. A receiver accepts a passkey user only when it holds a stamp for that user, and
// compares no times, so a user made while their domain was certified counts until the root
// withdraws the stamp key, and then with the next key's stamp of the same user (D-370, a
// passkey user counts only with a stamp from cogmer's stamp service, which stamps only for a
// domain the root certifies).

// The schemes of the stamp key's certificate and of a stamp.
const (
	stampKeyCertScheme = 1
	userStampScheme    = 1
)

// StampKeyCert is the root's certificate of the stamp key, with the period in which the
// service may stamp with it. A receiver checks only the root's signature, never the period.
type StampKeyCert struct {
	Scheme    int        `json:"scheme"`
	Root      string     `json:"root"`
	Key       string     `json:"key"`
	NotBefore string     `json:"notBefore"`
	NotAfter  string     `json:"notAfter"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

// UserStamp is the stamp key's signature over a user's domain and the hash of the user's
// identifier, carried with the root's certificate of the key.
type UserStamp struct {
	Scheme    int          `json:"scheme"`
	Domain    string       `json:"domain"`
	UserHash  string       `json:"userHash"`
	KeyCert   StampKeyCert `json:"keyCert"`
	Signature string       `json:"signature"`
}

func (c StampKeyCert) signingBytes() ([]byte, error) {
	switch c.Scheme {
	case stampKeyCertScheme:
		var b idBytes
		b.str(protocolNamespace + "/stamp-key-cert/v1")
		b.num(uint64(c.Scheme))
		b.str(c.Root)
		b.str(c.Key)
		b.str(c.NotBefore)
		b.str(c.NotAfter)
		return b, nil
	default:
		return nil, unknownScheme("stamp key certificate", c.Scheme)
	}
}

// Hash is the record's hash, which is the challenge of the root's assertion.
func (c StampKeyCert) Hash() [32]byte { return recordHash(c.signingBytes()) }

// Verify checks the certificate's fields and the root's signature, and reads no clock.
func (c StampKeyCert) Verify() error {
	msg, err := c.signingBytes()
	if err != nil {
		return err
	}
	if _, err := PublicFromPeerID(c.Key); err != nil {
		return fmt.Errorf("stamp key: %w", err)
	}
	from, err := parseCertTime("start", c.NotBefore)
	if err != nil {
		return err
	}
	until, err := parseCertTime("end", c.NotAfter)
	if err != nil {
		return err
	}
	if !from.Before(until) {
		return errors.New("stamp key certificate ends before it starts")
	}
	if err := verifyByRoot(c.Root, c.Assertion, msg); err != nil {
		return fmt.Errorf("stamp key certificate: %w", err)
	}
	return nil
}

// stampUserHash is the hash of a user's identifier that a stamp names, in base64url.
func stampUserHash(user string) string {
	h := sha256.Sum256([]byte(user))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func (s UserStamp) signingBytes() ([]byte, error) {
	switch s.Scheme {
	case userStampScheme:
		var b idBytes
		b.str(protocolNamespace + "/user-stamp/v1")
		b.str(s.Domain)
		b.str(s.UserHash)
		return b, nil
	default:
		return nil, unknownScheme("user stamp", s.Scheme)
	}
}

// SignStamp has the stamp key stamp the user whose identifier hashes to userHash, of domain.
func SignStamp(key ed25519.PrivateKey, cert StampKeyCert, domain, userHash string) UserStamp {
	s := UserStamp{Scheme: userStampScheme, Domain: domain, UserHash: userHash, KeyCert: cert}
	msg, _ := s.signingBytes()
	s.Signature = signID(key, msg)
	return s
}

// VerifyFor checks that s stamps user: it names the domain user's identifier names and the
// hash of that identifier, the root certified its key, and its key signed it. It reads no
// clock.
func (s UserStamp) VerifyFor(user string) error {
	_, domain, err := splitUserID(user)
	if err != nil {
		return errors.New("only a passkey user, who belongs to a domain, is stamped")
	}
	msg, err := s.signingBytes()
	if err != nil {
		return err
	}
	if s.Domain != domain {
		return fmt.Errorf("the stamp is for a user of %.64q, not %s", s.Domain, domain)
	}
	if s.UserHash != stampUserHash(user) {
		return errors.New("the stamp is for another user")
	}
	if err := s.KeyCert.Verify(); err != nil {
		return err
	}
	pub, _ := PublicFromPeerID(s.KeyCert.Key)
	return checkID(pub, msg, s.Signature, "the stamp key")
}

// stampsSchema is membership.db's table of the stamp of each passkey user this machine has
// verified, kept from the chains that carried them.
const stampsSchema = `
CREATE TABLE IF NOT EXISTS user_stamps (
  user TEXT PRIMARY KEY,
  body TEXT NOT NULL
);`

// stampKeyWithdrawn reports whether the revocation list this machine holds names key, a stamp
// key the root withdrew (D-358, the root signs a numbered list of revoked operator keys; D-370, a
// passkey user counts only with a stamp from cogmer's stamp service).
func (m *Membership) stampKeyWithdrawn(key string) bool {
	l, ok := m.Revocations()
	return ok && l.Revokes(key)
}

// HoldStamp keeps s for user when it stamps that user with a key the root has not withdrawn. It
// replaces a stamp held only when that one no longer counts, so that a user restamped after the
// root withdrew a stamp key counts again.
func (m *Membership) HoldStamp(user string, s UserStamp) error {
	if err := s.VerifyFor(user); err != nil {
		return err
	}
	if m.stampKeyWithdrawn(s.KeyCert.Key) {
		return errors.New("the stamp's key is one cogmer's root withdrew")
	}
	body, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if _, ok := m.Stamp(user); ok {
		return nil
	}
	_, err = m.db.Exec(`INSERT INTO user_stamps (user, body) VALUES (?, ?) ON CONFLICT(user) DO UPDATE SET body = excluded.body`, user, string(body))
	return err
}

// Stamp is the stamp this machine holds for user, and false when it holds none that verifies under
// a key the root has not withdrawn.
func (m *Membership) Stamp(user string) (UserStamp, bool) {
	var body string
	err := m.db.QueryRow(`SELECT body FROM user_stamps WHERE user = ?`, user).Scan(&body)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Printf("identity: the stamp of %.24s held here could not be read: %v", user, err)
		}
		return UserStamp{}, false
	}
	var s UserStamp
	if decodeExactly([]byte(body), &s) != nil || s.VerifyFor(user) != nil || m.stampKeyWithdrawn(s.KeyCert.Key) {
		return UserStamp{}, false
	}
	return s, true
}

// checkStamped refuses a passkey user whose chain carries no stamp under a key the root has not
// withdrawn, when this machine holds none for the user from an earlier chain.
func (m *Membership) checkStamped(user string, link ChainLink) error {
	if !IsP256ID(user) || link.Stamped && !m.stampKeyWithdrawn(link.StampKey) {
		return nil
	}
	if _, ok := m.Stamp(user); ok {
		return nil
	}
	_, domain, _ := splitUserID(user)
	return fmt.Errorf("the user carries no stamp from cogmer's stamp service, which stamps only users of a domain cogmer certifies, such as %s would need", domain)
}

// stampURL is where a machine asks for a stamp: the stamp route at id.<domain>, its user's
// domain's (D-401, a daemon reaches its user's domain only at names under it), which
// passes the request to cogmer's stamp service, or the place COGMER_STAMP_URL names, which a
// test sets.
func stampURL(domain string) string {
	if v := strings.TrimSpace(os.Getenv("COGMER_STAMP_URL")); v != "" {
		return v
	}
	return idBase(domain) + "/.cogmer/stamp"
}

// stampRequest is what a machine sends for a stamp: the domain and the hash of the identifier,
// and nothing else of the user.
type stampRequest struct {
	Domain   string `json:"domain"`
	UserHash string `json:"userHash"`
}

// maxStampBody bounds a stamp, which is under 2KB.
const maxStampBody = 64 << 10

// requestStamp asks the stamp service to stamp user, and returns the stamp when it stamps
// that user.
func requestStamp(ctx context.Context, user string) (UserStamp, error) {
	_, domain, err := splitUserID(user)
	if err != nil {
		return UserStamp{}, err
	}
	url := stampURL(domain)
	body, _ := json.Marshal(stampRequest{Domain: domain, UserHash: stampUserHash(user)})
	client := egressClient(20 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return UserStamp{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return UserStamp{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxStampBody+1))
	if err != nil {
		return UserStamp{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return UserStamp{}, fmt.Errorf("%s answered %s: %s", url, resp.Status, strings.TrimSpace(string(raw[:min(len(raw), 300)])))
	}
	var s UserStamp
	if err := decodeExactly(raw, &s); err != nil {
		return UserStamp{}, fmt.Errorf("%s sent no stamp: %w", url, err)
	}
	if err := s.VerifyFor(user); err != nil {
		return UserStamp{}, fmt.Errorf("%s sent a stamp that does not stamp this user: %w", url, err)
	}
	return s, nil
}

// withStamp sets a passkey user's new chain to carry the user's stamp, from this machine's own
// chain or from the stamps it holds, when the chain carries none.
func (d *Daemon) withStamp(c *Chain) {
	user := c.UserID()
	if c.Stamp != nil || !IsP256ID(user) {
		return
	}
	if d.id != nil && d.id.Chain != nil && d.id.User == user && d.id.Chain.Stamp != nil {
		c.Stamp = d.id.Chain.Stamp
		return
	}
	if s, ok := d.members.Stamp(user); ok {
		c.Stamp = &s
	}
}

// renewWithdrawnStamp asks the stamp service for a new stamp of this machine's user when the stamp
// its chain carries is under a key the root has withdrawn, and carries the new one in its chain,
// keeps it, and files the chain with the user's domain, so that colleagues that read the list
// count the user again at the next live act (D-370, a passkey user counts only with a stamp from
// cogmer's stamp service). A cloud session or a task takes its stamp from the user's machines.
func (d *Daemon) renewWithdrawnStamp(ctx context.Context) {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain == nil || id.Chain.IsSession() || id.Chain.IsTask() ||
		id.Chain.Stamp == nil || !d.members.stampKeyWithdrawn(id.Chain.Stamp.KeyCert.Key) {
		return
	}
	s, err := requestStamp(ctx, id.User)
	if err == nil && d.members.stampKeyWithdrawn(s.KeyCert.Key) {
		err = errors.New("the service stamped with a key the root withdrew")
	}
	if err != nil {
		log.Printf("identity: the root withdrew the key of this user's stamp, and no new stamp came: %v", err)
		return
	}
	if err := d.setOwnStamp(s); err != nil {
		log.Printf("identity: the new stamp was not kept: %v", err)
		return
	}
	log.Printf("identity: the root withdrew the key of this user's stamp, and the stamp service stamped the user again")
	d.publishChain()
	d.notify()
}

// setOwnStamp puts s into this machine's chain and identity.json and keeps it.
func (d *Daemon) setOwnStamp(s UserStamp) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := s.VerifyFor(d.id.User); err != nil {
		return err
	}
	next := *d.id
	chain := *next.Chain
	chain.Stamp = &s
	next.Chain = &chain
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return err
	}
	d.id = &next
	d.tls.reset()
	return d.members.HoldStamp(next.User, s)
}
