package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Every colleague has a name the user gives them from the moment they are recorded,
// and is unverified until the two words match (D-313). An unverified colleague
// exchanges nothing (D-054), so a name on one names an inert row. This file holds
// what happens when nobody is present to choose the name: the colleague's own chosen
// name is used, and a name another key holds becomes the first free numbered name
// (D-315), and a colleague recorded before every colleague had a name is named the
// same way, or the user is asked once (D-316).

// chosenName is the name a colleague chose for themselves, as far as this machine
// can tell: the display name on their latest turn in any room here. It is empty when
// none is known, or when it is the fingerprint computed from their key.
func (m *Membership) chosenName(peer string) string {
	name := reportedNames([]string{peer})[peer]
	if name == PeerName(peer) {
		return ""
	}
	return name
}

// RecordUnattended records a colleague with nobody present to choose their name:
// under candidate, or, given none, the name they chose for themselves, settled with
// any key that holds it as claim settles it (D-315). A colleague for whom no name can
// be found is recorded with none, and the view asks the user to name them (D-316). A
// colleague already recorded keeps the name they have. It returns the name written.
func (m *Membership) RecordUnattended(id *Identity, peerID, candidate, origin string) (string, error) {
	if _, err := PublicFromPeerID(peerID); err != nil {
		return "", fmt.Errorf("refusing to record an identifier that names no key: %w", err)
	}
	peerID = m.colleagueOf(peerID)
	if m.Knows(peerID) {
		return m.Label(peerID), nil
	}
	want, adopted := sanitizeName(candidate), false
	if want == PeerName(peerID) {
		want = ""
	}
	if want == "" {
		want = m.chosenName(peerID)
		adopted = want != ""
	}
	if want == "" {
		if err := m.writeName(peerID, "", origin); err != nil {
			return "", err
		}
		return "", m.listIfDiffers(id, m.listsFor(id), peerID)
	}
	return m.claim(id, m.listsFor(id), peerID, want, origin, adopted)
}

// listsFor is the user's lists, or empty ones for a machine with no user.
func (m *Membership) listsFor(id *Identity) userLists {
	if id.HasUser() {
		return m.lists(id.User)
	}
	return userLists{colleagues: map[string]colleagueEntry{}, rooms: map[string]roomEntry{}}
}

// keeps reports whether key a keeps a name it and key b were both given: a verified key
// over one not verified, and of two alike, the one recorded first on any of the user's
// machines, then the lower key, so that every path and every machine decides alike
// (D-315).
func (m *Membership) keeps(l userLists, a, b string) bool {
	if va, vb := m.verifiedIn(l, a), m.verifiedIn(l, b); va != vb {
		return va
	}
	return m.recordedFirst(l, a, b)
}

// verifiedIn is whether a key is verified here, or, for one not recorded here, on the
// user's lists.
func (m *Membership) verifiedIn(l userLists, k string) bool {
	if m.Knows(k) {
		return m.IsVerified(k)
	}
	return l.colleagues[k].Verified != ""
}

// claim gives peer the name want with nobody present, and returns the name peer has
// after. A name another key holds goes to whichever of the two keeps keeps it, and the
// other takes the first free numbered name; a numbered name given to another key is
// never taken. Every number is kept with its key, every clash is recorded for the
// notice, and both keys' names go to the user's lists, so that every machine of the
// user's settles on the same names (D-315; D-228, a user's colleagues, verifications,
// labels and rooms belong to the user and are copied between the user's machines).
// adopted says want is the name the colleague chose, which the view shows once
// (D-313).
func (m *Membership) claim(id *Identity, l userLists, peer, want, origin string, adopted bool) (string, error) {
	final := want
	if holder := m.holderOf(want, peer); holder != "" {
		if m.keeps(l, peer, holder) {
			if err := m.yield(id, holder, want, peer, origin); err != nil {
				return "", err
			}
		} else {
			n, err := m.standIn(peer, want, origin)
			if err != nil {
				return "", err
			}
			final = n
			m.recordClash(peer, want, holder)
		}
	} else if base, n, ok := splitNumbered(want); ok && (m.numberTakenByAnother(want, peer) || m.holderOf(base, peer) != "") {
		h := m.holderOf(base, peer)
		switch {
		case h != "" && m.keeps(l, peer, h):
			if err := m.yield(id, h, base, peer, origin); err != nil {
				return "", err
			}
			final = base
		case m.numberTakenByAnother(want, peer):
			s, err := m.standIn(peer, base, origin)
			if err != nil {
				return "", err
			}
			final = s
			if h != "" {
				m.recordClash(peer, base, h)
			}
		default:
			if err := m.writeName(peer, want, origin); err != nil {
				return "", err
			}
			m.keepNumber(base, n, peer)
			m.recordClash(peer, base, h)
		}
	} else if err := m.writeName(peer, want, origin); err != nil {
		return "", err
	}
	if adopted {
		m.recordAdopted(peer, final)
	}
	return final, m.listIfDiffers(id, l, peer)
}

// listIfDiffers writes a colleague to the user's lists when the lists do not hold them
// or hold another name for them, and otherwise writes nothing, so that applying the
// lists never signs again what another machine wrote.
func (m *Membership) listIfDiffers(id *Identity, l userLists, peer string) error {
	if v, ok := l.colleagues[peer]; ok && v.Label == m.Label(peer) {
		return nil
	}
	return m.RecordColleague(id, peer)
}

// yield gives holder the first free numbered form of name and winner the name, records
// the clash, and writes holder's new name to the user's lists.
func (m *Membership) yield(id *Identity, holder, name, winner, origin string) error {
	if _, err := m.standIn(holder, name, ""); err != nil {
		return err
	}
	if err := m.writeName(winner, name, origin); err != nil {
		return err
	}
	m.recordClash(holder, name, winner)
	return m.RecordColleague(id, holder)
}

// standIn gives peerID the first free numbered form of base, keeping a numbered form
// of base it already has, records a colleague not yet recorded, and returns the name.
// The caller records the clash once the other key has the name (D-315).
func (m *Membership) standIn(peerID, base, origin string) (string, error) {
	if b, n, ok := splitNumbered(m.Label(peerID)); ok && b == base && !m.numberTakenByAnother(m.Label(peerID), peerID) {
		m.keepNumber(base, n, peerID)
		return m.Label(peerID), nil
	}
	numbered, n := m.freeNumberedName(base, peerID)
	m.keepNumber(base, n, peerID)
	return numbered, m.writeName(peerID, numbered, origin)
}

// resettle settles again every clash peer is part of, once whether it is verified has
// changed: a key that keeps the name over the key holding it takes it, and the other
// takes a numbered name (D-315).
func (m *Membership) resettle(id *Identity, peer string) error {
	rows, err := m.db.Query(`SELECT peer_id, base, other FROM name_clashes WHERE peer_id = ? OR other = ?`, peer, peer)
	if err != nil {
		return err
	}
	var clashes []NameClash
	for rows.Next() {
		var c NameClash
		if rows.Scan(&c.Peer, &c.Base, &c.Other) == nil {
			clashes = append(clashes, c)
		}
	}
	rows.Close()
	l := m.listsFor(id)
	var errs []error
	for _, c := range clashes {
		if m.Label(c.Other) == c.Base && m.Knows(c.Peer) && m.keeps(l, c.Peer, c.Other) {
			errs = append(errs, m.yield(id, c.Other, c.Base, c.Peer, ""), m.RecordColleague(id, c.Peer))
		}
	}
	return errors.Join(errs...)
}

// recordAdopted keeps a name this machine adopted for a colleague with nobody present,
// so that the view says so once, with how to rename them (D-313).
func (m *Membership) recordAdopted(peerID, name string) {
	if _, err := m.db.Exec(`INSERT INTO adopted_names (peer_id, name, adopted_at) VALUES (?,?,?)
		ON CONFLICT(peer_id) DO UPDATE SET name = excluded.name, adopted_at = excluded.adopted_at, noticed_at = NULL`,
		peerID, name, time.Now().UTC().Format(time.RFC3339)); err != nil {
		log.Printf("colleagues: could not keep that %s was named %s: %v", peerID, name, err)
	}
	log.Printf("colleagues: named %s %s, from the name they chose; /cogmer:peer-rename %s <name> changes it", peerID, name, name)
}

// AdoptedName is a name adopted with nobody present that the user has not yet been
// shown.
type AdoptedName struct {
	Peer, Name string
}

// AdoptedNames lists each name adopted with nobody present that the view has not yet
// shown, for a colleague who still has it.
func (m *Membership) AdoptedNames() []AdoptedName {
	rows, err := m.db.Query(`SELECT a.peer_id, a.name FROM adopted_names a JOIN known_peers k ON k.peer_id = a.peer_id
		WHERE a.noticed_at IS NULL AND k.name = a.name ORDER BY a.adopted_at, a.peer_id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []AdoptedName
	for rows.Next() {
		var a AdoptedName
		if rows.Scan(&a.Peer, &a.Name) == nil {
			out = append(out, a)
		}
	}
	return out
}

// MarkAdoptedNoticed records that the view showed the user the names adopted for them.
func (m *Membership) MarkAdoptedNoticed() error {
	_, err := m.db.Exec(`UPDATE adopted_names SET noticed_at = ? WHERE noticed_at IS NULL`, time.Now().UTC().Format(time.RFC3339))
	return err
}

// holderOf is the key other than peerID that has name, or empty.
func (m *Membership) holderOf(name, peerID string) string {
	var holder string
	_ = m.db.QueryRow(`SELECT peer_id FROM known_peers WHERE name = ? AND peer_id <> ?`, name, peerID).Scan(&holder)
	return holder
}

// numberTakenByAnother reports whether name is a numbered name this machine gave a
// key other than peerID, which is never given to a second key.
func (m *Membership) numberTakenByAnother(name, peerID string) bool {
	base, n, ok := splitNumbered(name)
	if !ok {
		return false
	}
	var owner string
	if err := m.db.QueryRow(`SELECT peer_id FROM stand_in_names WHERE base = ? AND number = ?`, base, n).Scan(&owner); err != nil {
		return false
	}
	return owner != peerID
}

// splitNumbered splits "Sam 2" into "Sam" and 2. Only a number of 2 or more after a
// space counts, since the first holder of a name has it unnumbered.
func splitNumbered(name string) (string, int, bool) {
	sp := strings.LastIndex(name, " ")
	if sp <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(name[sp+1:])
	if err != nil || n < 2 || strconv.Itoa(n) != name[sp+1:] {
		return "", 0, false
	}
	return name[:sp], n, true
}

// freeNumberedName is the first of "base 2", "base 3" and on that no other key has as
// its name and that was never given to another key, checked against this machine's
// names before it is written. The base is shortened when the whole would be longer
// than a name may be, so that the number survives sanitizeName.
func (m *Membership) freeNumberedName(base, peerID string) (string, int) {
	for n := 2; ; n++ {
		suffix := " " + strconv.Itoa(n)
		b := base
		for len(b)+len(suffix) > 32 && b != "" {
			_, size := utf8.DecodeLastRuneInString(b)
			b = strings.TrimSpace(b[:len(b)-size])
		}
		cand := b + suffix
		if m.holderOf(cand, peerID) == "" && !m.numberTakenByAnother(cand, peerID) {
			return cand, n
		}
	}
}

// keepNumber records that base n was given to peerID, so it is never given to
// another key.
func (m *Membership) keepNumber(base string, n int, peerID string) {
	if b, _, ok := splitNumbered(fmt.Sprintf("%s %d", base, n)); ok {
		base = b
	}
	if _, err := m.db.Exec(`INSERT OR IGNORE INTO stand_in_names (base, number, peer_id) VALUES (?,?,?)`, base, n, peerID); err != nil {
		log.Printf("colleagues: could not keep the number given to %s: %v", peerID, err)
	}
}

func (m *Membership) recordClash(peerID, base, other string) {
	if _, err := m.db.Exec(`INSERT INTO name_clashes (peer_id, base, other) VALUES (?,?,?)
		ON CONFLICT(peer_id) DO UPDATE SET base = excluded.base, other = excluded.other`, peerID, base, other); err != nil {
		log.Printf("colleagues: could not keep the clash of %s with %s: %v", peerID, other, err)
	}
}

// dropClashes ends every clash peerID is part of, once it is renamed or forgotten.
func (m *Membership) dropClashes(peerID string) {
	_, _ = m.db.Exec(`DELETE FROM name_clashes WHERE peer_id = ? OR other = ?`, peerID, peerID)
}

// NameClash is a colleague recorded under a numbered name because another key held
// the name, and that key.
type NameClash struct {
	Peer    string // the colleague under the numbered name
	Base    string // the name the other key holds
	Other   string // the key that holds it
	Noticed bool   // whether the user dismissed the notice on this machine
}

// NameClashes lists every clash that stands: both keys are still recorded, and
// neither has been renamed since.
func (m *Membership) NameClashes() []NameClash {
	rows, err := m.db.Query(`SELECT c.peer_id, c.base, c.other, c.noticed_at IS NOT NULL FROM name_clashes c
		JOIN known_peers a ON a.peer_id = c.peer_id JOIN known_peers b ON b.peer_id = c.other
		WHERE b.name = c.base ORDER BY c.base, c.peer_id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []NameClash
	for rows.Next() {
		var c NameClash
		if rows.Scan(&c.Peer, &c.Base, &c.Other, &c.Noticed) == nil {
			out = append(out, c)
		}
	}
	return out
}

// MarkClashNoticed records that the user dismissed the notice about peer's clash on
// this machine, so it is shown once.
func (m *Membership) MarkClashNoticed(peer string) error {
	_, err := m.db.Exec(`UPDATE name_clashes SET noticed_at = ? WHERE peer_id = ? AND noticed_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339), peer)
	return err
}

// Origin is where a colleague came from, in words, or empty when this machine
// recorded them before it noted that.
func (m *Membership) Origin(peer string) string {
	var origin string
	_ = m.db.QueryRow(`SELECT COALESCE(origin, '') FROM known_peers WHERE peer_id = ?`, m.colleagueOf(peer)).Scan(&origin)
	return origin
}

// NameUnnamed gives every colleague with no name the name they chose for themselves,
// settled with any key that holds it as claim settles it, and leaves with none a
// colleague whose chosen name cannot be found, for the view to ask about (D-316). It
// runs when the daemon starts, since a colleague's chosen name is read from the rooms
// on this machine.
func (m *Membership) NameUnnamed(id *Identity) {
	rows, err := m.db.Query(`SELECT peer_id FROM known_peers WHERE name = '' ORDER BY added_at, peer_id`)
	if err != nil {
		return
	}
	var unnamed []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			unnamed = append(unnamed, p)
		}
	}
	rows.Close()
	for _, p := range unnamed {
		if chosen := m.chosenName(p); chosen != "" {
			if _, err := m.claim(id, m.listsFor(id), p, chosen, "", true); err != nil {
				log.Printf("colleagues: could not name %s: %v", p, err)
			}
		}
	}
}

// UnnamedToAsk lists the colleagues with no name whom the view has not yet asked
// the user to name.
func (m *Membership) UnnamedToAsk() []KnownPeer {
	known, err := m.KnownPeers()
	if err != nil {
		return nil
	}
	var out []KnownPeer
	for _, p := range known {
		if p.Name != "" {
			continue
		}
		var n int
		if m.db.QueryRow(`SELECT COUNT(*) FROM naming_asked WHERE peer_id = ?`, p.PeerID).Scan(&n) == nil && n == 0 {
			out = append(out, p)
		}
	}
	return out
}

// MarkNamingAsked records that the view asked the user to name peer, and the user
// answered or put it off, so it is asked once.
func (m *Membership) MarkNamingAsked(peer string) error {
	_, err := m.db.Exec(`INSERT OR IGNORE INTO naming_asked (peer_id, asked_at) VALUES (?,?)`,
		peer, time.Now().UTC().Format(time.RFC3339))
	return err
}

// calledOrKey is what a colleague is called in a message the user may type back: the
// name the user gives them, or their key when they have none, since a derived name is
// never something a user types (D-021).
func (m *Membership) calledOrKey(peer string) string {
	return firstNonEmpty(m.Label(peer), peer)
}

// clashNotice says what a clash is to the user, and where each of the two came from,
// as the colleague list prints it.
func clashNotice(m *Membership, c NameClash) string {
	var b strings.Builder
	b.WriteString(clashNoticeText(m, c))
	b.WriteString("\n")
	for _, k := range []string{c.Other, c.Peer} {
		state := "not verified"
		if m.IsVerified(k) {
			state = "verified"
		}
		fmt.Fprintf(&b, "  %s: %s, %s\n", m.calledOrKey(k), state, originText(m.Origin(k)))
	}
	b.WriteString(commandText("Renaming either one ends this: /cogmer:peer-rename <name> <new name>."))
	return b.String()
}

// clashNoticeText is the notice every machine of the user's shows once: a second key
// calls itself by a name the user gives a colleague, which of the two the user
// verified, and that a second key they were not expecting is not to be verified until
// they have checked (D-315).
func clashNoticeText(m *Membership, c NameClash) string {
	second := m.calledOrKey(c.Peer)
	var verified string
	switch first, other := m.IsVerified(c.Other), m.IsVerified(c.Peer); {
	case first && other:
		verified = "You verified both."
	case first:
		verified = fmt.Sprintf("You verified the first, %s, and not %s.", c.Base, second)
	case other:
		verified = fmt.Sprintf("You verified %s, and not the first, %s.", second, c.Base)
	default:
		verified = "You verified neither."
	}
	return fmt.Sprintf("A second key calls itself %s, so it is recorded as %s. %s If you were not expecting another %s, do not verify %s until you have checked with them.",
		c.Base, second, verified, c.Base, second)
}

// originText says where a colleague came from, for a colleague recorded before this
// machine noted it too.
func originText(origin string) string {
	if origin == "" {
		return "recorded before cogmer noted where a colleague came from"
	}
	return "from " + origin
}

// clearName takes back the name a pairing gave a colleague recorded with none, when
// the words did not match (D-184).
func (m *Membership) clearName(peer string) error {
	_, err := m.db.Exec(`UPDATE known_peers SET name = '' WHERE peer_id = ?`, m.colleagueOf(peer))
	return err
}

// namesView is what the view shows about colleagues' names.
type namesView struct {
	Clashes []clashView   `json:"clashes,omitempty"`
	Adopted []adoptedView `json:"adopted,omitempty"`
	Unnamed []unnamedView `json:"unnamed,omitempty"`
}

// adoptedView is a name adopted for a colleague with nobody present, shown once
// (D-313).
type adoptedView struct {
	Peer        string `json:"peer"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Origin      string `json:"origin"`
}

// clashView is one clash: the notice, until the user dismisses it on this machine, and
// the two colleagues with whether each is verified and where each came from, until one
// is renamed (D-315).
type clashView struct {
	Peer    string       `json:"peer"`
	Notice  string       `json:"notice,omitempty"`
	Holders []holderView `json:"holders"`
}

type holderView struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Verified    bool   `json:"verified"`
	Origin      string `json:"origin"`
}

// unnamedView is a colleague with no name, whom the view asks the user to name once
// (D-316). The fingerprint is shown, since the colleague has no other name to show.
type unnamedView struct {
	PeerID      string `json:"peerId"`
	Fingerprint string `json:"fingerprint"`
	Verified    bool   `json:"verified"`
	Origin      string `json:"origin"`
}

func (d *Daemon) namesView() *namesView {
	m := d.members
	var v namesView
	for _, c := range m.NameClashes() {
		cv := clashView{Peer: c.Peer}
		if !c.Noticed {
			cv.Notice = clashNoticeText(m, c)
		}
		for _, k := range []string{c.Other, c.Peer} {
			h := holderView{Name: m.calledOrKey(k), Verified: m.IsVerified(k), Origin: originText(m.Origin(k))}
			if !h.Verified {
				h.Fingerprint = PeerName(k)
			}
			cv.Holders = append(cv.Holders, h)
		}
		v.Clashes = append(v.Clashes, cv)
	}
	for _, a := range m.AdoptedNames() {
		v.Adopted = append(v.Adopted, adoptedView{Peer: a.Peer, Name: a.Name, Fingerprint: PeerName(a.Peer), Origin: originText(m.Origin(a.Peer))})
	}
	for _, p := range m.UnnamedToAsk() {
		v.Unnamed = append(v.Unnamed, unnamedView{PeerID: p.PeerID, Fingerprint: PeerName(p.PeerID),
			Verified: p.VerifiedAt != "", Origin: originText(p.Origin)})
	}
	if len(v.Clashes) == 0 && len(v.Adopted) == 0 && len(v.Unnamed) == 0 {
		return nil
	}
	return &v
}

type namesRequest struct {
	Peer string `json:"peer"`
	Name string `json:"name"`
}

// handleNamesNoticed records that the user dismissed a clash's notice on this
// machine, so it is shown once (D-315).
func (d *Daemon) handleNamesNoticed(w http.ResponseWriter, r *http.Request) {
	var req namesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.members.MarkClashNoticed(req.Peer); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	d.notify()
	writeJSON(w, map[string]string{"status": "noticed"})
}

// handleNamesName names a colleague with no name, from the view's question, and
// handleNamesLater puts the question off; either way it is asked once (D-316).
func (d *Daemon) handleNamesName(w http.ResponseWriter, r *http.Request) {
	var req namesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !d.members.Knows(req.Peer) || d.members.Label(req.Peer) != "" {
		writeJSON(w, map[string]string{"error": "that colleague has a name already"})
		return
	}
	name := sanitizeName(req.Name)
	if name == "" {
		writeJSON(w, map[string]string{"error": "give them a name"})
		return
	}
	if err := d.members.Allow(req.Peer, name); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	_ = d.members.MarkNamingAsked(req.Peer)
	if err := d.members.RecordColleague(d.id, req.Peer); err != nil {
		log.Printf("names: the name of %s was not written to your lists: %v", req.Peer, err)
	}
	d.notify()
	writeJSON(w, map[string]string{"status": "named", "name": name})
}

func (d *Daemon) handleNamesLater(w http.ResponseWriter, r *http.Request) {
	var req namesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.members.MarkNamingAsked(req.Peer); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	d.notify()
	writeJSON(w, map[string]string{"status": "later"})
}

// handleNamesAdopted records that the user saw the names adopted for colleagues with
// nobody present, so the view shows them once (D-313).
func (d *Daemon) handleNamesAdopted(w http.ResponseWriter, r *http.Request) {
	if err := d.members.MarkAdoptedNoticed(); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	d.notify()
	writeJSON(w, map[string]string{"status": "noticed"})
}
