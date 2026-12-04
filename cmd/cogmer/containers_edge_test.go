//go:build docker

package main

// --- the relays and the edge the containers reach ---
//
// A daemon in a container reaches its relay as a released daemon does: at
// wss://relay.<its user's domain>, on port 443, over TLS it verifies against the system's
// roots. It reaches its domain's documents and stamp route at https://id.<domain> and a hosted
// machine's wake host at https://wake.<domain> the same way. Each cluster runs a relay and those
// two names for each domain its users are on, in the test process, and one container that stands
// where every domain's edge proxy stands, at port 443. Every machine resolves each of those names,
// and each hosted machine's public name, to that container with --add-host, and trusts a
// certificate authority made for this run through Go's SSL_CERT_FILE, so the daemon reads nothing
// it would not read in a release.

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// otherDomain is a second domain the root certifies, for a colleague whose identity belongs to
// another operator than the first user's.
const otherDomain = "other.test"

// containerDomains are the domains whose relays every cluster runs, cogmer's among them, where a
// machine whose identity was made from a recovery phrase registers (D-372, an identity made from a
// recovery phrase runs only in the move release, which moves it to a passkey identity).
var containerDomains = []string{testDomain, otherDomain, "acme.test", defaultDomain}

// hostedLabel is the label of the public name hostBox certifies for a hosted machine, under its
// operator's domain.
const hostedLabel = "k3x9q"

// caInContainer is where each container finds the certificate authority made for this run.
const caInContainer = "/etc/cogmer-test-ca.pem"

var (
	testCAOnce sync.Once
	testCA     struct {
		cert *x509.Certificate
		key  *ecdsa.PrivateKey
		pool *x509.CertPool
		file string
		err  error
	}
)

// containerCA makes, once for the run, a certificate authority that every container trusts and
// nothing outside this run does, and writes its certificate to a file the containers mount.
func containerCA(t *testing.T) {
	t.Helper()
	testCAOnce.Do(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			testCA.err = err
			return
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cogmer container test CA " + runTag},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			testCA.err = err
			return
		}
		cert, _ := x509.ParseCertificate(der)
		dir, err := os.MkdirTemp("", "cogmer-test-ca-")
		if err != nil {
			testCA.err = err
			return
		}
		file := filepath.Join(dir, "ca.pem")
		if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
			testCA.err = err
			return
		}
		testCA.cert, testCA.key, testCA.file = cert, key, file
		testCA.pool = x509.NewCertPool()
		testCA.pool.AddCert(cert)
	})
	if testCA.err != nil {
		t.Fatalf("making the test certificate authority: %v", testCA.err)
	}
}

// removeContainerCA removes the authority's file at the end of the run.
func removeContainerCA() {
	if testCA.file != "" {
		_ = os.RemoveAll(filepath.Dir(testCA.file))
	}
}

// serverCert is a certificate from the test authority for the names and addresses given.
func serverCert(t *testing.T, names []string, ips []net.IP) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: names[0]},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: names, IPAddresses: ips, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, testCA.cert, &key.PublicKey, testCA.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// caClient is a client of the test process that trusts the test authority.
func caClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: testCA.pool},
		// HTTP/1.1 only, since a WebSocket opens with an HTTP/1.1 upgrade.
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
	}}
}

// clusterRelay is the relay of one domain, served in the test process.
type clusterRelay struct {
	domain string
	// base is where the test process and the edge reach it, wss://<gateway>:<port>.
	base string
	mu   sync.Mutex
	// asked is the path and query of each request the relay received, in order.
	asked []string
}

func (r *clusterRelay) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.asked...)
}

// gatewayOf is the address the containers on network reach the host by.
func gatewayOf(t *testing.T, network string) string {
	t.Helper()
	out, err := exec.Command("docker", "network", "inspect", "-f", "{{range .IPAM.Config}}{{.Gateway}}{{end}}", network).Output()
	gateway := strings.TrimSpace(string(out))
	if err != nil || gateway == "" {
		t.Fatalf("the gateway of %s: %v %q", network, err, out)
	}
	return gateway
}

// startRelays runs a relay for each of containerDomains at the gateway of c's network, each
// certified by its domain's operator under the test root and forwarding a dial for another of
// the domains to that domain's relay (D-408, a daemon reaches a machine on another domain through
// its own domain's relay, which forwards to that domain's relay), and starts the edge.
func (c *cluster) startRelays() {
	t := c.t
	t.Helper()
	containerCA(t)
	gateway := gatewayOf(t, c.network)
	certs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d := strings.Trim(r.URL.Path, "/")
		for _, known := range containerDomains {
			if d == known {
				_ = json.NewEncoder(w).Encode(testDomainCert(t, d))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(certs.Close)

	cert := serverCert(t, relayNames(), []net.IP{net.ParseIP(gateway)})
	c.relays = map[string]*clusterRelay{}
	listeners := map[string]net.Listener{}
	for _, d := range containerDomains {
		l, err := net.Listen("tcp", gateway+":0")
		if err != nil {
			t.Fatalf("listening at %s for the relay of %s: %v", gateway, d, err)
		}
		listeners[d] = l
		c.relays[d] = &clusterRelay{domain: d, base: "wss://" + l.Addr().String()}
	}
	for _, d := range containerDomains {
		cfg := testRelayConfig()
		cfg.domain = d
		cfg.certURL = func(other string) string { return certs.URL + "/" + other }
		cfg.peerRelay = func(other string) string {
			if r, ok := c.relays[other]; ok {
				return "https" + strings.TrimPrefix(r.base, "wss")
			}
			return "https://127.0.0.1:1" // a domain this cluster runs no relay for
		}
		cfg.client = caClient()
		srv := newRelayServer(cfg)
		relayPub, relayPriv, _ := ed25519.GenerateKey(nil)
		now := time.Now()
		srv.ident.Store(&relayIdentity{priv: relayPriv, creds: relayCredentials{Operator: testDomainCert(t, d),
			Relay: CertifyRelay(stateKeyFrom("operator/"+d).priv, d, relayPub, now.Add(-time.Hour), now.Add(24*time.Hour))}})
		r := c.relays[d]
		handler := srv.handler()
		hs := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				r.mu.Lock()
				r.asked = append(r.asked, req.URL.RequestURI())
				r.mu.Unlock()
				handler.ServeHTTP(w, req)
			}),
			TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
		}
		go func(l net.Listener) { _ = hs.ServeTLS(l, "", "") }(listeners[d])
		t.Cleanup(func() { _ = hs.Close() })
	}
	c.startSites(gateway)
	c.startEdge()
}

// clusterSites serves id.<domain> and wake.<domain> of each of containerDomains, in the test
// process: the test root's certificate of the domain's operator at /operator.json (D-356, the
// root certifies an operator's domain and key for a period), the stamp route, which stamps with
// the test stamp key under the test root (D-370, a passkey user counts only with a stamp from
// cogmer's stamp service), and the wake host, which
// takes a ping as an operator's does (D-350, a sender wakes a hosted machine before a request that
// must reach it). Every other document is not found, as at a domain that serves none.
type clusterSites struct {
	// addr is where the edge reaches them, <gateway>:<port>.
	addr string
	mu   sync.Mutex
	// asked is the host, method and path of each request, in order.
	asked []string
}

func (s *clusterSites) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

// siteNames are the names clusterSites serves, which one certificate covers.
func siteNames() []string {
	var names []string
	for _, d := range containerDomains {
		names = append(names, "id."+d, "wake."+d)
	}
	return names
}

func (c *cluster) startSites(gateway string) {
	t := c.t
	t.Helper()
	l, err := net.Listen("tcp", gateway+":0")
	if err != nil {
		t.Fatalf("listening at %s for the domains' sites: %v", gateway, err)
	}
	s := &clusterSites{addr: l.Addr().String()}
	stamps := testStampHandler(t)
	hs := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			s.asked = append(s.asked, r.Host+" "+r.Method+" "+r.URL.Path)
			s.mu.Unlock()
			switch {
			case strings.HasPrefix(r.Host, "id.") && r.URL.Path == "/.cogmer/stamp":
				stamps.ServeHTTP(w, r)
			case strings.HasPrefix(r.Host, "id.") && r.URL.Path == "/operator.json":
				host := r.Host
				if h, _, err := net.SplitHostPort(host); err == nil {
					host = h
				}
				_ = json.NewEncoder(w).Encode(testDomainCert(t, strings.TrimPrefix(host, "id.")))
			case strings.HasPrefix(r.Host, "wake.") && r.Method == http.MethodPost:
				w.WriteHeader(http.StatusAccepted)
			default:
				http.NotFound(w, r)
			}
		}),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{serverCert(t, siteNames(), nil)}},
	}
	go func() { _ = hs.ServeTLS(l, "", "") }()
	t.Cleanup(func() { _ = hs.Close() })
	c.sites = s
}

// relayNames are the relays' names, which one certificate covers.
func relayNames() []string {
	var names []string
	for _, d := range containerDomains {
		names = append(names, "relay."+d)
	}
	return names
}

// startEdge starts the edge container and routes each relay's name to its relay.
func (c *cluster) startEdge() {
	t := c.t
	t.Helper()
	c.edge = c.id + "-edge"
	args := []string{"run", "-d", "--name", c.edge, "--label", "cogmer-harness=" + c.id,
		"--network", c.network, "--entrypoint", "/containerdriver", harnessImage(t, imageWork), "edge", "/routes"}
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("starting the edge: %v\n%s", err, out)
	}
	out, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", c.edge).Output()
	c.edgeIP = strings.TrimSpace(string(out))
	if err != nil || net.ParseIP(c.edgeIP) == nil {
		t.Fatalf("the edge's address: %v %q", err, out)
	}
	for _, d := range containerDomains {
		c.routes = append(c.routes, "relay."+d+" relay "+strings.TrimPrefix(c.relays[d].base, "wss://"))
	}
	for _, name := range siteNames() {
		c.routes = append(c.routes, name+" site "+c.sites.addr)
	}
	c.writeRoutes()
}

// writeRoutes gives the edge the routes c holds.
func (c *cluster) writeRoutes() {
	c.t.Helper()
	cmd := exec.Command("docker", "exec", "-i", c.edge, "/containerdriver", "write", "/routes")
	cmd.Stdin = strings.NewReader(strings.Join(c.routes, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		c.t.Fatalf("writing the edge's routes: %v\n%s", err, out)
	}
}

// servePublicName has the edge pass a peer connection to the public name hostBox certified for
// m, under domain, to m's peer listener, as the proxy in front of hosted machines passes one to
// the machine it names (D-338, a dialer reaches a machine through the relay by its key, and
// first at a public name when it knows one).
func (c *cluster) servePublicName(m *box, domain string) {
	c.t.Helper()
	c.routes = append(c.routes, hostedLabel+"."+domain+" peer "+m.name+":4783")
	c.writeRoutes()
}

// edgeLog is what the edge has logged, one line for each connection it routed.
func (c *cluster) edgeLog() string {
	out, _ := exec.Command("docker", "logs", c.edge).CombinedOutput()
	return string(out)
}

// hostArgs are the docker run arguments that resolve every relay's name, every site's name and
// every hosted machine's public name to the edge, and mount the test authority where
// SSL_CERT_FILE names it.
func (c *cluster) hostArgs() []string {
	var args []string
	for _, d := range containerDomains {
		args = append(args, "--add-host", "relay."+d+":"+c.edgeIP, "--add-host", hostedLabel+"."+d+":"+c.edgeIP)
	}
	for _, name := range siteNames() {
		args = append(args, "--add-host", name+":"+c.edgeIP)
	}
	return append(args, "-v", testCA.file+":"+caInContainer+":ro")
}

// relayDialURL is where the test process dials key at the relay of domain, as a page does, for
// proto.
func (c *cluster) relayDialURL(domain, key, proto string) string {
	return c.relays[domain].base + "/dial?key=" + key + "&proto=" + proto
}

// dialOptions are the options with which the test process opens a WebSocket to a relay.
func dialOptions() *websocket.DialOptions {
	return &websocket.DialOptions{HTTPClient: caClient()}
}
