//go:build docker

package main

import (
	"strings"
	"testing"
	"time"
)

// TestContainerAChainOfInvitationsSharesEveryTurn runs this tree's binary on four machines: Tara
// lets Ben and Cleo in to a room by invitation links, and Cleo lets Dev in by one, so each user
// verified only the users their links joined them to. Every user's turn reaches every other user's
// session, and a user who did not verify its writer is given it with the name the writer's
// neighbour in the chain gave them and how they came in (D-470, a room accepts the people its
// verified members verified).
func TestContainerAChainOfInvitationsSharesEveryTurn(t *testing.T) {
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
		eventually(t, 90*time.Second, by.name+"'s offer reaching "+to.name, func() (bool, string) {
			out, err := by.cli(sessions[by], "invite", toCalled)
			if err != nil {
				return false, err.Error()
			}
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
