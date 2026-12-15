package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A cloud session's page removes the user's machines, with no choice of where their turns stop
// counting, and the user's default machine asks a machine it removed to erase its key when the user
// says it is in their hands (D-220, a removal is a notice, and each room's cutoff is an event the
// user's machines post; D-252, a removed machine the user holds is asked to erase its key when it
// next answers).

// cloudOfTwo is a user's laptop, which is their default, their desk, and a cloud session the
// passkey approved that has taken the user's lists from the laptop.
func cloudOfTwo(t *testing.T) (a, b, c *machine) {
	t.Helper()
	a, b = twoCloudMachines(t)
	keepAddresses(t, a, b)
	c = approvedTask(t, a, "")
	if err := c.d.members.SetMachineEndpoint(b.d.id.PeerID, a.d.id.User, b.addr); err != nil {
		t.Fatal(err)
	}
	c.use(t)
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatalf("the session did not take its user's lists: %v", err)
	}
	if def := c.d.members.defaultMachine(a.d.id.User); def != a.d.id.PeerID {
		t.Fatalf("the session finds the default %s, not the laptop, so this test shows nothing", PeerName(def))
	}
	return a, b, c
}

// A cloud session's machines page lists the user's machines with Remove alone, and its removal
// page asks whether someone other than the user could still use the machine and then makes the
// removal with no choice of cutoffs. Removing the default there first asks for the next default,
// as every removal page does (D-443, the user's first machine is their default machine until the
// user designates another).
func TestACloudSessionsPageRemovesAMachineWithNoChoiceOfCutoffs(t *testing.T) {
	a, b, c := cloudOfTwo(t)
	p := passkeyOf(a)
	user, laptop, desk := a.d.id.User, a.d.id.PeerID, b.d.id.PeerID

	propose := proposeOn(t, c, desk)
	if len(propose.Rooms) != 0 || propose.AsksNextDefault {
		t.Fatalf("the session's removal page is offered cutoffs or a next default for the desk: %+v", propose)
	}
	shown := removeOnPage(t, c, propose, desk)
	for _, want := range []string{"<b>laptop</b>", "<b>desk</b>", "default machine", "data-remove"} {
		if !strings.Contains(shown.Listed, want) {
			t.Errorf("the session's machines page does not show %q:\n%s", want, shown.Listed)
		}
	}
	for _, never := range []string{"data-default", "data-rename", "Make default", "Add a machine", "Copy install line"} {
		if strings.Contains(shown.Listed, never) {
			t.Errorf("the session's machines page shows %q:\n%s", never, shown.Listed)
		}
	}
	if !strings.Contains(shown.Shown, "Could someone other than you still use desk?") {
		t.Errorf("the session's removal page does not ask whether someone else could use the desk:\n%s", shown.Shown)
	}
	if body := shown.removal(t); body.Machine != desk || body.Answer != removeHeld || len(body.Cutoffs) != 0 {
		t.Errorf("the session's page posted the removal %+v", body)
	}

	if got := proposeOn(t, c, laptop); !got.AsksNextDefault || len(got.NextDefaults) != 1 || got.NextDefaults[0].Machine != desk {
		t.Errorf("the session's page is not asked for the next default before removing the laptop: %+v", got)
	}

	if res := removeOn(t, c, p, desk, removeWiped); res.Status != "removed" {
		t.Fatalf("the session's removal was answered %+v", res)
	}
	c.d.background.Wait()
	var notice Removal
	for _, r := range c.d.members.UserState(user, nil).Removals {
		if r.Machine == desk {
			notice = r
		}
	}
	if notice.Verify() != nil || notice.ChoseCutoffs || notice.ServedBy != "" || notice.OthersCanUse {
		t.Errorf("the session kept the notice %+v", notice)
	}
	if due, _ := c.d.members.dueErasures(time.Now()); len(due) != 0 {
		t.Errorf("a machine the user said was wiped is to be asked to erase its key: %+v", due)
	}
}

// When the user says on a cloud session's page that the machine they removed is in their hands, the
// session hands the notice and that answer to the user's default machine, which asks the removed
// machine to erase its key, waking it first when it is hosted (D-252; D-350, a sender wakes a hosted
// machine before a request that must reach it).
func TestTheDefaultAsksAMachineACloudSessionRemovedToEraseItsKeyWhenTheUserSaysItIsInTheirHands(t *testing.T) {
	a, b, c := cloudOfTwo(t)
	p := passkeyOf(a)
	holdKeys(t, b)
	exited := make(chan struct{}, 1)
	b.d.afterRetire = func() { exited <- struct{}{} }
	if res := removeOn(t, c, p, b.d.id.PeerID, removeHeld); res.Status != "removed" {
		t.Fatalf("the session's removal was answered %+v", res)
	}
	c.d.background.Wait()
	if n := c.d.askErasures(time.Now()); n != 1 {
		t.Fatalf("the session handed %d erasures to the default, want the one removed", n)
	}
	a.d.background.Wait()
	if due, _ := a.d.members.dueErasures(time.Now()); len(due) != 0 {
		t.Errorf("the default still owes the request after asking: %+v", due)
	}
	for f, held := range keysAt(b.d.homeDirectory()) {
		if held {
			t.Errorf("the removed machine still holds %s", f)
		}
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Error("the removed machine did not end after it erased its keys")
	}
	if n := c.d.askErasures(time.Now()); n != 0 {
		t.Error("the session handed the erasure over again")
	}
}

// eraseHandOffFrom is a hand-off that m signs carrying notice and answer, as handOffErasure builds
// one.
func eraseHandOffFrom(t *testing.T, m *machine, notice Removal, answer string) selfListsRequest {
	t.Helper()
	payload, _ := json.Marshal(eraseHandOff{Notice: notice, Answer: answer})
	chain := *m.d.id.Chain
	req := selfListsRequest{
		User: m.d.id.User, Signer: m.d.id.PeerID, Chain: &chain,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Nonce:     base64.RawURLEncoding.EncodeToString([]byte(time.Now().String() + answer + notice.Machine)),
		Payload:   payload,
	}
	req.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(m.d.id.private,
		selfRequestBytes(eraseHandOffTag, req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload)))
	return req
}

func postHandOff(t *testing.T, to *machine, req selfListsRequest) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(req)
	w := httptest.NewRecorder()
	to.d.PeerRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/self/erase", bytes.NewReader(body)))
	return w
}

// signedNotice is a notice of p's that removes machine, with the fields given.
func signedNotice(t *testing.T, p *softPasskey, user, machine string, othersCanUse bool) Removal {
	t.Helper()
	r, err := NewRemoval(user, machine, othersCanUse)
	if err != nil {
		t.Fatal(err)
	}
	h := r.Hash()
	a := p.assert(t, h[:])
	r.Assertion = &a
	return r
}

// The default takes a hand-off only from a cloud session of its own user that counts, carrying a
// notice the user's passkey signed that is not a retirement, says nobody else could use the machine
// and removes neither the default nor the machine taking it, with the user's answer that the
// machine is in their hands. It refuses one from another of the user's machines, from another
// user's cloud session and from a removed cloud session.
func TestTheDefaultTakesAnEraseHandOffOnlyFromItsOwnUsersCloudSession(t *testing.T) {
	a, b, c := cloudOfTwo(t)
	p := passkeyOf(a)
	user, laptop, desk := a.d.id.User, a.d.id.PeerID, b.d.id.PeerID
	spare := newMachine(t)
	addMachine(t, a, spare, "spare")
	held := signedNotice(t, p, user, spare.d.id.PeerID, false)

	x := newMachine(t)
	newCloudUser(t, x)
	stranger := approvedTask(t, x, "")
	strangers := signedNotice(t, passkeyOf(x), x.d.id.User, spare.d.id.PeerID, false)

	retirement, err := NewRetirement(user, spare.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	forged := held
	forged.NextDefault, forged.NextDefaultCounter = desk, 9
	for name, req := range map[string]selfListsRequest{
		"from another of the user's machines": eraseHandOffFrom(t, b, held, removeHeld),
		"from another user's cloud session":   eraseHandOffFrom(t, stranger, strangers, removeHeld),
		"without the answer that it is held":  eraseHandOffFrom(t, c, held, removeWiped),
		"carrying a retirement":               eraseHandOffFrom(t, c, retirement, removeHeld),
		"saying someone else could use it":    eraseHandOffFrom(t, c, signedNotice(t, p, user, spare.d.id.PeerID, true), removeHeld),
		"removing the default taking it":      eraseHandOffFrom(t, c, signedNotice(t, p, user, laptop, false), removeHeld),
		"whose notice does not verify":        eraseHandOffFrom(t, c, forged, removeHeld),
	} {
		if w := postHandOff(t, a, req); w.Code == http.StatusOK {
			t.Errorf("a hand-off %s was taken: %s", name, w.Body.String())
		}
	}
	if w := postHandOff(t, b, eraseHandOffFrom(t, c, signedNotice(t, p, user, laptop, false), removeHeld)); w.Code == http.StatusOK {
		t.Errorf("a hand-off removing the default with no next default was taken by another machine: %s", w.Body.String())
	}
	if due, _ := a.d.members.dueErasures(time.Now()); len(due) != 0 {
		t.Fatalf("a refused hand-off left the default owing a request: %+v", due)
	}

	if w := postHandOff(t, a, eraseHandOffFrom(t, c, held, removeHeld)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "owed") {
		t.Fatalf("the user's own cloud session's hand-off was refused: %d %s", w.Code, w.Body.String())
	}
	a.d.background.Wait()
	if !a.d.members.UserState(user, nil).Machines[spare.d.id.PeerID].Removed {
		t.Error("the default does not hold the notice the hand-off carried")
	}

	removeTask(t, a, c)
	if w := postHandOff(t, a, eraseHandOffFrom(t, c, held, removeHeld)); w.Code == http.StatusOK {
		t.Errorf("a hand-off from a removed cloud session was taken: %s", w.Body.String())
	}
}
