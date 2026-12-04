package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The wire format must not mention the agent that produced an event. A session
// identifier says where a turn came from; that it is currently a Claude Code
// session is a fact about the adapter, not about the protocol.
func TestWireFormatNamesNoAgent(t *testing.T) {
	buf, err := json.Marshal(toWire(Event{
		EventID: "e", PeerID: "ed25519:x", RoomID: "r", OriginSessionID: "s",
		EventType: EventUserPrompt, Content: "hi",
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"claude", "Claude", "anthropic"} {
		if strings.Contains(string(buf), leak) {
			t.Errorf("wire format mentions %q: %s", leak, buf)
		}
	}
	if !strings.Contains(string(buf), `"originSessionId"`) {
		t.Errorf("wire format lost the session field: %s", buf)
	}
}

// Round-tripping must not quietly drop a field, which is the failure a separate
// wire type exists to make visible rather than prevent.
func TestWireRoundTripPreservesEverything(t *testing.T) {
	in := Event{
		EventID: "e1", PeerID: "ed25519:abc", PeerSequence: 7, RoomID: "r1",
		Timestamp: "2026-09-17T00:00:00Z", UserID: "david", UserDisplayName: "David",
		MachineID: "m", OriginSessionID: "sess", EventType: EventAssistantMessage,
		Content: "text", Metadata: json.RawMessage(`{"toolCalls":2}`), Signature: "sig",
	}
	out := fromWire(toWire(in))
	a, _ := json.Marshal(in)
	b, _ := json.Marshal(out)
	if string(a) != string(b) {
		t.Errorf("round trip changed the event:\n in: %s\nout: %s", a, b)
	}
	// A field added to the stored event and forgotten in the mapping would show
	// up here as a shorter encoding, which is the whole point of the split.
	if strings.Count(string(b), `":`) != strings.Count(string(a), `":`) {
		t.Error("round trip dropped a field")
	}
}

// A signature covers field values, so a peer on a different protocol version may
// be signing something else entirely. Guessing is worse than refusing.
func TestProtocolVersionIsCarried(t *testing.T) {
	buf, _ := json.Marshal(syncResponse{Protocol: wireVersion, RoomID: "r"})
	if !strings.Contains(string(buf), `"protocol":`) {
		t.Errorf("sync response carries no protocol version: %s", buf)
	}
}

// The scheme must survive storage and the wire, or recording it accomplishes
// nothing: a receiver that does not know which scheme an event was signed under
// cannot verify it after a scheme is added.
func TestSigVersionSurvivesTheRoundTrip(t *testing.T) {
	e := Event{EventID: "e1", PeerID: "ed25519:x", EventType: EventUserPrompt,
		Content: "hi", Signature: "sig", SigVersion: 2}
	if got := fromWire(toWire(e)).SigVersion; got != 2 {
		t.Errorf("wire round trip gave scheme %d, want 2", got)
	}

	// A peer on an older build omits the field entirely. That must read as v2 --
	// the scheme in use before the field existed -- not as "unknown".
	var w wireEvent
	if err := json.Unmarshal([]byte(`{"eventId":"e1","peerId":"ed25519:x","signature":"sig"}`), &w); err != nil {
		t.Fatal(err)
	}
	if got := fromWire(w).SigVersion; got != 0 {
		t.Errorf("an omitted sigVersion became %d; it must stay 0 so it reads as v2", got)
	}
}

// Upgrading must not be a flag day. Two people pair daily; requiring both to
// upgrade in the same moment means the room goes silent until they do, and the
// failure names a version rather than saying what to do.
func TestAnOlderProtocolIsStillRead(t *testing.T) {
	for _, v := range []int{minWireVersion, wireVersion} {
		if !speaks(v) {
			t.Errorf("protocol v%d is refused; this build reads v%d to v%d", v, minWireVersion, wireVersion)
		}
	}
	// Zero means a peer predating the field, which spoke v1.
	if minWireVersion > 1 && speaks(0) {
		t.Error("an absent version was read as current rather than as v1")
	}
	// A version from the future is refused, because its events may not mean what
	// this build would take them to mean.
	if speaks(wireVersion + 1) {
		t.Errorf("protocol v%d was accepted by a build that speaks v%d", wireVersion+1, wireVersion)
	}
}

// An endpoint carries how to reach it, and the only kind a machine is reached at is a relay
// address (D-342, a machine is reached through its domain's relay or at a hosted machine's
// certified public name). A TCP address or an overlay address, which a machine of an earlier
// release recorded, is refused by name, so that it is never dialed.
func TestEndpointsCarryTheirTransport(t *testing.T) {
	for _, c := range []struct{ in, value string }{
		{"cr://AAAA", "AAAA"},
		{"cr://AAAA@relay.example.org", "AAAA@relay.example.org"},
	} {
		got, err := ParseEndpoint(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if got.Scheme != schemeRelay || got.Value != c.value || got.String() != c.in {
			t.Errorf("%q parsed as %s/%s, want %s/%s", c.in, got.Scheme, got.Value, schemeRelay, c.value)
		}
	}
	for _, bad := range []string{"", "   ", "carrier-pigeon://somewhere", "cr://", "198.51.100.7:4783", "tcp://198.51.100.7:4783", "tc://tcpGFwWCCcd6msMC"} {
		if _, err := ParseEndpoint(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// A transport this build does not dial is refused by name, not dialed as though it were an
// address.
func TestAnUnreachableTransportIsRefusedByName(t *testing.T) {
	for _, addr := range []string{"tc://whatever", "tcp://198.51.100.7:4783", "198.51.100.7:4783"} {
		_, err := clientFor(addr, time.Second, nil)
		if err == nil {
			t.Fatalf("a client was built for %s", addr)
		}
		if !strings.Contains(err.Error(), "relay address") {
			t.Errorf("the refusal of %s does not say a machine is reached only at its relay address: %v", addr, err)
		}
	}
}

// A relay address on another domain is longer than a log line can show beside what a person is
// reading, and appears in every reachability message.
func TestEndpointsAreReadableInLogs(t *testing.T) {
	long := "cr://" + strings.Repeat("x", 43) + "@relay.a-long-domain-name.example.org"
	short := shortEndpoint(long)
	if len(short) > 48 {
		t.Errorf("a logged endpoint is %d characters: %s", len(short), short)
	}
	if !strings.Contains(short, fmt.Sprint(len(long))) {
		t.Errorf("the short form hides how much was elided: %s", short)
	}
	// Something unparseable is passed through rather than swallowed: a log line
	// is where a malformed endpoint should be visible, not hidden.
	if got := shortEndpoint("not an endpoint"); got != "not an endpoint" {
		t.Errorf("an unparseable endpoint became %q", got)
	}
}
