package main

import (
	"errors"
	"testing"
	"time"
)

// renewed is the chain of the fixture's session after its key is renewed from the chain old, signed
// by from, to the key to, certified by the fixture's cloud key until expires.
func (f *joinFixture) renewed(t *testing.T, old Chain, from, to stateKey, expires time.Time) Chain {
	t.Helper()
	cert := CertifySession(stateKeyFrom("cloud-user/cloud").priv, f.u.id(), to.pub, expires)
	next := old
	next.Session = &cert
	next.Joins = nil
	next.Handovers, next.EarlierJoins = handOverChain(&old, from.priv, cert, time.Now())
	return next
}

// checkAs is the colleague's judgment of an act of signer in room with chain c.
func (f *joinFixture) checkAs(c Chain, signer, room string) error {
	link, err := f.m.checkLiveChain(f.u.id(), signer, c, time.Now())
	if err != nil {
		return err
	}
	return f.m.checkJoined(f.u.id(), link, &c, room)
}

// A renewed cloud session key takes part in the rooms its predecessor was approved for, through each
// renewal, and in no other: the chain carries the earlier key's join record behind a handover that key
// signed, and a colleague that keeps the earlier record needs only the handover (D-383, a renewed
// cloud session key takes part in the rooms its predecessor was approved for, by a handover the
// predecessor signs).
func TestARenewedCloudSessionKeyTakesPartWhereItsPredecessorWasApproved(t *testing.T) {
	f := newJoinFixture(t)
	joined := f.chain
	joined.Joins = []CloudJoin{testJoin(t, f.u.p.key, f.u.id(), f.session.id, "room-a")}
	k1, k2 := stateKeyFrom("cloud-user/session-1"), stateKeyFrom("cloud-user/session-2")
	first := f.renewed(t, joined, f.session, k1, time.Now().Add(2*time.Hour))
	if len(first.Handovers) != 1 || len(first.EarlierJoins) != 1 {
		t.Fatalf("the renewed chain carries %d handovers and %d earlier records", len(first.Handovers), len(first.EarlierJoins))
	}
	if err := f.checkAs(first, k1.id, "room-a"); err != nil {
		t.Fatalf("the renewed key was refused in the room its predecessor was approved for: %v", err)
	}
	if err := f.checkAs(first, k1.id, "room-b"); !errors.Is(err, errNotJoined) {
		t.Errorf("the renewed key was let into a room its predecessor was not approved for: %v", err)
	}
	second := f.renewed(t, first, k1, k2, time.Now().Add(3*time.Hour))
	if err := f.checkAs(second, k2.id, "room-a"); err != nil {
		t.Errorf("a key renewed twice was refused: %v", err)
	}

	// A colleague that keeps the first key's record needs only the handovers.
	if err := f.m.StoreChain(joined); err != nil {
		t.Fatal(err)
	}
	bare := second
	bare.EarlierJoins = nil
	if err := f.checkAs(bare, k2.id, "room-a"); err != nil {
		t.Errorf("a colleague keeping the earlier key's record refused the handed-over key: %v", err)
	}
}

// A key with no join record hands no room over, and a handover verifies only as the giving key's
// signature, to the next key, from a key whose certificate ran while it signed: each other chain is
// refused (D-383).
func TestAHandoverFromAKeyWithNoJoinRecordAdmitsNothing(t *testing.T) {
	f := newJoinFixture(t)
	k1 := stateKeyFrom("cloud-user/session-1")
	cloudKey := stateKeyFrom("cloud-user/cloud")
	if hs, js := handOverChain(&f.chain, f.session.priv, CertifySession(cloudKey.priv, f.u.id(), k1.pub, time.Now().Add(time.Hour)), time.Now()); hs != nil || js != nil {
		t.Errorf("a key with no join record handed over %d handovers and %d records", len(hs), len(js))
	}

	// A handover a key with no record signs, carried by hand, lets the new key into nothing.
	cert := CertifySession(cloudKey.priv, f.u.id(), k1.pub, time.Now().Add(time.Hour))
	forged := f.chain
	forged.Session = &cert
	forged.Handovers = []SessionHandover{HandOver(f.session.priv, *f.chain.Session, k1.id)}
	if err := f.checkAs(forged, k1.id, "room-a"); !errors.Is(err, errNotJoined) {
		t.Fatalf("a handover from a key with no join record admitted the new key, or failed otherwise: %v", err)
	}

	joined := f.chain
	joined.Joins = []CloudJoin{testJoin(t, f.u.p.key, f.u.id(), f.session.id, "room-a")}
	good := f.renewed(t, joined, f.session, k1, time.Now().Add(time.Hour))
	other := stateKeyFrom("cloud-user/someone")
	bad := map[string]func(c *Chain){
		"signed by another key": func(c *Chain) {
			c.Handovers = []SessionHandover{HandOver(other.priv, *f.chain.Session, k1.id)}
		},
		"to another key": func(c *Chain) {
			c.Handovers = []SessionHandover{HandOver(f.session.priv, *f.chain.Session, other.id)}
		},
		"whose earlier record names a key no handover leads from": func(c *Chain) {
			c.EarlierJoins = []CloudJoin{testJoin(t, f.u.p.key, f.u.id(), other.id, "room-a")}
		},
		"to a key certified a day after the giving key's ran out": func(c *Chain) {
			late := CertifySession(cloudKey.priv, f.u.id(), k1.pub, time.Now().Add(26*time.Hour))
			c.Session = &late
		},
		"under a scheme this build does not know": func(c *Chain) {
			h := c.Handovers[0]
			h.Scheme = sessionHandoverScheme + 1
			c.Handovers = []SessionHandover{h}
		},
	}
	for name, change := range bad {
		c := good
		c.Handovers = append([]SessionHandover{}, good.Handovers...)
		change(&c)
		if err := f.checkAs(c, k1.id, "room-a"); err == nil || errors.Is(err, errNotJoined) {
			t.Errorf("a chain with a handover %s was not refused as a bad chain: %v", name, err)
		}
	}

	// A key whose certificate has run out hands nothing over.
	expired := joined
	gone := CertifySession(cloudKey.priv, f.u.id(), f.session.pub, time.Now().Add(-time.Minute))
	expired.Session = &gone
	if hs, _ := handOverChain(&expired, f.session.priv, cert, time.Now()); hs != nil {
		t.Error("a key whose certificate had run out handed the session over")
	}
}

// A removal of the cloud key cuts off a handed-over key as it does any other session key: the chain
// is refused for a live act, and the new key's turns count for nothing past the cutoff the removal
// names for it, whatever it names for the key that handed over (D-250, a removal of a cloud key names
// a cutoff for each of its session keys in each room).
func TestAHandedOverKeyIsCutOffByTheCloudKeysRemoval(t *testing.T) {
	k0, k1 := stateKeyFrom("cloud-cutoff/s0"), stateKeyFrom("cloud-cutoff/s1")
	st, c := cloudState(t, func(u *stateUser, c stateKey) Removal {
		return mustRemoveCloud(t, u.sharedKey(1), LevelShared, 1, u.id(), c.id, SessionCutoff{"a", k0.id, 4})
	})
	u := newStateUser("cloud-cutoff")
	cert0 := CertifySession(c.priv, u.id(), k0.pub, time.Now().Add(time.Hour))
	cert1 := CertifySession(c.priv, u.id(), k1.pub, time.Now().Add(2*time.Hour))
	chain := Chain{Shared: u.share(1), Machine: u.certify(1, c, KindCloud, "web", 2), Session: &cert1,
		Handovers: []SessionHandover{HandOver(k0.priv, cert0, k1.id)}}
	if _, err := st.CheckEvent(chain, k1.id); err != nil {
		t.Fatalf("the handed-over key's chain does not verify: %v", err)
	}
	if _, err := st.Check(chain, k1.id); err == nil {
		t.Error("a handed-over key under a removed cloud key was let act")
	}
	checkCounts(t, st, c.id, []countCase{{k0.id, "a", 4, true}, {k1.id, "a", 1, false}})
}
