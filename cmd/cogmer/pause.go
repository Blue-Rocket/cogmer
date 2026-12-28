package main

import (
	"crypto/ed25519"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// A paused session sends nothing it captures to its room, and still receives its colleagues'
// turns at each prompt (D-462, pausing makes a session's turns private while the session goes
// on receiving its room). What it captures while paused is never sent, not when it resumes
// either: a user pauses to do something in the session that is not for their colleagues.
//
// Each part of a turn is judged when it is captured. A prompt taken while paused is withheld,
// and so is its answer, whenever the answer arrives. An answer captured while paused is withheld
// even when its prompt was sent, because the pause is what the user asked for at that moment and
// a sent answer cannot be taken back, while a prompt left unanswered in the room costs colleagues
// only the reply. Resuming therefore sends from the next turn. The commands that pause and resume
// are commands, so their own turns never reach the room at all (D-209, a command typed in a
// session is no turn of the room).

// AlreadyPausedError is a pause of a session that is paused.
type AlreadyPausedError struct{ Room Room }

func (e *AlreadyPausedError) Error() string {
	return fmt.Sprintf("this session is already paused in %s", e.Room.RoomName)
}

// NotPausedError is a resume of a session that is sending its turns.
type NotPausedError struct{ Room Room }

func (e *NotPausedError) Error() string {
	return fmt.Sprintf("this session is not paused: it is sending its turns to %s", e.Room.RoomName)
}

// inRoomForPause is the room a session is in now, or the refusal a pause or a resume of it
// gives: a session that left says which room it left, and one never in a room says so.
func (m *Membership) inRoomForPause(sessionID string) (Room, error) {
	room, ok := m.RoomForSession(sessionID)
	if ok {
		return room, nil
	}
	if was, left, bound := m.SessionBinding(sessionID); bound && left {
		return Room{}, fmt.Errorf("this session left %s, so it sends and receives nothing", was.RoomName)
	}
	return Room{}, errors.New("this session is not in a room, so nothing of it is shared")
}

// PauseSession stops a session sending what it captures to its room.
func (m *Membership) PauseSession(sessionID string) (Room, error) {
	room, err := m.inRoomForPause(sessionID)
	if err != nil {
		return Room{}, err
	}
	if m.SessionPaused(sessionID) {
		return room, &AlreadyPausedError{Room: room}
	}
	_, err = m.db.Exec(`UPDATE session_rooms SET paused_at = ? WHERE session_id = ? AND left_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339), sessionID)
	return room, err
}

// ResumeSession lets a session send again what it captures from now on. The prompt it withheld
// last stays withheld, so the answer to a turn begun while paused is not sent either.
func (m *Membership) ResumeSession(sessionID string) (Room, error) {
	room, err := m.inRoomForPause(sessionID)
	if err != nil {
		return Room{}, err
	}
	if !m.SessionPaused(sessionID) {
		return room, &NotPausedError{Room: room}
	}
	_, err = m.db.Exec(`UPDATE session_rooms SET paused_at = NULL WHERE session_id = ?`, sessionID)
	return room, err
}

// SessionPaused reports whether a session in a room is paused. A session in no room is not
// paused, and a database that cannot be read answers that it is, so that a fault never sends
// what the user asked to keep.
func (m *Membership) SessionPaused(sessionID string) bool {
	var at sql.NullString
	err := m.db.QueryRow(`SELECT paused_at FROM session_rooms WHERE session_id = ? AND left_at IS NULL`,
		sessionID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return err != nil || at.Valid
}

// WithholdPrompt records the prompt a paused session took, whose answer is never sent.
func (m *Membership) WithholdPrompt(sessionID, promptID string) error {
	_, err := m.db.Exec(`UPDATE session_rooms SET withheld_prompt = ? WHERE session_id = ?`, promptID, sessionID)
	return err
}

// PromptWithheld reports whether a prompt is the one a session last took while paused. A database
// that cannot be read answers that it is.
func (m *Membership) PromptWithheld(sessionID, promptID string) bool {
	if promptID == "" {
		return false
	}
	var withheld sql.NullString
	err := m.db.QueryRow(`SELECT withheld_prompt FROM session_rooms WHERE session_id = ?`, sessionID).Scan(&withheld)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return err != nil || (withheld.Valid && withheld.String == promptID)
}

// PausedInRoom is how many of this machine's sessions in a room are paused.
func (m *Membership) PausedInRoom(roomID string) int {
	var n int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM session_rooms WHERE room_id = ? AND left_at IS NULL AND paused_at IS NOT NULL`,
		roomID).Scan(&n)
	return n
}

// sharingChoices are the lines that tell a user how to keep a session's turns to itself and how
// to take it out of its room, pause first, since a user who wants to keep a turn from colleagues
// usually still wants to read theirs (D-462).
func sharingChoices() string {
	return commandText("To keep this session's turns to itself, run /cogmer:room-pause, and /cogmer:room-resume to share them again.\n") +
		commandText("To stop it sending and receiving, run /cogmer:room-leave.\n")
}

// stopForTheDay is the line of the replies of creating and joining a room that says what stopping for
// the day does, beside pausing and leaving, so that a session asked how to stop answers from what
// cogmer told it. Closing a session leaves it in its room, and the room stays on the user's machines;
// a colleague's turns are kept on the colleague's machines, and on the user's default machine while
// it is on, which for a hosted machine is all the time (D-443, the user's first machine is their
// default machine, which joins every ordinary room and keeps its turns), and a session receives them
// at its next prompt.
func stopForTheDay(room string) string {
	return fmt.Sprintf("To stop for the day, close this session or shut the computer down: nothing is lost, and you stay in %s. "+
		"Colleagues' turns made meanwhile wait on their machines, and on the machine that keeps your rooms while it is on, "+
		"which a hosted machine is all the time, and reach your assistant at your next message in a session in %s. "+
		"To bring a new session in, send /cogmer:room-join %s in it.\n", room, room, room)
}

// runPause pauses this session.
func runPause() {
	sid := sessionID()
	if sid == "" {
		fmt.Println(commandText("no agent session to pause here. Run /cogmer:room-pause inside the session whose turns"))
		fmt.Println("you want to keep to itself.")
		return
	}
	withMembership(func(m *Membership, _ *Identity) {
		room, err := m.PauseSession(sid)
		var already *AlreadyPausedError
		switch {
		case errors.As(err, &already):
			fmt.Printf("%v. Its turns are not being sent, and colleagues' turns still arrive.\n", err)
			fmt.Print(commandText("Run /cogmer:room-resume to share its turns again.\n"))
			return
		case err != nil:
			fmt.Printf("%v.\n", err)
			return
		}
		redrawPages()
		fmt.Printf("this session is paused in %s. Its turns are not sent to the room from now on, and\n", room.RoomName)
		fmt.Println("colleagues' turns still arrive at each prompt. What it does while paused is never sent,")
		fmt.Println("not even after you resume. What it already sent stays in the room.")
		fmt.Println("Colleagues see this session as paused on their room's page while they can reach this")
		fmt.Println("machine, and are told nothing about why or for how long.")
		fmt.Print(commandText("Run /cogmer:room-resume to share its turns again from the next turn, or /cogmer:room-leave to stop\n"))
		fmt.Println("it sending and receiving.")
	})
}

// runResume lets this session send its turns again.
func runResume() {
	sid := sessionID()
	if sid == "" {
		fmt.Println(commandText("no agent session to resume here. Run /cogmer:room-resume inside the paused session."))
		return
	}
	withMembership(func(m *Membership, _ *Identity) {
		room, err := m.ResumeSession(sid)
		if err != nil {
			fmt.Printf("%v.\n", err)
			return
		}
		redrawPages()
		fmt.Printf("this session shares its turns with %s again, from the next turn. What it did while\n", room.RoomName)
		fmt.Println("paused stays with this session and is never sent.")
		fmt.Print(commandText("Run /cogmer:room-pause to keep its turns to itself again.\n"))
	})
}

// redrawPages asks the daemon to draw its open pages again, so that a room's page shows a pause or
// a resume at once. A daemon that does not answer shows it at the next change.
func redrawPages() {
	var out struct{}
	_ = postLocalWithin("/view/redraw", struct{}{}, &out, 2*time.Second)
}

// --- what a colleague's machine is told of a pause ---
//
// A machine's answer to a poll of a room says how many of its own sessions are in the room and how
// many of those are paused (D-462, pausing makes a session's turns private while the session goes
// on receiving its room). It is a detail of the sessions' status, held as presence is (D-133,
// presence is not membership): the asking machine keeps it in memory under the key of the machine
// that answered, replaces it with each answer from that machine, and shows it only while that
// machine answers. Only the machine a session runs on reports it, since another machine of the
// user's holds no record of that session, so an answer from one machine never sets or clears what
// another reported.

// sessionsReport is what an answer says of the answering machine's sessions in the room.
type sessionsReport struct {
	InRoom int `json:"inRoom"`
	Paused int `json:"paused"`
}

type sessionReportKey struct{ room, machine string }

// sessionReport is a sessionsReport as the asking machine holds it, with when it arrived.
type sessionReport struct {
	sessionsReport
	at time.Time
}

// sessionsHere is this machine's report of its own sessions in a room, or nil when none is in it.
func (d *Daemon) sessionsHere(roomID string) *sessionsReport {
	n := d.members.SessionsInRoom(roomID)
	if n == 0 {
		return nil
	}
	return &sessionsReport{InRoom: n, Paused: d.members.PausedInRoom(roomID)}
}

// answeringMachine is the key of the machine that answered, from the certificate its connection
// presented, which the handshake checked against this machine's records (D-101, peer connections
// are TLS pinned to a key this machine has recorded). It is empty when the answer came over no
// such connection, and such an answer sets and clears nothing.
func answeringMachine(resp *http.Response) string {
	if resp == nil || resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		return ""
	}
	pub, ok := resp.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return ""
	}
	return PeerIDFromPublic(pub)
}

// noteSessions replaces what a machine reported of its sessions in a room with its newest answer,
// and redraws the room's pages when that changes what they show.
func (d *Daemon) noteSessions(roomID, machine string, r *sessionsReport) {
	if machine == "" {
		return
	}
	k := sessionReportKey{roomID, machine}
	d.peerMu.Lock()
	old, had := d.sessionReports[k]
	if r == nil || r.InRoom == 0 {
		delete(d.sessionReports, k)
	} else {
		if d.sessionReports == nil {
			d.sessionReports = map[sessionReportKey]sessionReport{}
		}
		d.sessionReports[k] = sessionReport{sessionsReport: *r, at: time.Now()}
	}
	changed := had != (r != nil && r.InRoom > 0) || (had && r != nil && old.sessionsReport != *r)
	d.peerMu.Unlock()
	if changed {
		d.notify()
	}
}

// reportedSessions is what a machine last reported of its sessions in a room, when it reported it
// within the time in which a machine that answered counts as reachable.
func (d *Daemon) reportedSessions(roomID, machine string) (sessionsReport, bool) {
	d.peerMu.Lock()
	defer d.peerMu.Unlock()
	r, ok := d.sessionReports[sessionReportKey{roomID, machine}]
	if !ok || time.Since(r.at) >= dormantPollCap+15*time.Second {
		return sessionsReport{}, false
	}
	return r.sessionsReport, true
}

// withPausedSessions marks, on each line of a room's reachability that is reachable, how many of
// that machine's sessions in the room are paused, from what the machine last reported. A line that
// is not reachable carries nothing, so a pause lapses with the machine's answers.
func (d *Daemon) withPausedSessions(roomID string, ps []uiPeer) []uiPeer {
	machines := d.members.EndpointMachines()
	for i := range ps {
		if !ps[i].Online {
			continue
		}
		k := machines[ps[i].addr]
		if k == "" || k == d.id.PeerID {
			continue
		}
		if r, ok := d.reportedSessions(roomID, k); ok {
			ps[i].Paused, ps[i].Sessions = r.Paused, r.InRoom
		}
	}
	return ps
}

// sharingStatus says whether this session is sharing its turns with its room or is paused, for the
// room's status (D-462).
func sharingStatus(m *Membership, sid string) string {
	if m.SessionPaused(sid) {
		return commandText("This session is paused: its turns are not sent to the room, colleagues' turns still arrive,\n" +
			"and colleagues see it as paused. /cogmer:room-resume shares its turns again.\n")
	}
	return commandText("This session is sharing its turns with the room. /cogmer:room-pause keeps them to itself.\n")
}
