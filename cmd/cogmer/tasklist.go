package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"
)

// --- the user's cloud sessions, listed and ended from the machines page ---
//
// Every cloud session that speaks for the user is listed on the machines page of each of the user's
// machines, and the user ends any of them there with a removal notice their passkey signs, which
// receivers honor as for a machine, so that a copied key stops being renewed and accepted at once
// rather than when the renewals run out (D-502, a user sees every cloud session that speaks for
// them and ends any of them with their passkey; D-387, the user's machines renew a cloud task's
// certificate for three days at a time, and a task none renews pauses its sharing). The user's
// machines exchange the passkey's certificates of the user's sessions with the other records they
// exchange, so that a session that reached any of them is listed on each.

// taskSeenSchema keeps, for each cloud session of this machine's user that asked this machine for
// the user's lists, when it last asked and the expiry of the renewal this machine last gave it.
const taskSeenSchema = `
CREATE TABLE IF NOT EXISTS task_seen (
  user          TEXT NOT NULL,
  task          TEXT NOT NULL,
  asked_at      TEXT NOT NULL,
  renewed_until TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (user, task)
);
`

// noteTaskAsked records that task, a cloud session of user, asked this machine for the lists at at,
// and the expiry of the renewal this machine gave it then, if it gave one.
func (m *Membership) noteTaskAsked(user, task string, at time.Time, renewed string) error {
	_, err := m.db.Exec(`INSERT INTO task_seen (user, task, asked_at, renewed_until) VALUES (?,?,?,?)
		ON CONFLICT(user, task) DO UPDATE SET asked_at = excluded.asked_at,
			renewed_until = CASE WHEN excluded.renewed_until = '' THEN task_seen.renewed_until ELSE excluded.renewed_until END`,
		user, task, at.UTC().Format(time.RFC3339), renewed)
	return err
}

// taskSeen is what this machine recorded of task's last request: when it asked and the renewal
// this machine gave it, each empty when there is none.
func (m *Membership) taskSeen(user, task string) (asked, renewed string) {
	err := m.db.QueryRow(`SELECT asked_at, renewed_until FROM task_seen WHERE user = ? AND task = ?`, user, task).Scan(&asked, &renewed)
	if err != nil && err != sql.ErrNoRows {
		return "", ""
	}
	return asked, renewed
}

// cloudSessionView is one cloud session of the user as the machines page lists it.
type cloudSessionView struct {
	Session string `json:"session"`
	// Name is the name computed from the session's key, which tells two sessions apart.
	Name string `json:"name"`
	// Approved is when the user's passkey approved the session, worked out from when that approval
	// runs out.
	Approved string `json:"approved"`
	// Rooms are the names of the rooms the user approved the session for, as the user's lists name
	// them, and empty for one the lists do not name yet.
	Rooms []string `json:"rooms,omitempty"`
	// Until is the latest time this machine knows the session speaks for the user until: its
	// passkey's approval, or a renewal this machine gave it.
	Until string `json:"until"`
	// Asked is when the session last asked this machine for the user's lists, and empty when it never
	// asked this machine. This machine renews the session only on such a request.
	Asked string `json:"asked,omitempty"`
}

// cloudSessionViews is every cloud session of this machine's user that a passkey certificate this
// machine holds approves and no removal notice ends, newest approval first. A cloud session's own
// page lists none, since a cloud session renews nothing and its user ends sessions on a machine's
// page.
func (d *Daemon) cloudSessionViews() []cloudSessionView {
	id := d.id
	if !id.HasUser() || d.isTask() {
		return nil
	}
	user := id.User
	st := d.members.UserState(user, nil)
	ended := map[string]bool{}
	for _, r := range st.Removals {
		ended[r.Machine] = true
	}
	names := map[string]string{}
	for room, e := range d.members.lists(user).rooms {
		names[room] = e.Name
	}
	tasks := d.members.storedTasks(user)
	joins := d.members.taskJoinRooms(user)
	out := []cloudSessionView{}
	for key, t := range tasks {
		if ended[key] {
			continue
		}
		v := cloudSessionView{Session: key, Name: PeerName(key), Until: t.Expires}
		if exp, err := time.Parse(time.RFC3339, t.Expires); err == nil {
			v.Approved = exp.Add(-taskCertTTL).UTC().Format(time.RFC3339)
		}
		seen := map[string]bool{}
		for _, room := range append([]string{t.RoomFor(user)}, joins[key]...) {
			if n := names[room]; n != "" && !seen[n] {
				seen[n] = true
				v.Rooms = append(v.Rooms, n)
			}
		}
		sort.Strings(v.Rooms)
		asked, renewed := d.members.taskSeen(user, key)
		v.Asked = asked
		if renewed > v.Until {
			v.Until = renewed
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Approved != out[j].Approved {
			return out[i].Approved > out[j].Approved
		}
		return out[i].Session < out[j].Session
	})
	return out
}

// storedTasks is, by key, the latest passkey certificate this machine holds of each cloud session of
// user that verifies.
func (m *Membership) storedTasks(user string) map[string]CloudTask {
	out := map[string]CloudTask{}
	rows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordCloudTask)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var body string
		var k storedTask
		if rows.Scan(&body) != nil || json.Unmarshal([]byte(body), &k) != nil || k.User != user {
			continue
		}
		if k.Task.VerifyFor(user, k.Task.Session) != nil {
			continue
		}
		if cur, ok := out[k.Task.Session]; !ok || k.Task.Expires > cur.Expires {
			out[k.Task.Session] = k.Task
		}
	}
	return out
}

// taskJoinRooms is, by session key, each room a join record of user that this machine holds
// approves that session for.
func (m *Membership) taskJoinRooms(user string) map[string][]string {
	out := map[string][]string{}
	rows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordCloudJoin)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var body string
		var j CloudJoin
		if rows.Scan(&body) != nil || json.Unmarshal([]byte(body), &j) != nil || j.User != user {
			continue
		}
		if j.VerifyFor(user, j.Session) == nil {
			out[j.Session] = append(out[j.Session], j.Room)
		}
	}
	return out
}

type endSessionRequest struct {
	Session string `json:"session"`
}

// handleEndSession sends the user to the signing page with the notice that ends one of their cloud
// sessions, and keeps it once the passkey signs it, as a machine's removal is kept.
func (d *Daemon) handleEndSession(w http.ResponseWriter, r *http.Request) {
	var req endSessionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	page, err := d.endSession(req.Session)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, page)
}

// endSession makes the notice that ends the cloud session whose key is session, one the machines page
// lists, and has it wait for the passkey. The notice says that nobody other than the user could
// use the session and names, in each room whose structure this machine holds, the last of the
// session's turns held here, so that the turns it shared keep counting and anything it signs after
// them does not (D-502, a user sees every cloud session that speaks for them and ends any of them
// with their passkey; D-220, a removal is a notice, and each room's cutoff is an event the user's
// machines post).
func (d *Daemon) endSession(session string) (passkeyPage, error) {
	id := d.id
	if !IsP256ID(id.User) {
		return passkeyPage{}, errors.New("only your passkey ends a cloud session, and this machine's user has none")
	}
	if d.isTask() {
		return passkeyPage{}, errors.New("end a cloud session from the machines page of one of your own machines")
	}
	listed := false
	for _, v := range d.cloudSessionViews() {
		listed = listed || v.Session == session
	}
	if !listed {
		return passkeyPage{}, errors.New("that is not one of your cloud sessions, or it is ended already")
	}
	cutoffs, err := chosenCutoffs(d.cutoffRooms(session, false), nil)
	if err != nil {
		return passkeyPage{}, err
	}
	notice, err := NewNamedRemoval(id.User, session, false, cutoffs, "", 0)
	if err != nil {
		return passkeyPage{}, err
	}
	act := &passkeyAct{created: time.Now(), queue: []any{notice}, finish: func(signed []any) (any, error) {
		return d.keepRemoval(signed[0].(Removal), false)
	}}
	return d.awaitPasskey(act, id.Passkey)
}
