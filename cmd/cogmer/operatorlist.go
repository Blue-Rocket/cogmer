package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// --- the list of revoked operators, and the operators a colleague is shown ---
//
// The root signs a numbered list of revoked operator keys. Each release carries the
// newest beside checksums.txt and in the program, every daemon fetches it from
// its user's domain once a day, and a daemon takes a list only when its version is higher than
// the one it holds, so a list served old cannot bring a revoked operator back (D-358,
// the root signs a numbered list of revoked operator keys, which every daemon fetches
// daily and takes only when newer).

// releasedRevocations is the list this release carries, a copy of
// plugin/operator-revocations.json.
//
//go:embed operator-revocations.json
var releasedRevocations []byte

// defaultRevocationsURL is where cogmer publishes the newest list.

// revocationsEvery is how often a daemon fetches the list.
const revocationsEvery = 24 * time.Hour

// maxRevocationsBody bounds a fetched list, which at the most keys a list may name is
// under 600KB.
const maxRevocationsBody = 1 << 20

// revocationsURL is where this daemon fetches the list: at id.<domain>, its user's domain's
// (D-368, a user's identifier names the domain their passkey belongs to; D-401, a daemon reaches
// its user's domain only at names under it), another named by
// COGMER_REVOCATIONS_URL, or nowhere when COGMER_REVOCATIONS is off, in which case the
// daemon holds only the lists releases carry.
func revocationsURL(domain string) string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("COGMER_REVOCATIONS")), "off") {
		return ""
	}
	if v := strings.TrimSpace(os.Getenv("COGMER_REVOCATIONS_URL")); v != "" {
		return v
	}
	return idBase(domain) + "/operator-revocations.json"
}

// operatorsSchema is membership.db's one row holding the newest revocation list this
// machine has verified.
const operatorsSchema = `
CREATE TABLE IF NOT EXISTS operator_revocations (
  id          INTEGER PRIMARY KEY CHECK (id = 1),
  version     INTEGER NOT NULL,
  body        TEXT NOT NULL,
  received_at TEXT NOT NULL
);`

// parseRevocations reads a list as JSON, refusing a field the list does not have.
func parseRevocations(body []byte) (RevocationList, error) {
	var l RevocationList
	if err := decodeExactly(body, &l); err != nil {
		return RevocationList{}, fmt.Errorf("not a revocation list: %w", err)
	}
	return l, nil
}

// maxRevocationsStep bounds how far above the version held a list's version may be, so that a
// list issued at a version no later list could follow, by a slip or by whoever holds a root key,
// is refused rather than held for good. The root signs one version after another, so a daemon
// that missed every list for years is still within it.
const maxRevocationsStep = 1000

// verifiedLists remembers which list bodies verified under which root keys, so that the list
// held is verified at each read without its signature being checked each time.
var verifiedLists sync.Map

// listVerifies is parseRevocations and Verify, remembered by the body and the program's root keys.
func listVerifies(body []byte) (RevocationList, error) {
	l, err := parseRevocations(body)
	if err != nil {
		return RevocationList{}, err
	}
	h := sha256.Sum256(body)
	key := string(h[:]) + "|" + strings.Join(rootKeys, ",")
	if _, ok := verifiedLists.Load(key); ok {
		return l, nil
	}
	if err := l.Verify(); err != nil {
		return RevocationList{}, err
	}
	verifiedLists.Store(key, true)
	return l, nil
}

// releasedList is the list this release carries, when it verifies.
func releasedList() (RevocationList, bool) {
	if len(bytes.TrimSpace(releasedRevocations)) == 0 {
		return RevocationList{}, false
	}
	l, err := listVerifies(releasedRevocations)
	return l, err == nil
}

// revocationsBase is the version a new list is measured against: the held list's, the released
// list's when the held one no longer verifies or there is none, or 0.
func revocationsBase(held *RevocationList) uint64 {
	if held != nil {
		return held.Version
	}
	if l, ok := releasedList(); ok {
		return l.Version
	}
	return 0
}

// checkRevocationsStep refuses a list whose version is not above base or is more than
// maxRevocationsStep above it.
func checkRevocationsStep(l RevocationList, base uint64) error {
	if l.Version > base && l.Version-base > maxRevocationsStep {
		return fmt.Errorf("revocation list version %d is more than %d above version %d, the one held", l.Version, maxRevocationsStep, base)
	}
	return nil
}

// HoldRevocations keeps body as this machine's list when it verifies, its version is higher than
// the one held and no more than maxRevocationsStep above it, and reports whether it did. A list at
// or below the held version is left untaken, whatever it says, so that nothing that serves the list
// can return a daemon to an older one. A held list that no longer verifies, as after a release
// replaced the root key that signed it, holds nothing back.
func (m *Membership) HoldRevocations(body []byte) (bool, error) {
	l, err := listVerifies(body)
	if err != nil {
		return false, err
	}
	held, heldOK := m.heldRevocations()
	var base uint64
	if heldOK {
		base = revocationsBase(&held)
	} else {
		base = revocationsBase(nil)
	}
	if err := checkRevocationsStep(l, base); err != nil {
		return false, err
	}
	cond := "WHERE excluded.version > operator_revocations.version"
	if !heldOK {
		cond = ""
	}
	res, err := m.db.Exec(`INSERT INTO operator_revocations (id, version, body, received_at)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET version = excluded.version, body = excluded.body,
		  received_at = excluded.received_at
		`+cond,
		int64(l.Version), string(body), time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// heldRevocations is the list stored here when it verifies under the program's root keys.
func (m *Membership) heldRevocations() (RevocationList, bool) {
	var body string
	err := m.db.QueryRow(`SELECT body FROM operator_revocations WHERE id = 1`).Scan(&body)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Printf("operators: the revocation list held here could not be read: %v", err)
		}
		return RevocationList{}, false
	}
	l, err := listVerifies([]byte(body))
	if err != nil {
		return RevocationList{}, false
	}
	return l, true
}

// Revocations is the list this machine holds, verified as it is read, or the list this release
// carries when the held one does not verify, and false when there is neither.
func (m *Membership) Revocations() (RevocationList, bool) {
	if l, ok := m.heldRevocations(); ok {
		return l, true
	}
	return releasedList()
}

// checkOperator refuses a hosted machine whose operator's key the held list revokes.
func (m *Membership) checkOperator(h *HostedLink) error {
	if h == nil {
		return nil
	}
	if l, ok := m.Revocations(); ok && l.Revokes(h.OperatorKey) {
		return fmt.Errorf("cogmer has revoked its operator %s (revocation list version %d)", h.Domain, l.Version)
	}
	return nil
}

// holdReleasedRevocations offers the list this release carries, so that a daemon of a
// newer release holds at least its list with no fetch.
func (d *Daemon) holdReleasedRevocations() {
	if len(bytes.TrimSpace(releasedRevocations)) == 0 {
		return
	}
	if took, err := d.members.HoldRevocations(releasedRevocations); err != nil {
		log.Printf("operators: the revocation list this release carries does not verify: %v", err)
	} else if took {
		log.Printf("operators: holding the revocation list this release carries")
	}
}

// fetchRevocations fetches the list at url once and offers it to the store.
func (d *Daemon) fetchRevocations(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRevocationsBody+1))
	if err != nil {
		return err
	}
	if len(body) > maxRevocationsBody {
		return fmt.Errorf("%s sent more than %d bytes", url, maxRevocationsBody)
	}
	took, err := d.members.HoldRevocations(body)
	if err != nil {
		return err
	}
	if took {
		l, _ := d.members.Revocations()
		log.Printf("operators: holding revocation list version %d from %s", l.Version, url)
	}
	return nil
}

// RunRevocations fetches the list at url now and once a day after, until ctx ends. A
// failed fetch leaves the list held as it was and is tried again the next day.
func (d *Daemon) RunRevocations(ctx context.Context, url string, every time.Duration) {
	client := egressClient(30 * time.Second)
	for {
		d.refreshDomainCert(ctx)
		d.reloadHosting(true)
		d.fileIfChanged()
		if err := d.fetchRevocations(ctx, client, url); err != nil && ctx.Err() == nil {
			log.Printf("operators: fetching the revocation list: %v", err)
		}
		d.renewWithdrawnStamp(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// --- a hosted machine's own certificates ---

// hostingFile is where an operator puts a hosted machine's two certificates, in its
// state directory.
const hostingFile = "hosting.json"

// attachHosting sets a machine's own chain to carry the certificates its operator put
// in its state directory, when they verify for this machine and its user. A machine with
// no such file is one its user runs, and a file that does not verify is left out, with
// the reason, so that the machine speaks for its user as an ordinary one.
func attachHosting(id *Identity, dir string) {
	if !id.HasUser() || id.Chain.IsSession() {
		return
	}
	id.Chain.Hosting = nil
	raw, err := os.ReadFile(filepath.Join(dir, hostingFile))
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("operators: %s could not be read: %v", hostingFile, err)
		}
		return
	}
	var h Hosting
	if err := json.Unmarshal(raw, &h); err != nil {
		log.Printf("operators: %s is not hosting certificates: %v", hostingFile, err)
		return
	}
	if _, err := h.Verify(id.User, id.PeerID); err != nil {
		log.Printf("operators: %s does not certify this machine: %v", hostingFile, err)
		return
	}
	id.Chain.Hosting = &h
}

// hostingStamp names the hosting file's state in dir, its time and size, or "" when
// there is none, so that a change to it is noticed without reading it.
func hostingStamp(dir string) string {
	fi, err := os.Stat(filepath.Join(dir, hostingFile))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d %d", fi.ModTime().UnixNano(), fi.Size())
}

// reloadHosting reads the hosting file again, when it changed since the last read or
// when force is set, so that an operator renews a machine's certificates without
// restarting it (D-357, a hosted machine is marked by a certificate from its
// operator's key). The daemon's identity is replaced whole, as becomeUser replaces it,
// and the chain is kept with the user's records when it carries new certificates.
func (d *Daemon) reloadHosting(force bool) {
	home := d.homeDirectory()
	stamp := hostingStamp(home)
	d.mu.Lock()
	if (!force && stamp == d.hostingStamp) || !d.id.HasUser() || d.id.Chain.IsSession() {
		d.hostingStamp = stamp
		d.mu.Unlock()
		return
	}
	d.hostingStamp = stamp
	next := *d.id
	chain := *next.Chain
	next.Chain = &chain
	attachHosting(&next, home)
	attachDomainCert(&next, home)
	changed := hostingHash(d.id.Chain.Hosting) != hostingHash(chain.Hosting) ||
		domainCertHash(d.id.Chain.Domain) != domainCertHash(chain.Domain)
	if changed {
		d.id = &next
		d.tls.reset()
	}
	d.mu.Unlock()
	if changed && (chain.Hosting != nil || chain.Domain != nil) {
		if err := d.members.StoreChain(chain); err != nil {
			log.Printf("operators: this machine's hosting certificates were not kept: %v", err)
			return
		}
		d.publishChain()
	}
}

func domainCertHash(c *OperatorCert) [32]byte {
	if c == nil {
		return [32]byte{}
	}
	return c.Hash()
}

func hostingHash(h *Hosting) [32]byte {
	if h == nil {
		return [32]byte{}
	}
	return h.Hash()
}

// --- the operators a colleague's view shows ---

// uiHosted is one operator that hosts a machine of a guest, as the view shows it
// (D-285, a user with no computer of their own has a machine hosted for them).
// Refused says why this machine refuses that machine, when it does.
type uiHosted struct {
	Operator string `json:"operator"`
	Refused  string `json:"refused,omitempty"`
}

// StoreHosting keeps a hosted machine's certificates that came in a chain that
// verified, so that the view names the operator without the chain.
func (m *Membership) StoreHosting(user string, h Hosting) error {
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	_, _, err = m.PutIdentityRecord(RecordHosting, user, raw)
	return err
}

// HostingOf is every pair of a hosted machine's certificates this machine keeps for user, as they
// came in chains that verified.
func (m *Membership) HostingOf(user string) []Hosting {
	rows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordHosting)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var all []Hosting
	for rows.Next() {
		var body string
		var h Hosting
		if rows.Scan(&body) == nil && json.Unmarshal([]byte(body), &h) == nil {
			all = append(all, h)
		}
	}
	return all
}

// HostedBy is each operator that hosts a machine of user that counts now: one this
// machine holds a current certificate for, from its user's shared key, that is not
// removed. An operator whose certificate this machine would refuse is named with the
// reason.
func (m *Membership) HostedBy(user string, now time.Time) []uiHosted {
	all := m.HostingOf(user)
	if len(all) == 0 {
		return nil
	}
	st := m.UserState(user, nil)
	// Each machine is named by the operator certificate that ends last, since an
	// operator renews its certificate and its machines carry the new one.
	best := map[string]HostedLink{}
	for _, h := range all {
		ms, ok := st.Machines[h.Machine.Machine]
		if !ok || !ms.Current || ms.Removed || ms.Disowned {
			continue
		}
		link, err := h.Verify(user, h.Machine.Machine)
		if err != nil {
			continue
		}
		if b, ok := best[h.Machine.Machine]; !ok || link.NotAfter.After(b.NotAfter) {
			best[h.Machine.Machine] = link
		}
	}
	seen := map[uiHosted]bool{}
	var out []uiHosted
	for _, link := range best {
		v := uiHosted{Operator: link.Domain}
		if err := link.LiveAt(now); err != nil {
			v.Refused = "its operator's certificate is not current"
		}
		if err := m.checkOperator(&link); err != nil {
			v.Refused = "cogmer has revoked its operator"
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Operator != out[j].Operator {
			return out[i].Operator < out[j].Operator
		}
		return out[i].Refused < out[j].Refused
	})
	return out
}
