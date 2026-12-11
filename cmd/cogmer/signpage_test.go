package main

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The signing page computes the challenge from the record it shows (D-330, a record the
// passkey signs is a WebAuthn assertion over the hash of its fields), so its encoding has
// to be the daemon's, or every assertion it gives fails to verify. This runs the page's
// encoding under node, when node is installed, against the hashes the daemon gives, and
// checks what the page shows of each record, which addresses it returns to and which new
// passkeys it warns cannot leave the computer (D-424, the signing page warns before a first run
// signs with a passkey that cannot leave the computer).
func TestTheSigningPageEncodesARecordAsTheDaemonDoes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the signing page's script cannot run here")
	}
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	h1 := c1.Hash()
	c2 := NewPasskeySharedCert(u.id(t), &c1, &h1, u.sharedKey("two").pub)
	m := stateKeyFrom("ann/lost")
	r3, _ := NewPasskeyRemoval(u.id(t), m.id, []RoomCutoff{{Room: "room-b", Sequence: 5}, {Room: "room-a", Sequence: 0}})
	r4, _ := NewPasskeyCloudRemoval(u.id(t), m.id, []SessionCutoff{{Room: "room-a", Session: stateKeyFrom("s").id, Sequence: 3}})
	signIn := PageSignIn{Scheme: pageSignInScheme, User: u.id(t), Machine: relayKey(stateKeyFrom("ann/hosted").pub),
		Page: "https://k3x9.cogmer.ai", PageKey: "BPageKey", Challenge: "Y2hhbGxlbmdl"}
	hx := func(h [32]byte) string { return hex.EncodeToString(h[:]) }
	type rec struct {
		Name     string   `json:"name"`
		Record   any      `json:"record"`
		Disowned any      `json:"disowned,omitempty"`
		Hash     string   `json:"hash"`
		Shows    []string `json:"shows"`
	}
	cases := map[string]any{
		"records": []rec{
			{Name: "first", Record: c1, Hash: hx(c1.Hash()), Shows: []string{"your first shared key", u.id(t), u.sharedKey("one").id}},
			{Name: "disowning", Record: c2, Disowned: c1, Hash: hx(c2.Hash()), Shows: []string{"Version: 2", "did not make: version 1, " + u.sharedKey("one").id + ", and every key after it"}},
			{Name: "removal", Record: r3, Hash: hx(r3.Hash()), Shows: []string{"removing a machine", m.id}},
			{Name: "cloud removal", Record: r4, Hash: hx(r4.Hash()), Shows: []string{"removing a cloud environment"}},
			{Name: "sign-in", Record: signIn, Hash: hx(signIn.Hash()), Shows: []string{"signing in to your page", "Page: https://k3x9.cogmer.ai", signIn.Machine}},
			{Name: "custody, controlled", Record: NewCustody(u.id(t), m.id, CustodyControlled), Hash: hx(NewCustody(u.id(t), m.id, CustodyControlled).Hash()),
				Shows: []string{"where one of your machines runs", m.id, "It runs on: a computer you control"}},
			{Name: "custody, hosted", Record: NewCustody(u.id(t), m.id, CustodyHosted), Hash: hx(NewCustody(u.id(t), m.id, CustodyHosted).Hash()),
				Shows: []string{"It runs on: a computer hosted by " + testDomain}},
			{Name: "cloud key", Record: NewCustody(u.id(t), m.id, CustodyCloud), Hash: hx(NewCustody(u.id(t), m.id, CustodyCloud).Hash()),
				Shows: []string{"a cloud environment you are adding", "Cloud key: " + m.id}},
			{Name: "cloud join", Record: NewCloudJoin(u.id(t), m.id, "room-a"), Hash: hx(NewCloudJoin(u.id(t), m.id, "room-a").Hash()),
				Shows: []string{"a cloud session taking part in one of your rooms", "Room's identifier: room-a", "Session's key: " + m.id}},
			{Name: "token grant", Record: UnattendedGrant{Scheme: unattendedGrantScheme, User: u.id(t), Token: m.id, Name: "nightly", Rooms: []string{"room-a", "room-b"}},
				Hash:  hx(UnattendedGrant{Scheme: unattendedGrantScheme, User: u.id(t), Token: m.id, Name: "nightly", Rooms: []string{"room-a", "room-b"}}.Hash()),
				Shows: []string{"a token with which your machines approve", "nightly, " + m.id, "room-a, room-b"}},
			{Name: "first run", Record: firstRunFixture(), Hash: hx(firstRunFixture().Hash()), Shows: []string{"signed together with one tap"}},
			{Name: "first run with a task", Record: firstRunTaskFixture(), Hash: hx(firstRunTaskFixture().Hash()), Shows: []string{"signed together"}},
			{Name: "link confirmation", Record: LinkConfirm{Scheme: linkConfirmScheme, Kind: "i", Link: "eyJrIjoiaSJ9", Challenge: "Y2hhbGxlbmdl"},
				Hash:  hx(LinkConfirm{Scheme: linkConfirmScheme, Kind: "i", Link: "eyJrIjoiaSJ9", Challenge: "Y2hhbGxlbmdl"}.Hash()),
				Shows: []string{"accepting an invitation link"}},
			{Name: "reply confirmation", Record: LinkConfirm{Scheme: linkConfirmScheme, Kind: "r", Link: "eyJrIjoiciJ9"},
				Hash:  hx(LinkConfirm{Scheme: linkConfirmScheme, Kind: "r", Link: "eyJrIjoiciJ9"}.Hash()),
				Shows: []string{"accepting a reply to your invitation link"}},
			{Name: "first run accepting an invitation", Record: FirstRun{Scheme: firstRunScheme, Shared: firstRunFixture().Shared, Custody: firstRunFixture().Custody, Accepts: firstRunFixture().Shared},
				Hash:  hx(FirstRun{Scheme: firstRunScheme, Shared: firstRunFixture().Shared, Custody: firstRunFixture().Custody, Accepts: firstRunFixture().Shared}.Hash()),
				Shows: []string{"signed together"}},
		},
		// A new passkey's public key, the user the page makes of it, and records sent before the
		// passkey existed, with the hash each has once the page fills in that user: only a first
		// certificate and a custody record with no user are filled in (D-309).
		"templates": func() map[string]any {
			p := newSoftPasskey(t)
			spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			first := NewPasskeySharedCert("", nil, nil, u.sharedKey("one").pub)
			custody := NewCustody("", m.id, CustodyControlled)
			filledFirst, filledCustody := first, custody
			filledFirst.User, filledCustody.User = p.ID(t), p.ID(t)
			return map[string]any{
				"spki": b64Strict.EncodeToString(spki), "site": testDomain, "user": p.ID(t),
				"fills": []map[string]any{
					{"template": first, "hash": hx(filledFirst.Hash())},
					{"template": custody, "hash": hx(filledCustody.Hash())},
				},
				// A later certificate, a record that names a user already, and a removal are refused.
				"refuses": []any{c2, c1, r3},
			}
		}(),
		// A sign-in, an address the page would return to, and whether the page signs it: only for
		// the hosted page it returns to (D-345).
		"signIns": [][3]any{
			{signIn, "https://k3x9.cogmer.ai/", true},
			{signIn, "https://other.cogmer.ai/", false},
			{signIn, "http://127.0.0.1:4782/identity", false},
			{c1, "http://127.0.0.1:4782/identity", true},
		},
		// Records the page signs for no page that sends it here, in mode=sign: a cloud session's
		// joining and task, and a first-run record, which names only hashes (D-397).
		"elsewhere": [][2]any{
			{map[string]any{"scheme": 9, "shared": hx(c1.Hash()), "custody": hx(c1.Hash())}, true},
			{map[string]any{"scheme": 7}, true},
			{map[string]any{"scheme": 8}, true},
			{c1, false},
			{signIn, false},
		},
		// Client data, and whether the page reads it as the daemon does.
		"clientData": clientDataCases,
		// Each address, the passkey's user handle (nil before the passkey answers), and
		// whether the page returns there: a hosted page only when the handle names it.
		// The signing page is at the site cogmer.ai here, which is any domain's case.
		"site": "cogmer.ai",
		"returns": [][3]any{
			{"http://127.0.0.1:4782/identity", nil, true},
			{"http://127.0.0.1:4782/identity", "random", true},
			{"http://localhost:51234/identity", "", true},
			{"https://k3x9.cogmer.ai/identity", nil, true},
			{"https://k3x9.cogmer.ai/identity", "k3x9", true},
			{"https://k3x9.cogmer.ai/identity", "other", false},
			{"https://k3x9.cogmer.ai/identity", "", false},
			{"https://cogmer.ai/identity", nil, false},
			{"https://a.b.cogmer.ai/", nil, false},
			{"http://k3x9.cogmer.ai/", "k3x9", false},
			{"https://k3x9.cogmer.ai:8443/", "k3x9", false},
			{"https://evil.example/", nil, false},
			{"https://cogmer.ai.evil.example/", nil, false},
			{"https://user@127.0.0.1/", nil, false},
			{"javascript:alert(1)", nil, false},
			{"", nil, false},
		},
	}
	raw, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "record.test.mjs", string(raw))
	cmd.Dir = filepath.Join("..", "..", "web", "sign")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the signing page disagrees with the daemon: %v\n%s", err, out)
	}
}

// A passkey made on the user's own computer carries no hosted page's <id>, and the signing page
// returns its signature to a hosted page only when the user's chain, from the copy at cogmer.ai,
// carries an operator's certificate naming that page's host name for a machine of this user,
// which the page checks itself (D-309, a user's master key is a passkey for their domain's site;
// D-357, a hosted machine is marked by a certificate from its operator's key). The user's machine
// publishes the certificates with the chain, and the copy files only those that verify for the
// user. This runs the page's check under node, when node is installed.
//
// It runs for an operator at the test domain and for one at a subdomain of it, so that nothing
// in the program or the page takes an operator's domain to be one a registrar sells (D-368, a
// user's identifier names the domain their passkey belongs to).
func TestTheSigningPageReturnsToAHostedPageOnlyWhenTheUsersChainCertifiesIt(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the signing page's script cannot run here")
	}
	t.Run("apex", func(t *testing.T) { signingPageReturnsOnlyWhenCertified(t, node) })
	t.Run("subdomain", func(t *testing.T) {
		t.Setenv(domainVar, "hosting."+testDomain)
		signingPageReturnsOnlyWhenCertified(t, node)
	})
}

// signingPageReturnsOnlyWhenCertified runs the page's check with a user and an operator of the
// domain COGMER_DOMAIN names.
func signingPageReturnsOnlyWhenCertified(t *testing.T, node string) {
	now := time.Now()
	released := rootKeys
	root := newSoftRoot(t)
	withRoots(t, root)
	opKey := stateKeyFrom("operator/cogmer")
	op := signOperator(t, root, serviceDomain(), opKey, now.Add(-time.Hour), now.Add(time.Hour))
	hosted := stateKeyFrom("ann/hosted")
	// The domain serves the root's certificate of its operator, without which no user is made
	// (D-368, a user's identifier names the domain their passkey belongs to).
	served, _ := json.Marshal(op)
	certSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(served) }))
	t.Cleanup(certSrv.Close)
	domainCertAt(t, certSrv.URL+"/operator.json")

	dir := newFakeDirectory()
	m := newMachine(t)
	m.d.directory = dir
	p := newSoftPasskey(t)
	p.domain, p.rpID, p.origin = serviceDomain(), serviceDomain(), signBase(serviceDomain())
	user := makePasskeyUser(t, m, p)
	ann := Hosting{Operator: op, Machine: CertifyHosted(opKey.priv, serviceDomain(), user, hosted.pub, "k3x9q."+serviceDomain())}
	if err := m.d.members.StoreHosting(user, ann); err != nil {
		t.Fatal(err)
	}
	// A pair the operator gave another user, which the copy does not file under this user, and
	// which the page refuses here even when it is handed one.
	bob := Hosting{Operator: op, Machine: CertifyHosted(opKey.priv, serviceDomain(), newPasskeyUser(t, "bob").id(t), hosted.pub, "b0b."+serviceDomain())}
	// The computer files no hosted machine's certificates, which the hosted machine files itself
	// (D-402, every machine's certificate and custody record is filed with the domain's copy of
	// chains), and the copy keeps them across the computer's filing.
	m.d.publishChain()
	if f := dir.filed[m.d.id.Passkey]; len(f) != 1 || len(f[0].Hosting) != 0 {
		t.Fatalf("the computer published %+v", f)
	}
	if err := dir.Publish(user, m.d.id.Passkey, dir.filed[m.d.id.Passkey][0].Chain, []Hosting{ann, bob}, nil, nil); err != nil {
		t.Fatal(err)
	}
	m.d.publishChain()
	filed, err := dir.Lookup(m.d.id.Passkey)
	if err != nil || len(filed) != 1 || len(filed[0].Hosting) != 1 || filed[0].Hosting[0].Machine.PublicName != "k3x9q."+serviceDomain() {
		t.Fatalf("the copy filed %+v, %v", filed, err)
	}
	filed[0].Hosting = append(filed[0].Hosting, bob)

	hash := sha256.Sum256([]byte("a record the passkey signs"))
	raw, err := json.Marshal(map[string]any{
		"filed":     filed,
		"assertion": p.assert(t, hash[:]),
		"hash":      b64Strict.EncodeToString(hash[:]),
		"roots":     rootKeys,
		"now":       now.UnixMilli(),
		"hosts": [][2]any{
			{"k3x9q." + serviceDomain(), true},
			{"b0b." + serviceDomain(), false},
			{"none." + serviceDomain(), false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "hosting.test.mjs", string(raw))
	cmd.Dir = filepath.Join("..", "..", "web", "sign")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the signing page's check of a hosted page disagrees: %v\n%s", err, out)
	}
	// The page holds the root keys the program holds.
	var got struct {
		RootKeys []string `json:"rootKeys"`
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &got); err != nil {
		t.Fatal(err)
	}
	if len(released) == 0 || strings.Join(got.RootKeys, ",") != strings.Join(released, ",") {
		t.Errorf("the signing page holds the root keys %v and the program %v", got.RootKeys, released)
	}
}

// firstRunFixture and firstRunTaskFixture are first-run records the signing page and the daemon
// encode alike (D-397).
func firstRunFixture() FirstRun {
	return FirstRun{Scheme: firstRunScheme, Shared: HashString([32]byte{1}), Custody: HashString([32]byte{2})}
}

func firstRunTaskFixture() FirstRun {
	f := firstRunFixture()
	f.Task = HashString([32]byte{3})
	return f
}

// The signing page asks a machine's user first whether they are new to cogmer: a new user's passkey
// is made with no request for one first, and a passkey request or signature that is cancelled,
// whether for a passkey the user says they have, for the one the browser remembers or for one made
// again after the warning about a passkey that cannot leave the computer, brings the user back to
// the choices, among them a new identity (D-426, the signing page asks whether the user is new to
// cogmer before it asks for a passkey). A hosted machine's claim, which offers no choices, goes back
// to its start instead. The page asks the browser to forget a passkey it made that then signs
// nothing, and forgets none when no passkey was made. web/sign/sign.test.mjs runs the page's own
// script under node, when node is installed.
func TestTheSigningPageAsksWhetherTheUserIsNewInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the signing page's script cannot run here")
	}
	cmd := exec.Command(node, "--test", "--test-reporter=tap", "sign.test.mjs")
	cmd.Dir = filepath.Join("..", "..", "web", "sign")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 9") {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// The signing page puts the action first and keeps what it discloses below it, inside the one control
// that is closed when the page opens, and every fact of those paragraphs is on the page: who serves it
// and sees the user's network address, what its script chooses, the list fetched once a day and the
// wake host (D-428, the signing page puts the action first, and what it discloses below it behind one
// control).
func TestTheSigningPageKeepsWhoSeesTheUsersAddressBehindOneControl(t *testing.T) {
	page := strings.Join(strings.Fields(string(mustRead(t, filepath.Join("..", "..", "web", "sign", "index.html")))), " ")
	about := strings.Index(page, `<details class="about"> <summary>About this page: who serves it and what they can see</summary>`)
	end := strings.Index(page, "</details>")
	if about < 0 || end < about {
		t.Fatal("the signing page has no closed control named for who serves it and what they can see")
	}
	if action := strings.Index(page, `id="go"`); action < 0 || action > about {
		t.Error("the signing page's button comes after what it discloses")
	}
	inside := page[about:end]
	for _, said := range []string{
		"<h2>Your passkey</h2>", "<h2>Who sees your network address</h2>",
		"no page, machine or operator can copy it",
		"asks for the passkey only for what is shown above",
		"travels in the part of the address after <code>#</code>",
		"fetches the copy of your signed keys",
		"a name its operator registers",
		"Whoever serves it sees your network address and supplies the script that chooses what your passkey signs",
		"once a day the list of hosting operators cogmer has revoked",
		"it asks that operator's wake host, <code>wake.cogmer.ai</code> for cogmer, to start it; each sees your network address",
	} {
		if !strings.Contains(inside, said) {
			t.Errorf("the signing page's control does not say %q", said)
		}
	}
}

// The signing pages and the daemon's identity page load nothing from another origin, the logo
// included, so that no other service sees the user's network address when a page opens (D-428). The
// one thing a page's styles load is a font, at a path of the page's own origin (D-430, the passkey
// pages load their typefaces from their own origin).
func TestThePasskeyPagesLoadNothingFromElsewhere(t *testing.T) {
	for _, c := range []struct{ name, page, fonts string }{
		{"the signing page", string(mustRead(t, filepath.Join("..", "..", "web", "sign", "index.html"))), "fonts/"},
		{"the link page", string(mustRead(t, filepath.Join("..", "..", "web", "sign", "link.html"))), "/sign/fonts/"},
		{"the identity page", identityPageSrc, "/font/"},
	} {
		for _, loads := range []string{`src="http`, `href="http`, `src="//`, `href="//`, "@import", "<link"} {
			if strings.Contains(c.page, loads) {
				t.Errorf("%s holds %q", c.name, loads)
			}
		}
		urls := regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(c.page, -1)
		if len(urls) != 2 {
			t.Errorf("%s loads %d things from its styles, want its two fonts", c.name, len(urls))
		}
		for _, u := range urls {
			if want := regexp.MustCompile(`^"` + regexp.QuoteMeta(c.fonts) + `[a-z-]+\.(ttf|woff2)"$`); !want.MatchString(u[1]) {
				t.Errorf("%s loads %s, which is no font of its own origin under %s", c.name, u[1], c.fonts)
			}
		}
	}
}

// The signing pages' policies and the identity page's let a font load from the page's own origin
// and from nowhere else, and change nothing else the pages' policies allow (D-430, the passkey pages
// load their typefaces from their own origin).
func TestThePasskeyPagesLoadFontsOnlyFromTheirOwnOrigin(t *testing.T) {
	const signing = "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'unsafe-inline'; font-src 'self'; base-uri 'none'; form-action 'none'"
	for _, f := range []string{"index.html", "link.html"} {
		page := string(mustRead(t, filepath.Join("..", "..", "web", "sign", f)))
		if want := `<meta http-equiv="Content-Security-Policy" content="` + signing + `">`; strings.Count(page, "Content-Security-Policy") != 1 || !strings.Contains(page, want) {
			t.Errorf("%s's policy is not %q", f, signing)
		}
	}
	d, _ := testDaemon(t)
	rec := httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/identity", nil))
	if got := rec.Header().Get("Content-Security-Policy"); got != "font-src 'self'; frame-ancestors 'none'" {
		t.Errorf("the identity page's policy is %q", got)
	}
}

// The daemon serves the identity page's fonts at /font/, as the bytes a domain serves beside the
// signing page, each with its font type and no sniffing, and serves nothing else there (D-430, the
// passkey pages load their typefaces from their own origin).
func TestTheDaemonServesTheIdentityPagesFonts(t *testing.T) {
	d, _ := testDaemon(t)
	for name, typ := range map[string]string{"quicksand.ttf": "font/ttf", "inter-latin.woff2": "font/woff2"} {
		rec := httptest.NewRecorder()
		d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/font/"+name, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != typ || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("/font/%s is %d %q %q", name, rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("X-Content-Type-Options"))
		}
		if string(rec.Body.Bytes()) != string(mustRead(t, filepath.Join("..", "..", "web", "sign", "fonts", name))) {
			t.Errorf("/font/%s is not web/sign/fonts/%s", name, name)
		}
	}
	for _, path := range []string{"/font/OFL-Inter.txt", "/font/", "/font/x.woff2", "/font/../web.go", "/font/fonts/inter-latin.woff2"} {
		rec := httptest.NewRecorder()
		d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code == http.StatusOK {
			t.Errorf("%s was served", path)
		}
	}
}

// With no command waiting, the identity page's finished state shows the steps from here, making a
// room, inviting a colleague and letting them in, with the daemon's step open and the others a line
// each, and never sends the user back to a session to run a command again (D-429, with no command
// waiting, the identity page shows the next step of making a room, inviting a colleague and letting
// them in). With a command waiting, it shows that command.
func TestTheIdentityPageShowsTheOpenStepWhenNoCommandIsWaiting(t *testing.T) {
	page := strings.Join(strings.Fields(identityPageSrc), " ")
	for _, said := range []string{
		"const stepOrder = ['room', 'invite', 'reply', 'joining', 'together'];",
		"function command(c){ return codex ? '$cogmer ' + c : '/cogmer:' + c; }",
		"cmdLine(command('room-create'), command('room-create'))", `data-copy="${esc(copied)}">Copy</button>`,
		"codex ? 'Using Claude Code instead?' : 'Using Codex instead?'",
		"<p class=\"hint\">This page moves on by itself once the room is made.</p>",
		"cmdLine(command('room-invite') + ' <name>', command('room-invite') + ' ')",
		"<details><summary>What will they see?</summary><ul>",
		"<li>What you ask ${assistant} in this session, with any image you paste, and what it answers.</li>",
		"<li>Nothing from a session of yours that is not in the room.</li>",
		"Open it, and once you are sure it came from ${esc(name)}, confirm it with your passkey.",
		"doneLine('Room made', '')", "doneLine('Invitation made', 'for ' + name)",
		"at === 3 ? Name + ' is added to the room' : Name + ' is in the room'",
		"together: ['You are working together',", "Ask it what ${esc(name)} has been working on.",
		"if(n.step !== 'together') setTimeout(() => followSteps(kind, shownStep), 3000);",
		"try { state = await post('/identity/state'); } catch(e){}",
		"if(state && state.pending){ pendingDone(kind, Date.now() + 60000); return; }",
		"The command you typed runs by itself in your session once your identity is made.",
	} {
		if !strings.Contains(page, said) {
			t.Errorf("the identity page does not hold %q", said)
		}
	}
	for _, never := range []string{"run the command again", "tool"} {
		if strings.Contains(strings.ToLower(page[strings.Index(page, "function stepsView"):strings.Index(page, "function doneHead")]), strings.ToLower(never)) {
			t.Errorf("the identity page's steps say %q", never)
		}
	}
}
