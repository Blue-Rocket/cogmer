//go:build chrome

package main

import (
	"encoding/json"
	"testing"
)

// A hosted user removes another of their machines on the hosted page in Chrome: the page signs in
// with the passkey, the machines card lists the machine, the user says it was wiped, the signing page
// shows the removal and the passkey signs it, and the page, sent back with the signature, gives it to
// its machine in its session, which makes the removal (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post) (D-231, a user's machines are managed from one command that opens the view).
func TestChromeHostedPageRemovesAMachine(t *testing.T) {
	h := newHostedMachine(t)
	if err := h.d.members.StoreChain(*h.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	certifiedAtThePage(h.d)
	desk := stateKeyFrom("desk/" + t.Name())
	c := signedTestCustody(t, h.passkey, NewCustody(h.d.id.User, desk.id, "desk", 1, CustodyControlled), desk.priv)
	raw, _ := json.Marshal(c)
	if _, _, err := h.d.members.PutIdentityRecord(RecordCustody, h.d.id.User, raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.d.members.countingMachines(h.d.id.User)[desk.id]; !ok {
		t.Fatal("the user's other machine does not count on the hosted machine")
	}
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")

	b.open("https://" + chromePageHost + "/")
	b.signInOnTheSigningPage()
	b.waitFor("the signed-in page's button for the machines", `(() => { const ban = document.getElementById('cogmerHostedBanner'); return !!ban && ban.hidden && !!document.getElementById('cogmerMachinesButton'); })()`)
	b.click("the machines button", `//button[@id="cogmerMachinesButton"]`)
	row := `//div[@id="cogmerMachines"]//div[@data-machine=` + jsString(desk.id) + `]`
	b.waitFor("the machines card listing the other machine", `!!document.evaluate(`+jsString(row)+`, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue`)
	// The card says who hosts each hosted machine on its line.
	b.waitFor("the machines card saying who hosts the hosted machine", `document.getElementById('cogmerMachines').innerText.includes(`+jsString("hosted by "+testDomain)+`)`)
	b.click("the other machine's Remove", row+`/button[normalize-space()="Remove"]`)
	b.click("the answer that the machine was wiped", `//div[@id="cogmerMachines"]//button[normalize-space()="No: it was wiped or destroyed"]`)
	b.waitFor("the signing page showing the removal", `location.origin === "`+signBase(testDomain)+`" && document.body.innerText.includes("Removing one of your machines")`)
	b.click("the signing page's button", `//button[@id="go" and normalize-space()="Sign with my passkey"]`)
	b.waitFor("the machines card saying the machine is removed", `(() => { const m = document.getElementById('cogmerMachines'); return !!m && m.innerText.includes("Removed.") && !m.innerText.includes("desk"); })()`)

	if !h.d.members.UserState(h.d.id.User, nil).Machines[desk.id].Removed {
		t.Fatal("the hosted machine does not hold the other machine removed")
	}
	b.mu.Lock()
	used := b.used
	b.mu.Unlock()
	if used != 2 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 2: the sign-in and the removal", used)
	}
}
