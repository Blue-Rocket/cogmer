//go:build docker

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestContainerAChainOfInvitationsSharesEveryTurn runs this tree's binary on four machines: Tara
// lets Ben and Cleo in to a room by invitation links, and Cleo lets Dev in by one, so each user
// verified only the users their links joined them to. Every user's turn reaches every other user's
// session, and a user who did not verify its writer is given it with the name the writer's
// neighbour in the chain gave them and how they came in (D-470, a room accepts the people its
// verified members verified).
func TestContainerAChainOfInvitationsSharesEveryTurn(t *testing.T) {
	cr := newChainCluster(t)
	tara, ben, cleo, dev, sessions := cr.tara, cr.ben, cr.cleo, cr.dev, cr.sessions
	says := cr.says
	given := cr.given
	all := []*box{tara, ben, cleo, dev}
	want := map[*box]map[string]string{
		dev:  {says[ben]: "ben letInBy tara", says[tara]: "tara letIn cleo"},
		tara: {says[dev]: "dev letInBy cleo"},
		ben:  {says[cleo]: "cleo letInBy tara", says[dev]: "dev letInBy cleo"},
	}
	for _, to := range all {
		given[to] = append(given[to], to.turn(sessions[to], "what is new?", "nothing"))
		for from, text := range says {
			if from == to {
				continue
			}
			var tr injectedTurnSeen
			found := false
			for _, block := range given[to] {
				if tr, found = findTurn(block, text); found {
					break
				}
			}
			if !found {
				t.Fatalf("%s's sessions were never given %q; they were given:\n%s", to.name, text, strings.Join(given[to], "\n---\n"))
			}
			vouched := ""
			if tr.VouchedAs != nil {
				vouched = tr.VouchedAs.Name + " " + tr.VouchedAs.How + " " + tr.VouchedAs.By
			}
			if w, ok := want[to][text]; ok && (tr.Verified || vouched != w) {
				t.Errorf("%s was given %q as verified %v, vouched as %q, want %q", to.name, text, tr.Verified, vouched, w)
			}
		}
	}
}

// chainCluster is four machines running this tree's binary in a room Tara made, which she let Ben
// and Cleo in to by invitation links, and to which Cleo let Dev in by one, with a turn of each user's
// reached every other user's machine.
type chainCluster struct {
	tara, ben, cleo, dev *box
	sessions             map[*box]string
	name                 string
	says                 map[*box]string
	given                map[*box][]string
}

func newChainCluster(t *testing.T) *chainCluster {
	t.Helper()
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	tara, ben, cleo, dev := c.start("tara", img), c.start("ben", img), c.start("cleo", img), c.start("dev", img)
	tara.createUser("Tara", "tara-laptop")
	ben.createUser("Ben", "ben-desktop")
	cleo.createUser("Cleo", "cleo-laptop")
	dev.createUser("Dev", "dev-desktop")
	pairBoxes(t, tara, ben, "ben", "tara")
	pairBoxes(t, tara, cleo, "cleo", "tara")
	pairBoxes(t, cleo, dev, "dev", "cleo")

	sessions := map[*box]string{tara: "session-tara", ben: "session-ben", cleo: "session-cleo", dev: "session-dev"}
	name := tara.createRoom(sessions[tara])
	join := func(by, to *box, toCalled string) {
		t.Helper()
		// The invitation completes with the inviting user's passkey, whose approval it carries to every
		// machine (D-478; D-496, a change to who may read a room or whom the user trusts counts only with
		// its author's passkey on it).
		eventually(t, 90*time.Second, by.name+"'s offer reaching "+to.name, func() (bool, string) {
			out := by.invite(sessions[by], toCalled)
			return strings.Contains(out, "Told them"), out
		})
		if out := to.mustCLI(sessions[to], "join", name); !strings.Contains(out, "joined "+name) {
			t.Fatalf("%s did not join %s:\n%s", to.name, name, out)
		}
	}
	join(tara, ben, "ben")
	join(tara, cleo, "cleo")
	// Cleo lets Dev in once her machine holds the room's events, so that her invitation is a change
	// to the room's one guest list.
	tara.turn(sessions[tara], "tara opens the room", "noted")
	eventually(t, 90*time.Second, "the room's events reaching cleo", func() (bool, string) {
		return cleo.viewHas(name, "tara opens the room"), "not in cleo's view"
	})
	join(cleo, dev, "dev")

	says := map[*box]string{tara: "tara says the schema is merged", ben: "ben says the tests pass",
		cleo: "cleo says the deploy is green", dev: "dev says the docs are up"}
	// A session is given each turn once, at whichever of its prompts comes first after the turn
	// arrives, so every block a session is given is kept.
	given := map[*box][]string{}
	for m, text := range says {
		given[m] = append(given[m], m.turn(sessions[m], text, "noted: "+text))
	}
	all := []*box{tara, ben, cleo, dev}
	for _, to := range all {
		for from, text := range says {
			if from == to {
				continue
			}
			eventually(t, 120*time.Second, from.name+"'s turn reaching "+to.name, func() (bool, string) {
				return to.viewHas(name, text), "not in the view"
			})
		}
	}
	return &chainCluster{tara: tara, ben: ben, cleo: cleo, dev: dev, sessions: sessions, name: name, says: says, given: given}
}

// TestContainerAGuestCutOffByARevocationIsToldWhyAndAnInvitationLinkLetsThemBackIn runs the chain of
// four machines, has Tara revoke Cleo, through whom Dev reached Tara and Ben, and Dev's machine learns
// of it from Tara's and Ben's, which refuse it: Dev's page names the break and Dev's session is told
// once. Tara then invites Dev by link: Dev's page gives the reply, though Dev holds the room, says he
// is let in only once Tara confirms it, and new turns pass both ways again (D-483, a guest whose chain
// a revocation broke is told why by the machines that refuse them) (D-404, an invitation link and its
// reply verify two colleagues over a channel they trust, with no call).
func TestContainerAGuestCutOffByARevocationIsToldWhyAndAnInvitationLinkLetsThemBackIn(t *testing.T) {
	cr := newChainCluster(t)
	tara, ben, dev, sessions, name := cr.tara, cr.ben, cr.dev, cr.sessions, cr.name
	// The revocation completes once Tara approves it with her passkey (D-478, an act that changes who
	// may read a room or whom the user knows completes only on the user's passkey or a colleague's own
	// act).
	if out := tara.mustCLI(sessions[tara], "revoke", "cleo"); !strings.Contains(out, "approve it with your passkey") {
		t.Fatalf("Tara's revocation of Cleo does not wait for the passkey:\n%s", out)
	}
	if done := tara.approveActs(); !strings.Contains(done, "may no longer enter") {
		t.Fatalf("Tara's approved revocation of Cleo said:\n%s", done)
	}
	type broken struct {
		Through   string   `json:"through"`
		Names     []string `json:"names"`
		RevokedBy []string `json:"revokedBy"`
	}
	chainsBroken := func(m *box) []broken {
		raw, err := m.drive("stream", "/stream?room="+name, nil)
		if err != nil {
			t.Fatalf("%s: reading the view: %v", m.name, err)
		}
		var st struct {
			ChainsBroken []broken `json:"chainsBroken"`
		}
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatalf("%s: the view did not read: %v", m.name, err)
		}
		return st.ChainsBroken
	}
	eventually(t, 120*time.Second, "Dev's page naming the broken chain", func() (bool, string) {
		b := chainsBroken(dev)
		return len(b) == 1 && b[0].Through == "cleo" && strings.Join(b[0].Names, ",") == "ben,tara" && strings.Join(b[0].RevokedBy, ",") == "tara", fmt.Sprintf("%+v", b)
	})
	told := dev.turn(sessions[dev], "is everyone still getting what I write?", "checking")
	if !strings.Contains(told, `"tara" removed "cleo" from this session's room`) {
		t.Errorf("Dev's session was not told the chain broke:\n%s", told)
	}
	if again := dev.turn(sessions[dev], "anything new?", "no"); strings.Contains(again, `removed "cleo" from this session's room`) {
		t.Errorf("Dev's session was told of the break twice:\n%s", again)
	}

	out := tara.mustCLI(sessions[tara], "invite", "dev")
	invitation := invitationLinkLine.FindString(out)
	if invitation == "" {
		t.Fatalf("Tara's invitation of Dev printed no link:\n%s", out)
	}
	var res linkResult
	dev.confirmLink(t, invitation, linkKindInvitation, &res)
	if res.Error != "" || res.Reply == "" || res.In {
		t.Fatalf("Dev's confirmation of Tara's invitation gave %+v", res)
	}
	if a := linkAskOn(t, dev, invitation); a.Accepted == nil || a.Accepted.In || a.Accepted.Reply != res.Reply {
		t.Fatalf("Dev's page, opened again before Tara confirmed the reply, shows %+v", a.Accepted)
	}
	var added linkResult
	tara.confirmLink(t, res.Reply, linkKindReply, &added)
	if added.Error != "" || added.Added != "dev" {
		t.Fatalf("Tara's confirmation of Dev's reply gave %+v", added)
	}
	eventually(t, 120*time.Second, "Dev's page saying Tara let him in", func() (bool, string) {
		a := linkAskOn(t, dev, invitation)
		return a.Accepted != nil && a.Accepted.In, fmt.Sprintf("%+v", a.Accepted)
	})
	dev.turn(sessions[dev], "dev says after the new link", "noted")
	ben.turn(sessions[ben], "ben says after the new link", "noted")
	for _, to := range []*box{tara, ben} {
		eventually(t, 120*time.Second, "Dev's new turn reaching "+to.name, func() (bool, string) {
			return to.viewHas(name, "dev says after the new link"), "not in the view"
		})
	}
	eventually(t, 120*time.Second, "Ben's new turn reaching Dev", func() (bool, string) {
		return dev.viewHas(name, "ben says after the new link"), "not in the view"
	})
	for _, m := range []*box{tara, ben, dev} {
		if b := chainsBroken(m); len(b) != 0 {
			t.Errorf("%s's page still names a broken chain: %+v", m.name, b)
		}
	}
}

// linkAskOn is what m's machine answers a page that opens link, as the browser asks it before the
// passkey's tap.
func linkAskOn(t *testing.T, m *box, link string) linkAsk {
	t.Helper()
	pub, err := PublicFromPeerID(machineKeyOn(t, m))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, m.c.relayDialURL(m.passkey.domain, relayKey(pub), relayProtoNoise), dialOptions())
	if err != nil {
		t.Fatalf("dialing %s through the relay: %v", m.name, err)
	}
	page := openPageSession(t, ctx, ws, pub)
	open, _ := json.Marshal(linkOpenLine{Credential: boxCredential, Link: link})
	page.line("link " + string(open))
	status, body := page.reply()
	var ask linkOpenAnswer
	if status != "200" || json.Unmarshal(body, &ask) != nil {
		t.Fatalf("%s answered the link's page %s %s", m.name, status, body)
	}
	return ask.Ask
}
