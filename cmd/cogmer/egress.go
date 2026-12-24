package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// A sandbox that a host runs, a Cowork task's or a Claude Code cloud session's, reaches the
// internet only through an egress proxy that refuses with 403 every host outside the domains the
// user's account or organization allows (the sandbox-outbound-network report of
// Blue-Rocket/agent-plugin-probes at 52c09e6). The daemon reaches its user's domain only at names
// under it, `id.<domain>` for the domain's documents and `relay.<domain>` for the relay, so that
// `*.<domain>` is the one entry an owner allows (D-401, a daemon reaches its user's domain only at
// names under it). When the proxy refuses one of them, the daemon remembers it, and
// /cogmer:self-status and the task's page give the user a message to send whoever sets the
// allowed domains.

// idHost is the name under a domain that serves the documents a daemon fetches: the copy of
// chains, the root's certificate of the domain's operator, the revocation list, the stamp route
// and the release document.
func idHost(domain string) string { return "id." + domain }

// idBase is https://id.<domain>.
func idBase(domain string) string { return "https://" + idHost(domain) }

// refusedHosts are the hosts an egress proxy refused, each with when it last did.
var refusedHosts = &hostRefusals{at: map[string]time.Time{}}

type hostRefusals struct {
	mu sync.Mutex
	at map[string]time.Time
}

// note records what the proxy answered a CONNECT to host: a 403 is a refusal, and a 200 ends
// one.
func (h *hostRefusals) note(host string, status int) {
	host = strings.ToLower(hostOnly(host))
	if host == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch status {
	case http.StatusForbidden:
		h.at[host] = time.Now()
	case http.StatusOK:
		delete(h.at, host)
	}
}

// list is the refused hosts, sorted.
func (h *hostRefusals) list() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.at))
	for host := range h.at {
		out = append(out, host)
	}
	sort.Strings(out)
	return out
}

func hostOnly(hostport string) string {
	if i := strings.LastIndex(hostport, ":"); i > 0 && !strings.Contains(hostport[i:], "]") {
		return hostport[:i]
	}
	return hostport
}

// noteProxyConnect is a Transport's OnProxyConnectResponse, which records a refusal before the
// transport turns the proxy's answer into an error that names no host.
func noteProxyConnect(_ context.Context, _ *url.URL, req *http.Request, resp *http.Response) error {
	if req == nil || resp == nil {
		return nil
	}
	// A CONNECT names its target as the request's host, and as its URL's opaque part.
	host := req.Host
	if host == "" && req.URL != nil {
		host = firstNonEmpty(req.URL.Host, req.URL.Opaque)
	}
	refusedHosts.note(host, resp.StatusCode)
	return nil
}

// egressTransport is a transport through the proxy the environment names, which records the
// hosts the proxy refuses.
func egressTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.OnProxyConnectResponse = noteProxyConnect
	return t
}

// egressClient is a client of egressTransport that gives up after timeout.
func egressClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: egressTransport()}
}

// egressState is what /egress answers: the hosts a proxy refused, and the message for whoever
// sets the allowed domains, or nothing when no host was refused.
type egressState struct {
	Refused []string `json:"refused,omitempty"`
	Message string   `json:"message,omitempty"`
}

func (d *Daemon) egressState() egressState {
	refused := refusedHosts.list()
	if len(refused) == 0 {
		return egressState{}
	}
	return egressState{Refused: refused, Message: egressMessage(d.domain(), refused, os.Getenv("CLAUDE_CODE_ENTRYPOINT"))}
}

func (d *Daemon) handleEgress(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.egressState())
}

// underDomain splits refused into the hosts under the user's domain and the others. A daemon
// reaches a colleague on another domain through its own domain's relay (D-408, a daemon reaches a
// machine on another domain through its own domain's relay, which forwards to that domain's
// relay), so a host outside the domain is refused only for a relay a colleague runs themselves or the
// relay of a domain cogmer's root no longer certifies, which no entry the message suggests covers.
func underDomain(domain string, refused []string) (own, other []string) {
	for _, h := range refused {
		if strings.HasSuffix(h, "."+domain) {
			own = append(own, h)
		} else {
			other = append(other, h)
		}
	}
	return own, other
}

// egressMessage says which hosts the sandbox's network settings refused. For a host under the
// user's domain it gives a message the user sends whoever sets the allowed domains, naming
// *.<domain>, the one entry that covers every host of the domain, and it names any other host
// refused without asking for it to be allowed. entrypoint is CLAUDE_CODE_ENTRYPOINT, which is
// remote_cowork in a Cowork task.
func egressMessage(domain string, refused []string, entrypoint string) string {
	own, other := underDomain(domain, refused)
	var b strings.Builder
	if len(other) > 0 {
		fmt.Fprintf(&b, "This sandbox's network settings refuse %s, outside %s. cogmer reaches colleagues on other domains through the relay of %s, so a host outside it is a relay a colleague runs themselves, or that of a service cogmer no longer certifies, which this session cannot reach.\n", strings.Join(other, ", "), domain, domain)
	}
	if len(own) == 0 {
		return b.String()
	}
	entry := "*." + domain
	fmt.Fprintf(&b, "This sandbox's network settings refuse %s, which cogmer needs, so this session cannot share with any colleague until %s is allowed.\n", strings.Join(own, ", "), entry)
	if entrypoint != "" && entrypoint != "remote_cowork" {
		fmt.Fprintf(&b, "Add %s to the allowed domains of this cloud environment's network settings, or send this to\n", entry)
		fmt.Fprintf(&b, "whoever manages them:\n\n")
		fmt.Fprintf(&b, "  Please add %s to the allowed domains of our Claude Code cloud environment, so that cogmer can reach its relay and its users' public records. An entry that starts with *. covers every name under it.\n\n", entry)
		fmt.Fprintf(&b, "A session started after the change can reach %s.\n", entry)
		return b.String()
	}
	fmt.Fprintf(&b, "On a Team or Enterprise plan, send this to an owner of your organization:\n\n")
	fmt.Fprintf(&b, "  Please add %s to the allowed domains of Cowork's network settings for our organization, so that cogmer can reach its relay and its users' public records. An entry that starts with *. covers every name under it.\n\n", entry)
	fmt.Fprintf(&b, "On a Pro or Max plan, add %s yourself to your account's allowed domains in Cowork's network settings.\n", entry)
	fmt.Fprintf(&b, "A session started after the change can reach %s.\n", entry)
	return b.String()
}

// writeEgressNotice asks this sandbox's daemon which hosts the proxy refused, and gives the
// message when it refused any.
func writeEgressNotice(w io.Writer) {
	if !inCloudContainer() {
		return
	}
	var st egressState
	if err := postLocalWithin("/egress", struct{}{}, &st, 2*time.Second); err != nil || st.Message == "" {
		return
	}
	fmt.Fprintf(w, "\n%s", st.Message)
}
