//go:build chrome

package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// accountStandIn is the account service's add as the hosting service serves it at
// https://account.<domain>/, reduced to what the pages see (D-439, a user with an identity gets a
// hosted machine through the account service, which hands the machine's page the custody record
// their passkey signed): #add sends the browser to the signing page in join mode with the new
// machine's custody template, and the signing page's return is posted to /api/add/finish, which
// checks the record and answers with the machine's page, the claim and the record.
const accountStandIn = `<!doctype html><meta charset="utf-8"><title>account</title><p id="say">account</p><script>
const p = new URLSearchParams(location.hash.slice(1));
if (location.hash === '#add') {
  fetch('/api/add/begin', {method: 'POST'}).then(r => r.json()).then(b => {
    const t = btoa(JSON.stringify(b.template)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
    location.assign(b.sign + '#' + new URLSearchParams({mode: 'join', template: t, return: location.origin + '/#added'}));
  });
} else if (p.get('mode') === 'joined') {
  fetch('/api/add/finish', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(Object.fromEntries(p))})
    .then(r => r.json()).then(b => { if (b.page) location.assign(b.page); else document.getElementById('say').textContent = b.error; });
}
</script>`

// A user whose identity is on a computer of their own presses "Get a hosted machine", taps their
// passkey once on the signing page in Chrome, and the new hosted machine joins their identity through
// that computer's machine: the machine's page sends the record the account service handed it on the
// claim session, the computer's machine adds it, the account service is sent the claim, and the
// computer's machine lists the hosted one.
func TestChromeAddsAHostedMachineToAnIdentityWithOneTap(t *testing.T) {
	const token = "the token from the add"
	e, p := newMachine(t), newSoftPasskey(t)
	makePasskeyUser(t, e, p)
	n := newUnclaimedMachine(t, token)
	reachOnly(t, map[string]string{e.d.id.PeerID: e.addr})
	site := newChromeSite(t, n)
	finished := 0
	account := http.NewServeMux()
	account.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(accountStandIn))
	})
	account.HandleFunc("POST /api/add/begin", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"sign": signBase(testDomain) + "/sign/",
			"template": map[string]any{"scheme": custodyScheme, "machine": n.d.id.PeerID, "name": hostedMachineName(testDomain), "serial": 1, "where": CustodyHosted}})
	})
	account.HandleFunc("POST /api/add/finish", func(w http.ResponseWriter, r *http.Request) {
		var got map[string]string
		_ = json.NewDecoder(r.Body).Decode(&got)
		c := NewCustody("", n.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted)
		c.Assertion = &Assertion{AuthenticatorData: got["authenticatorData"], ClientDataJSON: got["clientDataJSON"], Signature: got["signature"]}
		if err := c.verifyPasskey(got["user"], n.d.id.PeerID); err != nil {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		finished++
		raw, _ := json.Marshal(c)
		frag := url.Values{"claim": {token}, "custody": {base64.RawURLEncoding.EncodeToString(raw)}, "user": {got["user"]}, "credential": {got["id"]}, "machines": {got["machines"]}}
		_ = json.NewEncoder(w).Encode(map[string]string{"page": "https://" + chromePageHost + "/#" + frag.Encode()})
	})
	site.serve("account."+testDomain, account)
	b := openChrome(t, site)
	b.importPasskey(p.key, "Y3JlZA", "made-on-a-computer")
	// The browser on the domain remembers the user and the computer's machine, as it does once the
	// user signed there for that machine (D-389).
	b.open(signBase(testDomain) + "/sign/")
	known, _ := json.Marshal(map[string]any{"user": p.ID(t), "credential": "Y3JlZA", "machines": []string{e.d.id.PeerID}})
	if _, err := eval[any](b, `localStorage.setItem('cogmer.known', `+jsString(string(known))+`)`); err != nil {
		t.Fatal(err)
	}

	b.open("https://account." + testDomain + "/#add")
	b.waitFor("the signing page asking for the passkey alone", `location.origin === "`+signBase(testDomain)+`" && document.body.innerText.includes("Add a hosted machine")`)
	if shown, _ := eval[string](b, `document.body.innerText`); strings.Contains(shown, "Start a new cogmer identity") {
		t.Error("the signing page offered a new identity to a user adding a hosted machine")
	}
	// The record the passkey signs is on the page with the choice, so that the press of the choice is
	// the press that signs it, with no second press before the passkey's prompt.
	b.waitFor("the record beside the choice", `document.getElementById("what").innerText.includes("Your new machine, hosted by")`)
	b.click("the passkey choice", `//button[@id="go" and starts-with(normalize-space(), "Continue with my passkey")]`)
	b.waitFor("the hosted machine's rooms", signedInShowing("No rooms yet"))

	if n.d.id.User != p.ID(t) {
		t.Fatalf("the hosted machine speaks for %q, want the user %q", n.d.id.User, p.ID(t))
	}
	if c := n.d.id.Chain.Custody; c == nil || c.Where != CustodyHosted {
		t.Errorf("the hosted machine's chain carries the custody record %+v", c)
	}
	listed := false
	for _, m := range e.d.machineViews() {
		listed = listed || m.Machine == n.d.id.PeerID
	}
	if !listed || !e.d.userHasHosted() {
		t.Errorf("the computer's machine does not list the hosted one: %+v", e.d.machineViews())
	}
	site.mu.Lock()
	claims := append([]string(nil), site.claims...)
	site.mu.Unlock()
	if finished != 1 || len(claims) != 1 || claims[0] != token {
		t.Errorf("the account service finished %d adds and was sent the claims %q", finished, claims)
	}
	b.mu.Lock()
	made, used := b.made, b.used
	b.mu.Unlock()
	if made != 0 || used != 1 {
		t.Errorf("Chrome's authenticator made %d passkeys and gave %d assertions, want none made and one tap", made, used)
	}
}
