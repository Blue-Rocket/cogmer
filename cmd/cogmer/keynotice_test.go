package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func putNoticeRecord(t *testing.T, m *Membership, kind, user string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.PutIdentityRecord(kind, user, raw); err != nil {
		t.Fatal(err)
	}
}

// A machine tells the user of each new shared key that reaches it, says when it is not
// certified under it, says what it disowns, shows it once in each Claude Code session,
// and stops once the user dismisses it there (D-311, each of the user's machines tells
// the user when a new shared key is certified). Keys it held when it first looked are
// not announced.
func TestEachNewSharedKeyIsToldUntilTheUserDismissesIt(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	u := newPasskeyUser(t, "ann")
	laptop := stateKeyFrom("ann/laptop")
	c1 := u.cert(t, "one", nil, nil)
	mc := u.certify(t, "one", 1, laptop, "laptop", 1)
	putNoticeRecord(t, m, RecordShared, u.id(t), c1)
	putNoticeRecord(t, m, RecordMachine, u.id(t), mc)
	id := &Identity{PeerID: laptop.id, User: u.id(t), Chain: &Chain{Shared: c1, Machine: mc}}
	d.id = id

	if got := m.KeyNotices(id); len(got) != 0 {
		t.Fatalf("a key held when the machine first looked was announced: %+v", got)
	}
	c2 := u.cert(t, "two", &c1, nil)
	putNoticeRecord(t, m, RecordShared, u.id(t), c2)
	got := m.KeyNotices(id)
	if len(got) != 1 || got[0].Version != 2 || !got[0].Suspended || got[0].Disowns != 0 {
		t.Fatalf("notices %+v, want version 2 with this machine suspended", got)
	}
	for _, want := range []string{"version 2", "suspended until you add it again", "If you did not make this key"} {
		if !strings.Contains(got[0].Text, want) {
			t.Errorf("the notice does not say %q: %s", want, got[0].Text)
		}
	}

	if d.keyNoticeForSession(codexHost{}, "s1") != "" {
		t.Error("a host that shows no hook line was given the notice")
	}
	if d.keyNoticeForSession(claudeHost{}, "s1") == "" {
		t.Fatal("the first prompt of a session was not given the notice")
	}
	if d.keyNoticeForSession(claudeHost{}, "s1") != "" {
		t.Error("the notice was given twice in one session")
	}
	if d.keyNoticeForSession(claudeHost{}, "s2") == "" {
		t.Error("another session was not given the notice")
	}

	if err := m.DismissKeyNotice(id.User, got[0].Hash); err != nil {
		t.Fatal(err)
	}
	if got := m.KeyNotices(id); len(got) != 0 {
		t.Fatalf("a dismissed notice is still told: %+v", got)
	}

	h2 := c2.Hash()
	c3 := u.cert(t, "three", &c2, &h2)
	putNoticeRecord(t, m, RecordShared, u.id(t), c3)
	got = m.KeyNotices(id)
	if len(got) != 1 || got[0].Version != 3 || got[0].Disowns != 2 || !strings.Contains(got[0].Text, "disowns the key of version 2") {
		t.Fatalf("the notice of a disowning key is %+v", got)
	}
	if d.keyNoticeForSession(claudeHost{}, "s1") == "" {
		t.Error("a later key has no notice of its own in a session told of the one before")
	}
}
