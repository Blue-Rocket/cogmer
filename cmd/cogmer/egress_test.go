package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The daemon fetches its domain's documents only at id.<domain>, and reaches its relay at
// relay.<domain>, so that *.<domain> is the one entry an owner allows (D-401, a daemon reaches its
// user's domain only at names under it).
func TestTheDaemonFetchesItsDomainsDocumentsAtANameUnderIt(t *testing.T) {
	for _, v := range []string{"COGMER_CHAINS_URL", "COGMER_DOMAIN_CERT_URL", "COGMER_REVOCATIONS_URL", "COGMER_REVOCATIONS", "COGMER_STAMP_URL", "COGMER_RELEASE_DOC_URL", "COGMER_RELEASE_CHECK", "COGMER_RELAY_URL"} {
		t.Setenv(v, "")
	}
	const domain = "service.test"
	for _, u := range []string{chainsURL(domain) + "/chains/x", domainCertURL(domain), revocationsURL(domain), stampURL(domain), releaseDocURL(domain), relayBaseURL(domain)} {
		parsed, err := url.Parse(u)
		if err != nil || !strings.HasSuffix(parsed.Hostname(), "."+domain) {
			t.Errorf("the daemon reaches %s, which is not a name under %s", u, domain)
		}
	}
}

// A proxy that refuses a host with 403, as a sandbox's egress proxy refuses a host outside the
// allowed domains, is remembered, and the daemon's message names *.<domain> for a host of the
// user's domain and tells a Pro or Max user where to add it, and names a host outside the domain
// without asking for it to be allowed, since a colleague on another domain is reached through the
// user's own relay (D-408).
func TestARefusedHostGivesAMessageNamingTheOneEntry(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		http.NotFound(w, r)
	}))
	defer proxy.Close()
	pu, _ := url.Parse(proxy.URL)
	tr := egressTransport()
	tr.Proxy = http.ProxyURL(pu)
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	refusedHosts.mu.Lock()
	refusedHosts.at = map[string]time.Time{}
	refusedHosts.mu.Unlock()
	t.Cleanup(func() {
		refusedHosts.mu.Lock()
		refusedHosts.at = map[string]time.Time{}
		refusedHosts.mu.Unlock()
	})
	for _, u := range []string{"https://id.service.test/chains/x", "https://relay.other.test/serve"} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, u, nil)
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			t.Fatalf("the proxy let %s through", u)
		}
	}
	got := refusedHosts.list()
	if strings.Join(got, " ") != "id.service.test relay.other.test" {
		t.Fatalf("the refused hosts are %v", got)
	}
	cowork := egressMessage("service.test", got, "remote_cowork")
	for _, want := range []string{"Please add *.service.test to", "an owner of your organization", "Pro or Max", "your account's allowed domains in Cowork's network settings", "refuse relay.other.test, outside service.test"} {
		if !strings.Contains(cowork, want) {
			t.Errorf("the Cowork message lacks %q:\n%s", want, cowork)
		}
	}
	if strings.Contains(cowork, "add relay.other.test") || strings.Contains(cowork, "and relay.other.test") || strings.Contains(cowork, " service.test ") {
		t.Errorf("the Cowork message names more than the one entry for the user's domain:\n%s", cowork)
	}
	if web := egressMessage("service.test", got, "remote"); !strings.Contains(web, "cloud environment's network settings") || strings.Contains(web, "Cowork") {
		t.Errorf("the message in a Claude Code cloud session is:\n%s", web)
	}

	// A host the proxy lets through again is no longer named, and a refused host outside the
	// domain alone asks for nothing to be allowed.
	refusedHosts.note("id.service.test:443", http.StatusOK)
	if got := refusedHosts.list(); len(got) != 1 || got[0] != "relay.other.test" {
		t.Errorf("after the proxy let id.service.test through, the refused hosts are %v", got)
	}
	if m := egressMessage("service.test", refusedHosts.list(), "remote_cowork"); strings.Contains(m, "Please add") || !strings.Contains(m, "relay.other.test") {
		t.Errorf("with only a host outside the domain refused, the message is:\n%s", m)
	}
}
