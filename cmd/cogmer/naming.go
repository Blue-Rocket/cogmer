package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// A colleague has a name only when the user gives one (D-313). A colleague the user has
// not named is shown by the name they claim, followed by the end of their key, computed
// each time it is shown and never stored, only where another colleague is shown by the same
// name, and the view asks the user once to name them (D-316). A name the user gave more than one key, which only machines out of touch can
// do, shows the end of each key, and nothing settles it but the user (D-315).

// RecordUnattended records a colleague with nobody present: under candidate, a name the
// user gave them on another of their machines, or with no name. A colleague's own claim
// never names them (D-313). A colleague already recorded keeps the name they have. It
// returns the name written.
func (m *Membership) RecordUnattended(id *Identity, peerID, candidate, origin string) (string, error) {
	if err := CheckUserID(peerID); err != nil {
		return "", fmt.Errorf("refusing to record an identifier that names no key: %w", err)
	}
	if m.Knows(peerID) {
		return m.Label(peerID), nil
	}
	name := sanitizeName(candidate)
	if name == PeerName(peerID) {
		name = ""
	}
	if err := m.writeName(peerID, name, origin); err != nil {
		return "", err
	}
	return name, m.listIfAbsent(id, peerID)
}

// RecordGiven records a colleague under a name the user gives with a person present,
// and writes the name to the user's lists at once, so that it reaches the user's other
// machines whatever happens next (D-313, a colleague has a name only when the user
// gives one; D-228).
func (m *Membership) RecordGiven(id *Identity, peer, name, origin string) error {
	if err := m.Record(peer, name, origin); err != nil {
		return err
	}
	return m.RecordColleague(id, peer)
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

// standInMark separates a name from the end of a key, and standInChars is how many
// characters of the key are shown at least (D-315, a name the user gave more than one key is shown
// with the end of each key; D-316, a colleague the user has not named is shown by their claim).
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
	body := keyBody(peer)
	if n > len(body) {
		n = len(body)
	}
	return body[len(body)-n:]
}

// ownNaming is the user's own key and the name they chose, as this machine's identity holds them,
// read without creating anything, and empty where there is none.
func ownNaming() (key, name string) {
	data, err := os.ReadFile(filepath.Join(homeDir(), "identity.json"))
	if err != nil {
		return "", ""
	}
	var id Identity
	if json.Unmarshal(data, &id) != nil {
		return "", ""
	}
	key = id.Peer()
	if id.NameChosen {
		name = sanitizeName(id.UserDisplayName)
	}
	return key, name
}

// ShownNames maps each colleague to the name the view and the commands show them by, as
// names gives it.
func (m *Membership) ShownNames() map[string]string {
	return m.names().shown
}

// nameTable is how this machine shows its colleagues, which the view and every command read,
// so that what a person sees is what a command finds.
type nameTable struct {
	// shown is the name each colleague is shown by.
	shown map[string]string
	// called is the name the user gave each colleague, or for one the user has not named the
	// name they claim, which a name followed by the end of a key is read against.
	called map[string]string
	// alone holds each colleague the user has not named who is shown by their claim alone,
	// which reaches them as typed.
	alone map[string]bool
	// taken counts, by nameKey, every name a colleague could be shown or recognized by: the
	// name derived from their key, and the name the user gave them or the name they claim.
	taken map[string]int
}

// names is how this machine shows its colleagues:
//   - the name the user gave them, when the user gave it to no other key;
//   - that name with the end of their key, when the user gave it to more than one key
//     (D-315);
//   - for a colleague the user has not named, the name they claim, with the end of their
//     key where any other colleague would be shown by a name nobody could tell from it, a
//     name the user gave and a name derived from a key included, or where the claim reads as
//     a name with the end of a key or mixes alphabets (D-316), or the name derived from their
//     key when no claim is known.
//
// Names are compared as nameKey writes them. A colleague whose name the user gave, or whose
// name is derived from their key, never shows the end of their key because of another's claim:
// the claimant does. Where two names shown would be the same, the ones with the end of a key
// show more of it, so that no two colleagues are shown alike. Nothing here is stored.
func (m *Membership) names() nameTable {
	t := nameTable{shown: map[string]string{}, called: map[string]string{}, alone: map[string]bool{}}
	known, err := m.KnownPeers()
	if err != nil {
		return t
	}
	given := map[string]int{}
	var unnamed []string
	for _, p := range known {
		if p.Name != "" {
			given[nameKey(p.Name)]++
		} else {
			unnamed = append(unnamed, p.PeerID)
		}
	}
	claims := reportedNames(unnamed)
	claimOf := func(p KnownPeer) string {
		if c := claims[p.PeerID]; p.Name == "" && c != "" && !sameName(c, PeerName(p.PeerID)) {
			return c
		}
		return ""
	}
	// Every name a colleague could be shown or recognized by, and the user's own, so that a claim
	// shown alone is one no other colleague's name looks like and a sentence naming the claimant
	// is never read as one about the user.
	taken := map[string]int{}
	if _, own := ownNaming(); own != "" {
		taken[nameKey(own)]++
	}
	for _, p := range known {
		taken[nameKey(PeerName(p.PeerID))]++
		if p.Name != "" {
			taken[nameKey(p.Name)]++
		} else if c := claimOf(p); c != "" {
			taken[nameKey(c)]++
		}
	}
	base, chars := map[string]string{}, map[string]int{}
	for _, p := range known {
		switch c := claimOf(p); {
		case p.Name != "" && given[nameKey(p.Name)] == 1:
			t.shown[p.PeerID], t.called[p.PeerID] = p.Name, p.Name
		case p.Name != "":
			base[p.PeerID], chars[p.PeerID], t.called[p.PeerID] = p.Name, standInChars, p.Name
		case c != "" && taken[nameKey(c)] == 1 && !claimTellsApart(c):
			t.shown[p.PeerID], t.called[p.PeerID], t.alone[p.PeerID] = c, c, true
		case c != "":
			base[p.PeerID], chars[p.PeerID], t.called[p.PeerID] = c, standInChars, c
		default:
			t.shown[p.PeerID] = PeerName(p.PeerID)
		}
	}
	for {
		shown := map[string][]string{}
		for peer, name := range t.shown {
			if _, stand := chars[peer]; !stand {
				shown[nameKey(name)] = append(shown[nameKey(name)], peer)
			}
		}
		for peer, n := range chars {
			name := standIn(base[peer], peer, n)
			shown[nameKey(name)] = append(shown[nameKey(name)], peer)
			t.shown[peer] = name
		}
		longer := false
		for _, peers := range shown {
			if len(peers) < 2 {
				continue
			}
			// A claim shown without the end of a key that looks like another colleague's name with
			// the end of a key, such as Sam.wAlK beside Sam·wAlK, is told apart, and the other
			// colleague keeps the form they are shown by.
			claimed := false
			for _, peer := range peers {
				if t.alone[peer] {
					delete(t.alone, peer)
					base[peer], chars[peer], longer, claimed = t.called[peer], standInChars, true, true
				}
			}
			if claimed {
				continue
			}
			for _, peer := range peers {
				if n, ok := chars[peer]; ok && n < len(keyBody(peer)) {
					chars[peer], longer = n+1, true
				}
			}
		}
		if !longer {
			break
		}
	}
	t.taken = taken
	return t
}

// Called is the name a colleague is shown by, as ShownNames gives it. A colleague
// whose name the user gave no other key needs no claim read, so it costs one query.
func (m *Membership) Called(peer string) string {
	if label := m.Label(peer); label != "" && m.holderOf(label, peer) == "" {
		return label
	}
	return m.ShownNames()[peer]
}

// shownAs maps each peer to how the user sees them where one piece of text names them:
// a colleague as ShownNames shows them, and a key this machine does not know, such as
// a guest the user forgot, by the name they claim, or by
// their derived name (D-316, a colleague the user has not named is shown by their claim, with the end of their key only where it tells two colleagues apart; D-073, forgetting a peer changes no room's guest list).
func (m *Membership) shownAs(peers []string) map[string]string {
	out := map[string]string{}
	t := m.names()
	var rest []string
	for _, p := range peers {
		if name := t.shown[p]; name != "" {
			out[p] = name
		} else {
			rest = append(rest, p)
		}
	}
	if len(rest) == 0 {
		return out
	}
	// A key this machine does not know is shown by its claim alone, as a colleague is, unless any
	// name a colleague or another such key could be shown or recognized by looks like it, or the
	// claim reads as a name with the end of a key or mixes alphabets (D-316).
	taken := map[string]int{}
	for k, n := range t.taken {
		taken[k] = n
	}
	for _, name := range t.shown {
		taken[nameKey(name)]++
	}
	claims := reportedNames(rest)
	claimOf := func(p string) string {
		if c := claims[p]; c != "" && !sameName(c, PeerName(p)) {
			return c
		}
		return ""
	}
	// The user is shown by the name they chose, which the table counts already.
	ownKey, ownName := ownNaming()
	for _, p := range rest {
		if p == ownKey {
			continue
		}
		taken[nameKey(PeerName(p))]++
		if c := claimOf(p); c != "" {
			taken[nameKey(c)]++
		}
	}
	for _, p := range rest {
		if p == ownKey && ownName != "" {
			out[p] = ownName
			continue
		}
		switch c := claimOf(p); {
		case c != "" && taken[nameKey(c)] == 1 && !claimTellsApart(c):
			out[p] = c
		case c != "":
			out[p] = standIn(c, p, standInChars)
		default:
			out[p] = PeerName(p)
		}
	}
	return out
}

// roomNamer is how one room names each user in it to a person, which every place that names somebody
// in a room reads, the room's page, its turns, its changes, the room's status, the colleague list and
// the cards and signing pages of a removal, and which a command that acts on the room reaches them by,
// so that one person has one name in the room: a guest the user has not named whom the user accepts
// through a chain by the name the guest before them gave them (D-471, a guest accepted through a chain
// is shown by the name the guest who verified them gave them), and anybody else as shownAs shows them
// (D-316, a colleague the user has not named is shown by their claim). users are those the caller will
// name, whose names are read at once; anybody else is read when named.
func (m *Membership) roomNamer(t *roomTrust, users []string) func(string) string {
	vouched, _ := m.vouchNames(t)
	shown := m.shownAs(users)
	return func(u string) string {
		if n := vouched[u]; n != "" && n != "you" && m.Label(u) == "" {
			return n
		}
		if n, ok := shown[u]; ok {
			return n
		}
		shown[u] = m.ShownAs(u)
		return shown[u]
	}
}

// ShownAs is shownAs for one peer.
func (m *Membership) ShownAs(peer string) string {
	return m.shownAs([]string{peer})[peer]
}

// calledOrKey is what a colleague is called in a message the user may type back: the
// name they are shown by, or their key when that is the name derived from their key,
// which nobody types (D-317, a derived name is a fingerprint that nobody types).
func (m *Membership) calledOrKey(peer string) string {
	if c := m.Called(peer); c != "" && c != PeerName(peer) {
		return c
	}
	return peer
}

// resolveStandIn finds the colleagues a name followed by the end of a key names: those
// the user gave that name, or, with no name given, who claim it, as a person reads it, whose
// key ends in at least standInChars of those characters (D-315, a name the user gave more than one
// key is shown with the end of each key; D-316, a colleague the user has not named is shown by
// their claim). The mark may be typed as a full stop, which no key holds, or as a character drawn
// like it.
//
// A keyboard holds no mark, so the form may also be typed with a space or nothing in the mark's
// place, such as Sam-Pmv for Sam·-Pmv, and every split of arg into a name and the end of a key is
// read, since a key's end may begin with a character a name may hold too.
func (t nameTable) resolveStandIn(arg string) []string {
	var out []string
	for _, r := range standInReadings(arg) {
		for peer, called := range t.called {
			if sameName(called, r.name) && endsKey(peer, r.end) && !slices.Contains(out, peer) {
				out = append(out, peer)
			}
		}
	}
	sort.Strings(out)
	return out
}

// endsKey reports whether peer's key ends in end, of at least standInChars characters, or of one
// fewer when the key's character before them is a hyphen or an underscore, which a person reading
// Sam·-Pmv takes for punctuation and leaves out.
func endsKey(peer, end string) bool {
	body := keyBody(peer)
	if !strings.HasSuffix(body, end) {
		return false
	}
	if len(end) >= standInChars {
		return true
	}
	return len(end) == standInChars-1 && len(body) > len(end) && strings.ContainsRune("-_", rune(body[len(body)-len(end)-1]))
}

// standInReading is one way to read typed text as a name followed by the end of a key.
type standInReading struct{ name, end string }

// standInReadings is every way arg reads as a name followed by at least one fewer than
// standInChars characters of the end of a key, which endsKey judges: split at its last mark, a character drawn like the mark, or full stop, and
// split before each run of characters a key is written in that ends arg, with any spaces between
// the name and the run left out, and with any hyphens or underscores just before the run left out too.
func standInReadings(arg string) []standInReading {
	var out []standInReading
	if name, end, ok := splitStandIn(arg); ok && len(end) >= standInChars-1 {
		out = append(out, standInReading{name, end})
	}
	for i := len(arg) - (standInChars - 1); i > 0; i-- {
		end := arg[i:]
		if !writtenAsKey(end) {
			break
		}
		if name := strings.TrimRight(arg[:i], " "); name != "" {
			out = append(out, standInReading{name, end})
		}
		// A hyphen or an underscore typed in the mark's place, such as Nora-munY for Nora·munY, is left
		// out as the mark is.
		if name := strings.TrimRight(arg[:i], " -_"); name != "" && name != strings.TrimRight(arg[:i], " ") {
			out = append(out, standInReading{name, end})
		}
	}
	return out
}

// writtenAsKey reports whether s holds only characters a key is written in.
func writtenAsKey(s string) bool {
	for _, r := range s {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return s != ""
}

// resolveInRoom is resolvePeer for a command that acts on one room, which also finds a guest of that
// room the user has not named, such as one a colleague let in whom this machine does not know, by every
// name the room shows them by or a person may read them by: the name roomNamer gives them, which for a
// guest accepted through a chain is the name the guest before them gave them (D-471, a guest accepted
// through a chain is shown by the name the guest who verified them gave them), their claim (D-316, a
// colleague the user has not named is shown by their claim, with the end of their key only where it
// tells two colleagues apart), or either followed by the end of their key, typed with the mark, a full
// stop, a hyphen, a space or nothing between. Such a guest is looked for only when no colleague the user
// knows is found, and a form that fits more than one of them names nobody.
func resolveInRoom(m *Membership, roomID, self, arg string) (string, error) {
	pid, err := resolvePeer(m, arg)
	var none *noPeerCalledError
	if !errors.As(err, &none) {
		return pid, err
	}
	guests, gerr := m.Guests(roomID)
	if gerr != nil {
		return "", err
	}
	var unnamed []string
	for _, g := range guests {
		if g != self && (!m.Knows(g) || m.Label(g) == "") {
			unnamed = append(unnamed, g)
		}
	}
	if len(unnamed) == 0 {
		return "", err
	}
	name := m.roomNamer(m.RoomTrust(roomID, self), unnamed)
	claims := reportedNames(unnamed)
	// shownTable holds the name the room shows each such guest by, and claimTable and vouchTable the
	// claim and the name a vouch gave them, which a name followed by the end of a key is read against.
	shownTable := nameTable{called: map[string]string{}, shown: map[string]string{}, alone: map[string]bool{}}
	claimTable := nameTable{called: map[string]string{}, shown: map[string]string{}, alone: map[string]bool{}}
	vouchTable := nameTable{called: map[string]string{}, shown: map[string]string{}, alone: map[string]bool{}}
	for _, p := range unnamed {
		shown := name(p)
		shownTable.shown[p] = shown
		if base, _, ok := strings.Cut(shown, standInMark); ok && base != "" {
			vouchTable.called[p], vouchTable.shown[p] = base, shown
		}
		if c := claims[p]; c != "" && !sameName(c, PeerName(p)) {
			claimTable.called[p], claimTable.shown[p] = c, c
			if m.shownAs([]string{p})[p] == c {
				claimTable.alone[p] = true
			}
		}
	}
	if k, ok := shownTable.shownAlone(arg); ok {
		return k, nil
	}
	var matches []string
	for _, found := range [][]string{claimTable.resolveStandIn(arg), vouchTable.resolveStandIn(arg), claimTable.resolveAlone(arg)} {
		for _, k := range found {
			if !slices.Contains(matches, k) {
				matches = append(matches, k)
			}
		}
	}
	switch len(matches) {
	case 0:
		return "", err
	case 1:
		return matches[0], nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s names %d different keys, so it names nobody. Say which:", quotedName(arg), len(matches))
	for _, k := range matches {
		fmt.Fprintf(&b, "\n  %s, %s", quotedName(shownTable.shown[k]), k)
	}
	return "", errors.New(b.String())
}

// shownAlone is the one colleague the view shows by arg, compared as nameKey writes names, or false
// when it shows nobody or more than one so. A name derived from a key reaches nobody, since it is a
// fingerprint that nobody types (D-317).
func (t nameTable) shownAlone(arg string) (string, bool) {
	found := ""
	for peer, shown := range t.shown {
		if shown != PeerName(peer) && sameName(shown, arg) {
			if found != "" {
				return "", false
			}
			found = peer
		}
	}
	return found, found != ""
}

// resolveAlone finds the colleagues the user has not named who are shown by their claim alone
// and whose claim is arg as a person reads it (D-316).
func (t nameTable) resolveAlone(arg string) []string {
	var out []string
	for peer := range t.alone {
		if sameName(t.shown[peer], arg) {
			out = append(out, peer)
		}
	}
	sort.Strings(out)
	return out
}

// holderOf is a key other than peerID whose name the user gave looks the same as name, compared
// as nameKey writes them, or empty (D-315, a name the user gave more than one key is shown with
// the end of each key).
func (m *Membership) holderOf(name, peerID string) string {
	known, _ := m.KnownPeers()
	for _, p := range known {
		if p.PeerID != peerID && p.Name != "" && sameName(p.Name, name) {
			return p.PeerID
		}
	}
	return ""
}

// NameClash is a name the user gave more than one key, with those keys and whether the
// user dismissed the notice about them on this machine (D-315).
type NameClash struct {
	Name    string
	Peers   []string
	Noticed bool
}

// NameClashes lists every name the user gave more than one key, names that look the same
// compared as nameKey writes them counting as one, under the first of them in order. A clash is
// noticed once the user dismissed it for every key it holds, so a key that joins it brings the
// notice back.
func (m *Membership) NameClashes() []NameClash {
	rows, err := m.db.Query(`SELECT name, peer_id, clash_noticed_at IS NOT NULL FROM known_peers
		WHERE name <> '' ORDER BY name, peer_id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	byKey := map[string]*NameClash{}
	var keys []string
	for rows.Next() {
		var name, peer string
		var noticed bool
		if rows.Scan(&name, &peer, &noticed) != nil {
			continue
		}
		k := nameKey(name)
		c, ok := byKey[k]
		if !ok {
			c = &NameClash{Name: name, Noticed: true}
			byKey[k] = c
			keys = append(keys, k)
		}
		c.Peers = append(c.Peers, peer)
		c.Noticed = c.Noticed && noticed
	}
	var out []NameClash
	for _, k := range keys {
		if c := byKey[k]; len(c.Peers) > 1 {
			sort.Strings(c.Peers)
			out = append(out, *c)
		}
	}
	return out
}

// MarkClashNoticed records that the user dismissed the notice about name on this
// machine, for the keys the notice showed that still have it, so that a key that joined
// the clash after the notice was drawn brings it back (D-315).
func (m *Membership) MarkClashNoticed(name string, peers []string) error {
	at := time.Now().UTC().Format(time.RFC3339)
	for _, p := range peers {
		if label := m.Label(p); label == "" || !sameName(label, name) {
			continue
		}
		if _, err := m.db.Exec(`UPDATE known_peers SET clash_noticed_at = ? WHERE peer_id = ? AND name <> ''`, at, p); err != nil {
			return err
		}
	}
	return nil
}

// Origin is where a colleague came from, in words, or empty when this machine
// recorded them before it noted that.
func (m *Membership) Origin(peer string) string {
	var origin string
	_ = m.db.QueryRow(`SELECT COALESCE(origin, '') FROM known_peers WHERE peer_id = ?`, peer).Scan(&origin)
	return origin
}

// UnnamedPeer is a colleague the view asks the user to name, with the name they claim
// when one is known, which the view offers as the name (D-316).
type UnnamedPeer struct {
	KnownPeer
	Claim string
}

// UnnamedToAsk lists the colleagues the user has not named and the view has not yet
// asked about (D-316, a colleague the user has not named is shown by their claim, with the end of their key only where it tells two colleagues apart).
func (m *Membership) UnnamedToAsk() []UnnamedPeer {
	known, err := m.KnownPeers()
	if err != nil {
		return nil
	}
	var out []UnnamedPeer
	var ids []string
	for _, p := range known {
		if p.Name != "" {
			continue
		}
		var n int
		if m.db.QueryRow(`SELECT COUNT(*) FROM naming_asked WHERE peer_id = ?`, p.PeerID).Scan(&n) == nil && n == 0 {
			out = append(out, UnnamedPeer{KnownPeer: p})
			ids = append(ids, p.PeerID)
		}
	}
	claims := reportedNames(ids)
	for i := range out {
		if c := claims[out[i].PeerID]; c != PeerName(out[i].PeerID) {
			out[i].Claim = c
		}
	}
	return out
}

// MarkNamingAsked records that the view asked the user to name peer, and the user
// answered or put it off, so that the view asks once.
func (m *Membership) MarkNamingAsked(peer string) error {
	_, err := m.db.Exec(`INSERT OR IGNORE INTO naming_asked (peer_id, asked_at) VALUES (?,?)`,
		peer, time.Now().UTC().Format(time.RFC3339))
	return err
}

// clashNotice is the notice about a name the user gave more than one key, with where
// each came from, as the colleague list prints it.
func clashNotice(m *Membership, c NameClash) string {
	var b strings.Builder
	// The notice is printed by a command, whose output the model is given, so each name is a
	// quotation (D-475, a name in cogmer's own words to a model is written as a quotation).
	b.WriteString(clashNoticeText(m, c, m.calledText, quotedName))
	b.WriteString("\n")
	for _, k := range c.Peers {
		state := "not verified"
		if m.IsVerified(k) {
			state = "verified"
		}
		fmt.Fprintf(&b, "  %s, %s: %s, %s\n", m.calledText(k), k, state, originText(m.Origin(k)))
	}
	b.WriteString(commandText("Renaming all but one ends this: /cogmer:peer-rename <name shown or key> <new name>."))
	return b.String()
}

// clashNoticeText is the notice each machine of the user's shows once: the user gave
// one name to more than one key, which of them the user verified, and that one not
// verified is not to be verified until the user has checked with them (D-315). called names a key
// and name writes the name the user gave, each as the text the notice is shown in needs.
func clashNoticeText(m *Membership, c NameClash, called, name func(string) string) string {
	var verified, unverified []string
	for _, k := range c.Peers {
		if m.IsVerified(k) {
			verified = append(verified, called(k))
		} else {
			unverified = append(unverified, called(k))
		}
	}
	sort.Strings(verified)
	sort.Strings(unverified)
	text := fmt.Sprintf("You call %d keys %s, which happens when two of your machines name different keys before they hear of each other, and when a key is sent in somebody's place. Each is shown with the end of its key until you rename all but one.", len(c.Peers), name(c.Name))
	if len(verified) > 0 {
		text += fmt.Sprintf(" You verified %s.", strings.Join(verified, " and "))
	}
	if len(unverified) > 0 {
		text += fmt.Sprintf(" Do not verify %s until you have checked with them.", strings.Join(unverified, " or "))
	}
	return text
}

// originText says where a colleague came from, for a colleague recorded before this
// machine noted it too.
func originText(origin string) string {
	if origin == "" {
		return "recorded before cogmer noted where a colleague came from"
	}
	return "from " + origin
}

// clearName takes back a colleague's name when a label is taken back from a removed machine
// (D-228, a user's colleagues, verifications, labels and rooms belong to the user).
func (m *Membership) clearName(peer string) error {
	_, err := m.db.Exec(`UPDATE known_peers SET name = '', clash_noticed_at = NULL WHERE peer_id = ?`, peer)
	return err
}

// namesView is what the view shows about colleagues' names.
type namesView struct {
	Clashes []clashView   `json:"clashes,omitempty"`
	Unnamed []unnamedView `json:"unnamed,omitempty"`
}

// clashView is a name the user gave more than one key: the notice, until the user
// dismisses it on this machine, and each key with whether it is verified and where it
// came from, until all but one are renamed (D-315).
type clashView struct {
	Name    string       `json:"name"`
	Notice  string       `json:"notice,omitempty"`
	Holders []holderView `json:"holders"`
}

type holderView struct {
	PeerID      string `json:"peerId"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Verified    bool   `json:"verified"`
	Origin      string `json:"origin"`
}

// unnamedView is a colleague the user has not named, whom the view asks the user to
// name once, offering the name they claim (D-316), with the fingerprint, since a claim
// is not bound to the key (D-317).
type unnamedView struct {
	PeerID      string `json:"peerId"`
	Shown       string `json:"shown"`
	Claim       string `json:"claim,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Verified    bool   `json:"verified"`
	Origin      string `json:"origin"`
}

func (d *Daemon) namesView() *namesView {
	m := d.members
	var v namesView
	for _, c := range m.NameClashes() {
		cv := clashView{Name: c.Name}
		if !c.Noticed {
			cv.Notice = clashNoticeText(m, c, m.calledOrKey, func(s string) string { return s })
		}
		for _, k := range c.Peers {
			h := holderView{PeerID: k, Name: m.calledOrKey(k), Verified: m.IsVerified(k), Origin: originText(m.Origin(k))}
			if !h.Verified {
				h.Fingerprint = PeerName(k)
			}
			cv.Holders = append(cv.Holders, h)
		}
		v.Clashes = append(v.Clashes, cv)
	}
	for _, p := range m.UnnamedToAsk() {
		v.Unnamed = append(v.Unnamed, unnamedView{PeerID: p.PeerID, Shown: m.Called(p.PeerID), Claim: p.Claim,
			Fingerprint: PeerName(p.PeerID), Verified: p.VerifiedAt != "", Origin: originText(p.Origin)})
	}
	if len(v.Clashes) == 0 && len(v.Unnamed) == 0 {
		return nil
	}
	return &v
}

type namesRequest struct {
	Peer string `json:"peer"`
	Name string `json:"name"`
	// Peers are the keys a clash notice showed, which its dismissal marks.
	Peers []string `json:"peers,omitempty"`
}

// handleNamesNoticed records that the user dismissed the notice about a name the user
// gave more than one key, on this machine, so it is shown once (D-315).
func (d *Daemon) handleNamesNoticed(w http.ResponseWriter, r *http.Request) {
	var req namesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.members.MarkClashNoticed(req.Name, req.Peers); err != nil {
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

// handleLocalNamesName is handleNamesName for a click on the computer's own page, which any program
// running as the user can make as the page does. It names nobody: the name waits as a card on the
// user's page until their passkey approves it (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).
func (d *Daemon) handleLocalNamesName(w http.ResponseWriter, r *http.Request) {
	var req namesRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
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
	sign, err := d.pageActSignURL(actRequest{Act: actRename, Peer: req.Peer, Operand2: name})
	if err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]string{"status": "sign", "signUrl": sign})
}

// nameFromPage gives the colleague peer the name name once the user's passkey approved the card a
// click on the page made, as the click itself does on a page the passkey signed in.
func (d *Daemon) nameFromPage(peer, name string) (string, error) {
	if !d.members.Knows(peer) || d.members.Label(peer) != "" {
		return "", errors.New("That colleague has a name already, or you do not know them any more.")
	}
	if err := d.members.Allow(peer, name); err != nil {
		return "", err
	}
	_ = d.members.MarkNamingAsked(peer)
	if err := d.members.RecordColleague(d.id, peer); err != nil {
		log.Printf("names: the name of %s was not written to your lists: %v", peer, err)
	}
	d.notify()
	return "You call " + PeerName(peer) + " " + pageQuoted(name) + " now, on every machine of yours.", nil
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
