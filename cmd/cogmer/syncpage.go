package main

import (
	"sort"
)

// A poll is answered a page at a time (D-366, a sync answer carries a bounded page of
// events and the asker asks again from what it then holds). A poll of a wire version before
// the one that pages is answered with this version and no events, which tells its user to
// upgrade, since that version would answer or expect a whole room at once.
//
// The page holds the changes to the guest list first, since the receiver judges every other event by the list
// they make (D-235, a room's one guest list), and then the
// other events in the order the room lists them, each signer's from the sequence after the
// one the asker holds, so that every signer's part of a page continues the asker's run.
// The asker stores the page and asks again from what it then holds, until an answer says
// nothing more is waiting.

// The bounds of a page, which a test makes small.
var (
	syncPageEvents = 500
	syncPageBytes  = 2 << 20
)

// syncAnswerLimit is the most a poll reads of one answer, as a backstop against a peer
// that answers a whole room in one. Past it the answer is refused, and the room is asked
// of the other machines that hold it.
var syncAnswerLimit int64 = 32 << 20

// pageChunk is how many events of one signer are read from the store at a time while a
// page is cut, so that a page never reads more of a signer than it can send.
const pageChunk = 64

// eventSize is what an event counts for against a page's bytes: its text, its metadata
// and its certificate chain, which are what grow with a turn.
func eventSize(e *Event) int {
	n := len(e.Content) + len(e.Metadata) + 300
	if e.Chain != nil {
		n += 600
	}
	return n
}

// signerCursor reads one signer's events after a sequence, a chunk at a time.
type signerCursor struct {
	s      *Store
	room   string
	signer string
	after  int64
	buf    []Event
	done   bool
	// capped says the cursor stops after the sequence until (D-377).
	capped bool
	until  int64
	// whole says the cursor stops at the first row that holds only an outline, for an asker
	// that takes events whole (D-441, an event is signed over a digest of its text and
	// metadata, so that its outline verifies without them). Sending the events past it would
	// leave the asker a gap that every later poll asks across again.
	whole bool
}

func (c *signerCursor) head() (*Event, error) {
	if len(c.buf) == 0 && !c.done {
		rows, err := c.s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? AND signer = ?
			AND peer_sequence > ? AND event_type NOT IN `+structureTypesSQL+`
			ORDER BY peer_sequence LIMIT ?`,
			c.room, c.signer, c.after, pageChunk)
		if err != nil {
			return nil, err
		}
		evs, err := scanEvents(rows)
		if err != nil {
			return nil, err
		}
		c.buf = evs
		if len(evs) < pageChunk {
			c.done = true
		}
		if len(evs) > 0 {
			c.after = evs[len(evs)-1].PeerSequence
		}
	}
	if len(c.buf) == 0 {
		return nil, nil
	}
	if c.capped && c.buf[0].PeerSequence > c.until || c.whole && c.buf[0].Outline {
		c.buf, c.done = nil, true
		return nil, nil
	}
	return &c.buf[0], nil
}

// EventsPage is a page of what an asker that holds have is missing from room: the changes
// to the guest list after have, then the other events, each signer's from the sequence
// from[signer] names when it is past have, merged in the room's order. more says that
// events were left out.
func (s *Store) EventsPage(room string, have, from map[string]int64) ([]Event, bool, error) {
	return s.EventsPageUntil(room, have, from, nil)
}

// pageForm is what of a room a page carries for its asker.
type pageForm int

const (
	// pageWhole is every event whole, for an asker that holds the room's turns. A signer's
	// events stop at the first this machine holds only as an outline.
	pageWhole pageForm = iota
	// pageOutlines is the room's structure whole and every other event as an outline, for a
	// machine of this machine's user that holds the room's structure apart from its turns
	// (D-442, every non-cloud machine of a user holds the structure of the user's ordinary
	// rooms).
	pageOutlines
	// pageStructure is the room's structure alone, which is all a machine that holds only
	// the structure serves an asker that takes events whole.
	pageStructure
)

// EventsPageUntil is EventsPage with, for each signer until names, no turn past the sequence
// it gives, as an enclave holds a guest's turns from a newcomer they have not acknowledged
// (D-377, in an enclave a guest's turns are held from a newcomer until the guest acknowledges
// them).
func (s *Store) EventsPageUntil(room string, have, from, until map[string]int64) ([]Event, bool, error) {
	return s.eventsPageAs(room, have, from, until, pageWhole)
}

// eventsPageAs is EventsPageUntil in the form the asker takes. An outline page turns every
// event that is not of the structure into its outline, with the digest the store records for
// it.
func (s *Store) eventsPageAs(room string, have, from, until map[string]int64, form pageForm) ([]Event, bool, error) {
	out, more, err := s.eventsPageOf(room, have, from, until, form)
	if form == pageOutlines {
		for i := range out {
			if !isStructureEventType(out[i].EventType) {
				out[i].Outline = true
			}
		}
	}
	return out, more, err
}

func (s *Store) eventsPageOf(room string, have, from, until map[string]int64, form pageForm) ([]Event, bool, error) {
	signers, err := s.signers(room)
	if err != nil {
		return nil, false, err
	}
	var out []Event
	size := 0
	full := func() bool { return len(out) >= syncPageEvents || size >= syncPageBytes }
	// The room's structure, its guest list's changes and its cutoffs, is a few small events,
	// and every one after what the asker holds is sent whatever the page's bounds (D-364, a
	// daemon keeps of each room only the newest history its operator's configuration file
	// allows). A page
	// that stopped among them could hold the same ones at every poll while the asker's run of
	// their signer waits on a turn. Each signer's are read through the index on the signer
	// and sequence.
	var guests []Event
	for _, k := range signers {
		rows, err := s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? AND signer = ?
			AND peer_sequence > ? AND event_type IN `+structureTypesSQL+` ORDER BY peer_sequence`,
			room, k, have[k])
		if err != nil {
			return nil, false, err
		}
		evs, err := scanEvents(rows)
		if err != nil {
			return nil, false, err
		}
		guests = append(guests, evs...)
	}
	sort.SliceStable(guests, func(i, j int) bool { return orderKey(guests[i]) < orderKey(guests[j]) })
	for i := range guests {
		out = append(out, guests[i])
		size += eventSize(&guests[i])
	}
	if form == pageStructure {
		return out, false, nil
	}
	cursors := make([]*signerCursor, 0, len(signers))
	for _, k := range signers {
		after := have[k]
		if from[k] > after {
			after = from[k]
		}
		c := &signerCursor{s: s, room: room, signer: k, after: after, whole: form == pageWhole}
		if u, ok := until[k]; ok {
			c.capped, c.until = true, u
		}
		cursors = append(cursors, c)
	}
	for {
		var next *signerCursor
		var nextKey string
		for _, c := range cursors {
			h, err := c.head()
			if err != nil {
				return nil, false, err
			}
			if h == nil {
				continue
			}
			if k := orderKey(*h); next == nil || k < nextKey {
				next, nextKey = c, k
			}
		}
		if next == nil {
			return out, false, nil
		}
		if len(out) > 0 && full() {
			return out, true, nil
		}
		out = append(out, next.buf[0])
		size += eventSize(&next.buf[0])
		next.buf = next.buf[1:]
	}
}

// sameHave says whether two polls asked from the same place.
func sameHave(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}
