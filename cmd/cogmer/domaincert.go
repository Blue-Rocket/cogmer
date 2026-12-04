package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// --- the root's certificate of the domain a new user is made under ---
//
// A machine makes a passkey user only under a domain that cogmer's root has certified: it
// holds an operator certificate the root signed for exactly that domain, which counts now by
// this machine's clock and whose key the revocation list this machine holds does not name
// (D-356, the root certifies an operator's domain and key for a period). Nothing checks
// the certificate after the user is made, so a user never depends on it.

// domainCertFile is where a machine keeps the root's certificate of the domain it made its
// user under, in its state directory.
const domainCertFile = "domain-certificate.json"

// maxDomainCertBody bounds a fetched certificate, which is under 2KB.
const maxDomainCertBody = 64 << 10

// domainCertRoute is where a machine fetches the root's certificate of domain: at id.<domain>
// (D-401, a daemon reaches its user's domain only at names under it), and no setting names
// another place.
func domainCertRoute(domain string) string { return idBase(domain) + "/operator.json" }

// domainCertURL is domainCertRoute, which a test in this process replaces to serve a certificate
// of its own.
var domainCertURL = domainCertRoute

// certifiesDomainAt checks that the root signed c for exactly domain, that c counts at now,
// and that revoked, the list this machine holds, does not name c's key.
func (c OperatorCert) certifiesDomainAt(domain string, now time.Time, revoked *RevocationList) error {
	if c.Domain != domain {
		return fmt.Errorf("the root's certificate is for %.64q", c.Domain)
	}
	if err := c.Verify(); err != nil {
		return err
	}
	from, _ := parseCertTime("start", c.NotBefore)
	until, _ := parseCertTime("end", c.NotAfter)
	if now.Before(from) || !now.Before(until) {
		return fmt.Errorf("the root's certificate counts from %s to %s", c.NotBefore, c.NotAfter)
	}
	if revoked != nil && revoked.Revokes(c.Key) {
		return fmt.Errorf("cogmer has revoked its operator (revocation list version %d)", revoked.Version)
	}
	return nil
}

// certifiedDomain is the root's certificate of the domain this machine makes a new user
// under: the one kept in its state directory when it still holds, or else one fetched from the
// domain, which is then kept. It refuses when neither holds, saying that cogmer's root has not
// certified the domain.
func (d *Daemon) certifiedDomain(ctx context.Context) (OperatorCert, error) {
	domain, home, now := d.domain(), d.homeDirectory(), time.Now()
	var revoked *RevocationList
	if l, ok := d.members.Revocations(); ok {
		revoked = &l
	}
	if raw, err := os.ReadFile(filepath.Join(home, domainCertFile)); err == nil {
		var c OperatorCert
		if decodeExactly(raw, &c) == nil && c.certifiesDomainAt(domain, now, revoked) == nil {
			return c, nil
		}
	}
	c, err := fetchDomainCert(ctx, domainCertURL(domain))
	if err == nil {
		err = c.certifiesDomainAt(domain, now, revoked)
	}
	if err != nil {
		return OperatorCert{}, fmt.Errorf("%s is not certified by cogmer's root, so this machine makes no user of it: %w", domain, err)
	}
	raw, _ := json.MarshalIndent(c, "", "  ")
	if err := ensureDir(home); err != nil {
		return OperatorCert{}, err
	}
	if err := os.WriteFile(filepath.Join(home, domainCertFile), raw, 0o600); err != nil {
		return OperatorCert{}, err
	}
	return c, nil
}

// errNotThisDomain is a certificate a domain served for another domain.
var errNotThisDomain = errors.New("the certificate it served is for another domain")

// fetchDomainCert fetches a certificate of the root from url.
func fetchDomainCert(ctx context.Context, url string) (OperatorCert, error) {
	return fetchDomainCertWith(ctx, egressClient(20*time.Second), url)
}

// fetchDomainCertWith is fetchDomainCert over client.
func fetchDomainCertWith(ctx context.Context, client *http.Client, url string) (OperatorCert, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return OperatorCert{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return OperatorCert{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return OperatorCert{}, fmt.Errorf("%s answered %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDomainCertBody+1))
	if err != nil {
		return OperatorCert{}, err
	}
	if len(body) > maxDomainCertBody {
		return OperatorCert{}, fmt.Errorf("%s sent more than %d bytes", url, maxDomainCertBody)
	}
	var c OperatorCert
	if err := decodeExactly(body, &c); err != nil {
		return OperatorCert{}, fmt.Errorf("%s sent no certificate of the root: %w", url, err)
	}
	return c, nil
}
