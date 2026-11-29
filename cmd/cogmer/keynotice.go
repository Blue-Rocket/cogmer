package main

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"
)

// Each of the user's machines tells the user when a new shared key is certified, in
// the view and once in each Claude Code session through a hook's systemMessage, until
// the user dismisses the notice on that machine (D-311, each of the user's machines
// tells the user when a new shared key is certified). A passkey's prompt never shows
// what it signs, so a key a hostile page had certified looks to every machine like
// one the user made, and only the user can tell them apart.

// keyNotice is a notice of one certificate of the user's winning chain.
type keyNotice struct {
	Hash       string `json:"hash"`
	Version    uint64 `json:"version"`
	ReceivedAt string `json:"receivedAt"`
	// Suspended says this machine is not certified under the new key.
	Suspended bool `json:"suspended,omitempty"`
	// Passkey says the user's master key is a passkey, which can sign a new key on top
	// of this one from this machine.
	Passkey bool `json:"passkey,omitempty"`
	// Disowns is the version of the key the certificate disowns, or 0 (D-314, a user
	// can disown a shared key they did not make).
	Disowns uint64 `json:"disowns,omitempty"`
	Text    string `json:"text"`
}

// KeyNotices gives the notices this machine shows id's user, oldest first. The first
// time it looks for a user it records every certificate it holds as told, so that a
// machine added to a user, or one upgraded, does not announce keys from before it.
func (m *Membership) KeyNotices(id *Identity) []keyNotice {
	if !id.HasUser() {
		return nil
	}
	st := m.UserState(id.User, nil)
	var seen int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM key_notices WHERE user = ?`, id.User).Scan(&seen); err != nil {
		return nil
	}
	if seen == 0 {
		for _, h := range st.SharedCerts {
			m.markKeyNotice(id.User, h, "held")
		}
		return nil
	}
	var out []keyNotice
	for v, h := range st.SharedCerts {
		if v < 2 {
			continue
		}
		hx := hex.EncodeToString(h[:])
		var state string
		err := m.db.QueryRow(`SELECT state FROM key_notices WHERE hash = ?`, hx).Scan(&state)
		if err == nil {
			continue
		}
		if err != sql.ErrNoRows {
			return nil
		}
		n := keyNotice{Hash: hx, Version: v, Passkey: IsP256ID(id.User)}
		var body string
		if err := m.db.QueryRow(`SELECT received_at, body FROM identity_records WHERE hash = ?`, hx).Scan(&n.ReceivedAt, &body); err != nil {
			continue
		}
		var c SharedKeyCert
		if json.Unmarshal([]byte(body), &c) == nil && c.Disowns != "" {
			for dv, dh := range st.SharedCerts {
				if HashString(dh) == c.Disowns {
					n.Disowns = dv
				}
			}
		}
		if ms, ok := st.Machines[id.PeerID]; !ok || ms.Cert.SharedVersion < v {
			n.Suspended = true
		}
		n.Text = keyNoticeText(n)
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out
}

// keyNoticeText is what the view and the hook say of a notice.
func keyNoticeText(n keyNotice) string {
	at := n.ReceivedAt
	if t, err := time.Parse(time.RFC3339, n.ReceivedAt); err == nil {
		at = t.Local().Format("2006-01-02 15:04")
	}
	s := fmt.Sprintf("cogmer: a new shared key, version %d, was certified for you with your passkey, and reached this machine on %s.", n.Version, at)
	if n.Disowns > 0 {
		which := fmt.Sprintf("the key of version %d", n.Disowns)
		if n.Disowns < n.Version-1 {
			which = fmt.Sprintf("the keys of versions %d to %d", n.Disowns, n.Version-1)
		}
		s += " It disowns " + which + ", so every machine only those keys certified is removed and its turns are marked."
	}
	if n.Suspended {
		s += " This machine is not certified under it, so it is suspended until you add it again from one of your machines that is"
		if n.Passkey {
			s += ", or sign a new key on top of it on this machine's page (/cogmer:self-machines) with your passkey"
		}
		s += "."
	}
	return s + " If you did not make this key, sign a new one from a machine you trust, and say this one was not yours."
}

// markKeyNotice records that the user needs no notice of the certificate h: this
// machine made it, held it before it first looked, or the user dismissed it.
func (m *Membership) markKeyNotice(user string, h [32]byte, state string) {
	_, _ = m.db.Exec(`INSERT OR IGNORE INTO key_notices (hash, user, state, at) VALUES (?,?,?,?)`,
		hex.EncodeToString(h[:]), user, state, time.Now().UTC().Format(time.RFC3339))
}

// DismissKeyNotice records the user's dismissal of the notice of the certificate whose
// hash is hx, on this machine alone.
func (m *Membership) DismissKeyNotice(user, hx string) error {
	raw, err := hex.DecodeString(hx)
	if err != nil || len(raw) != 32 {
		return fmt.Errorf("%.16q is not a certificate's hash", hx)
	}
	var h [32]byte
	copy(h[:], raw)
	m.markKeyNotice(user, h, "dismissed")
	return nil
}

// keyNoticeForSession is the first notice not yet shown in session, recorded as shown
// there, for a host that shows the person a hook's line, or "".
func (d *Daemon) keyNoticeForSession(host Host, session string) string {
	if _, ok := host.(noticeShower); !ok || session == "" {
		return ""
	}
	for _, n := range d.members.KeyNotices(d.id) {
		res, err := d.members.db.Exec(`INSERT OR IGNORE INTO key_notice_sessions (hash, session) VALUES (?,?)`, n.Hash, session)
		if err != nil {
			return ""
		}
		if k, _ := res.RowsAffected(); k == 1 {
			return n.Text
		}
	}
	return ""
}

// handleKeyNoticeDismiss is the view's dismissal of a notice.
func (d *Daemon) handleKeyNoticeDismiss(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash string `json:"hash"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil || !d.id.HasUser() {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.members.DismissKeyNotice(d.id.User, req.Hash); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	d.notify()
	writeJSON(w, map[string]string{"status": "dismissed"})
}
