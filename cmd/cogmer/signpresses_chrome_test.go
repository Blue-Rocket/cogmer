//go:build chrome

package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A user adding a computer to the identity a browser remembers sees, on the signing page in Chrome,
// the record of where the computer runs beside the choices, and one press of "Continue with my
// passkey" has the passkey sign it and sends the answer back to the computer's page, with no second
// press before the passkey's prompt (D-398, a machine is added with the user's passkey alone; D-426,
// the signing page asks whether the user is new to cogmer before it asks for a passkey).
func TestChromeAddsAComputerToARememberedIdentityWithOnePress(t *testing.T) {
	e, p := newMachine(t), newSoftPasskey(t)
	makePasskeyUser(t, e, p)
	_, _, base := useTestRelay(t)
	site := newCloudPageSite(t, base)
	// The new computer's own page, which the signing page sends the answer back to.
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><title>the computer's page</title>"))
	}))
	t.Cleanup(local.Close)

	b := openChrome(t, site)
	b.importPasskey(p.key, "Y3JlZA", "made-on-a-computer")
	b.open(signBase(testDomain) + "/sign/")
	known, _ := json.Marshal(map[string]any{"user": p.ID(t), "credential": "Y3JlZA", "machines": []string{e.d.id.PeerID}})
	if _, err := eval[any](b, `localStorage.setItem('cogmer.known', `+jsString(string(known))+`)`); err != nil {
		t.Fatal(err)
	}
	// A navigation that changes only the part after # loads no new page, so the browser leaves the
	// signing page first.
	b.open("about:blank")
	templates, _ := json.Marshal([]map[string]any{{"scheme": custodyScheme, "machine": "ed25519:new-computer", "name": "laptop", "serial": 1, "where": CustodyControlled}})
	b.open(signBase(testDomain) + "/sign/#" + url.Values{"mode": {"create"}, "return": {local.URL + "/identity"},
		"templates": {base64.RawURLEncoding.EncodeToString(templates)}}.Encode())
	b.waitFor("the choices with the record beside them", `document.getElementById("title").innerText === "Welcome back" && document.getElementById("what").innerText.includes("Your new machine, on a computer you control") && document.getElementById("what").innerText.includes("Name: laptop")`)
	b.click("the passkey choice", `//button[@id="go" and starts-with(normalize-space(), "Continue with my passkey")]`)
	b.waitFor("the computer's page", `location.origin === `+jsString(local.URL))

	b.mu.Lock()
	used, hands := b.used, append([]string(nil), b.hands...)
	b.mu.Unlock()
	if used != 1 || len(hands) != 1 {
		t.Fatalf("Chrome's authenticator gave %d assertions and the page sent back %d answers, want one of each", used, len(hands))
	}
	got, _ := url.ParseQuery(hands[0])
	if got.Get("mode") != "joined" || got.Get("user") != p.ID(t) || !strings.Contains(got.Get("machines"), e.d.id.PeerID) {
		t.Errorf("the page sent back %v, want the remembered user's passkey signing that the computer joins", got)
	}
}
