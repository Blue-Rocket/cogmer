package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// --- a token for tasks with nobody there to approve them (D-399) ---
//
// A task that joins a room with nobody there to tap, such as a scheduled one, is certified with a
// token the user opts in to uploading as a plugin, since an upload is the only way to store a secret
// where a new task reads it. The token is an Ed25519 key. The user's passkey signs, once, a grant
// that names the token's public key and the rooms its tasks may take part in. A task signs a vouch
// with the token for its own key and presents grant and vouch to one of the user's machines, which
// checks that the user's lists hold the token and do not mark it withdrawn, limits how often it is
// used, and certifies the task's key with a renewal of D-387 for three days. Colleagues take the
// task's key on the grant, the vouch and that renewal, so only the user's own machines honor the
// token, and one of them withdrawing it ends its tasks within three days.

const (
	// unattendedGrantScheme is the grant's scheme among the records a passkey signs (D-330).
	unattendedGrantScheme = 10
	// tokenVouchScheme is the scheme of the vouch the token signs. A later format takes a new
	// number, and this one is never edited, since receivers hold chains that carry it.
	tokenVouchScheme = 1
	// maxGrantRooms bounds the rooms a grant names.
	maxGrantRooms = 16
	// maxGrantName bounds the name a grant gives its token, in bytes.
	maxGrantName = 64
	// tokenUsesPerDay bounds the tasks a machine certifies with one token in 24 hours.
	tokenUsesPerDay = 48
	// tokenPluginPrefix starts the name of the plugin that holds a token, and tokenFile is the
	// file in it.
	tokenPluginPrefix = "cogmer-token-"
	tokenFile         = "task.token"
	// entryToken starts the entry of the user's lists that holds a token's grant and whether the
	// user withdrew it.
	entryToken = "token:"
)

// UnattendedGrant is the user's passkey's word that tasks holding the token whose public key is
// Token may speak for the user in the rooms Rooms names. Name is what the user calls the token.
type UnattendedGrant struct {
	Scheme    int        `json:"scheme"`
	User      string     `json:"user"`
	Token     string     `json:"token"`
	Name      string     `json:"name"`
	Rooms     []string   `json:"rooms"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

func (g UnattendedGrant) signingBytes() ([]byte, error) {
	if g.Scheme != unattendedGrantScheme {
		return nil, unknownScheme("token's grant", g.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/unattended-grant/v10")
	b.num(unattendedGrantScheme)
	b.str(g.User)
	b.str(g.Token)
	b.str(g.Name)
	b.num(uint64(len(g.Rooms)))
	for _, r := range g.Rooms {
		b.str(r)
	}
	return b, nil
}

func (g UnattendedGrant) Hash() [32]byte { return recordHash(g.signingBytes()) }

// VerifyFor checks that the grant is user's passkey's word on its token and rooms.
func (g UnattendedGrant) VerifyFor(user string) error {
	if g.User != user {
		return errors.New("the token's grant is for another user")
	}
	if _, err := PublicFromPeerID(g.Token); err != nil {
		return fmt.Errorf("the token's grant names no key: %w", err)
	}
	if len(g.Name) > maxGrantName || strings.IndexFunc(g.Name, unicode.IsControl) >= 0 {
		return errors.New("the token's name is too long or holds a control character")
	}
	if len(g.Rooms) == 0 || len(g.Rooms) > maxGrantRooms {
		return fmt.Errorf("the token's grant names %d rooms, not 1 to %d", len(g.Rooms), maxGrantRooms)
	}
	for _, r := range g.Rooms {
		if r == "" || len(r) > maxJoinRoom || strings.IndexFunc(r, unicode.IsControl) >= 0 {
			return errors.New("the token's grant names a room that is no room's identifier")
		}
	}
	if g.Assertion == nil {
		return errors.New("the token's grant carries no signature of the user's passkey")
	}
	if err := g.Assertion.VerifyBy(user, g.Hash()); err != nil {
		return fmt.Errorf("the user's passkey: %w", err)
	}
	return nil
}

// names reports whether the grant names room.
func (g UnattendedGrant) names(room string) bool {
	for _, r := range g.Rooms {
		if r == room {
			return true
		}
	}
	return false
}

// TokenVouch is the token's word that the task key Session holds it, made at At.
type TokenVouch struct {
	Scheme    int    `json:"scheme"`
	User      string `json:"user"`
	Token     string `json:"token"`
	Session   string `json:"session"`
	At        string `json:"at"`
	Signature string `json:"signature"`
}

// VouchWithToken is the vouch of the token for the task key session at now.
func VouchWithToken(token ed25519.PrivateKey, user, session string, now time.Time) TokenVouch {
	v := TokenVouch{Scheme: tokenVouchScheme, User: user, Token: PeerIDFromPublic(token.Public().(ed25519.PublicKey)),
		Session: session, At: now.UTC().Format(time.RFC3339)}
	msg, _ := v.signingBytes()
	v.Signature = signID(token, msg)
	return v
}

func (v TokenVouch) signingBytes() ([]byte, error) {
	if v.Scheme != tokenVouchScheme {
		return nil, unknownScheme("token's vouch", v.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/token-vouch/v1")
	b.num(tokenVouchScheme)
	b.str(v.User)
	b.str(v.Token)
	b.str(v.Session)
	b.str(v.At)
	return b, nil
}

func (v TokenVouch) Hash() [32]byte { return recordHash(v.signingBytes()) }

// verifyUnder checks that the grant's token signed the vouch for session.
func (v TokenVouch) verifyUnder(g UnattendedGrant, session string) (time.Time, error) {
	if v.User != g.User || v.Token != g.Token || v.Session != session {
		return time.Time{}, errors.New("the token's vouch names another user, token or key")
	}
	at, err := time.Parse(time.RFC3339, v.At)
	if err != nil {
		return time.Time{}, errors.New("the token's vouch carries a time that does not parse")
	}
	msg, err := v.signingBytes()
	if err != nil {
		return time.Time{}, err
	}
	pub, err := PublicFromPeerID(v.Token)
	if err != nil {
		return time.Time{}, err
	}
	if err := checkID(pub, msg, v.Signature, "the token"); err != nil {
		return time.Time{}, err
	}
	return at, nil
}

// verifyTokenTask is Chain.Verify for a task a token started: the passkey's grant names the
// token, the token vouches for signer, and a renewal one of the user's machines gave certifies
// signer until it runs out, no later than taskRenewSpan after the vouch.
func (c Chain) verifyTokenTask(user, signer string) (ChainLink, error) {
	if c.TaskUser != user {
		return ChainLink{}, errors.New("a task's chain is for another user")
	}
	if c.Machine != (MachineCert{}) || c.Session != nil || c.Hosting != nil || c.Custody != nil ||
		len(c.Handovers)+len(c.EarlierJoins) > 0 {
		return ChainLink{}, errors.New("a task's chain carries a record only a machine or a cloud key's session carries")
	}
	if c.Vouch == nil || c.Renewal == nil {
		return ChainLink{}, errors.New("a task a token started carries no vouch of the token or no renewal of the user's machine")
	}
	if err := c.Grant.VerifyFor(user); err != nil {
		return ChainLink{}, err
	}
	at, err := c.Vouch.verifyUnder(*c.Grant, signer)
	if err != nil {
		return ChainLink{}, err
	}
	r, s := c.Renewal, c.Shared
	if s.User != user {
		return ChainLink{}, errors.New("a task's renewal comes with a shared-key certificate of another user")
	}
	if err := s.Verify(); err != nil {
		return ChainLink{}, fmt.Errorf("shared-key certificate: %w", err)
	}
	msg, err := r.signingBytes()
	if err != nil {
		return ChainLink{}, err
	}
	if r.User != user || r.Session != signer || r.SharedVersion != s.Version {
		return ChainLink{}, errors.New("a task's renewal names another user, key or shared version than its chain")
	}
	sharedPub, _ := PublicFromPeerID(s.SharedKey)
	if err := checkID(sharedPub, msg, r.Signature, "the shared key"); err != nil {
		return ChainLink{}, fmt.Errorf("a task's renewal: %w", err)
	}
	until, err := time.Parse(time.RFC3339, r.Expires)
	if err != nil {
		return ChainLink{}, errors.New("a task's renewal carries an expiry that does not parse")
	}
	if until.After(at.Add(taskRenewSpan)) {
		return ChainLink{}, errors.New("a task's renewal runs past the time a renewal may run to after the token's vouch")
	}
	link := ChainLink{User: user, Kind: KindTask, Machine: signer, Name: "cloud task", Signer: signer,
		Expires: r.Expires, TaskExpires: c.Vouch.At, SharedVersion: s.Version}
	if c.Stamp != nil {
		if err := c.Stamp.VerifyFor(user); err != nil {
			return ChainLink{}, fmt.Errorf("stamp: %w", err)
		}
		link.Stamped = true
	}
	for _, j := range c.Joins {
		if err := j.VerifyFor(user, signer); err != nil {
			return ChainLink{}, fmt.Errorf("join record: %w", err)
		}
	}
	return link, nil
}

// --- the token as the user's lists hold it ---

// tokenEntry is a token as the user's lists hold it: its grant, and whether the user withdrew it.
type tokenEntry struct {
	Grant     UnattendedGrant `json:"grant"`
	Withdrawn bool            `json:"withdrawn,omitempty"`
}

// tokenListed is the user's lists' entry for token, as this machine has merged them.
func (m *Membership) tokenListed(user, token string) (tokenEntry, bool) {
	_, changes, err := m.IdentityRecords(user)
	if err != nil {
		return tokenEntry{}, false
	}
	c, ok := MergeListChanges(user, changes)[entryToken+token]
	if !ok {
		return tokenEntry{}, false
	}
	var e tokenEntry
	if json.Unmarshal([]byte(c.Value), &e) != nil {
		return tokenEntry{}, false
	}
	return e, true
}

// tokensListed is every token the user's lists hold, by its key.
func (m *Membership) tokensListed(user string) map[string]tokenEntry {
	out := map[string]tokenEntry{}
	_, changes, err := m.IdentityRecords(user)
	if err != nil {
		return out
	}
	for entry, c := range MergeListChanges(user, changes) {
		if !strings.HasPrefix(entry, entryToken) {
			continue
		}
		var e tokenEntry
		if json.Unmarshal([]byte(c.Value), &e) == nil {
			out[strings.TrimPrefix(entry, entryToken)] = e
		}
	}
	return out
}

// --- a machine's side: certifying a task that presents a token ---

// tokenUsesFile is where a machine counts, per token, the tasks it certified with it, and when it
// last did, which the machines page shows. The count is kept in the state directory, so that the
// limit holds across a hosted machine's stops and starts.
const tokenUsesFile = "token-uses.json"

func (d *Daemon) tokenUsesPath() string { return filepath.Join(d.homeDirectory(), tokenUsesFile) }

// tokenGrant is what a task presents in its TLS certificate: the grant and the vouch.
type tokenGrant struct {
	Grant UnattendedGrant `json:"grant"`
	Vouch TokenVouch      `json:"vouch"`
}

// tokenExtensionOID names the certificate extension that carries a task's grant and vouch, beside
// the custody record of joiningExtensionOID.
var tokenExtensionOID = asn1.ObjectIdentifier{2, 25, 2060991052, 2}

// certToken reads the grant and vouch a task's certificate carries, or nil when it carries none.
func certToken(cert *x509.Certificate) (*tokenGrant, error) {
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(tokenExtensionOID) {
			var g tokenGrant
			if err := json.Unmarshal(ext.Value, &g); err != nil {
				return nil, fmt.Errorf("the certificate's token does not parse: %w", err)
			}
			return &g, nil
		}
	}
	return nil, nil
}

// storedTokenTask is a token task's grant and vouch as a machine keeps them, with the user they
// verified for.
type storedTokenTask struct {
	User  string          `json:"user"`
	Grant UnattendedGrant `json:"grant"`
	Vouch TokenVouch      `json:"vouch"`
}

// tokenTaskAnswer is what a machine gives a task that presented a token.
type tokenTaskAnswer struct {
	Renewal  TaskRenewal    `json:"renewal"`
	Shared   SharedKeyCert  `json:"shared"`
	Stamp    *UserStamp     `json:"stamp,omitempty"`
	Display  string         `json:"display,omitempty"`
	Machines []cloudMachine `json:"machines,omitempty"`
}

// handleTokenTask certifies a task that presents its user's token: the grant verifies under this
// machine's user's passkey, the user's lists hold the token and do not mark it withdrawn, and the
// token has certified fewer than tokenUsesPerDay tasks here in a day (D-399).
func (d *Daemon) handleTokenTask(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	cert := r.TLS.PeerCertificates[0]
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	task := PeerIDFromPublic(pub)
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain.IsSession() {
		http.Error(w, "this machine certifies no task", http.StatusForbidden)
		return
	}
	g, err := certToken(cert)
	if err != nil || g == nil {
		http.Error(w, "the task presents no token", http.StatusUnauthorized)
		return
	}
	if err := g.Grant.VerifyFor(id.User); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	at, err := g.Vouch.verifyUnder(g.Grant, task)
	now := time.Now()
	if err != nil || at.After(now.Add(5*time.Minute)) || now.Sub(at) > time.Hour {
		http.Error(w, "the token's vouch is not this task's, or not made within the hour", http.StatusForbidden)
		return
	}
	e, listed := d.members.tokenListed(id.User, g.Grant.Token)
	if !listed || e.Withdrawn || e.Grant.Hash() != g.Grant.Hash() {
		http.Error(w, "your machines do not honor this token: it was withdrawn or never added", http.StatusForbidden)
		return
	}
	if !d.tokens.take(d.tokenUsesPath(), g.Grant.Token, now, usageLimit{24 * time.Hour, tokenUsesPerDay}) {
		http.Error(w, fmt.Sprintf("this token certified %d tasks here in the last day, which is as many as it may", tokenUsesPerDay), http.StatusTooManyRequests)
		return
	}
	shared, version, ok, err := loadSharedKeyIn(d.homeDirectory())
	if err != nil || !ok || version != id.Chain.Shared.Version {
		http.Error(w, "this machine holds no current shared key", http.StatusServiceUnavailable)
		return
	}
	renewal := RenewTask(shared, id.User, version, task, now.Add(taskCertTTL))
	zero(shared)
	log.Printf("token: %q certified a task %s until %s", e.Grant.Name, PeerName(task), renewal.Expires)
	writeJSON(w, tokenTaskAnswer{Renewal: renewal, Shared: id.Chain.Shared, Stamp: id.Chain.Stamp,
		Display: id.UserDisplayName, Machines: d.ownMachinesForCloud()})
}

// --- the task's side ---

// tokenValue is what the plugin's task.token holds: the user, the token's seed, the grant, the
// user's machines to present it to, and the operators' certificates of those that are hosted, from
// which a task finds the wake host of a hosted machine before it dials it (D-350, a sender wakes a
// hosted machine before a request that must reach it).
type tokenValue struct {
	User     string          `json:"user"`
	Seed     string          `json:"seed"`
	Grant    UnattendedGrant `json:"grant"`
	Machines []string        `json:"machines"`
	Hosting  []Hosting       `json:"hosting,omitempty"`
	// Credential is the user's passkey's credential, under which the domain's copy of chains files
	// the operators' certificates as they are renewed.
	Credential string `json:"credential,omitempty"`
}

// tokenWakes is the wake host's domain and the public name of each of the token's machines that is
// hosted, from the operators' certificates the plugin carries and, when none of those holds now,
// the ones the domain's copy of chains files for the user. A machine named by no certificate that
// verifies, that holds now and whose operator the root has not revoked is sent no ping.
func (d *Daemon) tokenWakes(v *tokenValue, now time.Time) map[string]HostedLink {
	out := map[string]HostedLink{}
	if !wakeOn() {
		return out
	}
	take := func(all []Hosting) {
		for _, h := range all {
			m := h.Machine.Machine
			if _, done := out[m]; done || !slices.Contains(v.Machines, m) {
				continue
			}
			link, err := h.Verify(v.User, m)
			if err != nil || link.LiveAt(now) != nil || d.members.checkOperator(&link) != nil {
				continue
			}
			out[m] = link
		}
	}
	take(v.Hosting)
	if len(out) == 0 && v.Credential != "" {
		filed, _ := taskLookup(d, v.Credential)
		for _, f := range filed {
			if f.User == v.User {
				take(f.Hosting)
			}
		}
	}
	return out
}

// readTokenPlugins is the first token in the plugin folders under root, named as the machines page
// names its plugin, whose grant verifies for the user it names.
func readTokenPlugins(root string) (*tokenValue, ed25519.PrivateKey) {
	if root == "" {
		return nil, nil
	}
	paths, _ := filepath.Glob(filepath.Join(root, "*", tokenPluginPrefix+"*", tokenFile))
	sort.Strings(paths)
	for _, p := range paths {
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() > pluginValueMax {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var v tokenValue
		if json.Unmarshal(raw, &v) != nil || v.Grant.VerifyFor(v.User) != nil {
			continue
		}
		seed, err := base64.RawURLEncoding.DecodeString(v.Seed)
		if err != nil || len(seed) != ed25519.SeedSize {
			continue
		}
		key := ed25519.NewKeyFromSeed(seed)
		if PeerIDFromPublic(key.Public().(ed25519.PublicKey)) != v.Grant.Token {
			continue
		}
		return &v, key
	}
	return nil, nil
}

// tokenTaskCert is the task's certificate that carries the grant and a vouch.
func tokenTaskCert(id *Identity, g tokenGrant) (tls.Certificate, error) {
	pub := id.private.Public().(ed25519.PublicKey)
	raw, err := json.Marshal(g)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: id.PeerID},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(100, 0, 0),
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtKeyUsage:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		ExtraExtensions: []pkix.Extension{{Id: tokenExtensionOID, Critical: false, Value: raw}},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, id.private)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: id.private}, nil
}

// tokenEndpoint is where a task dials one of its user's machines with a token, which a test
// replaces.
var tokenEndpoint = func(d *Daemon, machine string) string {
	pub, err := PublicFromPeerID(machine)
	if err != nil {
		return ""
	}
	return relayEndpoint(pub, relayBaseURL(d.domain()))
}

// takeToken has one of the user's machines certify this task with the token, and makes the task
// speak for the user (D-399). It returns the user.
func (d *Daemon) takeToken(v *tokenValue, token ed25519.PrivateKey, now time.Time) (string, error) {
	if !d.isTask() {
		return "", errors.New("only a cloud task with no cloud value takes a token")
	}
	user := v.User
	if _, dom, err := splitUserID(user); err != nil || dom != d.domain() {
		return "", errors.New("the token is of a user of another domain")
	}
	g := tokenGrant{Grant: v.Grant, Vouch: VouchWithToken(token, user, d.id.PeerID, now)}
	cert, err := tokenTaskCert(d.id, g)
	if err != nil {
		return "", err
	}
	var reasons []string
	wakes := d.tokenWakes(v, now)
	for _, m := range v.Machines {
		endpoint := tokenEndpoint(d, m)
		if endpoint == "" {
			continue
		}
		trust := pinTrust{self: user, live: func(string, string, Chain) error { return nil }, knows: func(k string) bool { return k == m }}
		conf := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true,
			VerifyPeerCertificate: pinnedVerifier(trust, m)}
		client, err := clientFor(endpoint, 20*time.Second, conf)
		if err != nil {
			continue
		}
		// A hosted machine stopped while nothing needed it is woken first, and the request is sent
		// again while it starts (D-350).
		link, hosted := wakes[m]
		if hosted {
			d.sendWakeFor(link)
			client.Timeout = max(client.Timeout, wakeStartTimeout)
		}
		var resp *http.Response
		err = whileStarting(hosted, func() error {
			var err error
			resp, err = client.Post(peerURL("/self/task-token"), "application/json", bytes.NewReader([]byte("{}")))
			return err
		})
		if err != nil {
			reasons = append(reasons, PeerName(m)+": "+err.Error())
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			reasons = append(reasons, PeerName(m)+": "+strings.TrimSpace(string(body)))
			continue
		}
		var a tokenTaskAnswer
		if json.Unmarshal(body, &a) != nil {
			continue
		}
		chain := Chain{Grant: &g.Grant, Vouch: &g.Vouch, Renewal: &a.Renewal, Shared: a.Shared, Stamp: a.Stamp, TaskUser: user}
		if _, err := chain.Verify(user, d.id.PeerID); err != nil {
			reasons = append(reasons, PeerName(m)+": "+err.Error())
			continue
		}
		if err := d.becomeTokenTask(user, a.Display, chain, a.Machines); err != nil {
			return "", err
		}
		return user, nil
	}
	return "", fmt.Errorf("none of your machines certified this task with its token: %s", strings.Join(reasons, "; "))
}

// becomeTokenTask writes the task's chain and identity, as a task its passkey approved writes its
// own, and asks the machines for the user's lists.
func (d *Daemon) becomeTokenTask(user, display string, chain Chain, machines []cloudMachine) error {
	d.mu.Lock()
	next := *d.id
	next.User, next.Chain = user, &chain
	if display != "" && next.UserDisplayName == "" {
		next.UserDisplayName = display
	}
	if next.MachineID == "" {
		next.MachineID = "cloud task"
	}
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		d.mu.Unlock()
		return err
	}
	if err := d.members.StoreChain(chain); err != nil {
		log.Printf("cloud: the task's chain was not kept: %v", err)
	}
	d.id = &next
	d.tls.reset()
	c := d.cloud
	c.mu.Lock()
	c.setup.user, c.setup.stamp = user, chain.Stamp
	c.paused, c.pauseTold = false, nil
	c.mu.Unlock()
	d.mu.Unlock()
	st := d.loadTask()
	known := map[string]bool{}
	for _, m := range st.Machines {
		known[m.Machine] = true
	}
	for _, m := range machines {
		if !known[m.Machine] {
			known[m.Machine] = true
			st.Machines = append(st.Machines, m)
		}
	}
	if err := d.saveTask(st); err != nil {
		log.Printf("cloud: what the task needs across a wake was not kept: %v", err)
	}
	c.mu.Lock()
	c.setup.machines = st.Machines
	c.nextFetch = time.Time{}
	c.mu.Unlock()
	for _, m := range st.Machines {
		_ = d.members.SetMachineEndpoint(m.Machine, user, m.Endpoint)
	}
	log.Printf("cloud: this task speaks for %s with its user's token, until %s", PeerName(user), chain.Renewal.Expires)
	d.ensureCloudLoop()
	go d.completeIntent()
	return nil
}

// --- the machines page: adding and withdrawing a token ---

// tokenView is a token as the machines page shows it.
type tokenView struct {
	Token     string   `json:"token"`
	Name      string   `json:"name"`
	Rooms     []string `json:"rooms"`
	Withdrawn bool     `json:"withdrawn,omitempty"`
	LastUsed  string   `json:"lastUsed,omitempty"`
}

// tokenViews is each of the user's tokens, with when this machine last certified a task with it.
func (d *Daemon) tokenViews() []tokenView {
	var out []tokenView
	for key, e := range d.members.tokensListed(d.id.User) {
		v := tokenView{Token: key, Name: e.Grant.Name, Withdrawn: e.Withdrawn}
		for _, r := range e.Grant.Rooms {
			name := r
			if room, ok := d.members.RoomByID(r); ok {
				name = room.RoomName
			}
			v.Rooms = append(v.Rooms, name)
		}
		if t := d.tokens.last(d.tokenUsesPath(), key); !t.IsZero() {
			v.LastUsed = roughDuration(time.Since(t)) + " ago"
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type tokenAddRequest struct {
	Name  string   `json:"name"`
	Rooms []string `json:"rooms"`
}

type tokenAddResponse struct {
	Plugin     string `json:"plugin,omitempty"`
	PluginFile string `json:"pluginFile,omitempty"`
	Error      string `json:"error,omitempty"`
}

// handleTokenAdd makes a token for tasks with nobody there to approve them: a new key, and the
// grant the user's passkey signs for it, which names the rooms its tasks take part in. Once the
// grant is signed, the token goes into the user's lists and the page offers it as a plugin to
// upload (D-399).
func (d *Daemon) handleTokenAdd(w http.ResponseWriter, r *http.Request) {
	var req tokenAddRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || d.isCloudSession() {
		writeJSON(w, passkeyPage{Error: "Only a machine of a user whose identity is a passkey adds a token."})
		return
	}
	name := sanitizeName(req.Name)
	if name == "" {
		writeJSON(w, passkeyPage{Error: "Give the token a name, such as the task that uses it."})
		return
	}
	var rooms []string
	for _, rid := range req.Rooms {
		if _, ok := d.members.RoomByID(rid); ok {
			rooms = append(rooms, rid)
		}
	}
	if len(rooms) == 0 || len(rooms) > maxGrantRooms {
		writeJSON(w, passkeyPage{Error: fmt.Sprintf("Choose from 1 to %d of your rooms for its tasks.", maxGrantRooms)})
		return
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	grant := UnattendedGrant{Scheme: unattendedGrantScheme, User: id.User, Token: PeerIDFromPublic(pub), Name: name, Rooms: rooms}
	act := &passkeyAct{created: time.Now(), queue: []any{grant}, finish: func(signed []any) (any, error) {
		g := signed[0].(UnattendedGrant)
		defer zero(priv)
		if err := d.members.writeListChange(d.id, entryToken+g.Token, tokenEntry{Grant: g}); err != nil {
			return nil, err
		}
		var machines []string
		for _, m := range d.ownMachinesForCloud() {
			machines = append(machines, m.Machine)
		}
		hosting := d.members.HostingOf(g.User)
		if h := d.id.Chain.Hosting; h != nil {
			hosting = append(hosting, *h)
		}
		v := tokenValue{User: g.User, Seed: base64.RawURLEncoding.EncodeToString(priv.Seed()), Grant: g, Machines: machines,
			Hosting: hosting, Credential: d.id.Passkey}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		zipped, file, err := tokenPluginZip(g.User, name, raw)
		if err != nil {
			return nil, err
		}
		log.Printf("token: %q added for %d room(s)", name, len(g.Rooms))
		d.notify()
		return tokenAddResponse{Plugin: base64.StdEncoding.EncodeToString(zipped), PluginFile: file}, nil
	}}
	next, err := d.awaitPasskey(act, id.Passkey)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, next)
}

// handleTokenWithdraw marks a token withdrawn in the user's lists, so that this machine certifies
// no task with it from now on, and each of the user's machines from its next exchange of lists.
func (d *Daemon) handleTokenWithdraw(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	e, ok := d.members.tokenListed(d.id.User, req.Token)
	if !ok {
		writeJSON(w, identityResult{Error: "Your lists hold no such token."})
		return
	}
	e.Withdrawn = true
	if err := d.members.writeListChange(d.id, entryToken+req.Token, e); err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	log.Printf("token: %q withdrawn", e.Grant.Name)
	d.notify()
	writeJSON(w, identityResult{Status: "withdrawn"})
}

// tokenPluginZip is the zip of a plugin that holds the token's value as task.token with mode 600,
// and nothing else but its manifest, as the cloud value's plugin is made (D-278).
func tokenPluginZip(user, name string, value []byte) ([]byte, string, error) {
	plugin := tokenPluginPrefix + cloudPluginDigits(user)
	manifest, err := json.MarshalIndent(map[string]string{
		"name": plugin, "version": "1.0.0",
		"description": "A cogmer token, " + name + ", with which your machines approve cloud tasks that nobody is there to approve. Upload it once as a personal plugin, and share and publish it nowhere.",
	}, "", "  ")
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range []struct {
		name string
		body []byte
		mode os.FileMode
	}{{".claude-plugin/plugin.json", manifest, 0o644}, {tokenFile, value, 0o600}} {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: time.Now().UTC()}
		h.SetMode(f.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			return nil, "", err
		}
		if _, err := w.Write(f.body); err != nil {
			return nil, "", err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), plugin + ".zip", nil
}
