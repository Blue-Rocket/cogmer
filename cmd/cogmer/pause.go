package main

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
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
// are commands, so their own turns never reach the room at all (D-209, a command in a session is no turn of the room).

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
	if _, err = m.db.Exec(`UPDATE session_rooms SET paused_at = ? WHERE session_id = ? AND left_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339), sessionID); err != nil {
		return room, err
	}
	if err := m.checkpoint(); err != nil {
		return room, fmt.Errorf("this session is paused, but saving the pause failed: %w", err)
	}
	return room, nil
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
	if _, err = m.db.Exec(`UPDATE session_rooms SET paused_at = NULL WHERE session_id = ?`, sessionID); err != nil {
		return room, err
	}
	if err := m.checkpoint(); err != nil {
		return room, fmt.Errorf("this session shares its turns again, but saving that failed: %w", err)
	}
	return room, nil
}

// checkpoint writes what the database's write-ahead log holds into its main file before a pause or a
// resume is reported. A pause held only in the log is lost when the main file comes back without the
// log beside it, as a cloud session's state directory can, and the session would then send its next
// turn as if it had never paused.
func (m *Membership) checkpoint() error {
	var busy, frames, written int
	if err := m.db.QueryRow(`PRAGMA wal_checkpoint(FULL)`).Scan(&busy, &frames, &written); err != nil {
		return err
	}
	if busy != 0 || written < frames {
		return fmt.Errorf("the database was busy, and %d of %d changes reached its main file", max(written, 0), frames)
	}
	return nil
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

// WithholdPrompt records a prompt whose answer is never sent: one a paused session took, or the one
// at which a waiting session joined its room (D-466, a session whose user sent the join with an
// invitation joins the room once let in). It records nothing about whether the session is
// paused, which only paused_at says.
func (m *Membership) WithholdPrompt(sessionID, promptID string) error {
	_, err := m.db.Exec(`UPDATE session_rooms SET withheld_prompt = ? WHERE session_id = ?`, promptID, sessionID)
	return err
}

// PromptWithheld reports whether a prompt is the one a session last withheld while paused. A database that cannot be read answers that it is.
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
// at its next prompt. here says this machine is the user's default, which the line then names as this
// computer, so that a reader whose computer keeps their rooms is not sent looking for another machine.
func stopForTheDay(room string, here bool) string {
	keeps := "and on your default machine, which keeps your rooms, while it is on, as a hosted machine always is, "
	if here {
		keeps = "and on this computer, which keeps your rooms, while it is on, "
	}
	return fmt.Sprintf("To stop for the day, close this session or shut the computer down: nothing is lost, and you stay in %s. "+
		"Colleagues' turns made meanwhile wait on their machines, "+keeps+
		"and reach your assistant at your next message in a session in %s. "+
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
		room, ok := m.RoomForSession(sid)
		if !ok || !m.SessionPaused(sid) {
			// Nothing would change, so no message is spent on it.
			if _, err := m.ResumeSession(sid); err != nil {
				fmt.Printf("%v.\n", err)
			}
			return
		}
		if gateWords(m, actRequest{Act: actResume, RoomID: room.RoomID}) == refused {
			os.Exit(1)
		}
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

// --- pausing and resuming from the room's page ---
//
// The room's page offers to pause or resume a session only where the machine the session runs on
// serves the page or answers it directly: a computer's own page, and a cloud session's own page,
// which reaches the session through the relay with a handshake to its key (D-462, pausing makes a
// session's turns private while the session goes on receiving its room). A click does to that one
// session what the command typed in it does, through PauseSession and ResumeSession, and nothing
// asks another machine to pause anything. Every other page shows a pause and offers no button.

// uiSession is a session of this machine in a room, as the room's page shows it: a handle that names
// it to this machine alone, whether it is paused, the latest turn it shared, which carries its button,
// and the start of the last prompt it shared, by which the page tells the user which session it is.
type uiSession struct {
	Handle  string `json:"handle"`
	Paused  bool   `json:"paused,omitempty"`
	Turn    string `json:"turn,omitempty"`
	Shared  string `json:"shared,omitempty"`
	Machine string `json:"machine"`
}

// sessionHandleLabel separates a session's handle from every other value made from this machine's key.
const sessionHandleLabel = "cogmer-page-session-v1"

// sessionHandle names a session of this machine to its pages. Only this machine's key makes it, so a
// handle names no session on any other machine, and a click names the session by what the page was
// given for it.
func (d *Daemon) sessionHandle(sid string) string {
	mac := hmac.New(sha256.New, d.id.private.Seed())
	mac.Write([]byte(sessionHandleLabel))
	mac.Write([]byte{0})
	mac.Write([]byte(sid))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

// sessionByHandle is the session of this machine in room roomID that handle names.
func (d *Daemon) sessionByHandle(roomID, handle string) (string, bool) {
	if handle == "" || d.id.private == nil {
		return "", false
	}
	for _, sid := range d.members.SessionIDsInRoom(roomID) {
		if hmac.Equal([]byte(handle), []byte(d.sessionHandle(sid))) {
			return sid, true
		}
	}
	return "", false
}

// sharedTurn is the latest turn a session of this machine shared in a room, and the last prompt it
// shared.
type sharedTurn struct{ turn, prompt string }

// ownSessions is each session of this machine in room roomID, with the latest turn it shared from
// latest, which the snapshot gathers from the room's events.
func (d *Daemon) ownSessions(roomID string, latest map[string]sharedTurn) []uiSession {
	if d.id.private == nil {
		return nil
	}
	machine := d.thisMachineName()
	var out []uiSession
	for _, sid := range d.members.SessionIDsInRoom(roomID) {
		t := latest[sid]
		out = append(out, uiSession{Handle: d.sessionHandle(sid), Paused: d.members.SessionPaused(sid),
			Turn: t.turn, Shared: promptStart(t.prompt), Machine: machine})
	}
	return out
}

// thisMachineName is this machine's name as the user's records give it, or as its own identity does.
func (d *Daemon) thisMachineName() string {
	if n := d.ownMachineNames()[d.id.PeerID]; n != "" {
		return shownName(n)
	}
	if d.id.Chain != nil && d.id.Chain.MachineName() != "" {
		return shownName(d.id.Chain.MachineName())
	}
	return shownName(d.id.MachineID)
}

// promptStartRunes is how much of a prompt the page quotes to say which session is paused.
const promptStartRunes = 48

// promptStart is the start of a prompt on one line, with an ellipsis where it is cut.
func promptStart(p string) string {
	p = strings.Join(strings.Fields(p), " ")
	if utf8.RuneCountInString(p) <= promptStartRunes {
		return p
	}
	return string([]rune(p)[:promptStartRunes]) + "\u2026"
}

// sharingRequest names the session a click on the room's page pauses or resumes, by the room and
// the session's handle.
type sharingRequest struct {
	Room    string `json:"roomId"`
	Session string `json:"session"`
}

// handleSharing pauses or resumes the session of this machine that a click on the room's page names,
// as /cogmer:room-pause or /cogmer:room-resume typed in that session does, and redraws the pages. A
// session already as the click asks is answered as done, since the page drew it before it changed.
// The local route is guarded as every action is (D-087, the local API requires a header that a web
// page cannot send), and a cloud session's route is served only to a page its user's passkey signed
// in (D-422, a cloud session's page reads nothing until the user's passkey signs in that browser,
// which admits a key the page keeps). Resuming is the act to guard, since a resume nobody asked for
// would send turns the user meant to keep.
func (d *Daemon) handleSharing(pause bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req sharingRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
			sharingRefusal(w, http.StatusBadRequest, "bad request")
			return
		}
		sid, ok := d.sessionByHandle(req.Room, req.Session)
		if !ok {
			sharingRefusal(w, http.StatusNotFound, "no session on this machine is in that room by that name")
			return
		}
		var err error
		was := d.members.SessionPaused(sid)
		if pause {
			_, err = d.members.PauseSession(sid)
		} else {
			_, err = d.members.ResumeSession(sid)
		}
		if err == nil {
			d.pageSharing.note(sid, was)
		}
		d.notify()
		var already *AlreadyPausedError
		var sharing *NotPausedError
		if err != nil && !errors.As(err, &already) && !errors.As(err, &sharing) {
			sharingRefusal(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"paused": pause})
	}
}

// handleLocalResume is the computer's own page's resume. Any program on the computer can make the
// page's request, so the click puts the resume before the user as a card, and only their passkey
// completes it (D-479); pausing stays one click, since it only keeps the session's turns private.
func (d *Daemon) handleLocalResume(w http.ResponseWriter, r *http.Request) {
	var req sharingRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		sharingRefusal(w, http.StatusBadRequest, "bad request")
		return
	}
	sid, ok := d.sessionByHandle(req.Room, req.Session)
	if !ok {
		sharingRefusal(w, http.StatusNotFound, "no session on this machine is in that room by that name")
		return
	}
	room, _ := d.members.RoomForSession(sid)
	sign, err := d.pageActSignURL(actRequest{Act: actResume, Session: sid, RoomID: room.RoomID,
		SessionShown: d.sessionShown(room.RoomID, sid)})
	if err != nil {
		sharingRefusal(w, http.StatusForbidden, err.Error())
		return
	}
	writeJSON(w, map[string]string{"signUrl": sign})
}

// sessionShown names session sid of room roomID as the room's page does: this machine and the start of
// the last prompt the session shared there.
func (d *Daemon) sessionShown(roomID, sid string) string {
	shown := "your session on " + d.thisMachineName()
	store, err := d.storeFor(roomID)
	if err != nil {
		return shown
	}
	evs, err := store.ListRoom(roomID)
	if err != nil {
		return shown
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if e := evs[i]; e.EventType == EventUserPrompt && e.OriginSessionID == sid {
			return shown + " that last shared \u201c" + promptStart(e.Content) + "\u201d"
		}
	}
	return shown + " that has shared no turn yet"
}

// resumeFromPage resumes session sid once the user's passkey approved the card a click on the page
// made, as the click itself does on a page the passkey signed in.
func (d *Daemon) resumeFromPage(sid string) (string, error) {
	was := d.members.SessionPaused(sid)
	room, err := d.members.ResumeSession(sid)
	var sharing *NotPausedError
	if err != nil && !errors.As(err, &sharing) {
		return "", err
	}
	d.pageSharing.note(sid, was)
	d.notify()
	return "This session shares its turns with " + room.RoomName + " again, from its next turn.", nil
}

// sharingRefusal answers a click the daemon did not carry out, as JSON, which the page reads.
func sharingRefusal(w http.ResponseWriter, status int, why string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": why})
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

// sessionsHere is this machine's report of its own sessions in a room, a count of none included, so
// that an asking machine tells a machine with no session in the room from one whose report it lacks.
func (d *Daemon) sessionsHere(roomID string) *sessionsReport {
	n := d.members.SessionsInRoom(roomID)
	if n == 0 {
		return &sessionsReport{}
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
	if r == nil {
		delete(d.sessionReports, k)
	} else {
		if d.sessionReports == nil {
			d.sessionReports = map[sessionReportKey]sessionReport{}
		}
		d.sessionReports[k] = sessionReport{sessionsReport: *r, at: time.Now()}
	}
	changed := had != (r != nil) || (had && r != nil && old.sessionsReport != *r)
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
			ps[i].Paused, ps[i].Sessions, ps[i].sessionsKnown = r.Paused, r.InRoom, true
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
