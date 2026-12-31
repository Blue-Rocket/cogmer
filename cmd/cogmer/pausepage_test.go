package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// The room's page pauses and resumes a session of the machine that serves it, as the commands typed
// in that session do, and a pause is in the main database file before it is reported (D-462,
// pausing makes a session's turns private while the session goes on receiving its room).

// sharingClick is what a click on the room's page sends the daemon, with or without the header only
// the daemon's own pages send, and the answer's status.
func (r *pauseRig) sharingClick(path, roomID, handle string, header bool, origin string) (int, string) {
	r.t.Helper()
	b, _ := json.Marshal(sharingRequest{Room: roomID, Session: handle})
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	if header {
		req.Header.Set(localGuardHeader, localGuardValue)
		proveTestRequest(req)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	r.d.LocalRoutes().ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// resumeOnPage clicks Resume sharing on the computer's page for the session handle names, checks that
// the click alone resumed nothing and gave the signing page, and approves it as the user's passkey would,
// through what the daemon does once the passkey signs (D-479, an act that starts or widens the user's
// own sharing, or changes a name they give, completes only when their own message in its turn names it).
func (r *pauseRig) resumeOnPage(handle string) {
	r.t.Helper()
	sid, ok := r.d.sessionByHandle(r.room.RoomID, handle)
	if !ok {
		r.t.Fatal("no session by that handle")
	}
	was := r.d.members.SessionPaused(sid)
	code, body := r.sharingClick("/room/session/resume", r.room.RoomID, handle, true, "")
	var res struct {
		SignURL string `json:"signUrl"`
	}
	if code != http.StatusOK || json.Unmarshal([]byte(body), &res) != nil || res.SignURL == "" {
		r.t.Fatalf("the page's resume was answered %d %s", code, body)
	}
	if r.d.members.SessionPaused(sid) != was {
		r.t.Fatal("the click alone changed the session")
	}
	r.d.acts.mu.Lock()
	for _, a := range append([]*pendingAct(nil), r.d.acts.acts...) {
		if a.Req.Act == actResume && a.Req.FromPage && a.Req.Session == sid {
			r.d.acts.drop(a.ID)
		}
	}
	r.d.acts.mu.Unlock()
	if _, err := r.d.resumeFromPage(sid); err != nil {
		r.t.Fatal(err)
	}
}

// ownSession is what the room's snapshot says of the rig's session.
func (r *pauseRig) ownSession() uiSession {
	r.t.Helper()
	st, err := r.d.snapshot(r.room)
	if err != nil {
		r.t.Fatal(err)
	}
	if len(st.OwnSessions) != 1 {
		r.t.Fatalf("the snapshot names %d sessions of this machine, want 1: %+v", len(st.OwnSessions), st.OwnSessions)
	}
	return st.OwnSessions[0]
}

// The snapshot names the session by a handle and points at the latest turn it shared, its answer,
// with the start of its last shared prompt; a click on the page's button pauses the session, so that
// its next turn is withheld, and a click on Resume shares its next turn again.
func TestTheRoomPagesButtonsPauseAndResumeTheSessionAsTheCommandsDo(t *testing.T) {
	r := newPauseRig(t)
	r.prompt("p0", "an older shared prompt")
	r.answer("p0", "an older shared answer")
	r.colleagueSays("a colleague's turn in between")
	r.prompt("p1", "the latest shared prompt, which is long enough that the page quotes only its start")
	r.answer("p1", "the latest shared answer")

	s := r.ownSession()
	evs, err := r.store.ListRoom(r.room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var answer string
	for _, e := range evs {
		if e.Content == "the latest shared answer" {
			answer = e.ID()
		}
	}
	if s.Turn != answer || s.Paused || s.Handle == "" || s.Handle == "mine" {
		t.Errorf("the snapshot says of the session %+v, want its handle and its turn %s", s, answer)
	}
	if want := "the latest shared prompt, which is long enough t…"; s.Shared != want {
		t.Errorf("the snapshot quotes the session's last shared prompt as %q, want %q", s.Shared, want)
	}

	if code, body := r.sharingClick("/room/session/pause", r.room.RoomID, s.Handle, true, ""); code != http.StatusOK {
		t.Fatalf("the page's pause was answered %d %s", code, body)
	}
	if !r.d.members.SessionPaused("mine") || !r.ownSession().Paused {
		t.Fatal("the page's pause did not pause the session")
	}
	r.prompt("p2", "PRIVATE AFTER THE CLICK")
	r.answer("p2", "PRIVATE ANSWER AFTER THE CLICK")
	if r.sent("PRIVATE AFTER THE CLICK") || r.sent("PRIVATE ANSWER AFTER THE CLICK") {
		t.Error("a turn taken after the page's pause was sent")
	}
	if got := r.ownSession(); got.Turn != answer {
		t.Errorf("the paused session's latest shared turn is %s, want %s", got.Turn, answer)
	}

	r.resumeOnPage(s.Handle)
	if r.d.members.SessionPaused("mine") {
		t.Fatal("the page's resume did not resume the session")
	}
	r.prompt("p3", "SHARED AFTER RESUMING")
	if !r.sent("SHARED AFTER RESUMING") {
		t.Error("a turn taken after the page's resume was not sent")
	}
	if r.sent("PRIVATE AFTER THE CLICK") {
		t.Error("resuming sent a turn taken while paused")
	}
}

// A page cannot pause or resume a session without the header only the daemon's own pages send, nor
// from another origin, nor by a read, and a click acts only on a session of this machine in the room
// it names: a session of another room, one that left, and a handle another machine's key made are
// refused, and none changes what the session does.
func TestTheRoomPagesPauseAndResumeRefuseAPageAndEverySessionButThisMachinesInTheRoom(t *testing.T) {
	r := newPauseRig(t)
	handle := r.ownSession().Handle

	other, err := createTestRoom(r.d.members, r.d.id.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.d.members.BindSession("elsewhere", other.RoomID); err != nil {
		t.Fatal(err)
	}
	if err := r.d.members.BindSession("gone", r.room.RoomID); err != nil {
		t.Fatal(err)
	}
	goneHandle := r.d.sessionHandle("gone")
	if _, err := r.d.members.LeaveSession("gone"); err != nil {
		t.Fatal(err)
	}
	another := &Daemon{id: testMachine(t), members: r.d.members}

	for _, path := range []string{"/room/session/pause", "/room/session/resume"} {
		if path == "/room/session/resume" {
			if _, err := r.d.members.PauseSession("mine"); err != nil {
				t.Fatal(err)
			}
		}
		paused := r.d.members.SessionPaused("mine")
		for name, c := range map[string]struct {
			room, handle string
			header       bool
			origin       string
			want         int
		}{
			"without the header":                 {r.room.RoomID, handle, false, "", http.StatusForbidden},
			"from another site's page":           {r.room.RoomID, handle, true, "https://evil.example", http.StatusForbidden},
			"naming another room":                {other.RoomID, handle, true, "", http.StatusNotFound},
			"naming a session of another room":   {r.room.RoomID, r.d.sessionHandle("elsewhere"), true, "", http.StatusNotFound},
			"naming a session that left":         {r.room.RoomID, goneHandle, true, "", http.StatusNotFound},
			"with a handle another machine made": {r.room.RoomID, another.sessionHandle("mine"), true, "", http.StatusNotFound},
			"naming the session by its own name": {r.room.RoomID, "mine", true, "", http.StatusNotFound},
			"with no handle":                     {r.room.RoomID, "", true, "", http.StatusNotFound},
		} {
			if code, body := r.sharingClick(path, c.room, c.handle, c.header, c.origin); code != c.want {
				t.Errorf("%s %s was answered %d %s, want %d", path, name, code, body, c.want)
			}
			if r.d.members.SessionPaused("mine") != paused {
				t.Fatalf("%s %s changed whether the session is paused", path, name)
			}
		}
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set(localGuardHeader, localGuardValue)
		proveTestRequest(req)
		w := httptest.NewRecorder()
		r.d.LocalRoutes().ServeHTTP(w, req)
		if w.Code != http.StatusMethodNotAllowed || r.d.members.SessionPaused("mine") != paused {
			t.Errorf("a read of %s was answered %d", path, w.Code)
		}
	}
	if r.d.members.SessionPaused("elsewhere") {
		t.Error("a click paused a session of another room")
	}
}

// A cloud session's page pauses and resumes the session only on a connection its user's passkey
// signed in, as it reads the room only on one (D-422, a cloud session's page reads nothing until the
// user's passkey signs in that browser, which admits a key the page keeps).
func TestACloudSessionsPagePausesAndResumesItsSessionOnlyOnceSignedIn(t *testing.T) {
	c, p, room, base := cloudPageServing(t)
	if err := c.d.members.BindSession("cloud-session", room.RoomID); err != nil {
		t.Fatal(err)
	}
	click := sharingRequest{Room: room.RoomID, Session: c.d.sessionHandle("cloud-session")}

	page := openCloudPage(t, c, base)
	if status, body := page.postJSON("/room/session/pause", click); status != "401" {
		t.Errorf("a pause on a connection that holds only the link was answered %s %s", status, body)
	}
	if c.d.members.SessionPaused("cloud-session") {
		t.Fatal("a connection that holds only the link paused the session")
	}
	if _, err := c.d.members.PauseSession("cloud-session"); err != nil {
		t.Fatal(err)
	}
	if status, body := page.postJSON("/room/session/resume", click); status != "401" {
		t.Errorf("a resume on a connection that holds only the link was answered %s %s", status, body)
	}
	if !c.d.members.SessionPaused("cloud-session") {
		t.Fatal("a connection that holds only the link resumed the session")
	}

	signInCloudPage(t, c, p, newPageKey(t), page)
	if status, body := page.postJSON("/room/session/resume", click); status != "200" || c.d.members.SessionPaused("cloud-session") {
		t.Fatalf("a signed-in page's resume was answered %s %s", status, body)
	}
	if status, body := page.postJSON("/room/session/pause", click); status != "200" || !c.d.members.SessionPaused("cloud-session") {
		t.Fatalf("a signed-in page's pause was answered %s %s", status, body)
	}
}

// A pause and a resume are in the database's main file when they are reported, so that a copy of the
// main file taken without the write-ahead log beside it, as a cloud session's state can come back,
// holds the session paused and its next turn is withheld.
func TestAPauseIsInTheMainDatabaseFileWhenItIsReported(t *testing.T) {
	r := newPauseRig(t)
	// What came before the pause is in the main file, so that only the pause can be missing from it.
	if _, err := r.d.members.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	r.withMainFileOnly()
	if !r.d.members.SessionPaused("mine") {
		t.Fatal("the main database file holds the session unpaused after a pause was reported")
	}
	r.prompt("p1", "PRIVATE AFTER LOSING THE LOG")
	if r.sent("PRIVATE AFTER LOSING THE LOG") {
		t.Error("the session's turn was sent after its state came back without the log")
	}

	if _, err := r.d.members.ResumeSession("mine"); err != nil {
		t.Fatal(err)
	}
	r.withMainFileOnly()
	if r.d.members.SessionPaused("mine") {
		t.Error("the main database file holds the session paused after a resume was reported")
	}
}

// withMainFileOnly replaces the daemon's membership with a copy of its main database file alone, as a
// state directory that came back without the write-ahead log and its index.
func (r *pauseRig) withMainFileOnly() {
	r.t.Helper()
	db := filepath.Join(homeDir(), "membership.db")
	snap := filepath.Join(r.t.TempDir(), "membership.db")
	copyFile(r.t, db, snap)
	r.d.members.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(db + suffix); err != nil && !os.IsNotExist(err) {
			r.t.Fatal(err)
		}
	}
	copyFile(r.t, snap, db)
	m, err := OpenMembership()
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { m.Close() })
	r.d.members = m
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// A paused session whose binding is written again, as a join of the room it is in writes it, and whose
// daemon opens the membership database again, as a restart does, is still paused, and its next turn is
// not sent.
func TestAPauseOutlastsJoiningTheSameRoomAgainAndReopeningTheDatabase(t *testing.T) {
	r := newPauseRig(t)
	room, err := r.d.members.PauseSession("mine")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.d.members.BindSession("mine", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if !r.d.members.SessionPaused("mine") {
		t.Fatal("joining the same room again took the session out of its pause")
	}
	r.d.members.Close()
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	r.d.members = m
	if !r.d.members.SessionPaused("mine") {
		t.Fatal("opening the database again took the session out of its pause")
	}
	r.prompt("p1", "PRIVATE AFTER REJOINING")
	if r.sent("PRIVATE AFTER REJOINING") {
		t.Error("a paused session's turn was sent after it joined its room again")
	}
}
