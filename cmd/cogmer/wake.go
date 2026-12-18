package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"
)

// A hosted machine may be stopped while nothing needs it, and is started again by an
// empty POST naming its public name at the wake host, which a sender makes before a
// request that has to reach it. A poll makes none, so a colleague's polls never keep a
// machine running (D-350, a sender wakes a hosted machine before a request that must
// reach it, and never before a poll). The public name is the one its operator's
// certificate of the machine names (D-357, a hosted machine is marked by a certificate
// from its operator's key, carried in its chain with the operator's certificate).

// wakeURL is where the machine at publicName is woken: the wake host under its operator's
// domain, with the public name as the path. The domain is one cogmer's root certified for
// the operator (D-356, the root certifies an operator's domain and key for a period), so a
// ping goes to no host the root has not named.
func wakeURL(domain, publicName string) string {
	return "https://" + wakeHostOf(domain) + "/" + publicName
}

// wakeHostOf is the wake host of the operator whose domain is domain, `wake.` and the domain,
// which the identity page names to the user as well.
func wakeHostOf(domain string) string { return "wake." + domain }

const (
	// wakePingTimeout bounds the ping itself, which the wake host answers once it has
	// asked for the machine to start, without waiting for the start.
	wakePingTimeout = 10 * time.Second
	// wakeStartTimeout is how long a request sent after a ping waits for its answer,
	// which includes the machine's start.
	wakeStartTimeout = 60 * time.Second
)

// wakeOn is whether this machine pings at all. Only a development or test build whose
// environment sets COGMER_TEST_NO_WAKE sends no ping, for a test of several machines that runs
// no wake host; a release build always pings (D-350, a sender wakes a hosted machine before a
// request that must reach it).
func wakeOn() bool { return wakeOnIf(isDevelopmentBuild()) }

func wakeOnIf(development bool) bool {
	return !development || os.Getenv("COGMER_TEST_NO_WAKE") == ""
}

// wakeRetryEvery is how soon a request to a woken machine that could not be reached is
// sent again, while the machine starts. A test shortens it.
var wakeRetryEvery = 2 * time.Second

// whileStarting sends a request to a woken machine again while the machine cannot be
// reached, until wakeStartTimeout passes: a machine that is starting has not yet
// registered with the relay, which refuses a dial to it at once (D-337, the relay
// refuses a dial to a key no machine has registered at once). A request to a machine
// that was not woken is sent once.
func whileStarting(woken bool, send func() error) error {
	err := send()
	if !woken {
		return err
	}
	for deadline := time.Now().Add(wakeStartTimeout); err != nil && isReachErr(err) && time.Now().Before(deadline); {
		time.Sleep(wakeRetryEvery)
		err = send()
	}
	return err
}

// wakeClient sends the ping through the system's proxy, as a cloud session's sandbox
// requires, and never through a peer's pinned TLS, since the wake host is not a peer.
var wakeClient = egressClient(wakePingTimeout)

// wakeLog says once for each public name that a ping failed, until one succeeds.
var wakeLog struct {
	mu     sync.Mutex
	failed map[string]bool
}

// hostedAt is what the certificates its operator gave it say of the machine recorded at
// addr (D-357, a hosted machine is marked by a certificate from its operator's key,
// carried in its chain with the operator's certificate), and false when this machine
// holds no such certificates for it, or holds ones it would refuse now.
func (d *Daemon) hostedAt(addr string) (HostedLink, bool) {
	key := d.members.MachineAt(addr)
	if key == "" {
		return HostedLink{}, false
	}
	return d.hostedMachine(key)
}

// hostedMachine is hostedAt for a machine key.
func (d *Daemon) hostedMachine(key string) (HostedLink, bool) {
	user := d.members.machineUser(key)
	if user == "" {
		return HostedLink{}, false
	}
	return d.members.hostedLinkOf(user, key, time.Now())
}

// hostedNameAt is the public name of the machine recorded at addr, or "" when it is not
// hosted.
func (d *Daemon) hostedNameAt(addr string) string {
	link, _ := d.hostedAt(addr)
	return link.PublicName
}

// directNameOf is the host and port at which the machine whose relay key is key is
// dialed before the relay: its public name on port 443, where the proxy in front of
// hosted machines listens, or "" for a machine that is not hosted (D-338, a dialer
// reaches a machine through the relay by its key, and first at a public name when it
// knows one). The relay dialer asks it before each dial.
func (d *Daemon) directNameOf(key string) string {
	link, ok := d.hostedMachine(keyPrefix + key)
	if !ok {
		return ""
	}
	return net.JoinHostPort(link.PublicName, "443")
}

// wakeFor pings the wake host for the machine at addr when its certificate names a
// public name, and gives the timeout for the request that follows: usual for a machine
// that is not hosted, and at least wakeStartTimeout for one that was pinged.
func (d *Daemon) wakeFor(addr string, usual time.Duration) time.Duration {
	if !wakeOn() {
		return usual
	}
	link, ok := d.hostedAt(addr)
	if !ok {
		return usual
	}
	d.sendWakeFor(link)
	if usual < wakeStartTimeout {
		return wakeStartTimeout
	}
	return usual
}

// sendWakeFor wakes the machine link names: at its operator's wake host when the operator's
// domain is this machine's user's, and otherwise through this machine's relay, which forwards the
// request to the relay of the operator's domain, which posts to its wake host, so that the daemon
// contacts no host outside its own domain (D-408, a daemon reaches a machine on another domain
// through its own domain's relay, which forwards to that domain's relay).
func (d *Daemon) sendWakeFor(link HostedLink) {
	own := d.domain()
	if link.Domain == own {
		sendWake(link.Domain, link.PublicName)
		return
	}
	sendWakeThroughRelay(relayBaseURL(own), link.Domain, link.PublicName)
}

// sendWakeThroughRelay asks the relay at base to pass a wake request for name on to the relay of
// domain.
func sendWakeThroughRelay(base, domain, name string) {
	if checkPublicName(name) != nil || checkPublicName(domain) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), wakePingTimeout)
	defer cancel()
	q := url.Values{"via": {domain}, "name": {name}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, httpOf(base)+"/wake?"+q.Encode(), nil)
	if err != nil {
		return
	}
	noteWake(name, postWake(relayHTTPClient, req))
}

// postWake sends a wake request and reads its answer.
func postWake(client *http.Client, req *http.Request) error {
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return &wakeStatusError{resp.Status}
	}
	return nil
}

// sendWake posts nothing to the wake host at the path of the public name. A failure is logged and
// the request that follows is sent all the same, since a machine that is running
// answers it without a ping.
func sendWake(domain, name string) {
	if checkPublicName(name) != nil || checkPublicName(domain) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), wakePingTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wakeURL(domain, name), nil)
	if err != nil {
		return
	}
	noteWake(name, postWake(wakeClient, req))
}

// noteWake logs a failed wake request once for each public name, until one succeeds.
func noteWake(name string, err error) {
	wakeLog.mu.Lock()
	defer wakeLog.mu.Unlock()
	if wakeLog.failed == nil {
		wakeLog.failed = map[string]bool{}
	}
	if err != nil {
		if !wakeLog.failed[name] {
			log.Printf("wake: could not wake %s, and sends the request anyway: %v", name, err)
		}
		wakeLog.failed[name] = true
		return
	}
	delete(wakeLog.failed, name)
}

type wakeStatusError struct{ status string }

func (e *wakeStatusError) Error() string { return "the wake host answered " + e.status }

// machineUser is the user recorded for a machine key, or "" when none is.
func (m *Membership) machineUser(key string) string {
	var user sql.NullString
	if err := m.db.QueryRow(`SELECT user FROM machines WHERE machine_key = ?`, key).Scan(&user); err != nil {
		return ""
	}
	return user.String
}

// hostedLinkOf is what the newest certificates this machine holds from an operator say
// of user's machine key, when they verify, the machine is current and not removed, and
// this machine would not refuse it now for an ended operator certificate or a revoked
// operator key.
func (m *Membership) hostedLinkOf(user, key string, now time.Time) (HostedLink, bool) {
	var all []Hosting
	for _, h := range m.HostingOf(user) {
		if h.Machine.Machine == key {
			all = append(all, h)
		}
	}
	if len(all) == 0 {
		return HostedLink{}, false
	}
	if ms, ok := m.UserState(user, nil).Machines[key]; !ok || ms.Removed {
		return HostedLink{}, false
	}
	var best HostedLink
	found := false
	for _, h := range all {
		link, err := h.Verify(user, key)
		if err != nil || link.LiveAt(now) != nil || m.checkOperator(&link) != nil {
			continue
		}
		if !found || link.NotAfter.After(best.NotAfter) {
			best, found = link, true
		}
	}
	return best, found
}

// isReachErr distinguishes "that address is not answering" from a refusal, so a
// candidate list containing dead addresses does not abort the attempt.
func isReachErr(err error) bool {
	var ue *url.Error
	return errors.As(err, &ue)
}
