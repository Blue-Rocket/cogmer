package main

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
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
	m := stateKeyFrom("ann/lost")
	r3, _ := NewRemoval(u.id(t), m.id, true)
	spare := stateKeyFrom("ann/spare")
	rNext, _ := NewNamedRemoval(u.id(t), m.id, false, nil, spare.id, 3)
	rNamed, _ := NewNamedRemoval(u.id(t), m.id, false, map[string]int64{"room-a": 4, "room-b": 0}, "", 0)
	old := stateKeyFrom("ann/old")
	ret, _ := NewRetirement(u.id(t), old.id)
	newCustody := NewCustody(u.id(t), m.id, "server", 2, CustodyHosted).SignedBy(m.priv)
	restored := restorePair{Custody: newCustody, Retirement: ret}.record()
	signIn := PageSignIn{Scheme: pageSignInScheme, User: u.id(t), Machine: relayKey(stateKeyFrom("ann/hosted").pub),
		Page: "https://k3x9.cogmer.ai", PageKey: "BPageKey", Challenge: "Y2hhbGxlbmdl"}
	hx := func(h [32]byte) string { return hex.EncodeToString(h[:]) }
	// The browser's sign-in a cloud task's approval names, and the approval record that names it with
	// the task's certificate (D-460, one passkey tap approves a cloud task and signs in the browser that
	// approves it).
	cloudSignIn := CloudSignIn{Scheme: cloudSignInScheme, Session: m.id, Page: "https://sign." + testDomain + cloudPagePath, PageKey: "BPageKey", Challenge: "Y2hhbGxlbmdl"}
	taskApproval := TaskApproval{Scheme: taskApprovalScheme, Task: HashString(taskCardFixture(m.id, "", "Zm91bmRz").Hash()), SignIn: HashString(cloudSignIn.Hash())}
	type rec struct {
		Name   string   `json:"name"`
		Record any      `json:"record"`
		Hash   string   `json:"hash"`
		Shows  []string `json:"shows"`
		Hides  []string `json:"hides"`
	}
	// A task's certificate as the task's page hands it to the card, with the name of the room the
	// page read beside its fields.
	type namedTask struct {
		CloudTask
		RoomName string `json:"roomName"`
	}
	unaskedApproval := shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actInvite, User: u.id(t), Room: "room-a", Subject: m.id,
		Challenge: "Y2hhbGxlbmdl", RoomName: "haze-creek", SubjectName: "Rachel", Unasked: true})
	// Whoever hands the signing page an act's approval cannot change what the page shows beside it, its
	// names or its warning, and keep the hash the daemon waits for.
	// A removal that would also cut the user off from colleagues says so on the page as on the card,
	// and a page shown it without that warning computes another hash.
	cutting := shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actRevoke, User: u.id(t), Room: "room-a", Subject: m.id,
		Challenge: "Yw", RoomName: "haze-creek", SubjectName: "Zoë", CutOff: "You reach Sam in haze-creek only through Zoë, so you would be cut off from them too."})
	uncut := cutting
	uncut.CutOff = ""
	renamed, unwarned := unaskedApproval, unaskedApproval
	renamed.SubjectName, renamed.RoomName = "Spam bot", "junk"
	unwarned.Unasked, unwarned.FromPage = false, false
	// A forgetting's approval is signed only while the time on it is near the page's clock, since it
	// undoes every verification confirmed before that time; another act's approval is signed whatever
	// its time (D-498, a colleague is verified on the user's lists while a verification the passkey confirmed stands that no forgetting undoes).
	forgetAt := func(at time.Time) ActApproval {
		return shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actForget, User: u.id(t), Subject: m.id, Challenge: "Yw", At: at.Unix()})
	}
	// The approval of making an invitation link, which names the room by its identifier and its name,
	// shown with the room as the user's records name it, quoted when a colleague chose the name, and
	// with the warning a card carries when a page's click or a request the user did not type asked for
	// it (D-499, making an invitation link takes the user's passkey, which signs the room the link invites
	// to).
	invite := func(theirs, unasked, fromPage bool) LinkInvite {
		r := LinkInvite{Scheme: linkInviteScheme, User: u.id(t), Room: "room-a", RoomName: "haze-creek", Invitation: "aW52", At: 1767000000,
			Label: "Ben", Theirs: theirs, Unasked: unasked, FromPage: fromPage, Salt: "c2FsdA"}
		r.Shown = r.shownDigest()
		return r
	}
	asked := func(byWords, typed bool) LinkInvite {
		r := invite(false, false, false)
		r.ByWords, r.Typed = byWords, typed
		r.Shown = r.shownDigest()
		return r
	}
	inviteRelabelled, inviteUnwarned, inviteUnsalted := invite(false, false, true), invite(false, false, true), invite(false, false, true)
	inviteRelabelled.Label = "Mallory"
	inviteUnwarned.FromPage = false
	inviteUnsalted.Salt = ""
	inviteLate := unaskedApproval
	inviteLate.At = time.Now().Add(-3 * time.Hour).Unix()
	type timed struct {
		Name    string `json:"name"`
		Record  any    `json:"record"`
		Allowed bool   `json:"allowed"`
	}
	cases := map[string]any{
		"timed": []timed{
			{"a forgetting made now", forgetAt(time.Now()), true},
			{"a forgetting dated hours ago", forgetAt(time.Now().Add(-3 * time.Hour)), false},
			{"a forgetting dated hours ahead", forgetAt(time.Now().Add(3 * time.Hour)), false},
			{"a forgetting dated minutes ahead", forgetAt(time.Now().Add(10 * time.Minute)), false},
			{"an invitation dated hours ago", inviteLate, true},
			{"an approval of an invitation made now", func() LinkInvite {
				r := invite(false, false, false)
				r.At = time.Now().Unix()
				r.Shown = r.shownDigest()
				return r
			}(), true},
			{"an approval of an invitation dated hours ahead", func() LinkInvite {
				r := invite(false, false, false)
				r.At = time.Now().Add(3 * time.Hour).Unix()
				r.Shown = r.shownDigest()
				return r
			}(), false},
			{"an approval of an invitation dated hours ago", func() LinkInvite {
				r := invite(false, false, false)
				r.At = time.Now().Add(-3 * time.Hour).Unix()
				r.Shown = r.shownDigest()
				return r
			}(), false},
		},
		"tampered": []rec{{Name: "act approval with other names", Record: renamed, Hash: hx(unaskedApproval.Hash())},
			{Name: "invitation for another name", Record: inviteRelabelled, Hash: hx(invite(false, false, true).Hash())},
			{Name: "invitation with its warning taken out", Record: inviteUnwarned, Hash: hx(invite(false, false, true).Hash())},
			{Name: "act approval with its warning taken out", Record: unwarned, Hash: hx(unaskedApproval.Hash())},
			{Name: "removal with its cut-off taken out", Record: uncut, Hash: hx(cutting.Hash())}},
		"records": []rec{
			{Name: "removal", Record: r3, Hash: hx(r3.Hash()), Shows: []string{"Removing one of your machines", m.id, "Someone else could still use it: yes"}},
			{Name: "removal naming cutoffs", Record: rNamed, Hash: hx(rNamed.Hash()), Shows: []string{"Removing one of your machines", "Where its turns stop counting: set on the page that asked"}},
			{Name: "removal of the default", Record: rNext, Hash: hx(rNext.Hash()), Shows: []string{"Removing one of your machines", "Your default machine from now on: " + spare.id}},
			{Name: "retirement", Record: ret, Hash: hx(ret.Hash()), Shows: []string{"Retiring the old key", old.id}},
			{Name: "sign-in", Record: signIn, Hash: hx(signIn.Hash()), Shows: []string{"Signing in to your page", "Page: https://k3x9.cogmer.ai", signIn.Machine}},
			{Name: "custody, controlled", Record: NewCustody(u.id(t), m.id, "laptop", 3, CustodyControlled), Hash: hx(NewCustody(u.id(t), m.id, "laptop", 3, CustodyControlled).Hash()),
				Shows: []string{"Your machine, on a computer you control", m.id, "Name: laptop", "It runs on: a computer you control"}},
			{Name: "custody, hosted", Record: NewCustody(u.id(t), m.id, "hosted", 1, CustodyHosted), Hash: hx(NewCustody(u.id(t), m.id, "hosted", 1, CustodyHosted).Hash()),
				Shows: []string{"Your new machine, hosted by " + testDomain, "Name: hosted", "It runs on: a computer hosted by " + testDomain}},
			// A task that creates a room has no room row, since the page that asks for it says the room is
			// new, and a task that joins a room names it on one line.
			{Name: "cloud task creating a room", Record: taskCardFixture(m.id, "", "Zm91bmRz"), Hash: hx(taskCardFixture(m.id, "", "Zm91bmRz").Hash()),
				Shows: []string{"Your cloud session takes part in rooms as you while it runs", "Session's key: " + m.id, "Approved until: 2026-12-27T00:00:00Z"}, Hides: []string{"Room:"}},
			{Name: "cloud task creating a room the page names", Record: namedTask{taskCardFixture(m.id, "", "Zm91bmRz"), "haze-creek"}, Hash: hx(taskCardFixture(m.id, "", "Zm91bmRz").Hash()),
				Hides: []string{"Room:", "haze-creek"}},
			{Name: "cloud task joining a named room", Record: namedTask{taskCardFixture(m.id, "room-a", ""), "haze-creek"}, Hash: hx(taskCardFixture(m.id, "room-a", "").Hash()),
				Shows: []string{"Room: haze-creek", "Room's identifier: room-a"}},
			{Name: "cloud task joining a room", Record: taskCardFixture(m.id, "room-a", ""), Hash: hx(taskCardFixture(m.id, "room-a", "").Hash()),
				Shows: []string{"Room: the room you chose", "Room's identifier: room-a"}},
			// The machine's own signature is not among the bytes, so the page hashes a record that
			// carries it as the daemon does (D-445, a machine's certificate is the custody record its
			// user's passkey signs).
			{Name: "custody, signed by its machine", Record: NewCustody(u.id(t), m.id, "laptop", 3, CustodyControlled).SignedBy(m.priv),
				Hash: hx(NewCustody(u.id(t), m.id, "laptop", 3, CustodyControlled).Hash()), Shows: []string{"Name: laptop"}},
			{Name: "restore", Record: restored, Hash: hx(restored.Hash()), Shows: []string{"signed together"}},
			// An act an assistant asked for that the user's message did not is said so before what it does
			// (D-482, a request the user's message did not make is put to the user as a question whose safe
			// answer is the easier one).
			{Name: "act approval, unasked", Record: unaskedApproval,
				Hash:  hx(unaskedApproval.Hash()),
				Shows: []string{"Warning: You never typed this", "Letting a colleague in to a room", "Who: Rachel", "Room: haze-creek"}},
			{Name: "act approval, removal that cuts the user off", Record: cutting, Hash: hx(cutting.Hash()),
				Shows: []string{"Removing a colleague from a room", "Who: Zoë", "Warning: You reach Sam in haze-creek only through Zoë, so you would be cut off from them too."}},
			{Name: "act approval, asked", Record: shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actForget, User: u.id(t), Subject: m.id, Challenge: "Yw", SubjectName: "Sam"}),
				Hash:  hx(shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actForget, User: u.id(t), Subject: m.id, Challenge: "Yw", SubjectName: "Sam"}).Hash()),
				Shows: []string{"Forgetting a colleague", "Who: Sam"}, Hides: []string{"Warning"}},
			// Acknowledging a newcomer to an enclave shares the user's turns with them, so the passkey
			// signs it (D-496, a change to who may read a room or whom the user trusts counts only with
			// its author's passkey on it).
			{Name: "act approval, acknowledging a newcomer", Record: shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actAck, User: u.id(t), Room: "room-a", Subject: m.id, Challenge: "Yw", SubjectName: "Nia", RoomName: "haze-creek"}),
				Hash:  hx(shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actAck, User: u.id(t), Room: "room-a", Subject: m.id, Challenge: "Yw", SubjectName: "Nia", RoomName: "haze-creek"}).Hash()),
				Shows: []string{"Sharing your turns in an enclave", "Who: Nia", "Room: haze-creek"}, Hides: []string{"Warning"}},
			// A colleague the user knows is invited from the room page's Make the link, the only button that
			// asks for it, so the line that names the click names that button.
			{Name: "act approval, inviting a known colleague from a page", Record: shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actInvite, User: u.id(t), Room: "room-a", Subject: m.id, Challenge: "Yw", SubjectName: "Nia", RoomName: "haze-creek", FromPage: true}),
				Hash:  hx(shownFixture(ActApproval{Scheme: actApprovalScheme, Act: actInvite, User: u.id(t), Room: "room-a", Subject: m.id, Challenge: "Yw", SubjectName: "Nia", RoomName: "haze-creek", FromPage: true}).Hash()),
				Shows: []string{"If you didn't just click Make the link, choose No"}, Hides: []string{"click Invite,"}},
			{Name: "cloud join", Record: NewCloudJoin(u.id(t), m.id, "room-a"), Hash: hx(NewCloudJoin(u.id(t), m.id, "room-a").Hash()),
				Shows: []string{"Your cloud session takes part in this room as you", "Room's identifier: room-a", "Session's key: " + m.id}},
			{Name: "cloud task's approving browser", Record: cloudSignIn, Hash: hx(cloudSignIn.Hash()),
				Shows: []string{"This browser shows your cloud session’s rooms", "Page: " + cloudSignIn.Page, "This browser's key: BPageKey", "Session's key: " + m.id}},
			{Name: "cloud task's approval", Record: taskApproval, Hash: hx(taskApproval.Hash()), Shows: []string{"signed together with one tap"}},
			{Name: "first run", Record: firstRunFixture(), Hash: hx(firstRunFixture().Hash()), Shows: []string{"signed together with one tap"}},
			{Name: "first run with a task", Record: firstRunTaskFixture(), Hash: hx(firstRunTaskFixture().Hash()), Shows: []string{"signed together"}},
			{Name: "link confirmation", Record: LinkConfirm{Scheme: linkConfirmScheme, Kind: "i", Subject: u.id(t), LinkHash: linkHashOf("eyJrIjoiaSJ9"), RoomHash: "cm9vbQ", Challenge: "Y2hhbGxlbmdl", At: 1767000000},
				Hash:  hx(LinkConfirm{Scheme: linkConfirmScheme, Kind: "i", Subject: u.id(t), LinkHash: linkHashOf("eyJrIjoiaSJ9"), RoomHash: "cm9vbQ", Challenge: "Y2hhbGxlbmdl", At: 1767000000}.Hash()),
				Shows: []string{"Accepting this invitation"}},
			{Name: "reply confirmation", Record: LinkConfirm{Scheme: linkConfirmScheme, Kind: "r", Subject: u.id(t), LinkHash: linkHashOf("eyJrIjoiciJ9"), RoomHash: "cm9vbQ"},
				Hash:  hx(LinkConfirm{Scheme: linkConfirmScheme, Kind: "r", Subject: u.id(t), LinkHash: linkHashOf("eyJrIjoiciJ9"), RoomHash: "cm9vbQ"}.Hash()),
				Shows: []string{"Accepting a reply to your invitation link"}},
			{Name: "invitation link, typed", Record: invite(false, false, false), Hash: hx(invite(false, false, false).Hash()),
				Shows: []string{"What: Invite someone to \u201chaze-creek\u201d", "For: Ben", "Room's identifier: room-a"}, Hides: []string{"Warning"}},
			{Name: "invitation link to a room a colleague named", Record: invite(true, false, false), Hash: hx(invite(true, false, false).Hash()),
				Shows: []string{"What: Invite someone to \u201chaze-creek\u201d"}, Hides: []string{"Warning"}},
			{Name: "invitation link from a page", Record: invite(false, false, true), Hash: hx(invite(false, false, true).Hash()),
				Shows: []string{"Asked from your page. If you didn't just click Make the link, choose No", "Invite someone to \u201chaze-creek\u201d"}, Hides: []string{"Warning"}},
			{Name: "invitation link asked for in words", Record: asked(true, false), Hash: hx(asked(true, false).Hash()),
				Shows: []string{"Asked: You did not type this. Your assistant asked for it"}, Hides: []string{"Warning"}},
			{Name: "invitation link typed as a command", Record: asked(false, true), Hash: hx(asked(false, true).Hash()),
				Shows: []string{"Asked by a command you typed. If you didn't just type it, choose No"}, Hides: []string{"Warning"}},
			{Name: "invitation link not asked for", Record: invite(false, true, false), Hash: hx(invite(false, true, false).Hash()),
				Shows: []string{"Warning: You never typed this", "Invite someone to \u201chaze-creek\u201d"}},
			{Name: "first run accepting an invitation", Record: FirstRun{Scheme: firstRunScheme, Custody: firstRunFixture().Custody, Accepts: firstRunTaskFixture().Task},
				Hash:  hx(FirstRun{Scheme: firstRunScheme, Custody: firstRunFixture().Custody, Accepts: firstRunTaskFixture().Task}.Hash()),
				Shows: []string{"signed together"}},
		},
		// A new passkey's public key, the user the page makes of it, and records sent before the
		// passkey existed, with the hash each has once the page fills in that user: only a custody
		// record with no user is filled in (D-309, a user's master key is a passkey for their domain's site).
		"templates": func() map[string]any {
			p := newSoftPasskey(t)
			spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			custody := NewCustody("", m.id, "laptop", 1, CustodyControlled)
			filledCustody := custody
			filledCustody.User = p.ID(t)
			return map[string]any{
				"spki": b64Strict.EncodeToString(spki), "site": testDomain, "user": p.ID(t),
				"fills": []map[string]any{
					{"template": custody, "hash": hx(filledCustody.Hash())},
				},
				// A custody record that names a user already, a removal and a first-run record are refused.
				"refuses": []any{NewCustody(u.id(t), m.id, "laptop", 1, CustodyControlled), r3, firstRunFixture()},
			}
		}(),
		// A sign-in, an address the page would return to, and whether the page signs it: only for
		// the hosted page it returns to (D-345).
		"signIns": [][3]any{
			{signIn, "https://k3x9.cogmer.ai/", true},
			{signIn, "https://other.cogmer.ai/", false},
			{signIn, "http://127.0.0.1:4782/identity", false},
			{r3, "http://127.0.0.1:4782/identity", true},
		},
		// Records no passkey signs, which the page refuses to encode: a removal of a cloud key under
		// scheme 4, a custody record that answers cloud, read by no release (D-438, a cloud session
		// speaks for its user only as a task their passkey approves), a custody record with no name
		// or no serial, one under scheme 6, which no release signed (D-058, a released signature
		// scheme is current while its records are read), a removal under scheme 3, which named rooms'
		// cutoffs in the clear, and a removal notice whose sealed cutoffs do not read (D-220, a removal
		// is a notice, and each room's cutoff is an event the user's machines post).
		"unsignable": []any{
			map[string]any{"scheme": 3, "user": u.id(t), "machine": m.id, "signerLevel": 3, "signer": u.id(t), "signerVersion": 0, "cutoffs": []any{}},
			map[string]any{"scheme": removalScheme, "user": u.id(t), "machine": m.id, "cutoffs": []any{map[string]any{"room": "AA", "last": "AA"}}},
			map[string]any{"scheme": 4, "user": u.id(t), "machine": m.id, "signerLevel": 3, "signer": u.id(t), "signerVersion": 0,
				"sessionCutoffs": []any{map[string]any{"room": "room-a", "session": m.id, "sequence": 3}}},
			map[string]any{"scheme": custodyScheme, "user": u.id(t), "machine": m.id, "name": "laptop", "serial": 1, "where": "cloud"},
			map[string]any{"scheme": custodyScheme, "user": u.id(t), "machine": m.id, "serial": 1, "where": "controlled"},
			map[string]any{"scheme": custodyScheme, "user": u.id(t), "machine": m.id, "name": "laptop", "serial": 0, "where": "controlled"},
			map[string]any{"scheme": 6, "user": u.id(t), "machine": m.id, "where": "controlled"},
			// An invitation's approval with no salt could be shown with nothing beside it and keep the hash.
			inviteUnsalted,
		},
		// Records the page signs for no page that sends it here, in mode=sign: a cloud session's
		// joining and task, a first-run record and a restore record, which name only hashes (D-397).
		"elsewhere": [][2]any{
			{map[string]any{"scheme": firstRunScheme, "custody": hx(r3.Hash())}, true},
			{map[string]any{"scheme": restoreScheme, "custody": hx(r3.Hash()), "retires": hx(r3.Hash())}, true},
			{map[string]any{"scheme": 7}, true},
			{ret, true},
			{r3, false},
			// A link's confirmation is signed only on the link's own page, which puts its clock's time
			// on it, so that no page hands the passkey a confirmation dated past a later forgetting
			// (D-498).
			{LinkConfirm{Scheme: linkConfirmScheme, Kind: "i", Subject: u.id(t), LinkHash: linkHashOf("eyJrIjoiaSJ9"), RoomHash: "cm9vbQ", Challenge: "Yw", At: 4102444800}, true},
			{map[string]any{"scheme": 8}, true},
			{taskApproval, true},
			{cloudSignIn, true},
			{newCustody, false},
			{signIn, false},
		},
		// A restored machine's custody record and the retirement of its old key, and the restore
		// record's hash the page builds of them, or nil when it refuses the pair: a retirement of the
		// same key, a removal not marked as a retirement, a retirement of another user (D-397).
		"restores": [][3]any{
			{newCustody, ret, hx(restored.Hash())},
			{newCustody, func() Removal { r, _ := NewRetirement(u.id(t), m.id); return r }(), nil},
			{newCustody, r3, nil},
			{newCustody, func() Removal { r, _ := NewRetirement(newPasskeyUser(t, "eve").id(t), old.id); return r }(), nil},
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
	if err := dir.Publish(user, m.d.id.Passkey, []Hosting{ann, bob}, nil, m.d.ownFiling(), nil); err != nil {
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
	return FirstRun{Scheme: firstRunScheme, Custody: HashString([32]byte{2})}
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
// to its start instead. The account service adding a hosted machine to an identity is offered the
// user's passkey alone, and is the one page besides the user's own machines that join mode returns to
// (D-439, a user with an identity gets a hosted machine through the account service). The page asks
// the browser to forget a passkey it made that then signs nothing, and forgets none when no passkey
// was made. A first run started from a cloud task signs the task's approval with the sign-in of the
// browser the task's page was open in, and signs no sign-in kept for another task (D-460, one passkey
// tap approves a cloud task and signs in the browser that approves it). web/sign/sign.test.mjs runs
// the page's own script under node, when node is installed.
func TestTheSigningPageAsksWhetherTheUserIsNewInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the signing page's script cannot run here")
	}
	cmd := exec.Command(node, "--test", "--test-reporter=tap", "sign.test.mjs")
	cmd.Dir = filepath.Join("..", "..", "web", "sign")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 24") {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// The signing page puts the action first and keeps what it discloses below it, inside the one control
// that is closed when the page opens, and every fact of those paragraphs is on the page: who serves it
// and sees the user's network address, what its script chooses, the list fetched once a day and the
// wake host (D-428, the passkey pages put the action first, and what they disclose below it behind
// one control).
func TestTheSigningPageKeepsWhoSeesTheUsersAddressBehindOneControl(t *testing.T) {
	page := strings.Join(strings.Fields(string(mustRead(t, filepath.Join("..", "..", "web", "sign", "index.html")))), " ")
	about := strings.Index(page, `<details id="about" class="about"> <summary>About this page: who serves it and what they can see</summary>`)
	end := -1
	if about >= 0 {
		end = strings.Index(page[about:], "</details>") + about
	}
	if about < 0 || end < about {
		t.Fatal("the signing page has no closed control named for who serves it and what they can see")
	}
	// The keys of the records the passkey signs are in a control of their own beneath the cards, closed
	// when the page opens and before the button (D-459, a signing card names only what the user
	// recognizes, with every key behind one closed control).
	tech := strings.Index(page, `<details id="tech" class="about" hidden> <summary>Technical details</summary>`)
	if action := strings.Index(page, `id="go"`); tech < 0 || tech > action || strings.Contains(page[tech:action], " open") {
		t.Error("the signing page has no closed control for the records' technical details above its button")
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
		"it has that operator's wake host start the machine: it asks <code class=\"wake\">wake.cogmer.ai</code> itself for a machine that <code class=\"domain\">cogmer.ai</code> hosts",
		"it asks <code class=\"relay\">relay.cogmer.ai</code>, which passes the request on to that operator's relay and wake host. Each sees your network address.",
	} {
		if !strings.Contains(inside, said) {
			t.Errorf("the signing page's control does not say %q", said)
		}
	}
}

// identityPageRunner runs the identity page's own script under node, in a stand-in for the browser
// whose daemon answers /identity/state with the state in the file given, opened at the hash given,
// and prints what the page shows once it has loaded.
const identityPageRunner = `const fs = require('fs'), vm = require('vm');
const [page, stateFile, hash] = process.argv.slice(2);
const html = fs.readFileSync(page, 'utf8');
const script = html.slice(html.indexOf('<script>') + 8, html.lastIndexOf('</script>'));
const state = JSON.parse(fs.readFileSync(stateFile, 'utf8'));
const els = {};
const text = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
globalThis.document = {
  getElementById: (id) => (els[id] ??= { id, innerHTML: '', onclick: null, value: '' }),
  createElement: () => { const o = { innerHTML: '' }; Object.defineProperty(o, 'textContent', { set(v) { o.innerHTML = text(v); } }); return o; },
  querySelectorAll: () => [],
};
globalThis.location = { hash: hash || '', pathname: '/identity', origin: 'http://127.0.0.1:4782' };
globalThis.history = { replaceState() {} };
globalThis.fetch = async () => ({ ok: true, json: async () => state, text: async () => '' });
vm.runInThisContext(script);
// The steps view asks the daemon again every few seconds, so the runner ends once it has printed.
setTimeout(() => { process.stdout.write(els.stage.innerHTML, () => process.exit(0)); }, 50);
`

// showIdentityPage runs the identity page's script under node with the daemon's state given and the
// page opened at hash, and gives what the page shows with its spaces folded, or skips without node.
func showIdentityPage(t *testing.T, state, hash string) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the identity page's script cannot run here")
	}
	dir := t.TempDir()
	page, stateFile, runner := filepath.Join(dir, "identity.html"), filepath.Join(dir, "state.json"), filepath.Join(dir, "run.cjs")
	for f, b := range map[string]string{page: identityPageSrc, stateFile: state, runner: identityPageRunner} {
		if err := os.WriteFile(f, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := exec.Command(node, runner, page, stateFile, hash).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, raw)
	}
	return strings.Join(strings.Fields(string(raw)), " ")
}

// The identity page of a machine with no user puts the action first, a heading naming the kind of
// computer, the machine's name and the button, and keeps what it discloses below it, inside one
// control closed when the page opens, as the signing page does (D-428, the passkey pages put the
// action first, and what they disclose below it behind one control). Every fact of the
// disclosure is under it, with the wake host and the relay of this machine's own domain, which
// the daemon names, and the page asks the user to save the passkey where it syncs before the
// browser asks where to.
func TestTheIdentityPagePutsTheActionBeforeWhatItDisclosesInNode(t *testing.T) {
	m := newMachine(t)
	shown := showIdentityPage(t, m.local(t, "/identity/state", struct{}{}, nil), "")
	kind := machineKind(runtime.GOOS, false)
	if kind == "" {
		kind = "computer"
	}
	if !strings.Contains(shown, "<h1>Make this "+kind+" yours in cogmer</h1>") {
		t.Errorf("the identity page's heading does not name this %s:\n%s", kind, shown)
	}
	about := strings.Index(shown, `<details class="about"><summary>About this step: who serves the passkey page and what they can see</summary>`)
	end := strings.Index(shown, "</details>")
	if about < 0 || end < about {
		t.Fatalf("the identity page has no closed control named for who serves the passkey page and what they can see:\n%s", shown)
	}
	for _, before := range []string{`id="machine"`, `id="make"`,
		"If your browser asks where to save your passkey, choose "} {
		if at := strings.Index(shown, before); at < 0 || at > about {
			t.Errorf("the identity page does not show %q before what it discloses", before)
		}
	}
	inside := shown[about:end]
	for _, said := range []string{
		"<h2>Your passkey</h2>", "<h2>Who sees your network address</h2>", "<h2>What this machine fetches</h2>",
		"which your device makes and keeps, and syncs to your other devices. Nobody, cogmer included, can copy it.",
		"your passkey confirms that this machine is yours and runs on a computer you control, which your colleagues are shown",
		"Their machines check it before they share a room with this one.",
		"If you already use cogmer, one of your machines then adds this one.",
		"asks the name your colleagues will see, then makes your passkey, and a second tap confirms that this machine is yours.",
		"If example.test is ever lost, no passkey made under it can sign again.",
		"Whoever runs example.test serves the next page and sees your network address.",
		"Once a day this machine fetches from example.test the list of hosting operators cogmer has revoked, and whether example.test offers hosted machines.",
		"asks <code>wake.example.test</code> itself for a machine that example.test hosts",
		"each see this machine's network address",
	} {
		if !strings.Contains(inside, said) {
			t.Errorf("the identity page's control does not say %q", said)
		}
	}
	if strings.Contains(shown, "wake.cogmer.ai") {
		t.Error("the identity page of a machine whose domain is example.test names wake.cogmer.ai")
	}
	for _, c := range []struct {
		goos      string
		elsewhere bool
		want      string
	}{{"darwin", false, "Mac"}, {"windows", false, "Windows PC"}, {"linux", false, "Linux machine"}, {"darwin", true, ""}, {"plan9", false, ""}} {
		if got := machineKind(c.goos, c.elsewhere); got != c.want {
			t.Errorf("machineKind(%s, %v) = %q, want %q", c.goos, c.elsewhere, got, c.want)
		}
	}
}

// The machines page's card for adding a machine says what to do on the other computer and gives the
// line that installs cogmer, which comes, on a machine that has not read its domain's distribution,
// from the repository this machine's plugin is published from, which the plugin names in the
// daemon's environment, and no line where it named none (D-437, the machines page gives the line
// that installs the plugin from its own distribution repository). Nothing on the
// identity page speaks of a price or of anything being free, so that a change to what hosting costs
// changes no text here.
func TestTheMachinesPageGivesTheInstallLineOfItsOwnDistributionInNode(t *testing.T) {
	if regexp.MustCompile(`(?i)\bfree\b|\$[0-9]|\bprice|\btrial\b`).MatchString(identityPageSrc) {
		t.Error("the identity page speaks of a price or of something free")
	}
	m := newMachine(t)
	shownWith := func(repo string) string {
		t.Setenv(distributionVar, repo)
		var st map[string]any
		if err := json.Unmarshal([]byte(m.local(t, "/identity/state", struct{}{}, nil)), &st); err != nil {
			t.Fatal(err)
		}
		st["hasUser"], st["passkey"], st["displayName"], st["userName"] = true, true, "Ann", "ann"
		raw, _ := json.Marshal(st)
		return showIdentityPage(t, string(raw), "#machines")
	}
	shown := shownWith("example-owner/example-plugin")
	for _, said := range []string{
		`<div class="card" id="addMachine"><h2>Add a machine</h2> <h3>Another computer of yours</h3>`,
		"Install cogmer there, send <code>/cogmer:start</code> in Claude Code there, and continue with your passkey on the page it opens.",
		"Keep this computer on until the new one shows up in your machines above, since a machine of yours that is on lets the new one in.",
		`<button type="button" id="copyInstall" data-copy="curl -fsSL https://raw.githubusercontent.com/example-owner/example-plugin/main/install.sh | sh">Copy install line</button>`,
	} {
		if !strings.Contains(shown, said) {
			t.Errorf("the machines page does not show %q:\n%s", said, shown)
		}
	}
	if strings.Contains(shown, "Blue-Rocket/cogmer-plugin") {
		t.Error("the machines page names a repository other than the plugin's own")
	}
	for _, repo := range []string{"", "not a repository", "owner/name; rm -rf ~", "owner/name/extra"} {
		if strings.Contains(shownWith(repo), `id="copyInstall"`) {
			t.Errorf("the machines page offers an install line for the repository %q", repo)
		}
	}
}

// The signing pages and the daemon's identity page load nothing from another origin, the logo
// included, so that no other service sees the user's network address when a page opens (D-428). The
// one thing a page's styles load is a font, at a path of the page's own origin (D-430, pages load
// the brand's typefaces from their own origin).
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
// and from nowhere else, and change nothing else the pages' policies allow (D-430, pages load the
// brand's typefaces from their own origin).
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
// signing page, each with its font type and no sniffing, and serves nothing else there (D-430, pages
// load the brand's typefaces from their own origin).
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
		"<li>What you ask ${assistant} in the room's session, with any image you paste, and what it answers.</li>",
		"<li>Nothing from a session of yours that is not in the room.</li>",
		"Open it, and confirm it with your passkey only if it reached you from ${esc(name)}, in the chat or email you sent the invitation to.",
		"doneLine('Room made', '')", "doneLine('Invitation made', 'for ' + name)",
		"at === 3 ? Name + ' is added to the room' : Name + ' is in the room'",
		"together: ['You are working together',", "Ask it what ${esc(name)} has been working on.",
		"if(n.step !== 'together') setTimeout(() => followSteps(kind, shownStep), 3000);",
		"try { state = await post('/identity/state'); } catch(e){}",
		"if(state && state.pending){ pendingDone(kind, Date.now() + 60000); return; }",
		"The tap that makes your identity also approves it: it will ${esc(p.act)}, once, and then runs by itself.",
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

// taskCardFixture is a cloud task's certificate for the page to show, of the task's key, a room it joins
// and the nonce of a room it founds.
func taskCardFixture(session, room, founds string) CloudTask {
	return CloudTask{Scheme: cloudTaskScheme, Session: session, Expires: "2026-12-27T00:00:00Z", Room: room, Founds: founds}
}

// The identity page escapes quotes in what it puts in an attribute, such as a machine's name in its
// field's value or a link in a button's data-copy, so that no text the page shows ends the attribute
// early.
func TestTheIdentityPageEscapesQuotesInAttributesInNode(t *testing.T) {
	m := newMachine(t)
	var st map[string]any
	if err := json.Unmarshal([]byte(m.local(t, "/identity/state", struct{}{}, nil)), &st); err != nil {
		t.Fatal(err)
	}
	st["hostname"] = `a"b'c`
	raw, _ := json.Marshal(st)
	shown := showIdentityPage(t, string(raw), "")
	if !strings.Contains(shown, `value="a&quot;b&#39;c"`) {
		t.Errorf("the identity page puts the machine's name in its field as:\n%s", shown)
	}
}

// shownFixture is an act's approval with a fixed salt and the digest of what the page shows beside it.
func shownFixture(a ActApproval) ActApproval {
	a.Salt = "c2FsdA"
	return a.withShown()
}
