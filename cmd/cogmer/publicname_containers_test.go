//go:build docker

package main

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

// ipOf is the address m has on its cluster's network, which the edge logs a connection from.
func (m *box) ipOf() string {
	m.c.t.Helper()
	out, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", m.container).Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		m.c.t.Fatalf("the address of %s: %v %q", m.name, err, out)
	}
	return strings.TrimSpace(string(out))
}

// sharedRoomWithHosted has alice create a room, invite bob and bob join it, and has each one's
// turn reach the other.
func sharedRoomWithHosted(t *testing.T, alice, bob *box) string {
	t.Helper()
	pairBoxes(t, alice, bob, "bob", "alice")
	room := alice.createRoom("alice-1")
	if out := alice.mustCLI("alice-1", "invite", "bob"); !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach bob:\n%s", out)
	}
	bob.joinAs(t, "bob-1", room)
	mustSee(t, "bob", handOver(t, room, alice, "alice-1", bob, "bob-1", "alice says hello to the hosted machine"), "alice says hello to the hosted machine")
	mustSee(t, "alice", handOver(t, room, bob, "bob-1", alice, "alice-1", "the hosted machine answers alice"), "the hosted machine answers alice")
	return room
}

// peerConnectionsFrom is the edge's lines for peer connections from m to the public name of a
// machine the operator of domain hosts.
func peerConnectionsFrom(c *cluster, m *box, domain string) []string {
	var lines []string
	from := "from " + m.ipOf() + ":"
	for _, line := range strings.Split(c.edgeLog(), "\n") {
		if strings.Contains(line, from) && strings.Contains(line, `name "`+hostedLabel+"."+domain+`" peer true`) {
			lines = append(lines, line)
		}
	}
	return lines
}

// A colleague whose user is on the domain of a hosted machine's operator dials the machine at
// its public name, through the domain's edge, which passes the connection unread to the
// machine's peer listener, and the two share a room (D-338, a dialer reaches a machine through
// the relay by its key, and first at a public name when it knows one).
func TestContainerAColleagueOnTheOperatorsDomainReachesAHostedMachineAtItsPublicName(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	alice := c.startWith("alice", img, noWake)
	alice.createUser("Alice", "alice-laptop")
	bob := startHostedUser(t, c, img, "bob-hosted", "Bob", testDomain)
	c.servePublicName(bob, testDomain)
	room := sharedRoomWithHosted(t, alice, bob)
	// Alice's machine first dialed bob's through the relay, before it held his machine's
	// certificates, and keeps to the relay for ten minutes after a dial that went that way. That
	// is remembered only in memory, so a restarted daemon dials the name first.
	alice.restart(img)

	eventually(t, 90*time.Second, "alice's machine dialing bob's hosted machine at its public name", func() (bool, string) {
		alice.turn("alice-1", "alice probes the hosted machine", "noted")
		lines := peerConnectionsFrom(c, alice, testDomain)
		for _, l := range lines {
			if strings.Contains(l, `routed to "`+bob.name+`:4783"`) {
				return true, ""
			}
		}
		return false, "the edge passed no peer connection from alice to bob's public name:\n" + tail(c.edgeLog(), 20)
	})
	got := handOver(t, room, alice, "alice-1", bob, "bob-1", "alice says this once she dials the public name")
	mustSee(t, "bob", got, "alice says this once she dials the public name")
}

// A colleague whose user is on another domain never dials a hosted machine's public name, since
// a sandbox reaches only names under its user's domain, and reaches the machine through the relay
// of the colleague's own domain, which forwards the dial to the relay of the machine's (D-408, a
// daemon reaches a machine on another domain through its own domain's relay, which forwards to
// that domain's relay).
func TestContainerAColleagueOnAnotherDomainReachesAHostedMachineThroughTheRelays(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	alice := c.startWith("alice", img, noWake, "COGMER_DOMAIN="+otherDomain)
	p := newSoftPasskey(t)
	p.domain, p.rpID, p.origin = otherDomain, otherDomain, signBase(otherDomain)
	if user := alice.createUserWith(p, "Alice", "alice-laptop"); !strings.HasSuffix(user, "@"+otherDomain) {
		t.Fatalf("alice's user is %s, not one of %s", user, otherDomain)
	}
	bob := startHostedUser(t, c, img, "bob-hosted", "Bob", testDomain)
	c.servePublicName(bob, testDomain)
	sharedRoomWithHosted(t, alice, bob)

	if lines := peerConnectionsFrom(c, alice, testDomain); len(lines) != 0 {
		t.Fatalf("alice's machine dialed the public name of a machine on another domain:\n%s", strings.Join(lines, "\n"))
	}
	forwarded := false
	for _, q := range c.relays[otherDomain].requests() {
		if strings.HasPrefix(q, "/dial?") && strings.Contains(q, "via="+testDomain) {
			forwarded = true
		}
	}
	if !forwarded {
		t.Fatalf("alice's relay was asked no dial to forward to %s: %v", testDomain, c.relays[otherDomain].requests())
	}
}
