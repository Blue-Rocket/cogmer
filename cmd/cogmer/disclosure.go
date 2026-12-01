package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
)

// An operator's certificate carries its statement of where it departs from cogmer's
// commitments, and every colleague of its users is shown it (D-380, an operator's certificate
// carries its statement of where it departs from cogmer's commitments, which its users'
// colleagues are shown). A user's machine keeps its domain's certificate, refreshes it with
// the daily revocation list, and sends it with its chain; a receiver keeps the newest that
// verifies for each domain and shows it, and refuses nobody over it.

// domainCertsSchema is membership.db's table of the newest certificate of each domain this
// machine has seen in a colleague's chain.
const domainCertsSchema = `
CREATE TABLE IF NOT EXISTS domain_certs (
  domain TEXT PRIMARY KEY,
  not_before TEXT NOT NULL,
  body TEXT NOT NULL
);`

// HoldDomainCert keeps c as its domain's certificate when it verifies and starts later
// than the one held, and reports whether it took it.
func (m *Membership) HoldDomainCert(c OperatorCert) (bool, error) {
	if err := c.Verify(); err != nil {
		return false, err
	}
	body, err := json.Marshal(c)
	if err != nil {
		return false, err
	}
	res, err := m.db.Exec(`INSERT INTO domain_certs (domain, not_before, body) VALUES (?, ?, ?)
ON CONFLICT(domain) DO UPDATE SET not_before = excluded.not_before, body = excluded.body
WHERE excluded.not_before > domain_certs.not_before`, c.Domain, c.NotBefore, string(body))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DomainCert is the certificate this machine holds for domain, and false when it holds none
// that verifies.
func (m *Membership) DomainCert(domain string) (OperatorCert, bool) {
	var body string
	if err := m.db.QueryRow(`SELECT body FROM domain_certs WHERE domain = ?`, domain).Scan(&body); err != nil {
		if err != sql.ErrNoRows {
			log.Printf("operators: the certificate of %.64s held here could not be read: %v", domain, err)
		}
		return OperatorCert{}, false
	}
	var c OperatorCert
	if decodeExactly([]byte(body), &c) != nil || c.Verify() != nil || c.Domain != domain {
		return OperatorCert{}, false
	}
	return c, true
}

// disclosure is what the view shows of a colleague's domain: its operator's statement, or
// that no certificate of the domain reached this machine. It is empty for a user of the
// viewer's own domain, whose statement the viewer's own page shows, for a user whose
// identity has no domain, and for a domain whose operator departs from nothing.
type disclosure struct {
	Domain    string `json:"domain"`
	Statement string `json:"statement,omitempty"`
	None      bool   `json:"none,omitempty"`
}

// disclosureOf is the disclosure the view shows beside user, or nil.
func (d *Daemon) disclosureOf(user string) *disclosure {
	_, domain, err := splitUserID(user)
	if err != nil || domain == d.domain() {
		return nil
	}
	c, ok := d.members.DomainCert(domain)
	if !ok {
		return &disclosure{Domain: domain, None: true}
	}
	if c.Statement == "" {
		return nil
	}
	return &disclosure{Domain: domain, Statement: c.Statement}
}

// keptDomainCert is the certificate of this machine's own domain kept in dir, when it
// verifies for that domain.
func keptDomainCert(dir, domain string) (OperatorCert, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, domainCertFile))
	if err != nil {
		return OperatorCert{}, false
	}
	var c OperatorCert
	if decodeExactly(raw, &c) != nil || c.Domain != domain || c.Verify() != nil {
		return OperatorCert{}, false
	}
	return c, true
}

// attachDomainCert sets a passkey user's chain to carry the certificate of the user's domain
// kept in dir, which colleagues are shown and which counts for nothing else.
func attachDomainCert(id *Identity, dir string) {
	if !id.HasUser() || id.Chain.Session != nil || !IsP256ID(id.User) {
		return
	}
	_, domain, err := splitUserID(id.User)
	if err != nil {
		return
	}
	id.Chain.Domain = nil
	if c, ok := keptDomainCert(dir, domain); ok {
		id.Chain.Domain = &c
	}
}

// refreshDomainCert fetches the certificate of this machine's user's domain and keeps it in
// the state directory when it verifies for that domain and starts later than the one kept,
// so that a statement the operator changes reaches its users' colleagues within a day. It
// reports whether it kept a new one.
func (d *Daemon) refreshDomainCert(ctx context.Context) bool {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) {
		return false
	}
	_, domain, err := splitUserID(id.User)
	if err != nil {
		return false
	}
	c, err := fetchDomainCert(ctx, domainCertURL(domain))
	if err == nil && c.Domain != domain {
		err = errNotThisDomain
	}
	if err == nil {
		err = c.Verify()
	}
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("operators: fetching the certificate of %s: %v", domain, err)
		}
		return false
	}
	home := d.homeDirectory()
	if kept, ok := keptDomainCert(home, domain); ok && kept.NotBefore >= c.NotBefore {
		return false
	}
	raw, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(filepath.Join(home, domainCertFile), raw, 0o600); err != nil {
		log.Printf("operators: keeping the certificate of %s: %v", domain, err)
		return false
	}
	return true
}
