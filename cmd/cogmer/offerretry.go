package main

import (
	"log"
	"time"
)

// --- an offer sent until a machine of the colleague takes it ---
//
// The offer that tells a colleague they were let in is owed from the moment the inviting user
// confirms the reply, and recorded as owed before it is first sent, so that neither a colleague
// whose machines were all away nor a restart of the inviting machine loses it. The inviting machine
// sends it again while it runs, until one of the colleague's machines answers that it took the
// offer or asks for the room, or the invitation's time ends (D-105, an invitation is delivered to a
// paired guest as an offer over the paired channel). Until then the room's page says that it is
// waiting.

// owedOffersSchema keeps each offer owed to a colleague, with when it stops being owed and when it
// was last sent.
const owedOffersSchema = `
CREATE TABLE IF NOT EXISTS offers_owed (
  peer         TEXT NOT NULL,
  room_id      TEXT NOT NULL,
  until        TEXT NOT NULL,
  owed_at      TEXT NOT NULL,
  attempted_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (peer, room_id)
);
`

// offerRetryEvery is how long the inviting machine waits after sending an owed offer before it
// sends it again, so that a colleague's hosted machine is not woken more often than that.
const offerRetryEvery = time.Minute

// oweOffer records that peer is owed the offer of room until until.
func (m *Membership) oweOffer(peer, room string, until time.Time) error {
	_, err := m.db.Exec(`INSERT INTO offers_owed (peer, room_id, until, owed_at) VALUES (?,?,?,?)
		ON CONFLICT(peer, room_id) DO UPDATE SET until = MAX(offers_owed.until, excluded.until)`,
		peer, room, until.UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339))
	return err
}

// offerDelivered records that peer has the offer of room, or no longer needs it.
func (m *Membership) offerDelivered(peer, room string) {
	if _, err := m.db.Exec(`DELETE FROM offers_owed WHERE peer = ? AND room_id = ?`, peer, room); err != nil {
		log.Printf("offer: could not record that %s has the offer of a room: %v", PeerName(peer), err)
	}
}

// offerAttempted records that the offer of room was just sent to peer and not taken.
func (m *Membership) offerAttempted(peer, room string, at time.Time) {
	if _, err := m.db.Exec(`UPDATE offers_owed SET attempted_at = ? WHERE peer = ? AND room_id = ?`,
		at.UTC().Format(time.RFC3339), peer, room); err != nil {
		log.Printf("offer: could not record a failed offer to %s: %v", PeerName(peer), err)
	}
}

// offerWaiting reports whether peer is owed the offer of room.
func (m *Membership) offerWaiting(peer, room string) bool {
	var n int
	err := m.db.QueryRow(`SELECT COUNT(*) FROM offers_owed WHERE peer = ? AND room_id = ? AND until > ?`,
		peer, room, time.Now().UTC().Format(time.RFC3339)).Scan(&n)
	return err == nil && n > 0
}

// anyOfferOwed reports whether any offer is owed, so that a hosted machine that owes one is woken to
// send it, for as long after it was first owed as any other record counts there (D-351, a hosted
// machine keeps a file that says whether any machine lacks what it holds).
func (m *Membership) anyOfferOwed(now time.Time) bool {
	var n int
	err := m.db.QueryRow(`SELECT COUNT(*) FROM offers_owed WHERE until > ? AND owed_at > ?`,
		now.UTC().Format(time.RFC3339), now.Add(-owedPushFor).UTC().Format(time.RFC3339)).Scan(&n)
	return err != nil || n > 0
}

type owedOffer struct {
	peer, room string
	until      time.Time
	attempted  time.Time
}

func (m *Membership) owedOffers() []owedOffer {
	rows, err := m.db.Query(`SELECT peer, room_id, until, attempted_at FROM offers_owed`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []owedOffer
	for rows.Next() {
		var o owedOffer
		var until, at string
		if rows.Scan(&o.peer, &o.room, &until, &at) != nil {
			continue
		}
		o.until, _ = time.Parse(time.RFC3339, until)
		o.attempted, _ = time.Parse(time.RFC3339, at)
		out = append(out, o)
	}
	return out
}

// offerRoom owes peer the offer of r for as long as an invitation link stays open, counted from now,
// and sends it. Every offer goes this way, so that one none of the colleague's machines takes is sent
// again by sendOwedOffers (D-105, an invitation is delivered to a paired guest as an offer over the
// paired channel). It returns the error of a send none of the colleague's machines took.
func (d *Daemon) offerRoom(peerID string, r Room) error {
	if err := d.members.oweOffer(peerID, r.RoomID, time.Now().Add(linkInvitationTTL)); err != nil {
		log.Printf("offer: the offer of %s to %s was not recorded as owed: %v", r.RoomName, PeerName(peerID), err)
	}
	d.owedChanged()
	if err := d.deliverOffer(peerID, r); err != nil {
		d.members.offerAttempted(peerID, r.RoomID, time.Now())
		log.Printf("offer: could not tell %s about %s (%v); this machine sends it again until a machine of theirs takes it",
			PeerName(peerID), r.RoomName, err)
		return err
	}
	d.members.offerDelivered(peerID, r.RoomID)
	d.owedChanged()
	d.notify()
	return nil
}

// deliverPending offers peer every room that admits them. Called when the inviting user confirms a
// colleague's reply: the sequence a host expects, invite then verify, produces the room at the end of
// it rather than a silent one in the middle (D-105).
func (d *Daemon) deliverPending(peerID string) {
	for _, r := range d.members.RoomsAdmitting(peerID) {
		_ = d.offerRoom(peerID, r)
	}
}

// sendOwedOffers sends again each owed offer last sent more than offerRetryEvery ago, and forgets one
// whose invitation's time has ended or whose room no longer admits the colleague. One pass runs at a
// time, in the background, since a colleague's hosted machine may take a while to wake.
func (d *Daemon) sendOwedOffers(now time.Time) {
	if !d.sendingOffers.CompareAndSwap(false, true) {
		return
	}
	owed := d.members.owedOffers()
	if len(owed) == 0 {
		d.sendingOffers.Store(false)
		return
	}
	d.inBackground(func() {
		defer d.sendingOffers.Store(false)
		changed := false
		for _, o := range owed {
			if now.Sub(o.attempted) < offerRetryEvery {
				continue
			}
			room, admits := Room{}, false
			for _, r := range d.members.RoomsAdmitting(o.peer) {
				if r.RoomID == o.room {
					room, admits = r, true
				}
			}
			if !admits || !now.Before(o.until) {
				d.members.offerDelivered(o.peer, o.room)
				changed = true
				continue
			}
			if err := d.deliverOffer(o.peer, room); err != nil {
				d.members.offerAttempted(o.peer, o.room, time.Now())
				continue
			}
			log.Printf("offer: %s took the offer of %s", PeerName(o.peer), room.RoomName)
			d.members.offerDelivered(o.peer, o.room)
			changed = true
		}
		if changed {
			d.owedChanged()
			d.notify()
		}
	})
}
