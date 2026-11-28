package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

// Every colleague has a name the user gives them from the moment they are recorded,
// and is unverified until the two words match (D-313). An unverified colleague
// exchanges nothing (D-054), so a name on one names an inert row. This file holds
// what happens when nobody is present to choose the name: the colleague's own chosen
// name is used, and a colleague whose name another key holds is shown by it with the
// end of their key, computed each time it is shown (D-315), and a colleague recorded
// before every colleague had a name is named the same way, or the user is asked once
// (D-316).

// chosenName is the name a colleague chose for themselves, as far as this machine
// can tell: the display name on their latest turn signed for their user identity in
// any room here. It is empty when none is known, or when it is the fingerprint
// computed from their key.
func (m *Membership) chosenName(peer string) string {
	name := chosenNames([]string{peer})[peer]
	if name == PeerName(peer) {
		return ""
	}
	return name
}

// RecordUnattended records a colleague with nobody present to choose their name:
// under candidate, or, given none, the name they chose for themselves, placed as
// placeName places it (D-315). A colleague for whom no name can be found is recorded
// with none, and the view asks the user to name them (D-316). A colleague already
// recorded keeps the name they have. It returns the name written.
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
	name := ""
	if want == "" {
		if err := m.writeName(peerID, "", origin); err != nil {
			return "", err
		}
	} else {
		var err error
		if name, err = m.placeName(peerID, want, origin, false, adopted); err != nil {
			return "", err
		}
	}
	return name, m.listIfAbsent(id, peerID)
}

// listIfAbsent writes a colleague to the user's lists when the lists do not hold
// them, so that the user's other machines know them. A colleague the lists hold is
// left as the lists hold them, since this machine recorded them from the lists.
func (m *Membership) listIfAbsent(id *Identity, peer string) error {
	if !id.HasUser() {
		return nil
	}
	if _, ok := m.lists(id.User).colleagues[peer]; ok {
		return nil
	}
	return m.RecordColleague(id, peer)
}

// placeName gives peer the name want with nobody present, and returns the name peer
// has after. A name no other key holds is written. A name another key holds stays with
// that key, and peer is left with no name and shown by want with the end of their key
// until the user names them, unless want is a name the user gave, peer is verified and
// the key holding it is not: then peer takes the name, and that key is shown by it with
// the end of its own key. A name adopted from a claim never displaces anyone (D-315).
// Nothing here is written to the user's lists, so every machine of the user's places
// the name from the lists by this one rule. adopted says want is the name the
// colleague chose, which the view shows once (D-313).
func (m *Membership) placeName(peer, want, origin string, verified, adopted bool) (string, error) {
	holder := m.holderOf(want, peer)
	switch {
	case holder == "":
	case !adopted && m.yieldsToUsersName(holder, verified):
		// A name the user gave outranks a name a machine adopted, unless the holder is
		// verified and peer is not (D-315).
		if err := m.setClashing(holder, want, "", true); err != nil {
			return "", err
		}
	case verified && !adopted && !m.IsVerified(holder):
		if err := m.setClashing(holder, want, "", false); err != nil {
			return "", err
		}
	default:
		return "", m.setClashing(peer, want, origin, adopted)
	}
	if err := m.writeName(peer, want, origin); err != nil {
		return "", err
	}
	if adopted {
		if _, err := m.db.Exec(`UPDATE known_peers SET name_adopted = 1 WHERE peer_id = ?`, peer); err != nil {
			return "", err
		}
		m.recordAdopted(peer, want)
	}
	return want, nil
}

// setClashing records peer, with no name, as shown by name with the end of their key,
// since another key holds name, and whether name was adopted from a claim rather than
// given by the user, which decides who takes it once no key holds it (D-315).
func (m *Membership) setClashing(peer, name, origin string, adopted bool) error {
	flag := 0
	if adopted {
		flag = 1
	}
	if m.Knows(peer) && m.Label(peer) == "" && m.clashingName(peer) == name {
		_, err := m.db.Exec(`UPDATE known_peers SET clashing_adopted = MIN(clashing_adopted, ?) WHERE peer_id = ?`, flag, m.colleagueOf(peer))
		return err
	}
	// A colleague giving up a name of their own other than this one releases it; the
	// name a holder gives up to a verified key is taken by that key next.
	if before := m.Label(peer); before != name {
		defer m.releaseName(before)
	}
	_, err := m.db.Exec(`
		INSERT INTO known_peers (peer_id, name, added_at, origin, clashing_name, clashing_adopted) VALUES (?,'',?,NULLIF(?, ''),?,?)
		ON CONFLICT(peer_id) DO UPDATE SET name = '', name_adopted = 0, clashing_name = excluded.clashing_name,
			clashing_adopted = excluded.clashing_adopted, clash_noticed_at = NULL`,
		peer, time.Now().UTC().Format(time.RFC3339), origin, name, flag)
	if err == nil {
		log.Printf("colleagues: another key holds the name %s, so %s is shown as %s until you name them", name, peer, standIn(name, peer, standInChars))
	}
	return err
}

// clashingName is the name a colleague with no name is shown by with the end of
// their key, or empty.
func (m *Membership) clashingName(peer string) string {
	var name string
	_ = m.db.QueryRow(`SELECT COALESCE(clashing_name, '') FROM known_peers WHERE peer_id = ? AND name = ''`, m.colleagueOf(peer)).Scan(&name)
	return name
}

// standInMark separates a name from the end of a key in a stand-in, and standInChars
// is how many characters of the key a stand-in shows at least (D-315).
const (
	standInMark  = "\u00b7"
	standInChars = 4
)

// standIn is name followed by the last n characters of peer's key, as the key is
// written, such as Sam·3f9A.
func standIn(name, peer string, n int) string {
	return name + standInMark + keyEnd(peer, n)
}

// keyEnd is the last n characters of a key as it is written, without its prefix.
func keyEnd(peer string, n int) string {
	body := strings.TrimPrefix(peer, keyPrefix)
	if n > len(body) {
		n = len(body)
	}
	return body[len(body)-n:]
}

// ShownNames maps each colleague to the name the view and the commands show them by:
// the name the user gives them, or, for a colleague with none whose name another key
// holds, that name with the end of their key. Where two names shown would be the
// same, the stand-ins among them show more of the key, so that no two colleagues are
// shown alike (D-315). A colleague with neither has no entry.
func (m *Membership) ShownNames() map[string]string {
	out := m.Labels()
	known, err := m.KnownPeers()
	if err != nil {
		return out
	}
	chars := map[string]int{}
	for _, p := range known {
		if p.Name == "" && p.ClashingName != "" {
			chars[p.PeerID] = standInChars
		}
	}
	for {
		shown := map[string][]string{}
		for peer, name := range out {
			if _, stand := chars[peer]; !stand {
				shown[name] = append(shown[name], peer)
			}
		}
		for _, p := range known {
			if n, ok := chars[p.PeerID]; ok {
				name := standIn(p.ClashingName, p.PeerID, n)
				shown[name] = append(shown[name], p.PeerID)
				out[p.PeerID] = name
			}
		}
		longer := false
		for _, peers := range shown {
			if len(peers) < 2 {
				continue
			}
			for _, peer := range peers {
				if n, ok := chars[peer]; ok && n < len(strings.TrimPrefix(peer, keyPrefix)) {
					chars[peer], longer = n+1, true
				}
			}
		}
		if !longer {
			break
		}
	}
	// A turn a colleague's machine signed before its user existed carries the name the
	// user is shown by (D-242).
	for key, user := range m.Links() {
		if name, ok := out[user]; ok {
			out[key] = name
		}
	}
	return out
}

// Called is the name a colleague is shown by, as ShownNames gives it, or empty.
func (m *Membership) Called(peer string) string {
	peer = m.colleagueOf(peer)
	if label := m.Label(peer); label != "" || m.clashingName(peer) == "" {
		return label
	}
	return m.ShownNames()[peer]
}

// shownAs maps each peer to how the user sees them where one piece of text names them:
// the name they are shown by, or else the name they claim with the fingerprint from
// their key beside it, or else the fingerprint alone, as the view shows a colleague
// (D-094, the name you chose leads in the view; D-317, a derived name is a fingerprint
// that nobody types).
func (m *Membership) shownAs(peers []string) map[string]string {
	out := map[string]string{}
	shown := m.ShownNames()
	var rest []string
	for _, p := range peers {
		if name := shown[m.colleagueOf(p)]; name != "" {
			out[p] = name
		} else {
			rest = append(rest, p)
		}
	}
	if len(rest) == 0 {
		return out
	}
	claims := reportedNames(rest)
	for _, p := range rest {
		if c := claims[p]; c != "" && c != PeerName(p) {
			out[p] = c + " (" + PeerName(p) + ")"
		} else {
			out[p] = PeerName(p)
		}
	}
	return out
}

// ShownAs is shownAs for one peer.
func (m *Membership) ShownAs(peer string) string {
	return m.shownAs([]string{peer})[peer]
}

// resolveStandIn finds the colleagues a name followed by the end of a key names: those
// with that name, given or held by another key, whose key ends in at least
// standInChars of those characters (D-315). The mark may be typed as a full stop, which
// no key holds.
func resolveStandIn(known []KnownPeer, arg string) []string {
	i := strings.LastIndex(arg, standInMark)
	size := len(standInMark)
	if j := strings.LastIndex(arg, "."); j > i {
		i, size = j, 1
	}
	if i <= 0 {
		return nil
	}
	name, end := arg[:i], arg[i+size:]
	if len(end) < standInChars {
		return nil
	}
	var out []string
	for _, p := range known {
		if (p.Name == name || (p.Name == "" && p.ClashingName == name)) && strings.HasSuffix(strings.TrimPrefix(p.PeerID, keyPrefix), end) {
			out = append(out, p.PeerID)
		}
	}
	return out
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

// NameClash is a colleague with no name shown by a name another key holds, and that
// key.
type NameClash struct {
	Peer    string // the colleague shown with the end of their key
	Base    string // the name the other key holds
	Other   string // the key that holds it
	Noticed bool   // whether the user dismissed the notice on this machine
}

// NameClashes lists every colleague with no name whose name another key holds, while
// that key holds it.
func (m *Membership) NameClashes() []NameClash {
	rows, err := m.db.Query(`SELECT c.peer_id, c.clashing_name, h.peer_id,
		c.clash_noticed_at IS NOT NULL
		FROM known_peers c JOIN known_peers h ON h.name = c.clashing_name AND h.peer_id <> c.peer_id
		WHERE c.name = '' AND COALESCE(c.clashing_name, '') <> '' ORDER BY c.clashing_name, c.peer_id`)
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

// Origin is where a colleague came from, in words, or empty when this machine
// recorded them before it noted that.
func (m *Membership) Origin(peer string) string {
	var origin string
	_ = m.db.QueryRow(`SELECT COALESCE(origin, '') FROM known_peers WHERE peer_id = ?`, m.colleagueOf(peer)).Scan(&origin)
	return origin
}

// NameUnnamed gives every colleague with no name the name they chose for themselves,
// placed as placeName places it, and leaves with none a colleague whose chosen name
// cannot be found, for the view to ask about (D-316). A name adopted is this machine's
// and is never written to the user's lists, since each machine adopts it from the same
// claim. It runs when the daemon starts, since a colleague's
// chosen name is read from the rooms on this machine.
func (m *Membership) NameUnnamed(id *Identity) {
	rows, err := m.db.Query(`SELECT peer_id FROM known_peers WHERE name = '' AND COALESCE(clashing_name, '') = ''
		AND mismatched_at IS NULL ORDER BY peer_id`)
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
			if _, err := m.placeName(p, chosen, "", m.IsVerified(p), true); err != nil {
				log.Printf("colleagues: could not name %s: %v", p, err)
			}
		}
	}
}

// UnnamedToAsk lists the colleagues with no name, no stand-in and no claim this machine
// knows, whom the view has not yet asked the user to name. A colleague with a claim is
// named from it when the daemon starts (D-316).
func (m *Membership) UnnamedToAsk() []KnownPeer {
	known, err := m.KnownPeers()
	if err != nil {
		return nil
	}
	var candidates []KnownPeer
	var ids []string
	for _, p := range known {
		if p.Name != "" || p.ClashingName != "" || m.mismatched(p.PeerID) {
			continue
		}
		var n int
		if m.db.QueryRow(`SELECT COUNT(*) FROM naming_asked WHERE peer_id = ?`, p.PeerID).Scan(&n) == nil && n == 0 {
			candidates = append(candidates, p)
			ids = append(ids, p.PeerID)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	claims := chosenNames(ids)
	var out []KnownPeer
	for _, p := range candidates {
		if c := claims[p.PeerID]; c == "" || c == PeerName(p.PeerID) {
			out = append(out, p)
		}
	}
	return out
}

// MarkClashNoticed records that the user dismissed the notice that another key holds
// the name peer is shown by, so that the notice for this clash is shown once (D-315).
func (m *Membership) MarkClashNoticed(peer string) error {
	_, err := m.db.Exec(`UPDATE known_peers SET clash_noticed_at = ? WHERE peer_id = ?`,
		time.Now().UTC().Format(time.RFC3339), m.colleagueOf(peer))
	return err
}

// MarkNamingAsked records that the view asked the user to name peer, and the user
// answered or put it off, so that the view asks once.
func (m *Membership) MarkNamingAsked(peer string) error {
	_, err := m.db.Exec(`INSERT OR IGNORE INTO naming_asked (peer_id, asked_at) VALUES (?,?)`,
		peer, time.Now().UTC().Format(time.RFC3339))
	return err
}

// calledOrKey is what a colleague is called in a message the user may type back: the
// name they are shown by, or their key when they have none, since a derived name is
// never something a user types (D-317, a derived name is a fingerprint that nobody
// types).
func (m *Membership) calledOrKey(peer string) string {
	return firstNonEmpty(m.Called(peer), peer)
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
	fmt.Fprintf(&b, commandText("Naming %s ends this: /cogmer:peer-rename %s <name>."), m.calledOrKey(c.Peer), m.calledOrKey(c.Peer))
	return b.String()
}

// clashNoticeText is the notice every machine of the user's shows once: a second key
// goes by a name the user gives a colleague and is shown with the end of its key,
// which of the two the user verified, and that a second key they were not expecting is
// not to be verified until they have checked (D-315).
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
	return fmt.Sprintf("A second key goes by %s, so it is shown as %s, with the end of its key, until you name it. %s The end of a key proves nothing, since a key can be made to end in any characters. If you were not expecting another %s, do not verify %s until you have checked with them.",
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

// markMismatched takes back the name of a key never verified whose pairing ended in
// words that did not match, and records the mismatch, so that until a later pairing
// verifies the key the view never asks the user to name it and no name it claims is
// adopted for it (D-184).
func (m *Membership) markMismatched(peer string) error {
	if err := m.clearName(peer); err != nil {
		return err
	}
	_, err := m.db.Exec(`UPDATE known_peers SET mismatched_at = ? WHERE peer_id = ?`,
		time.Now().UTC().Format(time.RFC3339), m.colleagueOf(peer))
	return err
}

// confirmName makes a name this machine adopted for a colleague the user's own, once
// the user has seen it through a pairing that ended verified, so that it is written to
// the user's lists like any name the user gave (D-313). A name the user's lists give
// another key stays that key's: the colleague is then shown by it with the end of their
// key, which the notice about two keys under one name tells the user (D-315).
func (m *Membership) confirmName(id *Identity, peer string) error {
	peer = m.colleagueOf(peer)
	name := m.Label(peer)
	if name == "" || !m.adoptedName(peer) {
		return nil
	}
	if id.HasUser() {
		for k, v := range m.lists(id.User).colleagues {
			if k != peer && !v.Forgotten && v.Label == name {
				return m.setClashing(peer, name, "", true)
			}
		}
	}
	_, err := m.db.Exec(`UPDATE known_peers SET name_adopted = 0 WHERE peer_id = ?`, peer)
	return err
}

// mismatchedAt is when a key's pairing ended in a mismatch, or empty when it did not
// or a pairing has verified it since.
func (m *Membership) mismatchedAt(peer string) string {
	var at string
	_ = m.db.QueryRow(`SELECT COALESCE(mismatched_at, '') FROM known_peers WHERE peer_id = ?`, m.colleagueOf(peer)).Scan(&at)
	return at
}

// mismatched reports whether a key's pairing ended in a mismatch and no pairing has
// verified it since.
func (m *Membership) mismatched(peer string) bool {
	var n int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM known_peers WHERE peer_id = ? AND mismatched_at IS NOT NULL`, m.colleagueOf(peer)).Scan(&n)
	return n > 0
}

// clearName takes back a colleague's name, and any name another key holds that they
// were shown by, when the words did not match on a key never verified (D-184), or a
// label is taken back from a suspended machine (D-315).
func (m *Membership) clearName(peer string) error {
	before := m.Label(peer)
	_, err := m.db.Exec(`UPDATE known_peers SET name = '', clashing_name = NULL WHERE peer_id = ?`, m.colleagueOf(peer))
	m.releaseName(before)
	return err
}

// namesView is what the view shows about colleagues' names.
type namesView struct {
	Clashes []clashView   `json:"clashes,omitempty"`
	Adopted []adoptedView `json:"adopted,omitempty"`
	Unnamed []unnamedView `json:"unnamed,omitempty"`
}

// adoptedView is a name adopted for a colleague with nobody present, shown once, with
// the fingerprint beside a colleague not verified (D-313; D-317, a derived name is a
// fingerprint shown beside a colleague not verified or not named).
type adoptedView struct {
	Peer        string `json:"peer"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Origin      string `json:"origin"`
}

// clashView is one colleague shown with the end of their key: the notice, until the
// user dismisses it on this machine, and the two colleagues with whether each is
// verified and where each came from, until the second is named (D-315).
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
			if !h.Verified || m.Label(k) == "" {
				h.Fingerprint = PeerName(k)
			}
			cv.Holders = append(cv.Holders, h)
		}
		v.Clashes = append(v.Clashes, cv)
	}
	for _, a := range m.AdoptedNames() {
		av := adoptedView{Peer: a.Peer, Name: a.Name, Origin: originText(m.Origin(a.Peer))}
		if !m.IsVerified(a.Peer) {
			av.Fingerprint = PeerName(a.Peer)
		}
		v.Adopted = append(v.Adopted, av)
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

// handleNamesNoticed records that the user dismissed the notice about a colleague
// shown with the end of their key on this machine, so it is shown once (D-315).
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
