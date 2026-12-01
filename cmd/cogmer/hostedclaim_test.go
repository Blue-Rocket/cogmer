package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// serveHostedSocket serves d's socket on a Unix socket in a directory of the test's own, as
// runDaemon serves it with COGMER_SOCKET set, and gives the socket's path.
func serveHostedSocket(t *testing.T, d *Daemon) string {
	t.Helper()
	d.pageStatic = x25519FromEd25519(d.id.private)
	dir, err := os.MkdirTemp("", "hp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "daemon.sock")
	l, _, err := listenLocalSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d.SocketHandler()}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return path
}

// newUnclaimedMachine is a hosted machine its operator has just made: a machine key and no user,
// with the hash of the claim token written to its state directory, as the host agent writes it.
func newUnclaimedMachine(t *testing.T, token string) *hostedMachine {
	t.Helper()
	m := newMachine(t)
	if err := os.MkdirAll(m.d.homeDirectory(), 0o700); err != nil {
		t.Fatal(err)
	}
	if token != "" {
		if err := os.WriteFile(m.d.claimPath(), []byte(claimTokenHash(token)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &hostedMachine{d: m.d, socket: serveHostedSocket(t, m.d)}
}

// claimLine is the first line of a session from a page that holds the claim token.
func claimLine(t *testing.T, token string, k pageKey, hash [32]byte) string {
	t.Helper()
	raw, _ := json.Marshal(pageClaimLine{Claim: token, Page: "https://abc.example.test", PageKey: k.public(), Proof: k.proof(t, hash)})
	return "claim " + string(raw)
}

// claimed opens a session that opens with the claim, and fails the test when it is refused.
func (h *hostedMachine) claimed(t *testing.T, ctx context.Context, token string, k pageKey) *pageSession {
	t.Helper()
	s := h.dialSocket(t, ctx)
	if status, body := s.get(claimLine(t, token, k, s.hash)); status != "200" {
		t.Fatalf("a page that holds the claim was answered %s %s", status, body)
	}
	return s
}

// A hosted machine with no user yet answers nothing to a session that does not hold the token
// whose hash its operator wrote: not a request, not a challenge to sign in with, not a claim with
// another token, and nothing at all while its operator has written no claim (D-360).
func TestAnUnclaimedHostedMachineRefusesASessionWithoutItsClaim(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k := newPageKey(t)

	none := newUnclaimedMachine(t, "")
	s := none.dialSocket(t, ctx)
	if status, body := s.get(claimLine(t, "any token", k, s.hash)); status != "401" {
		t.Errorf("a machine whose operator wrote no claim took one: %s %s", status, body)
	}

	h := newUnclaimedMachine(t, "the right token")
	for _, first := range []string{"/rooms", "POST /identity/passkey/create 2", "challenge", "key", "wrong", "stale proof", ""} {
		s := h.dialSocket(t, ctx)
		line := first
		switch first {
		case "key":
			line = "key " + k.public() + " " + k.proof(t, s.hash)
		case "wrong":
			line = claimLine(t, "a wrong token", k, s.hash)
		case "stale proof":
			line = claimLine(t, "the right token", k, [32]byte{1}) // proves another session
		}
		status, body := s.get(line)
		if status != "401" {
			t.Errorf("an unclaimed machine answered a session that opened with %.40q: %s %s", first, status, body)
		}
		if next, _ := s.get("/rooms"); next != "closed" {
			t.Errorf("after refusing %.40q the machine answered a request: %s", first, next)
		}
	}
	if h.d.id.HasUser() {
		t.Fatal("a refused session made an identity")
	}
	if _, err := os.Stat(h.d.claimPath()); err != nil {
		t.Errorf("a refused claim took the claim away: %v", err)
	}
	// A session that holds the claim reaches the making of an identity and nothing else.
	c := h.claimed(t, ctx, "the right token", k)
	if status, _ := c.get("/rooms"); status != "404" {
		t.Errorf("a session that holds the claim asked for the rooms and got %s", status)
	}
}

// The page that holds the claim makes the machine's first identity with a passkey, through the
// signing page, over three sessions as the page leaves for the signing page and comes back twice.
// The machine then deletes the claim, so the token makes no second identity, admits the page's key,
// tells the page the chain the operator certifies, and files the chain with the copy at cogmer.ai.
func TestAClaimMakesAHostedMachinesFirstIdentityOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	copyAt := newChainCopy(t)
	h := newUnclaimedMachine(t, "the right token")
	h.d.directory = newHTTPDirectory(copyAt.URL)
	k := newPageKey(t)
	p := newSoftPasskey(t)

	var start passkeyPage
	status, body := h.claimed(t, ctx, "the right token", k).postJSON("/identity/passkey/create", createRequest{DisplayName: "Ann", MachineName: "hosted"})
	if json.Unmarshal(body, &start); status != "200" || start.Status != "create" {
		t.Fatalf("the page was not sent to make a passkey: %s %s", status, body)
	}
	spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var sign passkeyPage
	_, body = h.claimed(t, ctx, "the right token", k).postJSON("/identity/passkey/created", passkeyCreated{Credential: "Y3JlZA", PublicKey: b64Strict.EncodeToString(spki)})
	if json.Unmarshal(body, &sign); sign.Status != "sign" {
		t.Fatalf("the page was not sent to sign the first certificate: %s", body)
	}
	s := h.claimed(t, ctx, "the right token", k)
	status, body = s.postJSON("/identity/passkey/signed", signedBy(t, p, "Y3JlZA", sign))
	var done claimedResult
	if err := json.Unmarshal(body, &done); err != nil || status != "200" || done.Status != "created" || done.User != p.ID(t) {
		t.Fatalf("the identity was not made: %s %s", status, body)
	}
	if done.Chain == nil {
		t.Fatal("the page was not given the chain")
	}
	if _, err := done.Chain.Verify(p.ID(t), h.d.id.PeerID); err != nil {
		t.Fatalf("the chain the page was given does not certify this machine for the user: %v", err)
	}
	// The account service is also given the shared-key certificates from version 1 to the head the
	// chain carries, and the credential the copy at cogmer.ai files them under.
	if n := len(done.SharedChain); n == 0 || done.SharedChain[0].Version != 1 || done.SharedChain[n-1].Hash() != done.Chain.Shared.Hash() {
		t.Errorf("the page was given the shared chain %+v for the head %+v", done.SharedChain, done.Chain.Shared)
	}
	if done.Credential != "Y3JlZA" {
		t.Errorf("the page was given the credential %q", done.Credential)
	}
	if next, _ := s.get("/rooms"); next != "closed" {
		t.Errorf("the session that made the identity went on: %s", next)
	}
	if _, err := os.Stat(h.d.claimPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the claim is still in the state directory: %v", err)
	}
	if filed, err := h.d.directory.Lookup("Y3JlZA"); err != nil || len(filed) != 1 || filed[0].User != p.ID(t) {
		t.Errorf("the copy at cogmer.ai holds %+v, %v", filed, err)
	}

	// The browser that made the identity reads the rooms with the key it keeps.
	r := h.dialSocket(t, ctx)
	if status, body := r.get("key " + k.public() + " " + k.proof(t, r.hash)); status != "200" {
		t.Fatalf("the page that made the identity was answered %s %s", status, body)
	}
	if status, _ := r.get("/rooms"); status != "200" {
		t.Errorf("the page that made the identity asked for the rooms and got %s", status)
	}
	// The token is spent.
	again := h.dialSocket(t, ctx)
	if status, body := again.get(claimLine(t, "the right token", newPageKey(t), again.hash)); status != "401" {
		t.Errorf("a used claim was answered %s %s", status, body)
	}
}

// chainCopy is the copy at cogmer.ai as the hosting service serves it: POST /chains/<credential>
// with a body of exactly user, chain and hosting files a chain, and GET answers every chain filed
// under the credential as a JSON array, 404 when there is none, with a refusal as {"error"}. It
// files with fakeDirectory's checks.
type chainCopy struct {
	*httptest.Server
	mu    sync.Mutex
	posts []string
}

func newChainCopy(t *testing.T) *chainCopy {
	t.Helper()
	store := newFakeDirectory()
	c := &chainCopy{}
	refuse := func(w http.ResponseWriter, code int, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /chains/{credential}", func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			refuse(w, http.StatusBadRequest, "the body is not a chain to file")
			return
		}
		for k := range raw {
			if k != "user" && k != "chain" && k != "hosting" && k != "stamp" {
				refuse(w, http.StatusBadRequest, "the body has a field "+k)
				return
			}
		}
		var req struct {
			User    string          `json:"user"`
			Chain   []SharedKeyCert `json:"chain"`
			Hosting []Hosting       `json:"hosting"`
			Stamp   *UserStamp      `json:"stamp"`
		}
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &req)
		c.mu.Lock()
		c.posts = append(c.posts, r.PathValue("credential"))
		c.mu.Unlock()
		if err := store.Publish(req.User, r.PathValue("credential"), req.Chain, req.Hosting, req.Stamp); err != nil {
			refuse(w, http.StatusForbidden, "the chain does not verify under its user's passkey: "+err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /chains/{credential}", func(w http.ResponseWriter, r *http.Request) {
		filed, err := store.Lookup(r.PathValue("credential"))
		if err != nil {
			refuse(w, http.StatusNotFound, "no chain is filed under that credential")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(filed)
	})
	c.Server = httptest.NewServer(mux)
	t.Cleanup(c.Close)
	return c
}

// The daemon's client of the copy files a chain in the copy's encoding and reads back what the copy
// holds, and a user who lost every machine recovers through it; a credential with nothing filed
// and a refused filing are errors that say so.
func TestTheChainCopyClientFilesAndRecoversInTheCopysEncoding(t *testing.T) {
	copyAt := newChainCopy(t)
	dir := newHTTPDirectory(copyAt.URL)

	lost := newMachine(t)
	lost.d.directory = dir
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, lost, p)
	copyAt.mu.Lock()
	posts := append([]string(nil), copyAt.posts...)
	copyAt.mu.Unlock()
	if len(posts) != 1 || posts[0] != "Y3JlZA" {
		t.Fatalf("the copy was sent filings under %q", posts)
	}
	filed, err := dir.Lookup("Y3JlZA")
	if err != nil || len(filed) != 1 || filed[0].User != user || len(filed[0].Chain) != 1 {
		t.Fatalf("the copy answered %+v, %v", filed, err)
	}
	if _, err := dir.Lookup("b3RoZXI"); !errors.Is(err, errNoFiling) {
		t.Errorf("a credential with nothing filed was answered %v", err)
	}
	unsigned := NewPasskeySharedCert(user, nil, nil, newPasskeyUser(t, "x").sharedKey("one").pub)
	if err := dir.Publish(user, "Y3JlZA", []SharedKeyCert{unsigned}, nil, nil); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Errorf("a refused filing gave %v", err)
	}

	fresh := newMachine(t)
	fresh.d.directory = dir
	var start passkeyPage
	fresh.local(t, "/identity/passkey/recover", createRequest{DisplayName: "Ann", MachineName: "new"}, &start)
	var sign passkeyPage
	fresh.local(t, "/identity/passkey/identified", identified(t, p, "Y3JlZA"), &sign)
	if sign.Status != "sign" {
		t.Fatalf("the page was not sent to sign the next key: %+v", sign)
	}
	var done identityResult
	fresh.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", sign), &done)
	if done.Status != "created" || fresh.d.id.User != user || fresh.d.id.Chain.Shared.Version != 2 {
		t.Fatalf("the user was not recovered through the copy: %+v", done)
	}
	if filed, _ := dir.Lookup("Y3JlZA"); len(filed) != 1 || len(filed[0].Chain) != 2 {
		t.Errorf("the recovered key was not filed: %+v", filed)
	}
}

// A machine that has its user deletes a claim it still finds and takes no claim.
func TestAMachineWithAUserTakesNoClaim(t *testing.T) {
	h := newHostedMachine(t)
	if err := os.WriteFile(h.d.claimPath(), []byte(claimTokenHash("t")), 0o600); err != nil {
		t.Fatal(err)
	}
	if h.d.claimMatches("t") {
		t.Error("a machine with a user took a claim")
	}
	if _, err := os.Stat(h.d.claimPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the claim is still there: %v", err)
	}
}

// A page reads its machine's chain only in a session that signed in as the user: a session that
// proves nothing is refused before it asks, and a session that holds a claim reaches no such route.
// The answer says whether the operator's certificates are in the chain yet, which is when a page
// offers to finish setting the machine up (D-360).
func TestTheHostedChainIsReadOnlyInASignedInSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k := newPageKey(t)

	unclaimed := newUnclaimedMachine(t, "the right token")
	if status, _ := unclaimed.claimed(t, ctx, "the right token", k).get("/hosted/chain"); status != "404" {
		t.Errorf("a session that holds the claim read the chain: %s", status)
	}

	h := newHostedMachine(t)
	if err := h.d.members.StoreChain(*h.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	for name, dial := range map[string]func(*testing.T, context.Context) *pageSession{"socket": h.dialSocket, "relay": h.dialRelay} {
		s := dial(t, ctx)
		if status, body := s.get("/hosted/chain"); status != "401" || bytes.Contains(body, []byte(h.d.id.User)) {
			t.Errorf("%s: a session that proved nothing asked for the chain and got %s %s", name, status, body)
		}
		if next, _ := s.get("/hosted/chain"); next != "closed" {
			t.Errorf("%s: after a refusal the chain was answered %s", name, next)
		}
		s = dial(t, ctx)
		if status, _ := s.get("key " + k.public() + " " + k.proof(t, s.hash)); status != "401" {
			t.Errorf("%s: a key the machine never admitted was answered %s", name, status)
		}
	}

	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, h.challenge(t, ctx), h.passkey, k, s.hash)); status != "200" {
		t.Fatalf("sign-in: %s %s", status, body)
	}
	read := func() hostedChain {
		t.Helper()
		status, body := s.get("/hosted/chain")
		var got hostedChain
		if err := json.Unmarshal(body, &got); status != "200" || err != nil {
			t.Fatalf("a signed-in page asked for the chain and got %s %s", status, body)
		}
		return got
	}
	got := read()
	if got.Hosted || got.User != h.d.id.User || got.Credential != h.d.id.Passkey || got.Chain == nil || len(got.SharedChain) == 0 {
		t.Errorf("a machine with no operator's certificates answered %+v", got)
	}
	if _, err := got.Chain.Verify(h.d.id.User, h.d.id.PeerID); err != nil {
		t.Errorf("the chain read does not certify this machine: %v", err)
	}
	if status, _ := s.postJSON("/hosted/chain", struct{}{}); status != "405" {
		t.Errorf("the chain asked for as an action was answered %s", status)
	}

	h.d.mu.Lock()
	chain := *h.d.id.Chain
	chain.Hosting = &Hosting{Machine: HostedCert{PublicName: "k3x9q.example.test"}}
	next := *h.d.id
	next.Chain = &chain
	h.d.id = &next
	h.d.mu.Unlock()
	if !read().Hosted {
		t.Error("a machine whose chain carries its operator's certificates answered that it is not hosted")
	}
}
