package main

import (
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
)

// A user whose master key is a passkey belongs to a domain, which the user's identifier names
// and which serves the user's signing page, the copy of the user's chain, the relay the user's
// machines register with and the root's list of revoked operators (D-368, a user's identifier
// names the domain their passkey belongs to). cogmer's own service is at defaultDomain, and an
// operator that keeps its own users runs the same services at its own domain.

// defaultDomain is cogmer's own service, which a machine whose environment names no domain
// makes its user under.
const defaultDomain = "cogmer.ai"

// domainVar names the domain a machine makes a new user under. The plugin sets it from its
// service-domain.txt, and a hosting operator sets it in each hosted machine's environment.
const domainVar = "COGMER_DOMAIN"

// checkDomain refuses anything but a host name in lower case with at least two labels, so that
// one domain has one spelling and the signing page's origin is https:// and the domain.
func checkDomain(s string) error {
	if err := checkPublicName(s); err != nil {
		return fmt.Errorf("domain %.64q is not a host name in lower case", s)
	}
	return nil
}

var badDomainOnce sync.Once

// serviceDomain is the domain this machine makes a new user under: the one COGMER_DOMAIN names,
// or cogmer's. A value that is not a host name in lower case is logged once and not used.
func serviceDomain() string {
	v := strings.TrimSpace(os.Getenv(domainVar))
	if v == "" {
		return defaultDomain
	}
	if err := checkDomain(v); err != nil {
		badDomainOnce.Do(func() { log.Printf("%s: %v; using %s", domainVar, err, defaultDomain) })
		return defaultDomain
	}
	return v
}

// fetchDomain is the domain whose relay this machine registers with and whose revocation list
// it fetches: cogmer's for a user whose master key comes from a recovery phrase, who belongs
// to no domain, registers so that the new identity of a move reaches it there, and serves its
// rooms to their guests (D-372, a state directory from a release before passkey identities runs only in the move release, which moves it to a passkey identity), and otherwise domain.
func (d *Daemon) fetchDomain() string {
	if d.id != nil && d.id.User != "" && !IsP256ID(d.id.User) {
		return defaultDomain
	}
	return d.domain()
}

// domain is the domain whose services this machine uses: its user's, once a user whose master
// key is a passkey exists, since the identifier decides that whatever the environment says, and
// otherwise the one it would make a user under.
func (d *Daemon) domain() string {
	if d.id != nil && IsP256ID(d.id.User) {
		if _, dom, err := splitUserID(d.id.User); err == nil {
			return dom
		}
	}
	return serviceDomain()
}

// speaksForUser is the refusal to make a user on a machine that speaks for one. When the
// environment names a domain other than the user's, it names both, since a state directory
// holds one user and the user's domain decides its services (D-368).
func (d *Daemon) speaksForUser() string {
	if IsP256ID(d.id.User) {
		if _, own, err := splitUserID(d.id.User); err == nil && own != serviceDomain() {
			return fmt.Sprintf("This machine speaks for a user of %s already, and makes no user of %s. Use another COGMER_HOME for a user of %s.", own, serviceDomain(), serviceDomain())
		}
	}
	return "This machine speaks for a user already."
}
