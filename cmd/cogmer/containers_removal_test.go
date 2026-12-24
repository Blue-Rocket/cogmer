//go:build docker

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// signOnBox has p sign every record m's page sends to the signing page, as the signing page does
// for the user's tap, and decodes m's last answer into out.
func signOnBox(t *testing.T, m *box, p *softPasskey, page passkeyPage, out any) {
	t.Helper()
	signThrough(t, p, page.Credential, page, func(s passkeySigned) []byte {
		raw, _ := json.Marshal(s)
		reply, err := m.drive("post", "/identity/passkey/signed", raw)
		if err != nil {
			t.Fatalf("%s: the signed record was refused: %v", m.name, err)
		}
		return []byte(reply)
	}, out)
}

// removeOnBox has m's page remove machine with req, which names it, and has the user's passkey
// sign the notice, and returns what the page is told once it is signed.
func removeOnBox(t *testing.T, m *box, req removeRequest) identityResult {
	t.Helper()
	var page passkeyPage
	m.mustPost("/machines/remove", req, &page)
	if page.Status != "sign" || page.Error != "" {
		t.Fatalf("%s's page was not sent to the signing page to remove %s: %+v", m.name, PeerName(req.Machine), page)
	}
	var res identityResult
	signOnBox(t, m, m.passkey, page, &res)
	return res
}

// machinesOn is what m's identity page lists of its user's machines, by key.
func machinesOn(t *testing.T, m *box) map[string]machineView {
	t.Helper()
	var st identityState
	m.mustPost("/identity/state", struct{}{}, &st)
	out := map[string]machineView{}
	for _, x := range st.Machines {
		out[x.Machine] = x
	}
	return out
}

// markedOn says whether the room's page on m shows the turn whose content is text, and why it
// does not count when it is marked. It reads what the page itself is sent, since the room's raw
// events carry no mark.
func markedOn(t *testing.T, m *box, room, text string) (seen bool, marked string) {
	t.Helper()
	var st struct {
		Events []struct {
			Content string `json:"content"`
			Marked  string `json:"marked"`
		} `json:"events"`
	}
	if err := json.Unmarshal([]byte(m.snapshotOf(room)), &st); err != nil {
		t.Fatalf("%s: the page's view of %s did not read: %v", m.name, room, err)
	}
	for _, e := range st.Events {
		if e.Content == text {
			return true, e.Marked
		}
	}
	return false, ""
}

// TestContainerARemovedMachineStopsCountingAndTheDefaultHandsOver runs this tree's binary with
// one user on three machines in separate containers, the laptop their default, sharing a room
// with a colleague. The spare is lost: it goes off the network, and the laptop's page removes it
// with one tap of the passkey, saying someone else could use it and keeping its turns up to the
// last one the laptop holds (D-220, a removal is a notice, and each room's cutoff is an event the
// user's machines post). The colleague is away during the removal, and whoever holds the spare
// brings it back and writes while the user's other machines are away, so the colleague takes that
// turn before hearing of the removal. Once the colleague hears of it, the turn is marked in the
// colleague's view and reaches no session, the laptop refuses it, and the turn from before counts. Then the desk's page removes the laptop, the default, with the desk chosen as the
// next default and the laptop in the user's hands (D-443, the user's first machine is their
// default machine until the user designates another): the desk becomes the default, the laptop
// is asked to erase its key and does, the colleague's turns go on reaching the desk with the
// laptop gone, and the laptop, started again, holds no user.
func TestContainerARemovedMachineStopsCountingAndTheDefaultHandsOver(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	laptop := c.start("alice-laptop", img)
	laptop.createUser("Alice", "alice-laptop")
	desk := c.start("alice-desk", img)
	addBoxMachine(t, laptop, desk, "alice-desk")
	spare := c.start("alice-spare", img)
	addBoxMachine(t, laptop, spare, "alice-spare")
	tablet := c.start("alice-tablet", img)
	addBoxMachine(t, laptop, tablet, "alice-tablet")
	bob := c.start("bob", img)
	bob.createUser("Bob", "bob-desktop")
	pairBoxes(t, laptop, bob, "bob", "alice")
	room := laptop.createRoom("laptop-1")
	if out := laptop.mustCLI("laptop-1", "invite", "bob"); !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach bob:\n%s", out)
	}
	if out := bob.mustCLI("bob-1", "join", room); !strings.Contains(out, "joined "+room) {
		t.Fatalf("bob did not join %s:\n%s", room, out)
	}
	for _, m := range []*box{desk, spare} {
		// The user's room list reaches another of their machines by replication, and join by
		// name reads this machine's copy of it, so the join waits until the copy holds the room.
		eventually(t, 90*time.Second, m.name+" listing "+room, func() (bool, string) {
			raw, err := m.drive("get", "/rooms", nil)
			if err != nil {
				return false, err.Error()
			}
			var list []roomSummary
			if err := json.Unmarshal([]byte(raw), &list); err != nil {
				return false, raw
			}
			for _, s := range list {
				if s.Name == room {
					return true, ""
				}
			}
			return false, raw
		})
		if out := m.mustCLI(m.name+"-1", "join", room); !strings.Contains(out, "joined "+room) {
			t.Fatalf("%s did not join %s:\n%s", m.name, room, out)
		}
	}
	laptopKey, deskKey, spareKey := machineKeyOn(t, laptop), machineKeyOn(t, desk), machineKeyOn(t, spare)
	tabletKey := machineKeyOn(t, tablet)
	for _, m := range []*box{laptop, desk} {
		eventually(t, 60*time.Second, m.name+" listing four machines with the laptop the default", func() (bool, string) {
			ms := machinesOn(t, m)
			return len(ms) == 4 && ms[laptopKey].Default, toJSON(ms)
		})
	}

	const before, after = "SPARE BEFORE IT WAS LOST", "SPARE AFTER IT WAS TAKEN"
	spare.turn("alice-spare-1", before, "noted")
	for _, m := range []*box{laptop, bob} {
		eventually(t, 90*time.Second, "the spare's turn reaching "+m.name, func() (bool, string) {
			return m.viewHas(room, before), "not in the view"
		})
	}

	// The spare is lost, and bob is away. The laptop's page removes the spare, keeping its turns up
	// to the last one the laptop holds, since the user knows those were theirs.
	spare.disconnect()
	bob.disconnect()
	var prop removeProposeResponse
	laptop.mustPost("/machines/remove/propose", removeRequest{Machine: spareKey, Answer: removeOthersCanUse}, &prop)
	if prop.Error != "" || prop.AsksNextDefault {
		t.Fatalf("the proposal to remove the spare: %+v", prop)
	}
	cutoffs := map[string]int64{}
	for _, r := range prop.Rooms {
		if r.RoomName == room || r.Room == room {
			cutoffs[r.Room] = r.Last
		}
	}
	if len(cutoffs) != 1 {
		t.Fatalf("the laptop's page offers no cutoff in %s for the spare: %+v", room, prop.Rooms)
	}
	if res := removeOnBox(t, laptop, removeRequest{Machine: spareKey, Answer: removeOthersCanUse, Cutoffs: cutoffs}); res.Status != "removed" {
		t.Fatalf("removing the spare was answered %+v", res)
	}
	// A removed machine's turns are held from every assistant until the room says where they stop
	// counting, so the spare's earlier turn counting again on the laptop and the desk shows that the
	// room's cutoff reached both.
	for _, m := range []*box{laptop, desk} {
		eventually(t, 120*time.Second, m.name+" no longer listing the spare, and holding its cutoff", func() (bool, string) {
			_, listed := machinesOn(t, m)[spareKey]
			seen, marked := markedOn(t, m, room, before)
			return !listed && seen && marked == "", fmt.Sprintf("listed %v, earlier turn seen %v marked %q", listed, seen, marked)
		})
	}

	// Whoever holds the spare brings it back while the laptop and the desk are away, and writes as
	// the user. Bob, who has not yet heard of the removal, takes the turn as the user's. When the
	// laptop and the desk come back, bob learns of the removal and of the room's cutoff, and marks
	// the turn, and the laptop, offered it by bob, refuses to store it or holds it marked. The desk
	// takes the room's turns from the laptop, so it is offered nothing to judge. A turn merely
	// absent everywhere would show nothing, since the removal also stops the spare reaching anyone.
	laptop.disconnect()
	desk.disconnect()
	tablet.disconnect()
	spare.connect()
	bob.connect()
	spare.turn("alice-spare-1", after, "noted")
	eventually(t, 120*time.Second, "the spare's later turn reaching bob before bob hears of the removal", func() (bool, string) {
		return bob.viewHas(room, after), "not in bob's view:\n" + tail(bob.logs(), 15)
	})
	const refusedPastCutoff = "the machine that signed them is removed past its cutoff"
	logFrom := len(laptop.logs())
	laptop.connect()
	desk.connect()
	tablet.connect()
	eventually(t, 180*time.Second, "bob marking the spare's later turn", func() (bool, string) {
		_, marked := markedOn(t, bob, room, after)
		return marked == "from a removed machine", fmt.Sprintf("marked %q", marked)
	})
	eventually(t, 120*time.Second, "the spare's later turn refused or marked on the laptop", func() (bool, string) {
		if seen, marked := markedOn(t, laptop, room, after); seen {
			return marked != "", "seen unmarked"
		}
		logs := laptop.logs()
		return strings.Contains(logs[logFrom:], refusedPastCutoff), "neither refused nor in the view:\n" + tail(logs, 15)
	})
	for _, m := range []*box{laptop, desk, bob} {
		if seen, marked := markedOn(t, m, room, after); seen && marked == "" {
			t.Errorf("on %s the spare's turn from after its removal counts", m.name)
		}
		if seen, marked := markedOn(t, m, room, before); !seen || marked != "" {
			t.Errorf("on %s the spare's turn from before the cutoff is seen %v, marked %q", m.name, seen, marked)
		}
	}
	for _, s := range []struct {
		m       *box
		session string
	}{{laptop, "laptop-1"}, {bob, "bob-1"}, {desk, "alice-desk-1"}} {
		if _, given := findTurn(s.m.turn(s.session, "anything new?", "no"), after); given {
			t.Errorf("%s's session was given the removed spare's turn", s.m.name)
		}
	}
	const fromBob = "BOB AFTER THE SPARE WAS REMOVED"
	bob.turn("bob-1", fromBob, "noted")
	eventually(t, 90*time.Second, "bob's turn reaching the laptop", func() (bool, string) {
		return laptop.viewHas(room, fromBob), "not in the laptop's view"
	})
	time.Sleep(10 * time.Second)
	if spare.viewHas(room, fromBob) {
		t.Error("the removed spare was still given bob's turn")
	}

	// The user once made the tablet their default and then the laptop again. The tablet signed its
	// own copy of the designation naming it, which outlives the laptop's removal, so a removal whose
	// next default went unheeded would leave the tablet the default, not the desk.
	designate := func(machine string, name string) {
		var res identityResult
		laptop.mustPost("/machines/default", designateRequest{Machine: machine}, &res)
		if res.Error != "" {
			t.Fatalf("making %s the default: %+v", name, res)
		}
		for _, m := range []*box{laptop, desk, tablet} {
			eventually(t, 90*time.Second, m.name+" listing "+name+" as the default", func() (bool, string) {
				ms := machinesOn(t, m)
				return ms[machine].Default, toJSON(ms)
			})
		}
	}
	designate(tabletKey, "the tablet")
	time.Sleep(10 * time.Second)
	designate(laptopKey, "the laptop")

	// The desk's page removes the laptop, the default, in the user's hands, with the desk chosen.
	laptop.turn("laptop-1", "LAPTOP BEFORE IT IS RETIRED", "noted")
	eventually(t, 90*time.Second, "the laptop's turn reaching the desk", func() (bool, string) {
		return desk.viewHas(room, "LAPTOP BEFORE IT IS RETIRED"), "not in the desk's view"
	})
	desk.mustPost("/machines/remove/propose", removeRequest{Machine: laptopKey, Answer: removeHeld}, &prop)
	if !prop.AsksNextDefault {
		t.Fatalf("removing the default does not ask for the next default: %+v", prop)
	}
	offered := map[string]bool{}
	for _, ch := range prop.NextDefaults {
		offered[ch.Machine] = true
	}
	if !offered[deskKey] || offered[spareKey] || offered[laptopKey] {
		t.Fatalf("the next defaults offered are %+v: the desk missing, or a removed machine offered", prop.NextDefaults)
	}
	var refused passkeyPage
	desk.mustPost("/machines/remove", removeRequest{Machine: laptopKey, Answer: removeHeld}, &refused)
	if refused.Status == "sign" {
		t.Fatal("a removal of the default naming no next default was sent to the signing page")
	}
	if res := removeOnBox(t, desk, removeRequest{Machine: laptopKey, Answer: removeHeld, NextDefault: deskKey}); res.Status != "removed" {
		t.Fatalf("removing the laptop was answered %+v", res)
	}
	for _, m := range []*box{desk, tablet} {
		eventually(t, 90*time.Second, m.name+" listing the desk as the default with the laptop gone", func() (bool, string) {
			ms := machinesOn(t, m)
			_, listed := ms[laptopKey]
			return !listed && ms[deskKey].Default && !ms[tabletKey].Default, toJSON(ms)
		})
	}
	eventually(t, 120*time.Second, "the laptop erasing its key", func() (bool, string) {
		return strings.Contains(laptop.logs(), "retire: erased this machine's keys"), tail(laptop.logs(), 20)
	})
	laptop.end("stop")

	const whileGone = "BOB WITH ALICE'S LAPTOP RETIRED"
	bob.turn("bob-1", whileGone, "noted")
	eventually(t, 120*time.Second, "bob's turn reaching the desk, now the default", func() (bool, string) {
		return desk.viewHas(room, whileGone), "not in the desk's view"
	})
	if _, given := findTurn(desk.turn("alice-desk-1", "anything new?", "no"), whileGone); !given {
		t.Error("the desk's session was not given bob's turn after the laptop was retired")
	}

	files := laptop.stateFiles()
	for f := range files {
		if strings.HasSuffix(f, "/identity.key") || strings.HasSuffix(f, "/identity.json") {
			t.Errorf("the retired laptop still holds %s", f)
		}
	}
	laptop.run(img)
	var st identityState
	laptop.mustPost("/identity/state", struct{}{}, &st)
	if st.HasUser {
		t.Errorf("the retired laptop, started again, still holds a user: %+v", st)
	}
}
