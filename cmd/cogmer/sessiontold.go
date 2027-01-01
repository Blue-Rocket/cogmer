package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"
)

// A session is told at its next prompt what its user changed about its room outside it, in this
// machine's words and outside the block of other people's turns (D-467, a session is told at its
// next prompt what its user changed about its room outside it). An assistant that is not told
// answers from what it last knew: that its turns are shared when they are not, or that a colleague
// has yet to be invited when the user has let them in. Each notice is context the hook hands the
// session, which is never a turn of the room: the prompt the room receives is the one the user
// typed, and an answer is read from the assistant's own messages.

// pageSharingChanges is, for each session paused or resumed on the room's page since its last
// prompt, whether it was paused before the first such click. Only this daemon serves the click, so
// memory holds it; a restart loses only the one line that says the page changed it, and a paused
// session is still told it is paused at every prompt.
type pageSharingChanges struct {
	mu     sync.Mutex
	before map[string]bool
}

// note records a click on the room's page that paused or resumed a session that was paused, or not,
// as was says. A second click before the session's next prompt keeps what the first found.
func (c *pageSharingChanges) note(session string, was bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.before == nil {
		c.before = map[string]bool{}
	}
	if _, ok := c.before[session]; !ok {
		c.before[session] = was
	}
}

// take is what the clicks since the session's last prompt found before them, and forgets it.
func (c *pageSharingChanges) take(session string) (was, clicked bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	was, clicked = c.before[session]
	delete(c.before, session)
	return was, clicked
}

// sharingNotice is what a session's prompt is told of its own sharing: at every prompt while it is
// paused, that it is, that nothing it does is being sent, and how its user resumes, and once, when
// the room's page paused or resumed it since its last prompt, that the page did. A session that
// shares, and that nobody changed on the page, is given no notice, so that cogmer adds no words to a
// session that needs none (D-462, pausing makes a session's turns private while the session goes on
// receiving its room).
func (d *Daemon) sharingNotice(session string, paused bool, prefix string) string {
	was, clicked := d.pageSharing.take(session)
	changed := clicked && was != paused
	switch {
	case paused:
		lead := "This session is paused"
		if changed {
			lead = "This session was paused on the room's page since your user's last message, and is paused"
		}
		return "<cogmer-notice>\n" + lead + ": nothing it does is being sent to the room, your user's message and your answer to it included, " +
			"and nothing it does while paused is sent later, so its turns are private. Colleagues' turns still reach it. " +
			"If your user asks, " + prefix + "room-resume, or Resume sharing on the room's page, shares its turns again from the next turn.\n</cogmer-notice>\n"
	case changed:
		return "<cogmer-notice>\nThis session was resumed on the room's page since your user's last message: from this message on, its turns are sent to the room again. " +
			"What it did while paused stays with this session and is never sent.\n</cogmer-notice>\n"
	}
	return ""
}

// admissionNotice is what a session's prompt is told of the colleagues its user let in to its room
// since the session joined it, of the colleagues anyone removed and of colleagues' sessions that left
// it, and the events it tells of, which are recorded as offered with
// the turns so that each is told until the session's transcript shows it was. A colleague is told of
// once as let in, and once more when the first of their turns is among those offered, unless both
// are told at the same prompt. The colleague is named by the name the user gave them, by the name the
// guest who verified them gave them, or by the name derived from their key, and never by a name they
// claim; the room is not named, since its name may
// have reached this machine from a colleague's.
func (d *Daemon) admissionNotice(store *Store, room Room, session string, pending []Event) (string, []Event) {
	self := d.id.Peer()
	// A colleague the user accepts through a chain is named by the name the guest who verified them gave
	// them, as the room's page and the room's status name them, so that the assistant reads one person
	// under one name (D-467, a session is told at its next prompt what its user changed about its room
	// outside it; D-471, a guest accepted through a chain is shown by the name the guest who verified them
	// gave them).
	vouched, _ := d.members.vouchNames(d.trustIn(room.RoomID))
	named := func(u string) string {
		if n := vouched[u]; n != "" && n != "you" && d.members.Label(u) == "" {
			return quotedName(n)
		}
		return d.members.noticeText(u)
	}
	joined, ok := d.members.SessionJoinedAt(session)
	if !ok {
		return "", nil
	}
	invites, err := store.GuestInvitesBy(room.RoomID, self)
	if err != nil {
		return "", nil
	}
	list := d.guestList(room.RoomID)
	offered := map[string]bool{}
	for _, e := range pending {
		offered[e.ID()] = true
	}
	// Each line is kept with when its change was made, and the lines are told in that order, whichever
	// kind of change each is, so that a removal made after a let-back-in is never read as before it.
	type toldLine struct {
		at   time.Time
		text string
	}
	var lines []toldLine
	var tell []Event
	toldOf := map[string]bool{}
	for _, e := range invites {
		g, ok := guestEventFrom(e)
		// An invitation that lets a colleague back in after a removal is told below, with the other
		// let-back-ins.
		if !ok || g.Subject == self || len(g.Lifts) > 0 || toldOf[g.Subject] || (list != nil && !list.Admitted[g.Subject]) {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil || at.Before(joined) {
			continue
		}
		name := named(g.Subject)
		first, hasTurn := store.FirstTurnOf(room.RoomID, g.Subject)
		told, err := store.DeliveredTo(session, e.ID())
		if err != nil {
			continue
		}
		toldOf[g.Subject] = true
		switch {
		case !told:
			// The user's machine cannot tell whether the colleague sent the invitation's join command in a
			// session, which joins by itself at their next message there (D-466, a session whose user sent
			// the join with an invitation before being let in joins the room once let in), so the notice
			// says what is true either way, and that nothing is left for the user to do. A colleague whose
			// reply or an operator's certificate says their machine is hosted is given the hosted
			// machine's page first, whose button opens Claude with the room's join command filled in
			// (D-465, a reply link says when the replier's machine is hosted, and the inviting user is told
			// before admitting them).
			joins := fmt.Sprintf("A session of %s's joins once they send a message in the session where they pasted the invitation's join command, "+
				"or once they send the room's join command in a session", name)
			if d.colleagueRuns(g.Subject, time.Now()) == "hosted" {
				joins = fmt.Sprintf("%s's machine is hosted, so a session of theirs joins once they open the room on their hosted machine's page "+
					"and press its button, which opens Claude with the room's join command filled in. On a computer of theirs, a session joins "+
					"once they send a message in the session where they pasted the invitation's join command, or once they send the room's join command in a session", name)
			}
			took := fmt.Sprintf("No session of %s's has taken part in the room yet, and their turns reach this session once one does. "+
				"%s; nothing more is needed from your user.", name, joins)
			if hasTurn {
				took = fmt.Sprintf("A session of %s's has taken part in the room.", name)
			}
			lines = append(lines, toldLine{at, fmt.Sprintf("Your user let %s in to this session's room at %s, so %s is in the room and needs no invitation. %s\n",
				name, at.Local().Format("15:04"), name, took)})
			tell = append(tell, e)
		case hasTurn && offered[first]:
			lines = append(lines, toldLine{at, fmt.Sprintf("A session of %s's now takes part in this session's room: the first of their turns is among the colleagues' turns below.\n", name)})
		}
	}
	// Only a change the room's list counts is told, so that a removal or a let-back-in nobody with
	// standing made says nothing.
	counted := map[string]bool{}
	if resolved, _, err := d.resolveRoomGuests(store, room.RoomID); err == nil {
		for _, c := range resolved.Changes {
			counted[c.EventID] = true
		}
	}
	nameOf := func(u string) string {
		if u == self {
			return "Your user"
		}
		return named(u)
	}
	// Each removal is told once, with who made it, whether the user, on a page or by a command, or a
	// colleague, so that the assistant never says the colleague is still in the room, nor guesses who
	// removed them (D-520, a session is told at its next prompt who removed a colleague from its room).
	// A removal a let-back-in undid before the prompt is told too, with the let-back-in after it, so
	// that the assistant can say what happened in between. The user's own removal is told by the
	// notice that says the user was removed.
	revokes, err := store.GuestEventsOfKind(room.RoomID, GuestRevoke)
	if err != nil {
		revokes = nil
	}
	// A removal that broke a chain the user reached colleagues through is told by the notice of that
	// break, which names the removal with what it cut off (D-483, a guest whose chain a revocation broke
	// is told why by the machines that refuse them), so it is not told twice.
	brokeThrough := map[string]bool{}
	for _, b := range d.brokenView(room.RoomID, d.trustIn(room.RoomID)) {
		brokeThrough[b.through] = true
	}
	for _, e := range revokes {
		g, ok := guestEventFrom(e)
		back := list != nil && list.Admitted[g.Subject]
		if !ok || g.Subject == self || !counted[e.ID()] || (brokeThrough[g.Subject] && !back) {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil || at.Before(joined) {
			continue
		}
		if told, err := store.DeliveredTo(session, e.ID()); err != nil || told {
			continue
		}
		name := named(g.Subject)
		line := fmt.Sprintf("%s removed %s from this session's room at %s.", nameOf(e.PeerID), name, at.Local().Format("15:04"))
		if !back {
			line += fmt.Sprintf(" %s is no longer in the room: their new turns no longer reach it, and its new turns no longer reach them. "+
				"What they already read stays with them.", name)
		}
		lines = append(lines, toldLine{at, line + "\n"})
		tell = append(tell, e)
	}
	// Each let-back-in, an invitation that lifts a removal, is told once, with who made it, the user's
	// own included, so that the assistant says who let a colleague back in, and when, rather than
	// guessing, and knows that what they wrote while removed reaches the room (D-520; D-241, an
	// expelled user is told, through the refusal that carries the revocation).
	allInvites, err := store.GuestEventsOfKind(room.RoomID, GuestInvite)
	if err != nil {
		allInvites = nil
	}
	for _, e := range allInvites {
		g, ok := guestEventFrom(e)
		if !ok || len(g.Lifts) == 0 || !counted[e.ID()] {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil || at.Before(joined) {
			continue
		}
		if told, err := store.DeliveredTo(session, e.ID()); err != nil || told {
			continue
		}
		by := nameOf(e.PeerID)
		when := at.Local().Format("15:04")
		if g.Subject == self {
			lines = append(lines, toldLine{at, fmt.Sprintf("%s let your user back in to this session's room at %s, after a removal, so what your user wrote in it while removed reaches the room, and this session shares with the room again with no need to join.\n",
				named(e.PeerID), when)})
		} else {
			name := named(g.Subject)
			lines = append(lines, toldLine{at, fmt.Sprintf("%s let %s back in to this session's room at %s, after a removal, so what %s wrote in it while removed reaches the room.\n",
				by, name, when, name)})
		}
		tell = append(tell, e)
	}
	// A colleague's session leaving the room is told of once, so that the assistant tells a colleague
	// who left from one whose session is quiet (D-521, a session leaving its room is recorded in the
	// room for every colleague; D-520).
	lefts, err := store.SessionLeftEvents(room.RoomID)
	if err != nil {
		lefts = nil
	}
	for _, e := range lefts {
		if e.PeerID == self || (list != nil && !list.Admitted[e.PeerID]) {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil || at.Before(joined) {
			continue
		}
		if told, err := store.DeliveredTo(session, e.ID()); err != nil || told {
			continue
		}
		name := named(e.PeerID)
		lines = append(lines, toldLine{at, fmt.Sprintf("A session of %s's left this session's room at %s, by the leave command. %s is still let in to the room: "+
			"the turns of any other session of theirs in it still reach this session, and a session of theirs may join it again.\n",
			name, at.Local().Format("15:04"), name)})
		tell = append(tell, e)
	}
	if len(lines) == 0 {
		return "", nil
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].at.Before(lines[j].at) })
	out := ""
	for _, l := range lines {
		out += l.text
	}
	return "<cogmer-notice>\n" + out + "</cogmer-notice>\n", tell
}

// GuestEventsBy is every change of kind to a room's guest list that user signed, in the room's order.
func (s *Store) GuestEventsBy(room, user, kind string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events
		WHERE room_id = ? AND event_type = ? AND peer_id = ? AND content IS NOT NULL
		`+orderBy, room, kind, user)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// SessionJoinedAt is when a session in a room joined it.
func (m *Membership) SessionJoinedAt(sessionID string) (time.Time, bool) {
	var at string
	if err := m.db.QueryRow(`SELECT joined_at FROM session_rooms WHERE session_id = ? AND left_at IS NULL`, sessionID).Scan(&at); err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, at)
	return t, err == nil
}

// GuestInvitesBy is every invitation in a room that user signed, in the room's order.
func (s *Store) GuestInvitesBy(room, user string) ([]Event, error) {
	return s.GuestEventsBy(room, user, GuestInvite)
}

// FirstTurnOf is the identifier of a user's first turn in a room, a prompt or an answer.
func (s *Store) FirstTurnOf(room, user string) (string, bool) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events
		WHERE room_id = ? AND peer_id = ? AND event_type IN (?, ?) AND content IS NOT NULL
		`+orderBy+` LIMIT 1`, room, user, EventUserPrompt, EventAssistantMessage)
	if err != nil {
		return "", false
	}
	evs, err := scanEvents(rows)
	if err != nil || len(evs) == 0 {
		return "", false
	}
	return evs[0].ID(), true
}

// DeliveredTo reports whether a session has been confirmed to hold an event.
func (s *Store) DeliveredTo(sessionID, eventID string) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM session_delivered WHERE origin_session_id = ? AND event_id = ?`, sessionID, eventID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// commandPromptNotices is what a prompt that is a cogmer command is given: the notices of changes to
// the room's membership pending for the session, the user's own removal among them, and nothing of
// colleagues' turns (D-209, a command in a session is no turn of the room). The changes told are
// recorded as offered at the prompt, as an ordinary prompt's are, so that each is told once, when the
// command's stop finds the notices in the transcript, and again at the next prompt only when it does
// not (D-520, a session is told at its next prompt who removed a colleague from its room or let one
// back in, and which colleague's session left it).
func (d *Daemon) commandPromptNotices(session, promptID string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	room, ok := d.members.RoomForSession(session)
	if !ok {
		return ""
	}
	notice := d.expulsionNotice(room, session)
	if room.ShowOnly {
		return notice
	}
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		return notice
	}
	told, events := d.admissionNotice(store, room, session, nil)
	text := notice + told
	if len(events) > 0 {
		if err := store.RecordPending(promptID, session, events, text); err != nil {
			log.Printf("COMMAND session=%.8s: recording the notices offered failed: %v", session, err)
			return notice
		}
	}
	return text
}

// confirmCommandNotices records, at the stop of a turn whose prompt was a cogmer command, which of
// the notices offered at that prompt the session's transcript shows, as the stop of an ordinary turn
// does, and stores nothing of the turn itself (D-209).
func (d *Daemon) confirmCommandNotices(req stopReq, host Host) {
	room, ok := d.members.RoomForSession(req.SessionID)
	if !ok {
		return
	}
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		return
	}
	if n, _ := store.PendingFor(req.SessionID, req.PromptID); n == 0 {
		return
	}
	t := stopTranscriptFor(store, req.SessionID, req.TranscriptPath)
	defer t.Close()
	if d.confirmDelivery(store, req, host, t) {
		keepTranscriptCursor(store, req.SessionID, t)
	}
}
