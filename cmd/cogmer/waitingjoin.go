package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// --- a join sent with an invitation link before the user is let in (D-466) ---
//
// A user who sends the join command with a colleague's invitation link in a session has asked for
// that session to be in the room. The request is made before the colleague lets the user in and
// carried out after: once the colleague's machine has offered the room (D-105, an invitation is
// delivered to a paired guest as an offer), the session joins at its next prompt, and no other
// session of the user's does. A session that never prompts again, because its user closed it,
// never joins, which a machine could not otherwise tell from a session left idle. A session that
// has been in any room by then joins none (D-016, a session is in one room at most, and never
// joins a second), and is told so at its next prompt.
//
// The request is kept on the machine where it was sent, in waitingJoinsFile, for each invitation the
// latest session that sent it, and the session is given a file in waitingDirName, so that the hook
// script hands its prompts to the daemon while it waits, which the daemon answers with nothing until
// the session joins (D-284, a session in no room reaches cogmer only through the commands its user
// types, of which this is an exception for the session that asked to join).

const (
	waitingJoinsFile = "waiting-joins.json"
	waitingDirName   = "waiting-sessions"
)

// waitingJoin is one session's request to join the room of an invitation once its sender lets the
// user in. Session is the session as session_rooms stores it.
type waitingJoin struct {
	Invitation string    `json:"invitation"`
	Room       string    `json:"room"`
	RoomName   string    `json:"roomName"`
	Inviter    string    `json:"inviter"`
	Session    string    `json:"session"`
	Made       time.Time `json:"made"`
	Asked      time.Time `json:"asked"`
}

// expired reports whether the invitation the request was sent with can no longer be answered, which
// ends the request: a session waits no longer than its invitation does.
func (w waitingJoin) expired(now time.Time) bool {
	return now.Sub(w.Made) > linkInvitationTTL
}

// waitingJoinsIn is the requests kept in the state directory dir that have not expired.
func waitingJoinsIn(dir string, now time.Time) map[string]waitingJoin {
	all := map[string]waitingJoin{}
	if raw, err := os.ReadFile(filepath.Join(dir, waitingJoinsFile)); err == nil {
		_ = json.Unmarshal(raw, &all)
	}
	for k, w := range all {
		if w.expired(now) || w.Session == "" || !isRoomID(w.Room) {
			delete(all, k)
		}
	}
	return all
}

// waitingFor is the requests naming session, the latest first.
func waitingFor(dir, session string, now time.Time) []waitingJoin {
	var out []waitingJoin
	for _, w := range waitingJoinsIn(dir, now) {
		if w.Session == session {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Asked.After(out[j].Asked) })
	return out
}

// recordWaitingJoin is the command's side: it keeps, in the state directory dir, that session asked to
// join the room of the invitation p, replacing any session that asked for the same invitation before,
// and gives the session its file so that its prompts reach the daemon while it waits.
func recordWaitingJoin(dir string, p linkPayload, session string, now time.Time) error {
	if session == "" || p.Kind != linkKindInvitation || !isRoomID(p.Room) {
		return fmt.Errorf("nothing to wait for")
	}
	inviter, _, _ := parsePairing(p.Peer)
	// A link names when it was made, which its sender wrote, so a time after now is taken as now, and a
	// request never outlasts the invitation's life from the moment it was sent.
	made := now
	if p.Made != 0 && time.Unix(p.Made, 0).Before(now) {
		made = time.Unix(p.Made, 0)
	}
	w := waitingJoin{Invitation: p.Invitation, Room: p.Room, RoomName: p.RoomName, Inviter: inviter,
		Session: session, Made: made.UTC(), Asked: now.UTC()}
	if w.expired(now) {
		return errLinkExpired
	}
	all := waitingJoinsIn(dir, now)
	all[p.Invitation] = w
	if err := writeWaitingJoins(dir, all); err != nil {
		return err
	}
	if err := ensureDir(filepath.Join(dir, waitingDirName)); err != nil {
		return err
	}
	return writeMarker(filepath.Join(dir, waitingDirName), session)
}

// dropWaitingFor removes every request naming session and the session's file, for a session whose
// user took it out of rooms before it was let in. It reports the rooms it was waiting for.
func dropWaitingFor(dir, session string, now time.Time) []string {
	all := waitingJoinsIn(dir, now)
	var rooms []string
	for k, w := range all {
		if w.Session == session {
			rooms = append(rooms, w.RoomName)
			delete(all, k)
		}
	}
	if len(rooms) == 0 {
		return nil
	}
	_ = writeWaitingJoins(dir, all)
	removeWaitingMarker(dir, session)
	sort.Strings(rooms)
	return rooms
}

// dropWaitingJoin removes the request w, and the session's file when it has no other request, for a
// session told it was not let in here.
func dropWaitingJoin(dir string, w waitingJoin, now time.Time) {
	all := waitingJoinsIn(dir, now)
	if cur, ok := all[w.Invitation]; !ok || cur.Session != w.Session {
		return
	}
	delete(all, w.Invitation)
	_ = writeWaitingJoins(dir, all)
	for _, o := range all {
		if o.Session == w.Session {
			return
		}
	}
	removeWaitingMarker(dir, w.Session)
}

// writeWaitingJoins replaces the requests kept in dir with all, through a file of its own name, so that
// two commands writing at once never write into one file.
func writeWaitingJoins(dir string, all map[string]waitingJoin) error {
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, waitingJoinsFile+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(raw)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp, 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp, filepath.Join(dir, waitingJoinsFile))
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}

func removeWaitingMarker(dir, session string) {
	if name := markerName(session); name != "" {
		_ = os.Remove(filepath.Join(dir, waitingDirName, name))
	}
}

// letIn reports whether the user has been let in to the room w names by the colleague who invited
// them: the user accepted that colleague's invitation to that room by link on this machine, and that
// colleague's machine has offered the room, as an offer this machine holds from that colleague or as
// a let-in recorded on the acceptance of a room this machine holds. It returns the offer when one is
// held. An invitation accepted on another machine of the user's leaves nothing here that names it: the
// colleague's verification on the user's lists is the colleague's, from any link of theirs the user
// confirmed, and says nothing of this invitation, so such a session is told where it stands instead
// (acceptedElsewhereNotice).
func (d *Daemon) letIn(w waitingJoin, now time.Time) (Offer, bool, bool) {
	a, ok := d.acceptedInvitation(w.Room, w.Inviter, now)
	if !ok {
		return Offer{}, false, false
	}
	return letInWith(d.members, w, !a.Admitted.IsZero())
}

// acceptedElsewhereNotice tells a session in no room once, at a prompt, that the user was let in to a
// room it asked to join and that it did not join, because the invitation was not accepted on this
// machine (letIn), with what the user sends to have it join, and then ends the session's request, so
// that its prompts stop reaching the daemon. The user is let in as far as this machine can tell when
// it holds the inviting colleague's offer of that room, or the user's room list holds the room by the
// invitation's name offered by that colleague, or held for its structure here with that colleague as
// its guest, as a room a machine of the user's joined is. The machines of the user's that the list
// says joined the room are named, as where the invitation was most likely accepted. It is called with
// d.mu held.
func (d *Daemon) acceptedElsewhereNotice(session string, now time.Time) string {
	if !d.id.HasUser() || d.isTask() || inCloudContainer() {
		return ""
	}
	for _, w := range waitingFor(d.homeDirectory(), session, now) {
		if _, ok := d.acceptedInvitation(w.Room, w.Inviter, now); ok {
			continue
		}
		var on []string
		o, offered := d.members.FindOffer(w.Room)
		in := offered && o.Host == w.Inviter && o.RoomID == w.Room && o.RoomName == w.RoomName
		_, structure := d.members.StructureRoomByID(w.Room)
		if v, listed := d.members.roomEntryOf(d.id.User, w.Room); listed && v.Name == w.RoomName &&
			(v.OfferedBy == w.Inviter || (len(v.Machines) > 0 && structure && d.members.IsGuest(w.Room, w.Inviter))) {
			in = true
			names := d.ownMachineNames()
			for _, k := range v.Machines {
				if k != d.id.PeerID && names[k] != "" {
					on = append(on, shownName(names[k]))
				}
			}
		}
		if !in {
			continue
		}
		key := "elsewhere\x00" + session + "\x00" + w.Room
		d.joinTold.mu.Lock()
		told := d.joinTold.told[key]
		if !told {
			if d.joinTold.told == nil {
				d.joinTold.told = map[string]bool{}
			}
			d.joinTold.told[key] = true
		}
		d.joinTold.mu.Unlock()
		if told {
			continue
		}
		dropWaitingJoin(d.homeDirectory(), w, now)
		from := noticeName(d.members.noticeText(w.Inviter))
		where := ""
		if len(on) > 0 {
			sort.Strings(on)
			where = " It was most likely accepted on " + noticeName(strings.Join(on, " or ")) + ", which holds " + w.RoomName + "."
		}
		return "<cogmer-notice>\n" + from + " let the user in to " + w.RoomName + ", which the user asked this session to join, but the user" +
			" did not accept " + from + "'s invitation on this machine, so this session did not join " + w.RoomName + " by itself." + where +
			" Tell the user in one line that to have this session in " + w.RoomName + ", they send the join command with " + w.RoomName +
			" in this session.\n</cogmer-notice>\n"
	}
	return ""
}

// letInWith is letIn once the acceptance is found, admitted saying whether the inviter's offer was
// recorded on it. The room has to be the one the invitation named, by its name as well as its
// identifier, and a room this machine holds already has to have the inviter as a guest, so that an
// invitation naming the identifier of a room the user shares with others, offered by somebody who is
// no guest of it, never puts the session in that room.
func letInWith(m *Membership, w waitingJoin, admitted bool) (Offer, bool, bool) {
	r, held := m.RoomByID(w.Room)
	if held && (r.RoomName != w.RoomName || !m.IsGuest(w.Room, w.Inviter)) {
		return Offer{}, false, false
	}
	o, offered := m.FindOffer(w.Room)
	if offered && (o.Host != w.Inviter || o.RoomID != w.Room || o.RoomName != w.RoomName) {
		offered = false
	}
	if offered {
		return o, true, true
	}
	return Offer{}, false, held && admitted
}

// joinWaitingSession puts session, which is in no room, in the room it asked to join, once its user
// is let in, and gives the line the session is told at this prompt. A session that has been in a
// room, an enclave and a machine that speaks for no user are joined to nothing. It is called with
// d.mu held.
func (d *Daemon) joinWaitingSession(session string, now time.Time) (Room, string, bool) {
	id := d.id
	if !id.HasUser() || d.isTask() || inCloudContainer() {
		return Room{}, "", false
	}
	if _, _, bound := d.members.SessionBinding(session); bound {
		return Room{}, "", false
	}
	dir := d.homeDirectory()
	waits := waitingFor(dir, session, now)
	if len(waits) == 0 {
		// A file left by a request that has ended costs a call at each prompt, so it goes.
		removeWaitingMarker(dir, session)
		return Room{}, "", false
	}
	for _, w := range waits {
		o, offered, in := d.letIn(w, now)
		if !in || (offered && o.Enclave != nil) || d.members.IsEnclave(w.Room) {
			continue
		}
		r, err := d.joinWaiting(id, w, o, offered)
		if err != nil {
			log.Printf("waiting join: session %.8s did not join %s: %v", session, w.RoomName, err)
			continue
		}
		if err := d.members.BindSession(session, r.RoomID); err != nil {
			log.Printf("waiting join: session %.8s did not join %s: %v", session, w.RoomName, err)
			return Room{}, "", false
		}
		if err := d.members.RecordRoomMachine(r.RoomID, id.PeerID, id.Peer()); err != nil {
			log.Printf("waiting join: this machine was not recorded as one of %s's: %v", r.RoomName, err)
		}
		if err := d.members.RecordRoomOnList(id, r.RoomID, r.RoomName, withMachine(id.PeerID)); err != nil {
			log.Printf("waiting join: %s was joined here, but your other machines were not told: %v", r.RoomName, err)
		}
		if offered {
			_ = d.members.DropOffer(r.RoomID)
		}
		removeWaitingMarker(dir, session)
		from := d.members.noticeText(w.Inviter)
		log.Printf("WAITING JOIN session=%.8s joined %s, which %s let you in to", session, r.RoomName, from)
		d.notify()
		return r, joinedNotice(r.RoomName, from, d.members.colleagueHostLine(w.Inviter, now)), true
	}
	return Room{}, "", false
}

// joinWaiting has this machine hold the room w names as one a session here joins, as a join by its
// name would: from the offer when this machine holds the room for no session, and promoted from a
// room the default keeps with no session.
func (d *Daemon) joinWaiting(id *Identity, w waitingJoin, o Offer, offered bool) (Room, error) {
	r, held := d.members.RoomByID(w.Room)
	if !held {
		if !offered {
			return Room{}, fmt.Errorf("the room is neither held here nor offered")
		}
		if err := d.members.keepOffered(id, o); err != nil {
			return Room{}, err
		}
		if r, held = d.members.RoomByID(w.Room); !held {
			return Room{}, fmt.Errorf("the room was not kept")
		}
	}
	if r.kept() {
		if err := d.members.promoteRoom(id.PeerID, r.RoomID, r.RoomName, false); err != nil {
			return Room{}, err
		}
		var err error
		if r, err = d.members.FindRoom(r.RoomID); err != nil {
			return Room{}, err
		}
	}
	return r, nil
}

// joinedNotice is what the session that joined is told at the prompt that joined it, for the model to
// pass on. That prompt and its answer are shared with the room as every later turn is, since the user
// chose this session for the room when they sent the join command in it.
func joinedNotice(room, from, host string) string {
	from = noticeName(from)
	return "<cogmer-notice>\nThis session joined the room " + room + ": " + from + " let the user in, and the user asked for this session" +
		" to join when they sent the join command with the invitation " + from + " made. Host of the machine of " + from + ": " + host + "." +
		" This message of the user's, your answer to it" +
		" and the turns from then on are shared with the room. Tell the user in one line" +
		" that this session is in " + room + " now and who let them in, then \"Host of their machine:\" followed by the host's words," +
		" and that this message, your answer and what follows are shared with the room.\n</cogmer-notice>\n"
}

// waitingElsewhereNotice tells a session once, at a prompt, that the user was let in to a room it
// asked to join while it had been in another room, in, which it stays in (D-016). It is
// called with d.mu held.
func (d *Daemon) waitingElsewhereNotice(session string, in Room, now time.Time) string {
	if !d.id.HasUser() || d.isTask() {
		return ""
	}
	for _, w := range waitingFor(d.homeDirectory(), session, now) {
		if w.Room == in.RoomID {
			continue
		}
		if _, _, in := d.letIn(w, now); !in {
			continue
		}
		key := "waiting\x00" + session + "\x00" + w.Room
		d.joinTold.mu.Lock()
		told := d.joinTold.told[key]
		if !told {
			if d.joinTold.told == nil {
				d.joinTold.told = map[string]bool{}
			}
			d.joinTold.told[key] = true
		}
		d.joinTold.mu.Unlock()
		if told {
			continue
		}
		from := noticeName(d.members.noticeText(w.Inviter))
		return "<cogmer-notice>\n" + from + " let the user in to " + w.RoomName + ", which the user asked this session to join, but this" +
			" session has been in " + in.RoomName + ", and a session is in one room at most, so it did not join " + w.RoomName +
			". Tell the user in one line that to work in " + w.RoomName + " they start another session and send the join command with " +
			w.RoomName + " there.\n</cogmer-notice>\n"
	}
	return ""
}

// noticeName is a colleague's name as a notice to the model gives it: a name the colleague gave
// themselves may hold any printable character, so the marks that could close or open the notice's tags
// are left out.
func noticeName(s string) string {
	return strings.NewReplacer("<", "", ">", "").Replace(s)
}

// Values of linkResult's Session: the session that sent the join command with the invitation waits to
// be let in, is in the room, or has been in another room and joins none.
const (
	sessionWaits     = "waiting"
	sessionJoined    = "joined"
	sessionElsewhere = "elsewhere"
)

// waitingSessionState is, for the invitation to roomID from inviter that the user accepted here,
// where the session that sent the join command with it stands, and the room it has been in when that
// is another room. It is "" when no session here asked to join the room. An empty inviter matches an
// invitation to roomID from anybody.
func (d *Daemon) waitingSessionState(roomID, inviter string, now time.Time) (string, string) {
	var latest *waitingJoin
	for _, w := range waitingJoinsIn(d.homeDirectory(), now) {
		if w.Room == roomID && (inviter == "" || w.Inviter == inviter) && (latest == nil || w.Asked.After(latest.Asked)) {
			w := w
			latest = &w
		}
	}
	if latest == nil {
		return "", ""
	}
	was, _, bound := d.members.SessionBinding(latest.Session)
	switch {
	case !bound:
		return sessionWaits, ""
	case was.RoomID == roomID:
		return sessionJoined, ""
	default:
		return sessionElsewhere, was.RoomName
	}
}

// runJoinByLink is the join command given an invitation link. On a computer it keeps, for the session
// that sent it, the request to join the invitation's room once the user is let in (D-466), and then
// opens the invitation's page, where the user's passkey accepts it, or, with no identity yet, keeps
// the command and opens the page that makes the identity with the invitation carried in, whose tap
// that signs for the identity also accepts it (D-394, a command typed on a computer before the identity exists runs once the
// identity is made, of which this is an exception: the kept join waits for the let-in). A session
// already let in joins at once, as a join by the room's name does. A cloud session opens the page and
// keeps nothing, since its rooms come through its own approval (D-388).
func runJoinByLink(link string) {
	if inCloudContainer() {
		runLinkCommand(link)
		if p, _, err := parseLink(link); err == nil && p.Kind == linkKindInvitation {
			fmt.Print(commandText(cloudInvitationWords(p.RoomName)))
		}
		return
	}
	p, _, err := parseLink(link)
	if err != nil {
		runLinkCommand(link)
		return
	}
	sid := sessionID()
	now := time.Now()
	var hasUser, letIn, bound bool
	var was Room
	from, machine, hostLine := "", "", ""
	withMembership(func(m *Membership, id *Identity) {
		hasUser = id.HasUser()
		machine = id.PeerID
		inviter, _, claimed := parsePairing(p.Peer)
		// The name a link carries is whatever its maker wrote, so it is written as a quotation (D-475, a
		// name in cogmer's own words to a model is written as a quotation).
		from = nameOrColleague(firstNonEmpty(m.Label(inviter), claimed))
		// Where the inviting user's machine runs, from the records the invitation carries, which this
		// machine verifies (D-506, a colleague is shown where a newcomer's machine runs before admitting
		// them).
		hostLine, _, _ = m.hostLine(inviter, p.Runs, now)
		if sid != "" {
			was, _, bound = m.SessionBinding(sid)
		}
		if hasUser {
			letIn = acceptedAndLetIn(m, p, now)
		}
	})
	if letIn && (!bound || was.RoomID == p.Room) {
		joinNamed(p.Room, false, []string{p.Room}, false)
		return
	}
	waiting := false
	if sid != "" && !bound {
		if err := recordWaitingJoin(homeDir(), p, sid, now); err == nil {
			waiting = true
		} else if err != errLinkExpired {
			log.Printf("join: this session's request to join %s once you are let in was not kept: %v", p.RoomName, err)
		}
	}
	if !hasUser {
		writeIdentityNeededFor(os.Stdout, taskIntent{Op: "join", Args: []string{link}, Room: p.Room, RoomName: p.RoomName})
		return
	}
	// The page asks this machine first, so that the invitation is accepted where this session waits.
	runLinkCommandFrom(link, machine)
	fmt.Println()
	fmt.Printf("Host of %s's machine: %s.\n", from, hostLine)
	switch {
	case waiting:
		fmt.Print(commandText(waitingWords(from, p.RoomName)))
	case bound && was.RoomID != p.Room:
		fmt.Printf("This session has been in %s, and a session is in one room at most, so it will not join %s.\n", firstNonEmpty(was.RoomName, "another room"), p.RoomName)
		fmt.Printf(commandText("Once %s lets you in, send /cogmer:room-join %s in another session.\n"), from, p.RoomName)
	default:
		fmt.Printf(commandText("Once %s lets you in, send /cogmer:room-join %s in the session you want in the room.\n"), from, p.RoomName)
	}
}

// waitingWords is what the join command says of a session that will join the room once the user is
// let in.
func waitingWords(from, room string) string {
	return fmt.Sprintf("Once your passkey accepts the invitation, the page gives you the reply to send back to %s.\n", from) +
		fmt.Sprintf("When %s lets you in, this session joins %s at your next message here, and your\n", from, room) +
		"other sessions stay out of it. If you close this session before then, nothing joins: send\n" +
		fmt.Sprintf("/cogmer:room-join %s in the session you want once you are let in.\n", room)
}

// acceptedAndLetIn reports whether this machine's user accepted the invitation p here and has been let
// in to its room, as the invitation's page says they are in.
func acceptedAndLetIn(m *Membership, p linkPayload, now time.Time) bool {
	inviter, _, _ := parsePairing(p.Peer)
	a, ok := linkAwaitingIn(homeDir(), now)[p.Invitation]
	if !ok || a.Inviter != inviter || a.Room != p.Room {
		return false
	}
	_, _, in := letInWith(m, waitingJoin{Room: p.Room, RoomName: p.RoomName, Inviter: inviter}, !a.Admitted.IsZero())
	return in
}

// cloudInvitationWords is what a cloud session says after the invitation's address, so that a user
// with no cogmer yet takes the way in that works from a cloud session, a hosted machine, and knows
// how this session joins once they are let in. A cloud session keeps nothing of the user's past its
// sandbox, so it cannot be the machine that keeps their rooms (D-390, the cloud task's page offers a
// user with no passkey a hosted machine or a computer of their own; D-396, every Cowork task takes
// the cloud task's path).
func cloudInvitationWords(room string) string {
	room = firstNonEmpty(room, "the room's name")
	return "\nIf you are new to cogmer, choose Get a hosted machine on that page: a session in the cloud, as this one is, cannot keep your rooms itself.\n" +
		"Once you are let in, send /cogmer:room-join " + room + " in this session, and it joins the room.\n"
}
