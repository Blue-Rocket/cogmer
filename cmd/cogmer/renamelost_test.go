package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// A rename of another of the user's machines whose answer was lost: the renamed machine takes the
// record, and the page's machine is told nothing (D-447, a machine renamed from another machine's
// page signs its new custody record at that machine's signed request).

// losingCustodyAnswers serves h, except that while lose is set it drops the answer to a request
// that a machine sign its custody record after handling the request in full, as a connection
// lost on the way back does.
func losingCustodyAnswers(h http.Handler, lose *atomic.Bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !lose.Load() || r.URL.Path != "/self/custody" {
			h.ServeHTTP(w, r)
			return
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler)
	})
}

// renameWithLostAnswer has a's page rename b to name with the passkey p, while b's answer is lost
// on its way back, and gives what the page was told, the record b took and the switch that loses
// b's answers.
func renameWithLostAnswer(t *testing.T, a, b *machine, p *softPasskey, name string) (identityResult, MachineCustody, *atomic.Bool) {
	t.Helper()
	lose := &atomic.Bool{}
	lose.Store(true)
	lossy := servePeerTLSHandler(t, b.d, losingCustodyAnswers(b.d.PeerRoutes(), lose))
	if err := a.d.members.SetMachineEndpoint(b.d.id.PeerID, b.d.id.User, lossy); err != nil {
		t.Fatal(err)
	}
	var page passkeyPage
	a.local(t, "/machines/rename", renameRequest{Machine: b.d.id.PeerID, Name: name}, &page)
	if page.Status != "sign" {
		t.Fatalf("renaming the other machine was sent %+v", page)
	}
	var done identityResult
	a.localSign(t, p, page.Credential, page, &done)
	took := b.d.id.Chain.Custody
	if took == nil || took.Name != name {
		t.Fatalf("the renamed machine did not take the record whose answer was lost: %+v", took)
	}
	if held, _ := a.d.members.custodyOf(a.d.id.User, b.d.id.PeerID); held.Name == name {
		t.Fatal("the renaming machine holds the record already, so the answer was not lost")
	}
	return done, *took, lose
}

// A rename whose answer was lost is not reported failed: the page is told it is not confirmed yet,
// and the renaming machine sends the same record again, which the renamed machine signs again with
// no second tap of the passkey, and files the answer (D-445, a machine's certificate is the custody
// record its user's passkey signs, and a user has no shared key).
func TestARenameWhoseAnswerWasLostIsSentAgainWithNoSecondTap(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	a.d.exchangeSelfLists()

	done, took, lose := renameWithLostAnswer(t, a, b, p, "studio")
	if done.Status != "unconfirmed" || done.Error != "" {
		t.Fatalf("the page was told %+v of a rename whose answer was lost", done)
	}
	lose.Store(false)
	a.d.resendRenames()
	held, ok := a.d.members.custodyOf(a.d.id.User, b.d.id.PeerID)
	want, _ := json.Marshal(took)
	got, _ := json.Marshal(held)
	if !ok || string(got) != string(want) {
		t.Fatalf("after sending the rename again the renaming machine holds %s, not the record the renamed machine took with the passkey's one signature, %s", got, want)
	}
	for _, v := range a.d.machineViews() {
		if v.Machine == b.d.id.PeerID && (v.Name != "studio" || v.Renaming != "") {
			t.Errorf("the page lists the renamed machine as %+v", v)
		}
	}
}

// hostedMachinesRunner opens the hosted page's machines card under node with a minimal document,
// as the signing page sends the user back to it with the passkey's signature, the session reading
// the state file given and answering the signature with the result given, and prints the card's
// text.
const hostedMachinesRunner = `import { readFileSync } from 'node:fs';
const [script, stateFile, result] = process.argv.slice(2);
class Node {
  constructor(tag) { this.tag = tag; this.kids = []; this.text = ''; this.style = {}; this.dataset = {}; }
  set textContent(v) { this.text = String(v); this.kids = []; }
  get textContent() { return this.text + this.kids.map((k) => (typeof k === 'string' ? k : k.textContent)).join(''); }
  append(...n) { this.kids.push(...n); }
  appendChild(n) { this.kids.push(n); return n; }
  replaceChildren(...n) { this.text = ''; this.kids = n; }
  remove() {}
}
globalThis.document = { createElement: (tag) => new Node(tag), body: new Node('body') };
const { openMachines } = await import(script);
const state = JSON.parse(readFileSync(stateFile, 'utf8'));
const api = { get: async () => state, post: async () => JSON.parse(result), toSigningPage() {} };
openMachines(api, result === 'null' ? undefined : { id: 'c', authenticatorData: '', clientDataJSON: '', signature: '' });
await new Promise((r) => setTimeout(r, 50));
process.stdout.write(document.body.textContent);
`

// pageShows gives what the computer's page shows at its machines for st, and what the hosted page's
// machines card shows for st once the machine answered the passkey's signature with result.
func pageShows(t *testing.T, node string, st identityState, result identityResult) (computer, hosted string) {
	t.Helper()
	dir := t.TempDir()
	raw, _ := json.Marshal(st)
	hostedRaw, _ := json.Marshal(hostedMachinesState{User: st.User, UserName: st.UserName, DisplayName: st.DisplayName, Machines: st.Machines})
	res, _ := json.Marshal(result)
	files := map[string]string{
		"identity.html": identityPageSrc, "state.json": string(raw), "run.cjs": machinesPageRunner,
		"machines.mjs": string(mustRead(t, "../../web/hosted/machines.js")), "hosted.json": string(hostedRaw), "run.mjs": hostedMachinesRunner,
		"distribution.js": string(mustRead(t, "../../web/view/distribution.js")),
	}
	for f, body := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command(node, filepath.Join(dir, "run.cjs"), filepath.Join(dir, "identity.html"), filepath.Join(dir, "state.json")).Output()
	if err != nil {
		t.Fatalf("node, the computer's page: %v\n%s", err, out)
	}
	card, err := exec.Command(node, filepath.Join(dir, "run.mjs"), filepath.Join(dir, "machines.mjs"), filepath.Join(dir, "hosted.json"), string(res)).Output()
	if err != nil {
		t.Fatalf("node, the hosted page's card: %v\n%s", err, card)
	}
	return strings.Join(strings.Fields(string(out)), " "), strings.Join(strings.Fields(string(card)), " ")
}

// The computer's page and the hosted page's machines card say a rename whose answer was lost is not
// confirmed yet, beside the machine's name as it was, until the next exchange of the user's records
// brings the record the renamed machine took, which shows the new name, though the rename sent again
// at that exchange is lost too (D-447, a machine renamed from another machine's page signs its new
// custody record at that machine's signed request; D-231, a user's machines are managed from one
// command that opens the view).
func TestTheMachinesPageSaysARenameIsNotConfirmedYetUntilTheNewNameIsSeen(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	a.d.exchangeSelfLists()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the pages' scripts cannot run here")
	}

	done, _, _ := renameWithLostAnswer(t, a, b, p, "studio")
	a.use(t)
	computer, hosted := pageShows(t, node, a.d.identityState(), done)
	if !strings.Contains(computer, "<b>desk</b> <span class=\"hint\">renaming to studio, not confirmed yet</span>") {
		t.Errorf("the computer's page does not say the rename is not confirmed yet:\n%s", computer)
	}
	for _, want := range []string{"Rename sent, not confirmed yet.", "renaming to studio, not confirmed yet", "desk"} {
		if !strings.Contains(hosted, want) {
			t.Errorf("the hosted page's card does not say %q:\n%s", want, hosted)
		}
	}

	a.d.exchangeSelfLists()
	computer, hosted = pageShows(t, node, a.d.identityState(), identityResult{Status: "renamed"})
	for page, shown := range map[string]string{"the computer's page": computer, "the hosted page's card": hosted} {
		if strings.Contains(shown, "not confirmed") || !strings.Contains(shown, "studio") || strings.Contains(shown, "desk") {
			t.Errorf("after the exchange %s shows:\n%s", page, shown)
		}
	}
}
