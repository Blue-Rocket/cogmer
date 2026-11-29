package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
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

// wakeBaseDefault is where a hosted machine is woken: its public name, a host name,
// follows it.
const wakeBaseDefault = "https://wake.cogmer.ai/"

// wakeBase is wakeBaseDefault, or the address COGMER_WAKE_URL names, which a test sets.
func wakeBase() string {
	if v := strings.TrimSpace(os.Getenv("COGMER_WAKE_URL")); v != "" {
		return strings.TrimRight(v, "/") + "/"
	}
	return wakeBaseDefault
}

const (
	// wakePingTimeout bounds the ping itself, which the wake host answers once it has
	// asked for the machine to start, without waiting for the start.
	wakePingTimeout = 10 * time.Second
	// wakeStartTimeout is how long a request sent after a ping waits for its answer,
	// which includes the machine's start.
	wakeStartTimeout = 60 * time.Second
)

// wakeOn is whether this machine pings at all, which COGMER_WAKE=off stops. A hosted
// machine is then reached only while something else keeps it running.
func wakeOn() bool { return !strings.EqualFold(strings.TrimSpace(os.Getenv("COGMER_WAKE")), "off") }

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
var wakeClient = &http.Client{Timeout: wakePingTimeout}

// wakeLog says once for each public name that a ping failed, until one succeeds.
var wakeLog struct {
	mu     sync.Mutex
	failed map[string]bool
}

// hostedNameAt is the public name of the machine recorded at addr, as the certificate
// its operator gave it names it (D-357, a hosted machine is marked by a certificate from
// its operator's key, carried in its chain with the operator's certificate), or "" when
// this machine holds no such certificate for it, or holds one it would refuse now.
func (d *Daemon) hostedNameAt(addr string) string {
	key := d.members.MachineAt(addr)
	if key == "" {
		return ""
	}
	user := d.members.machineUser(key)
	if user == "" {
		return ""
	}
	link, ok := d.members.hostedLinkOf(user, key, time.Now())
	if !ok {
		return ""
	}
	return link.PublicName
}

// wakeFor pings the wake host for the machine at addr when its certificate names a
// public name, and gives the timeout for the request that follows: usual for a machine
// that is not hosted, and at least wakeStartTimeout for one that was pinged.
func (d *Daemon) wakeFor(addr string, usual time.Duration) time.Duration {
	if !wakeOn() {
		return usual
	}
	name := d.hostedNameAt(addr)
	if name == "" {
		return usual
	}
	sendWake(name)
	if usual < wakeStartTimeout {
		return wakeStartTimeout
	}
	return usual
}

// sendWake posts nothing to the wake host at the path of the public name. A failure is logged and
// the request that follows is sent all the same, since a machine that is running
// answers it without a ping.
func sendWake(name string) {
	if checkPublicName(name) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), wakePingTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wakeBase()+name, nil)
	if err != nil {
		return
	}
	resp, err := wakeClient.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			err = &wakeStatusError{resp.Status}
		}
	}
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
	rows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordHosting)
	if err != nil {
		return HostedLink{}, false
	}
	var all []Hosting
	for rows.Next() {
		var body string
		var h Hosting
		if rows.Scan(&body) == nil && json.Unmarshal([]byte(body), &h) == nil && h.Machine.Machine == key {
			all = append(all, h)
		}
	}
	rows.Close()
	if len(all) == 0 {
		return HostedLink{}, false
	}
	if ms, ok := m.UserState(user, nil).Machines[key]; !ok || !ms.Current || ms.Removed || ms.Disowned {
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
