package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"slices"
	"sync"
	"time"
)

// --- confidentiality between peers, pinned to the key we already verified (D-101, peer connections are TLS pinned) ---
//
// Events are signed, which is integrity and origin. Signing is not secrecy, and room
// content is a person's prompts and whatever their assistant said back. So every peer
// connection is TLS 1.3, over every transport, including the one that is already
// encrypted -- uniform, so that confidentiality never depends on which path a dial
// happened to take.
//
// There is no PKI here and nothing to manage. The burden people mean by
// "certificates" is a certificate authority, issuance, trust stores, expiry and
// revocation, and pinning removes all of it: a `peerId` IS an Ed25519 public key
// (D-042), already confirmed to be that person's by the two-word comparison (D-055).
// The certificate is a container for a key we hold, and verification is one
// comparison against it. Dates and chains are never consulted.
//
// The alternative -- deriving a key exchange from the same Ed25519 keys ourselves --
// would not avoid certificates so much as replace a reviewed TLS 1.3 implementation
// with a handshake, nonce discipline, replay window and rekeying of our own. The
// primitives would be sound and the composition is where this goes wrong silently.

// peerCert builds the self-signed certificate this daemon presents, both as a server
// and as a client. Held in memory: it carries no secret the identity file does not
// already hold, and regenerating it on restart costs nothing because nobody pins the
// certificate -- they pin the key inside it.
func peerCert(id *Identity) (tls.Certificate, error) {
	return peerCertWith(id, nil)
}

// peerCertWith is the machine's certificate, carrying the custody record cust in place of a chain
// when the machine has no user yet and is joining one (D-398, a machine is added with the user's
// passkey alone).
func peerCertWith(id *Identity, cust *MachineCustody) (tls.Certificate, error) {
	pub, ok := id.private.Public().(ed25519.PublicKey)
	if !ok {
		return tls.Certificate{}, errors.New("identity key is not ed25519")
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: id.PeerID},
		// Set because the format requires them, and never read: a pinned key is
		// the whole check, so an expiry would only be a way for this to stop
		// working for a reason unrelated to identity.
		NotBefore:   time.Now().Add(-time.Hour),
		NotAfter:    time.Now().AddDate(100, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	if id.HasUser() {
		raw, err := json.Marshal(id.Chain)
		if err != nil {
			return tls.Certificate{}, err
		}
		// Not critical: a peer on a build that does not read the extension pins
		// the key, as it always did, and ignores the rest.
		tmpl.ExtraExtensions = []pkix.Extension{{Id: chainExtensionOID, Critical: false, Value: raw}}
	} else if cust != nil {
		raw, err := json.Marshal(cust)
		if err != nil {
			return tls.Certificate{}, err
		}
		tmpl.ExtraExtensions = []pkix.Extension{{Id: joiningExtensionOID, Critical: false, Value: raw}}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, id.private)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: id.private}, nil
}

// chainExtensionOID names the certificate extension that carries a machine's chain to
// its user (D-101, peer connections are TLS pinned to a key this machine has
// recorded, whose certificates end at a recorded master key). It sits under 2.25,
// the arc of identifiers made from a random UUID (ITU-T X.667), which needs no
// registration. Go's certificate parser refuses an arc above 31 bits, and a
// certificate it cannot parse fails the handshake, so the arc is the top 31 bits of a
// UUID generated for this purpose (f5b07499-3e7e-4c94-b8fd-db678a821587) rather than
// all 128. That is not a UUID identifier in X.667's sense, and nothing else is known
// to use it. It never changes, since a certificate made by one build is read by
// another.
var chainExtensionOID = asn1.ObjectIdentifier{2, 25, 2060991052}

// joiningExtensionOID names the certificate extension that carries the custody record of a machine
// joining its user, which the user's passkey signed for the certificate's key (D-398). It is the
// chain's arc with one more number, and never changes.
var joiningExtensionOID = asn1.ObjectIdentifier{2, 25, 2060991052, 1}

// certJoining reads the custody record a joining machine's certificate carries, or nil when it
// carries none.
func certJoining(cert *x509.Certificate) (*MachineCustody, error) {
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(joiningExtensionOID) {
			var c MachineCustody
			if err := json.Unmarshal(ext.Value, &c); err != nil {
				return nil, fmt.Errorf("the certificate's custody record does not parse: %w", err)
			}
			return &c, nil
		}
	}
	return nil, nil
}

// certChain reads the chain a certificate carries, or nil when it carries none.
func certChain(cert *x509.Certificate) (*Chain, error) {
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(chainExtensionOID) {
			var c Chain
			if err := json.Unmarshal(ext.Value, &c); err != nil {
				return nil, fmt.Errorf("the certificate's chain does not parse: %w", err)
			}
			return &c, nil
		}
	}
	return nil, nil
}

// pinTrust is what a pin is checked against. knows is whether this machine has
// recorded a peer, by its identifier. self is this machine's own user, or empty when
// it has none. live checks a chain presented by a machine for its user against this
// machine's records of the user, refusing a removed or suspended machine, and is
// nil where nothing can judge one, which then refuses every chain.
type pinTrust struct {
	knows func(string) bool
	self  string
	live  func(user, signer string, c Chain) error
}

// pinnedVerifier checks that whoever is on the other end holds a key this machine
// knows, and — when the caller knows who it dialled — that it is the expected one.
//
// A key is known when the certificate carries a chain from the key to a user, and that
// user is a recorded peer or this machine's own user, so that a colleague verified once
// is reached on every machine of theirs and the user's own machines reach each other
// (D-101, D-219, a user is a master key that certifies machines through a shared key). A
// chain that does not verify, or whose machine is removed or suspended, refuses the
// connection (D-234, a suspended machine's connections are refused). A certificate that
// carries no chain is refused, whatever this machine has recorded of its key, except on a
// server for a machine joining this machine's user or a task presenting its user's token,
// each of which reaches one route only (D-370, a passkey user counts only with a stamp
// from cogmer's stamp service; D-398; D-399).
//
// `expect` is empty for a server, which cannot know who is calling until they
// present something, and for a client dialling a room address, because a room
// records where its members listen rather than which member listens there. Identity
// is still bound: the signed request inside the connection says who sent it (D-044, sync requests are signed).
// What this adds is that the binding now happens before a body is read.
func pinnedVerifier(trust pinTrust, expect string) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("no certificate presented, so there is nothing to pin to")
		}
		cert, err := x509.ParseCertificate(rawCerts[0])
		if err != nil {
			return fmt.Errorf("unreadable certificate: %w", err)
		}
		pub, ok := cert.PublicKey.(ed25519.PublicKey)
		if !ok {
			return errors.New("certificate does not carry an ed25519 key, so it names no peer")
		}
		got := PeerIDFromPublic(pub)
		chain, err := certChain(cert)
		if err != nil {
			return err
		}
		if chain != nil {
			return pinChain(trust, expect, got, *chain)
		}
		// A machine joining this machine's user presents a custody record the user's passkey
		// signed for its key, and reaches no route but the one that adds it (D-398).
		if expect == "" && trust.self != "" && IsP256ID(trust.self) {
			if cust, err := certJoining(cert); err == nil && cust != nil {
				if err := cust.VerifyFor(trust.self, got); err != nil {
					return fmt.Errorf("%s presents a custody record that is not its user's passkey's word on its key: %w", PeerName(got), err)
				}
				return nil
			}
			// A task that presents its user's token reaches the route that certifies it and no
			// other (D-399, a task with nobody there to approve it is certified by one of the
			// user's machines on a token the passkey granted).
			if g, err := certToken(cert); err == nil && g != nil {
				if err := g.Grant.VerifyFor(trust.self); err != nil {
					return fmt.Errorf("%s presents a token the user's passkey did not grant: %w", PeerName(got), err)
				}
				if _, err := g.Vouch.verifyUnder(g.Grant, got); err != nil {
					return fmt.Errorf("%s presents a token that does not vouch for its key: %w", PeerName(got), err)
				}
				return nil
			}
		}
		// A machine that presents no chain speaks for no passkey user, and carries no stamp, so it
		// is refused whatever this machine has recorded of its key (D-370, a passkey user counts
		// only with a stamp from cogmer's stamp service).
		return fmt.Errorf("%s presents no chain to a user, so it speaks for no passkey user", PeerName(got))
	}
}

// pinChain is the pin for a certificate that carries a chain. The chain must end at
// the key in the certificate, the user it names must be a passkey's and be known here or
// be this machine's own, the machine must be neither removed nor suspended, and a named
// peer must be the user or the key itself. A machine of an identity made from a recovery
// phrase is refused whichever way it would otherwise be known (D-372, a state directory from a release
// before passkey identities is never run by the general release).
func pinChain(trust pinTrust, expect, got string, c Chain) error {
	user := c.UserID()
	if _, err := c.Verify(user, got); err != nil {
		return fmt.Errorf("%s presents a chain that does not verify: %w", PeerName(got), err)
	}
	if err := refuseColleagueWithoutPasskey(user); err != nil {
		return fmt.Errorf("%s may not connect: %w", PeerName(got), err)
	}
	if expect != "" && user != expect && got != expect {
		return fmt.Errorf("expected %s and reached a machine of %s: the address answers for a different user",
			PeerName(expect), PeerName(user))
	}
	// RECORDED, not verified, and the difference is the whole ceremony. Verification is how
	// a recorded peer becomes a verified one, and it happens over this connection, so
	// requiring verification here would make it permanently unreachable and nobody could
	// ever be verified at all. Tightening this to IsVerified looks like hardening and is a
	// deadlock. What keeps an unverified peer harmless is D-054: its events are refused at
	// the layer above, and no transcript crosses.
	known := (trust.self != "" && user == trust.self) || (trust.knows != nil && (trust.knows(user) || trust.knows(got)))
	if !known {
		return fmt.Errorf("%s speaks for %s, who is not a peer this machine knows", PeerName(got), PeerName(user))
	}
	if trust.live == nil {
		return errors.New("nothing here can check a chain")
	}
	if err := trust.live(user, got, c); err != nil {
		return fmt.Errorf("%s may not connect: %w", PeerName(got), err)
	}
	return nil
}

// pinTrust is what this daemon pins against: its known peers, its own user, and its
// records of each user.
func (d *Daemon) pinTrust() pinTrust {
	self := ""
	if d.id.HasUser() {
		self = d.id.User
	}
	t := pinTrust{
		knows: d.members.Knows,
		self:  self,
		live: func(user, signer string, c Chain) error {
			// A task of this machine's own user connects after its certificate has run out, so
			// that this machine can renew it; every route but the lists' checks it again (D-387, the user's machines renew a cloud task's certificate).
			_, err := d.members.checkLiveChainFor(user, signer, c, time.Now(), self != "" && user == self)
			return err
		},
	}
	return t
}

// peerTLS caches the certificate, which is derived from the machine's key and, once
// the machine speaks for a user, from its chain. The chain changes when the user
// identity is made or the machine is renamed, so the certificate is made again then
// (reset), and every handshake reads the current one.
type peerTLS struct {
	mu   sync.Mutex
	have bool
	cert tls.Certificate
	err  error
}

func (p *peerTLS) certificate(id *Identity) (tls.Certificate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.have {
		p.cert, p.err = peerCert(id)
		p.have = true
	}
	return p.cert, p.err
}

// reset drops the cached certificate, so that the next handshake presents one made
// from the identity as it now is.
func (p *peerTLS) reset() {
	p.mu.Lock()
	p.have = false
	p.mu.Unlock()
}

// peerALPN is the ALPN protocol every peer connection offers in its TLS handshake, direct or
// relayed, so that the proxy in front of hosted machines, which reads the handshake's first
// message without ending TLS, passes a connection that offers it through to the machine and
// ends TLS itself for any other, which is a browser loading the user's page at the same name
// (D-338, a dialer reaches a machine through the relay by its key, and first at a public name
// when it knows one; D-346, a hosted user's page is at <id> under its operator's domain, a
// name that tells nothing of the user, under one wildcard
// certificate).
const peerALPN = "cogmer-peer/1"

// peerListener wraps a peer listener in TLS with conf, as tls.NewListener does, and hands
// net/http each connection as a type that is not a *tls.Conn. net/http serves HTTP/1.1 on a
// *tls.Conn only when the handshake negotiated no protocol or HTTP/1, and closes one that
// negotiated a protocol it has no handler for, such as peerALPN. On any other connection that
// can report its TLS state, it still performs the handshake and gives each request its TLS
// state, which is how a handler reads the peer's certificate.
func peerListener(l net.Listener, conf *tls.Config) net.Listener {
	return peerTLSListener{tls.NewListener(l, conf)}
}

type peerTLSListener struct{ net.Listener }

func (l peerTLSListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*tls.Conn); ok {
		return peerTLSConn{tc}, nil
	}
	return c, nil
}

// peerTLSConn is a peer's TLS connection as net/http receives it.
type peerTLSConn struct{ *tls.Conn }

// serverConfig is what the peer listeners present.
//
// The server lists only peerALPN, so Go refuses a handshake that offers other protocols and
// not this one, and the server refuses one that offers none, since every daemon of this release
// offers it on every peer connection and no daemon of an earlier release reaches this one (D-338,
// a dialer reaches a machine through the relay by its key, and first at a public name when it
// knows one).
//
// A client certificate is REQUIRED, not requested: an anonymous peer has nothing to
// pin and no business here, and refusing at the handshake is cheaper and clearer
// than refusing after a body has been read.
//
// The certificate and the trust are read at each handshake rather than once, since
// the listener outlives the moment the user identity is made in the page (D-230, a
// user identity is made in the daemon's page the first time the user needs one).
func (d *Daemon) serverConfig() (*tls.Config, error) {
	if _, err := d.tls.certificate(d.id); err != nil {
		return nil, err
	}
	return &tls.Config{
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			c, err := d.tls.certificate(d.id)
			return &c, err
		},
		MinVersion: tls.VersionTLS13,
		NextProtos: []string{peerALPN},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if !slices.Contains(hello.SupportedProtos, peerALPN) {
				return nil, errors.New("the handshake offers no " + peerALPN + ", which every peer connection offers")
			}
			return nil, nil
		},
		ClientAuth: tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(raw [][]byte, chains [][]*x509.Certificate) error {
			return pinnedVerifier(d.pinTrust(), "")(raw, chains)
		},
	}, nil
}

// clientConfig is what this daemon presents when dialling a peer.
//
// InsecureSkipVerify disables the checks that assume a certificate authority —
// chain, hostname, dates — none of which exist here. It does not disable
// VerifyPeerCertificate, which is the check that matters and is stricter than what
// it replaces: the key must be one this machine knows.
func (d *Daemon) clientConfig(expect string) (*tls.Config, error) {
	cert, err := d.tls.certificate(d.id)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates:          []tls.Certificate{cert},
		MinVersion:            tls.VersionTLS13,
		InsecureSkipVerify:    true,
		VerifyPeerCertificate: pinnedVerifier(d.pinTrust(), expect),
	}, nil
}

// identityClientConfig is clientConfig for fetching a user's records, which also reaches a
// machine whose shared-key certificate this machine cannot yet follow back to the user's passkey:
// what it answers are records that prove themselves, and the certificates before its own are what
// this machine asks it for (D-310, a shared key's version is the length of the chain of
// certificates that leads to it; D-221, an event whose identity version the receiver lacks is
// withheld from the assistant until fetched).
func (d *Daemon) identityClientConfig() (*tls.Config, error) {
	conf, err := d.clientConfig("")
	if err != nil {
		return nil, err
	}
	trust := d.pinTrust()
	live := trust.live
	trust.live = func(user, signer string, c Chain) error {
		var lacks *lacksLinksError
		if err := live(user, signer, c); err != nil && !errors.As(err, &lacks) {
			return err
		}
		return nil
	}
	conf.VerifyPeerCertificate = pinnedVerifier(trust, "")
	return conf, nil
}

// joiningClientConfig is the client configuration of a machine with no user that joins one: it
// presents cust in its certificate and pins the key of the user's machine it dials (D-398).
func (d *Daemon) joiningClientConfig(machine string, cust MachineCustody) (*tls.Config, error) {
	cert, err := peerCertWith(d.id, &cust)
	if err != nil {
		return nil, err
	}
	trust := pinTrust{self: cust.User, live: func(user, signer string, c Chain) error { return nil },
		knows: func(k string) bool { return k == machine }}
	return &tls.Config{
		Certificates:          []tls.Certificate{cert},
		MinVersion:            tls.VersionTLS13,
		InsecureSkipVerify:    true,
		VerifyPeerCertificate: pinnedVerifier(trust, machine),
	}, nil
}
