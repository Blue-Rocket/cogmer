package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// --- acts that wait for the user on their own page ---
//
// An act that changes who may read a room or whom the user knows completes only on the user's
// passkey (D-478, an act that changes who may read a room or whom the user knows completes only on
// the user's passkey or a colleague's own act), whoever started it, and an act on the user's own sharing or names
// user's own session that their message did not ask for completes only once they approve it there
// (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it). Either waits here, as a card on the pages this machine serves its user, until the user
// approves it with their passkey, dismisses it or leaves it to expire (D-482, a request the user's
// message did not make is put to the user as a question whose safe answer is the easier one).
//
// The card names only what this machine knows to be true: the colleague by the name the user gave
// them, or by the name derived from their key, the room by its name here, and what the act does.
// It never says who asked for the act, since cogmer cannot know what steered the model, and never
// shows a name or a reason a colleague chose.

const (
	// actApprovalScheme is the passkey's record that approves one act, under the tag
	// peer-room/act-approval/v23. A later format takes a new number, and this one is never edited.
	actApprovalScheme = 23
	// actTTL is how long an act waits for the user. One left longer is dropped, which is the same
	// as the user answering no.
	actTTL = 30 * time.Minute
	// actsKept bounds how many acts wait at once, so that a model asked to make many cannot bury
	// the page in cards; the oldest goes first.
	actsKept = 6
)

// passkeyActs are the acts that complete only on the passkey, whoever starts them, and which the
// daemon carries out once the passkey signs. Every other act that waits here is one the message
// check refused, and it completes when the command runs again after the passkey approved it.
var passkeyActs = map[string]bool{actInvite: true, actRevoke: true, actForget: true, actAck: true}

// actInviteByLink is how a card names an invitation of a name no colleague has, which makes a link.
const actInviteByLink = "invite-by-link"

// actNameColleague is how a card names giving a name to a colleague who has none, which a click on the
// computer's own page asks for.
const actNameColleague = "name-colleague"

// ActApproval is the record the user's passkey signs to approve one act: what the act is, the
// user, the room it changes or the empty string, what it names (a colleague's key, a room's name,
// a new name or a link) and a challenge from this machine, so that each approval acts once.
// RoomName, SubjectName, Host, Unasked, FromPage, ByWords and Typed are what the page shows beside the record. They are
// signed only through Shown, a digest of them with Salt, a random value of this machine's that the
// page is given, so that whoever hands the signing page the record cannot change what it shows without
// the approval failing, and an event that carries the approval carries the digest and none of the
// names, which are the user's own.
type ActApproval struct {
	Scheme      int        `json:"scheme"`
	Act         string     `json:"act"`
	User        string     `json:"user"`
	Room        string     `json:"room,omitempty"`
	Subject     string     `json:"subject,omitempty"`
	Challenge   string     `json:"challenge"`
	Assertion   *Assertion `json:"assertion,omitempty"`
	RoomName    string     `json:"roomName,omitempty"`
	SubjectName string     `json:"subjectName,omitempty"`
	// Host is, for an invitation of a colleague, the one line that says where their machine runs,
	// which the page shows before the tap admits them (D-506, a colleague is shown where a newcomer's
	// machine runs before admitting them).
	Host    string `json:"host,omitempty"`
	Unasked bool   `json:"unasked,omitempty"`
	// FromPage says the act was asked for by a click on the computer's own page, which any program
	// on the computer can also make.
	FromPage bool `json:"fromPage,omitempty"`
	// ByWords says the user's message asked for the act in their own words and the user did not type
	// the command, so that the page says the assistant ran it.
	ByWords bool `json:"byWords,omitempty"`
	// Typed says the user typed the act's own command, so that the page says so, since that reading
	// of the host's record is the one a program on the computer could forge.
	Typed bool   `json:"typed,omitempty"`
	Salt  string `json:"salt,omitempty"`
	Shown string `json:"shown,omitempty"`
	// CutOff is what a removal would also cost the user, the colleagues they reach in the room only
	// through the one removed, as the room's page says it, so that the signing page repeats it.
	CutOff string `json:"cutOff,omitempty"`
	// At is when this machine made the record, in Unix seconds, which the signing page refuses for a
	// forgetting when it is far from the page's own clock, so that a forgetting undoes every
	// verification of the colleague the user made before it (D-498, a colleague is verified on the user's lists while a verification the passkey confirmed stands that no forgetting undoes).
	At int64 `json:"at"`
}

// shownDigest is the digest of what the page shows beside r, with r's salt, which the signing page
// computes itself from what it shows.
func (r ActApproval) shownDigest() string {
	var b idBytes
	// A removal that would cut the user off from colleagues is shown with that, under a form of its
	// own, so that every other act's digest is as it was.
	if r.CutOff != "" {
		b.str(protocolNamespace + "/act-shown/v27")
	} else {
		b.str(protocolNamespace + "/act-shown/v26")
	}
	b.str(r.Salt)
	b.str(r.RoomName)
	b.str(r.SubjectName)
	b.str(r.Host)
	flag := func(v bool) uint64 {
		if v {
			return 1
		}
		return 0
	}
	b.num(flag(r.Unasked))
	b.num(flag(r.FromPage))
	b.num(flag(r.ByWords))
	b.num(flag(r.Typed))
	if r.CutOff != "" {
		b.str(r.CutOff)
	}
	return HashString(sha256.Sum256(b))
}

// withShown is r with a salt, when it has none, and the digest of what the page shows beside it.
func (r ActApproval) withShown() ActApproval {
	if r.Salt == "" {
		r.Salt = randomActValue()
	}
	r.Shown = r.shownDigest()
	return r
}

func (r ActApproval) signingBytes() ([]byte, error) {
	if r.Scheme != actApprovalScheme {
		return nil, unknownScheme("act approval", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/act-approval/v23")
	b.num(actApprovalScheme)
	b.str(r.Act)
	b.str(r.User)
	b.str(r.Room)
	b.str(r.Subject)
	b.str(r.Challenge)
	b.str(r.Shown)
	b.num(uint64(r.At))
	return b, nil
}

// Hash is what the passkey signs.
func (r ActApproval) Hash() [32]byte { return recordHash(r.signingBytes()) }

// actRequest is what a command sends when an act needs the user on their page.
type actRequest struct {
	Act     string `json:"act"`
	Session string `json:"session,omitempty"`
	RoomID  string `json:"roomId,omitempty"`
	// Peer is a colleague's key, for an act on a colleague.
	Peer string `json:"peer,omitempty"`
	// Operand is what else the act names: a room's name to join, a new name, a link, or the name a
	// new colleague is invited by.
	Operand string `json:"operand,omitempty"`
	// Operand2 is a second name, the new name of a renamed colleague.
	Operand2 string `json:"operand2,omitempty"`
	// Names are what the command checked the user's message against, as the user wrote them.
	Names []string `json:"names,omitempty"`
	// Asked is whether the user's own message asked for the act. It changes only how the card
	// reads: an act that needs the passkey needs it either way. The daemon decides it from the
	// host's own record, whatever a request says.
	Asked bool `json:"asked,omitempty"`
	// FromPage is an act a click on the computer's own page asked for, which the daemon carries out
	// once the passkey approves it, since any program on the computer can make the page's request
	// (D-478, an act that changes who may read a room or whom the user knows completes only on the
	// user's passkey or a colleague's own act), (D-479, an act that starts or widens the user's own
	// sharing, or changes a name they give, completes only when their own message in its turn names
	// it). Only the daemon sets it.
	FromPage bool `json:"-"`
	// SessionShown is how the card names the session a page's resume is for: this machine and the
	// start of the last prompt the session shared, which the daemon reads from the room.
	SessionShown string `json:"-"`
	// Refused says the command's own check refused the act, which makes the card read as a request the
	// user's message did not make whatever the daemon's own reading finds, since the two read the host's
	// record at different moments and the card says what is most cautious.
	Refused bool `json:"refused,omitempty"`
	// Typed is the user typing the act's own command, which the daemon reads from the host's record or
	// from what the prompt hook handed it. An act the user typed is never shown as a card: the command
	// opens the signing page at once, as the user asked for exactly that act.
	Typed bool `json:"-"`
	// NamedBy is each colleague whose turn this session received names what the act names, for an act
	// the user's message did not ask for, which the card states as a fact from the room's signed turns.
	NamedBy []string `json:"-"`
}

// actAskResponse is what the daemon answers a command that put an act before the user: the act's
// identifier, and for an act the user typed that completes on the passkey, the signing page's address,
// which the command opens with no card first.
type actAskResponse struct {
	ID      string `json:"id"`
	SignURL string `json:"signUrl,omitempty"`
	Error   string `json:"error,omitempty"`
	// Facts is what is true now of the colleague a forgetting names, in each room this machine holds,
	// for the model to describe the act from rather than from what it remembers of the room.
	Facts []string `json:"facts,omitempty"`
}

// forgetFacts is what is true now of colleague in each room this machine holds that ever admitted them:
// whether they are a guest or were removed, and which colleagues the user reaches there only through
// them, whose turns stop reaching the user once the user forgets them. Each name is written as a
// quotation (D-475, a name in cogmer's own words to a model is written as a quotation).
func (d *Daemon) forgetFacts(colleague string) []string {
	rooms, err := d.members.Rooms()
	if err != nil {
		return nil
	}
	who := d.knownAs(colleague)
	var out []string
	for _, r := range rooms {
		g := d.guestList(r.RoomID)
		if g == nil {
			continue
		}
		on, ever := g.Admitted[colleague]
		if !ever {
			continue
		}
		if !on {
			out = append(out, fmt.Sprintf("%s was removed from %s, and forgetting them changes nothing there.", who, quotedName(r.RoomName)))
			continue
		}
		out = append(out, fmt.Sprintf("%s is in %s, and stays in it: forgetting takes nobody out of a room.", who, quotedName(r.RoomName)))
		trust := d.trustIn(r.RoomID)
		names, _ := d.members.vouchNames(trust)
		var through []string
		for u := range trust.via {
			if reachedOnlyThrough(trust, u, colleague) {
				n := d.knownAs(u)
				if l := d.members.Label(u); l == "" && names[u] != "" {
					n = peerNameText(u, names[u])
				}
				through = append(through, n)
			}
		}
		sort.Strings(through)
		if len(through) > 0 {
			out = append(out, fmt.Sprintf("In %s you reach %s only through %s, so their turns stop reaching you too.", quotedName(r.RoomName), andWords(through), who))
		}
	}
	return out
}

// reachedOnlyThroughIn is each colleague the user reaches in a room only through colleague, as the
// user knows them, whom removing colleague from the room cuts the user off from.
func (d *Daemon) reachedOnlyThroughIn(roomID, colleague string) []string {
	trust := d.trustIn(roomID)
	var out []string
	for u := range trust.via {
		if u == colleague || !reachedOnlyThrough(trust, u, colleague) {
			continue
		}
		out = append(out, d.knownOnPage(roomID, u))
	}
	sort.Strings(out)
	return out
}

// reachedOnlyThrough reports whether the chain of vouches by which the user accepts u in a room passes
// through colleague.
func reachedOnlyThrough(t *roomTrust, u, colleague string) bool {
	seen := map[string]bool{}
	for x := u; !seen[x]; {
		seen[x] = true
		v, ok := t.via[x]
		if !ok {
			return false
		}
		if v.By == colleague {
			return true
		}
		x = v.By
	}
	return false
}

// key is what makes two requests the same act, so that a command run twice makes one card.
func (r actRequest) key() string {
	page := ""
	if r.FromPage {
		page = "page"
	}
	return strings.Join([]string{r.Act, r.Session, r.RoomID, r.Peer, r.Operand, r.Operand2, page}, "\x00")
}

// pendingAct is one act waiting for the user.
type pendingAct struct {
	ID      string
	Req     actRequest
	Created time.Time
	// Challenge is the value the passkey's record names, made when the user approves.
	Challenge string
	// Approved is when the passkey approved an act the message check refused, which the command
	// takes when it runs again.
	Approved time.Time
	// Change is the change to a room's guest list or to the user's colleagues the approval commits
	// to through its challenge, made when the user approves, so that the event or list entry the act
	// writes carries the approval and every machine can check it (D-496, a change to who may read a
	// room or whom the user trusts counts only with its author's passkey on it).
	Change *memberChange
	// Salt is the random value the digest of what the page shows beside the approval is made with.
	Salt string
	// At is when the user approved, which the approval record carries, made once so that the record
	// checked when the passkey answers is the one the passkey signed.
	At int64
	// CutOff is what a removal would also cost the user when they approve, made once for the same
	// reason as At.
	CutOff string
	// Record is the approval record the signing page was given, kept so that the record checked when
	// the passkey answers is the one the passkey signed, though what it shows, such as where a
	// colleague's machine runs, may have changed on this machine since.
	Record *ActApproval
}

// takenAct is an approval a command took, which the daemon honors once more for the same act within
// takenTTL, when the command asks the daemon to carry out what was approved.
type takenAct struct {
	key string
	at  time.Time
}

// takenTTL bounds how long a taken approval stands: the command asks at once.
const takenTTL = 2 * time.Minute

// actCard is how the page shows an act: the question, the facts that make the stakes plain, and
// the two answers, the safe one first and larger.
type actCard struct {
	ID      string   `json:"id"`
	Act     string   `json:"act"`
	Asked   bool     `json:"asked"`
	Heading string   `json:"heading"`
	Stakes  []string `json:"stakes"`
	// Host is, for an invitation of a colleague, the one line that says where their machine runs.
	Host string `json:"host,omitempty"`
	// Unasked is the line that says the user never typed this, empty when they did.
	Unasked string `json:"unasked,omitempty"`
	// Safe is the large answer, which is also what Enter, closing and ignoring the card do.
	Safe string `json:"safe"`
	// Go is the small answer, which leads to the passkey.
	Go       string `json:"go"`
	Approved bool   `json:"approved,omitempty"`
}

// actState is the acts waiting on this machine.
type actState struct {
	mu    sync.Mutex
	acts  []*pendingAct
	taken []takenAct
}

// spendTaken reports whether a command took the approval of the act req within takenTTL, and spends it.
func (s *actState) spendTaken(req actRequest) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	kept := s.taken[:0]
	found := false
	for _, t := range s.taken {
		switch {
		case now.Sub(t.at) > takenTTL:
		case !found && t.key == req.key():
			found = true
		default:
			kept = append(kept, t)
		}
	}
	s.taken = kept
	return found
}

func (s *actState) prune(now time.Time) {
	kept := s.acts[:0]
	for _, a := range s.acts {
		if now.Sub(a.Created) <= actTTL {
			kept = append(kept, a)
		}
	}
	s.acts = kept
}

func (s *actState) byID(id string) *pendingAct {
	for _, a := range s.acts {
		if a.ID == id {
			return a
		}
	}
	return nil
}

func (s *actState) drop(id string) {
	for i, a := range s.acts {
		if a.ID == id {
			s.acts = append(s.acts[:i], s.acts[i+1:]...)
			return
		}
	}
}

func randomActValue() string {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// actRoutes are the local routes of acts waiting for the user, every one guarded as a route that
// acts is (D-087, the local API requires a header that a web page cannot send). None of them
// carries out an act: only the passkey's assertion, taken by the signing round trip, does.
func (d *Daemon) actRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/act/ask", guardLocal(d.handleActAsk))
	mux.HandleFunc("/act/list", guardLocal(d.handleActList))
	mux.HandleFunc("/act/dismiss", guardLocal(d.handleActDismiss))
	mux.HandleFunc("/act/approve", guardLocal(d.handleActApprove))
	mux.HandleFunc("/act/take", guardLocal(d.handleActTake))
	mux.HandleFunc("/act/typed", guardLocal(d.guardWriter(d.handleTyped)))
	mux.HandleFunc("/act/typed-args", guardLocal(d.guardWriter(d.handleTypedArgs)))
}

// handleActAsk puts an act before the user as a card, and answers with its identifier.
func (d *Daemon) handleActAsk(w http.ResponseWriter, r *http.Request) {
	var req actRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if _, ok := actCommands[req.Act]; !ok {
		http.Error(w, "no such act", http.StatusBadRequest)
		return
	}
	if req.Act == actLink {
		http.Error(w, "a link is opened only from the user's own message", http.StatusBadRequest)
		return
	}
	req.clean()
	req.FromPage, req.SessionShown, req.NamedBy = false, "", nil
	// Whether the user asked, and whether they typed the command, is the daemon's own reading of the
	// host's record, so that a request the user's message did not make cannot have its card put calmly
	// or skip the card.
	msg, asked := d.askedMessage(req.Session, req.Act, req.Names)
	req.Asked = !req.Refused && d.namesFit(req) && d.roomFits(req) && asked
	req.Typed = req.Asked && msg.Command != ""
	// Which colleagues' turns name what the act names is looked for only with names that are the act's
	// own, so that a request cannot have the card say a colleague's turn names one thing by searching
	// for another.
	if !req.Asked && d.namesFit(req) {
		req.NamedBy = d.colleaguesNaming(req)
	}
	// A card names only what this machine knows: a colleague the user knows, or for a removal a guest on
	// the room's list, such as one a colleague let in, a room on this machine, and a room to join that is
	// offered, on the user's list or recorded here.
	if req.Peer != "" && !d.members.Knows(req.Peer) && !(req.Act == actRevoke && d.isGuestOf(req.RoomID, req.Peer)) {
		http.Error(w, "no such colleague", http.StatusBadRequest)
		return
	}
	if req.RoomID != "" {
		if _, ok := d.members.RoomByID(req.RoomID); !ok {
			http.Error(w, "no such room", http.StatusBadRequest)
			return
		}
	}
	if req.Act == actJoin && !d.joinable(req.Operand) {
		http.Error(w, "no room of that name is offered or on the user's list", http.StatusBadRequest)
		return
	}
	id := d.putAct(req)
	var facts []string
	if req.Act == actForget {
		facts = d.forgetFacts(req.Peer)
	}
	if !req.Typed || !req.needsPasskey() {
		writeJSON(w, actAskResponse{ID: id, Facts: facts})
		return
	}
	// The user typed the act's own command, so the signing page opens at once, as it does for an
	// invitation by link the user typed, and brings them back to the page of the act's room.
	page, err := d.approveAct(id)
	if err != nil {
		writeJSON(w, actAskResponse{ID: id, Error: err.Error()})
		return
	}
	writeJSON(w, actAskResponse{ID: id, Facts: facts, SignURL: d.signURL(page, "http://"+addr()+d.actPagePath(req.RoomID))})
}

// actPagePath is the path of the page of this computer's where an act on roomID waits and where the
// signing page brings the user back: the room's page, or the identity page for an act on no room.
func (d *Daemon) actPagePath(roomID string) string {
	if room, ok := d.members.RoomByID(roomID); ok && !room.ShowOnly {
		return "/room/" + url.PathEscape(room.RoomName)
	}
	return "/identity"
}

// colleaguesNaming is each colleague one of whose turns this session received names every name req
// was checked against, newest first, from the room's turns as signed by their writers. It says nothing
// of what steered the model, only which colleagues' turns that reached the session name what the act
// names.
func (d *Daemon) colleaguesNaming(req actRequest) []string {
	if req.Session == "" || len(req.Names) == 0 {
		return nil
	}
	room, ok := d.members.RoomForSession(req.Session)
	if !ok {
		return nil
	}
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		return nil
	}
	users, err := store.deliveredTurnAuthorsNaming(room.RoomID, req.Session, d.id.Peer(), req.Names)
	if err != nil {
		return nil
	}
	return users
}

// namesFit reports whether the names a command checked the user's message against are what req
// names: the first resolves to the colleague's key, a second is the new name, and a name to join or
// to invite by, a new name of the user's own or a room to leave is the name itself.
func (d *Daemon) namesFit(req actRequest) bool {
	n := req.Names
	joined := strings.Join(n, " ")
	resolves := func(name, peer string) bool {
		pid, err := resolveForCommand(d.members, d.id.Peer(), req.Session, name)
		return err == nil && pid == peer
	}
	switch req.Act {
	case actCreate, actResume:
		return len(n) == 0
	case actRevoke:
		pid, err := resolveInRoom(d.members, req.RoomID, d.id.Peer(), joined)
		return len(n) > 0 && err == nil && pid == req.Peer
	case actInvite, actForget:
		if req.Peer == "" {
			return req.Act == actInvite && len(n) > 0 && sanitizeName(joined) == req.Operand
		}
		return len(n) > 0 && resolves(joined, req.Peer)
	case actRename:
		return len(n) == 2 && resolves(n[0], req.Peer) && sanitizeName(n[1]) == req.Operand2
	case actJoin:
		want := actRequest{Act: actJoin, Operand: joined}
		want.clean()
		return len(n) > 0 && want.Operand == req.Operand
	case actName, actCancelInvite:
		return len(n) > 0 && sanitizeName(joined) == req.Operand
	case actLeave:
		room, ok := d.members.RoomByID(req.RoomID)
		return ok && len(n) == 1 && n[0] == room.RoomName
	}
	return false
}

// roomFits reports whether the room an act changes, if it names one, is the room of the session the
// command ran from, as the command's own act is.
func (d *Daemon) roomFits(req actRequest) bool {
	if req.RoomID == "" {
		return true
	}
	room, ok := d.members.RoomForSession(req.Session)
	return ok && room.RoomID == req.RoomID
}

// putApprovedAct records an act the user's passkey has approved by another tap, such as the one that
// made the identity, for its command to take once when it runs.
func (d *Daemon) putApprovedAct(req actRequest) {
	now := time.Now()
	d.acts.mu.Lock()
	defer d.acts.mu.Unlock()
	d.acts.prune(now)
	d.acts.acts = append(d.acts.acts, &pendingAct{ID: randomActValue(), Req: req, Created: now, Approved: now})
}

// putAct puts an act before the user as a card, or finds the card the same act has already, and
// gives its identifier.
func (d *Daemon) putAct(req actRequest) string {
	now := time.Now()
	d.acts.mu.Lock()
	defer d.acts.mu.Unlock()
	d.acts.prune(now)
	for _, a := range d.acts.acts {
		if a.Req.key() == req.key() && a.Approved.IsZero() {
			// A request the message check refused and the same request asked for later read alike on
			// the card only if the later one was asked; the card says what is most cautious.
			a.Req.Asked = a.Req.Asked && req.Asked
			return a.ID
		}
	}
	a := &pendingAct{ID: randomActValue(), Req: req, Created: now}
	d.acts.acts = append(d.acts.acts, a)
	if len(d.acts.acts) > actsKept {
		d.acts.acts = d.acts.acts[len(d.acts.acts)-actsKept:]
	}
	if req.FromPage {
		log.Printf("act: %s, asked for on the computer's own page, waits for the user's passkey", req.Act)
	} else {
		log.Printf("act: %s waits for the user on their page (asked in their message: %v)", req.Act, req.Asked)
	}
	d.notify()
	return a.ID
}

// clean puts what a request names in the form a card shows and a later request is matched by: a
// room's name as one line of at most a room name's length, and every other name as a name is kept.
func (r *actRequest) clean() {
	if r.Act == actJoin {
		op := strings.TrimSpace(strings.ToValidUTF8(r.Operand, ""))
		if i := strings.IndexAny(op, "\r\n"); i >= 0 {
			op = op[:i]
		}
		if r := []rune(op); len(r) > maxRoomNameLen {
			op = string(r[:maxRoomNameLen])
		}
		r.Operand = strings.Map(func(c rune) rune {
			if unseen(c) || c < 0x20 {
				return -1
			}
			return c
		}, op)
	} else {
		r.Operand = sanitizeName(r.Operand)
	}
	r.Operand2 = sanitizeName(r.Operand2)
}

// needsPasskey reports whether an act completes only on the passkey, whoever starts it, and is
// carried out once the passkey signs: inviting a colleague, by link included, revoking, forgetting and
// acknowledging (D-499, making an invitation link takes the user's passkey, which signs the room the
// link invites to).
func (r actRequest) needsPasskey() bool {
	return passkeyActs[r.Act] || r.FromPage
}

// handleActList gives the cards of the acts waiting.
func (d *Daemon) handleActList(w http.ResponseWriter, r *http.Request) {
	d.acts.mu.Lock()
	d.acts.prune(time.Now())
	acts := append([]*pendingAct(nil), d.acts.acts...)
	d.acts.mu.Unlock()
	sort.SliceStable(acts, func(i, j int) bool { return acts[i].Created.Before(acts[j].Created) })
	cards := []actCard{}
	for _, a := range acts {
		// An act the user typed, or one a click on the computer's own page asked for, waits on the
		// signing page the command or the click opened, not as a card.
		if a.Req.Typed || a.Req.FromPage {
			continue
		}
		cards = append(cards, d.cardFor(a))
	}
	writeJSON(w, map[string]any{"acts": cards})
}

// handleActDismiss drops an act, which is the user's no.
func (d *Daemon) handleActDismiss(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d.acts.mu.Lock()
	d.acts.drop(req.ID)
	d.acts.mu.Unlock()
	d.notify()
	writeJSON(w, map[string]bool{"dismissed": true})
}

// handleActApprove sends the user to the signing page to approve an act with their passkey. The
// click that reaches here is not the approval: a program running as the user can make it as the
// page does, and only the passkey's assertion over the record completes the act.
func (d *Daemon) handleActApprove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
		// Back is the path of the page of this computer's where the user approved the card, a room's
		// page, which the signing page brings them back to, so that what the act made, such as an
		// invitation link, shows where they asked for it. Any other value, or none, is the identity page.
		Back string `json:"back,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain.IsTask() {
		writeJSON(w, passkeyPage{Error: "Only a machine of a user whose identity is a passkey approves this here."})
		return
	}
	page, err := d.approveAct(req.ID)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	// The room's page knows no signing page, so it is given the address to send the user to, which
	// brings them back to the page they approved the card on with the passkey's answer.
	page.SignURL = d.signURL(page, "http://"+addr()+backPath(req.Back))
	writeJSON(w, page)
}

// backPath is the page of this computer's that the signing page brings the user back to: a room's page
// when back names one, and the identity page otherwise.
func backPath(back string) string {
	u, err := url.Parse(back)
	if err != nil || u.Scheme != "" || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/room/") ||
		strings.Contains(u.Path, "//") || strings.Contains(u.Path, "..") || back != u.EscapedPath() {
		return "/identity"
	}
	return back
}

// signURL is the signing page's address with page's record, which brings the user back to ret, or
// with no return address when ret is empty, for a page that adds its own.
func (d *Daemon) signURL(page passkeyPage, ret string) string {
	raw, err := json.Marshal(page.Record)
	if err != nil {
		return ""
	}
	v := url.Values{"mode": {"sign"}, "record": {base64.RawURLEncoding.EncodeToString(raw)}}
	if ret != "" {
		v.Set("return", ret)
	}
	if page.Credential != "" {
		v.Set("id", page.Credential)
	}
	return "https://sign." + d.domain() + "/sign/#" + v.Encode()
}

// approveAct has the act waiting under id wait for the passkey's approval, with the change it would
// make prepared first for an act on a room's guest list or on the user's colleagues, and gives what
// the page sends the user to the signing page with.
func (d *Daemon) approveAct(actID string) (passkeyPage, error) {
	gone := errors.New("Nothing is waiting for that any more. Ask your assistant again if you still want it.")
	d.acts.mu.Lock()
	d.acts.prune(time.Now())
	a := d.acts.byID(actID)
	if a == nil || !a.Approved.IsZero() {
		d.acts.mu.Unlock()
		return passkeyPage{}, gone
	}
	req := a.Req
	d.acts.mu.Unlock()
	if req.Act == actInvite && req.Peer == "" {
		return d.approveLinkInvite(actID, req)
	}
	change, err := d.changeFor(req)
	if err != nil {
		return passkeyPage{}, err
	}
	d.acts.mu.Lock()
	a = d.acts.byID(actID)
	if a == nil || !a.Approved.IsZero() {
		d.acts.mu.Unlock()
		return passkeyPage{}, gone
	}
	a.Change, a.Challenge, a.Salt, a.At = change, randomActValue(), randomActValue(), time.Now().Unix()
	if room, ok := d.members.RoomByID(a.Req.RoomID); ok {
		a.CutOff = d.cutOffLine(a.Req, room.RoomName)
	}
	if change != nil {
		a.Challenge = change.ref()
	}
	rec := d.approvalRecord(a)
	a.Record = &rec
	d.acts.mu.Unlock()
	act := &passkeyAct{created: time.Now(), queue: []any{rec}, finish: func(signed []any) (any, error) {
		return d.finishAct(actID, signed[0].(ActApproval))
	}}
	return d.awaitPasskey(act, d.id.Passkey)
}

// approveLinkInvite has the act waiting under actID, an invitation of a name no colleague has, wait for
// the passkey to sign the invitation's record, whose tap makes the link (D-499, making an invitation link
// takes the user's passkey, which signs the room the link invites to). The signing page shows the
// warning the card shows, that the user's message did not ask for it or that a page's click did.
func (d *Daemon) approveLinkInvite(actID string, req actRequest) (passkeyPage, error) {
	gone := errors.New("Nothing is waiting for that any more. Ask your assistant again if you still want it.")
	rec, err := d.prepareLinkInvite(req.RoomID, req.Operand, !req.Asked, req.FromPage, time.Now())
	if err != nil {
		return passkeyPage{}, err
	}
	if req.Asked && !req.Typed && !req.FromPage {
		rec.ByWords = true
		rec.Shown = rec.shownDigest()
	}
	d.acts.mu.Lock()
	a := d.acts.byID(actID)
	if a == nil || !a.Approved.IsZero() {
		d.acts.mu.Unlock()
		return passkeyPage{}, gone
	}
	a.Challenge = rec.Invitation
	d.acts.mu.Unlock()
	act := &passkeyAct{created: time.Now(), queue: []any{rec}, finish: func(signed []any) (any, error) {
		s := signed[0].(LinkInvite)
		d.acts.mu.Lock()
		a := d.acts.byID(actID)
		if a == nil || a.Challenge == "" || a.Challenge != s.Invitation {
			d.acts.mu.Unlock()
			return nil, errors.New("Nothing is waiting for that approval any more.")
		}
		d.acts.drop(actID)
		d.acts.mu.Unlock()
		return d.finishLinkInvite(s)
	}}
	return d.awaitPasskey(act, d.id.Passkey)
}

// changeFor is the change an act on a room's guest list kept as events, or on the user's colleagues,
// makes, which its approval commits to, or nil for any other act.
func (d *Daemon) changeFor(req actRequest) (*memberChange, error) {
	if !req.needsPasskey() {
		return nil, nil
	}
	var c memberChange
	var err error
	switch req.Act {
	case actForget:
		c = d.members.prepareForget(d.id, req.Peer)
	case actInvite, actRevoke, actAck:
		// An invitation of a name no colleague has makes a link, which changes no guest list.
		if req.Peer == "" || !d.members.EventListed(req.RoomID) {
			return nil, nil
		}
		kind := map[string]string{actInvite: GuestInvite, actRevoke: GuestRevoke, actAck: GuestAck}[req.Act]
		if c, err = d.prepareChange(kind, req.RoomID, req.Peer); err != nil {
			return nil, err
		}
	default:
		return nil, nil
	}
	return &c, nil
}

// approvalRecord is the record the passkey signs to approve a, with the names the page shows.
func (d *Daemon) approvalRecord(a *pendingAct) ActApproval {
	rec := ActApproval{Scheme: actApprovalScheme, Act: a.Req.Act, User: d.id.User, Room: a.Req.RoomID,
		Challenge: a.Challenge, Unasked: !a.Req.Asked, FromPage: a.Req.FromPage, At: a.At,
		ByWords: a.Req.Asked && !a.Req.Typed && !a.Req.FromPage, Typed: a.Req.Typed}
	if room, ok := d.members.RoomByID(a.Req.RoomID); ok {
		rec.RoomName = room.RoomName
	}
	switch {
	case a.Req.FromPage && a.Req.Act == actResume:
		rec.Subject, rec.SubjectName = d.sessionHandle(a.Req.Session), a.Req.SessionShown
	case a.Req.Peer != "":
		rec.Subject, rec.SubjectName = a.Req.Peer, d.knownOnPage(a.Req.RoomID, a.Req.Peer)
		if a.Req.Act == actInvite {
			rec.Host = d.members.colleagueHostLine(a.Req.Peer, time.Now())
		}
		if a.Req.Operand2 != "" {
			rec.Subject += " " + a.Req.Operand2
			rec.SubjectName += " → " + a.Req.Operand2
		}
	default:
		rec.Subject, rec.SubjectName = a.Req.Operand, a.Req.Operand
	}
	rec.CutOff = a.CutOff
	// An approval of a change names the change's room and colleague, which the change it commits to
	// names as well (D-496).
	if a.Change != nil {
		rec.Room, rec.Subject = a.Change.Room, a.Change.Subject
	}
	rec.Salt = a.Salt
	return rec.withShown()
}

// handleRoomAck has the user acknowledge a newcomer to an enclave from the room's page, which shares
// the user's turns there with them (D-377), with their passkey, as every change to who reads the
// user's turns is (D-496).
func (d *Daemon) handleRoomAck(w http.ResponseWriter, r *http.Request) {
	d.roomPageAct(w, r, actAck, func(room Room, user string) string {
		if !d.isUnacknowledgedNewcomer(room.RoomID, user) {
			return "Nobody of that key waits to be acknowledged in " + room.RoomName + "."
		}
		return ""
	})
}

// handleRoomRevoke has the user remove a guest from a room for everyone from the room's page, with
// their passkey, as every change to a room's guest list is (D-478; D-496).
func (d *Daemon) handleRoomRevoke(w http.ResponseWriter, r *http.Request) {
	d.roomPageAct(w, r, actRevoke, func(room Room, user string) string {
		if user == d.id.User {
			return "You leave a room by leaving it, not by removing yourself."
		}
		if g := d.guestList(room.RoomID); g == nil || !g.Admitted[user] {
			return "Nobody of that key is in " + room.RoomName + "."
		}
		return ""
	})
}

// roomPageAct puts act, on the guest a click on the room's page names, to the user's passkey: it
// answers with the signing page's address, to which the page adds the address to come back to: the
// room's page on a computer, and on a hosted page that page's own address, the one page a hosted
// machine serves. refuse says why the act names nobody it could change, or nothing.
func (d *Daemon) roomPageAct(w http.ResponseWriter, r *http.Request, act string, refuse func(Room, string) string) {
	var req struct {
		RoomID string `json:"roomId"`
		User   string `json:"user"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain.IsTask() {
		writeJSON(w, passkeyPage{Error: "Only a machine of a user whose identity is a passkey does this."})
		return
	}
	room, err := d.members.FindRoom(req.RoomID)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	if err := CheckUserID(req.User); err != nil {
		writeJSON(w, passkeyPage{Error: "That names nobody."})
		return
	}
	if why := refuse(room, req.User); why != "" {
		writeJSON(w, passkeyPage{Error: why})
		return
	}
	// A click on the page, which any program that can reach the page's routes can also make, so the
	// signing page says so rather than that the user asked (D-478).
	page, err := d.pageActPage(actRequest{Act: act, RoomID: room.RoomID, Peer: req.User})
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, page)
}

// pageActSignURL has an act a click on the computer's own page asked for wait for the user's passkey,
// and gives the signing page's address with its record and no return address, which the page adds as
// its own, so that the click goes straight to the passkey with no question on the page first: the
// signing page names the page and the button the click came from, with No the larger answer, and the
// tap is the step no program on the computer can take (D-478, an act that changes who may read a room or
// whom the user knows completes only on the user's passkey or a colleague's own act).
func (d *Daemon) pageActSignURL(req actRequest) (string, error) {
	page, err := d.pageActPage(req)
	return page.SignURL, err
}

// pageActPage is pageActSignURL with the record the signing page is given.
func (d *Daemon) pageActPage(req actRequest) (passkeyPage, error) {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain.IsTask() {
		return passkeyPage{}, errors.New("Only a machine of a user whose identity is a passkey does this.")
	}
	req.Asked, req.FromPage = true, true
	page, err := d.approveAct(d.putAct(req))
	if err != nil {
		return passkeyPage{}, err
	}
	page.SignURL = d.signURL(page, "")
	return page, nil
}

// knownAs is how a card names a colleague: by the name the user's records hold for them, as the room's
// page shows it, with the end of their key only where two colleagues share the name, so that one
// colleague has one name on the page and the card, in quotation marks, since an accepted invitation
// records the name its sender chose; or, for a key the user's records do not name, by the name derived
// from it.
func (d *Daemon) knownAs(peer string) string {
	if d.members.Label(peer) != "" {
		return quotedName(d.members.ShownAs(peer))
	}
	return PeerName(peer)
}

// knownOnPage is how a card, a signing page or the page that says what an act did names peer, which a
// person reads and no model is given: as knownAs names them, with a name a person chose quoted as the
// pages quote a name, or, for a guest of the room roomID the user has not named whom the user accepts
// there through a chain, by the name the room shows them by, which the colleague who vouched for them
// gave them and which is no claim of theirs (D-471, a guest accepted through a chain is shown by the
// name the guest who verified them gave them).
func (d *Daemon) knownOnPage(roomID, peer string) string {
	if d.members.Label(peer) != "" {
		return pageQuoted(d.members.ShownAs(peer))
	}
	if roomID != "" {
		trust := d.trustIn(roomID)
		if _, vouched := trust.vouchFor(peer); vouched {
			return pageQuoted(d.members.roomNamer(trust, nil)(peer))
		}
	}
	return PeerName(peer)
}

// isGuestOf reports whether peer is on the guest list of the room roomID.
func (d *Daemon) isGuestOf(roomID, peer string) bool {
	if roomID == "" {
		return false
	}
	guests, err := d.members.Guests(roomID)
	return err == nil && slices.Contains(guests, peer)
}

// joinable reports whether name is a room this machine could put a session in: offered to the user,
// on the user's room list, or recorded here.
func (d *Daemon) joinable(name string) bool {
	if _, ok := d.members.FindOffer(name); ok {
		return true
	}
	if _, err := d.members.FindRoom(name); err == nil {
		return true
	}
	if d.id.HasUser() {
		if _, _, ok := d.members.RoomOnList(d.id.User, name); ok {
			return true
		}
	}
	return false
}

// finishAct takes the passkey's approval of an act: one that needs the passkey is carried out
// now, and one the message check refused is marked approved, for its command to take when it runs
// again.
func (d *Daemon) finishAct(id string, signed ActApproval) (any, error) {
	d.acts.mu.Lock()
	a := d.acts.byID(id)
	if a == nil || a.Challenge == "" || a.Challenge != signed.Challenge || !a.Approved.IsZero() {
		d.acts.mu.Unlock()
		return nil, errors.New("Nothing is waiting for that approval any more.")
	}
	want := d.approvalRecord(a)
	if a.Record != nil {
		want = *a.Record
	}
	if want.Hash() != signed.Hash() {
		d.acts.mu.Unlock()
		return nil, errors.New("The approval names something other than what is waiting.")
	}
	req, change := a.Req, a.Change
	a.Challenge = ""
	if !req.needsPasskey() {
		a.Approved = time.Now()
		d.acts.mu.Unlock()
		d.notify()
		return actResult{Status: "act", Done: "Approved. Tell your assistant to go ahead, and it does this once, now."}, nil
	}
	d.acts.drop(id)
	d.acts.mu.Unlock()
	done, err := d.carryOut(req, change, signed)
	d.notify()
	if err != nil {
		return nil, err
	}
	res := actResult{Status: "act", Done: done}
	if back := d.actPagePath(req.RoomID); back != "/identity" {
		res.Back = back
	}
	return res, nil
}

// actResult is what the page shows once the passkey approved an act, with the invitation link the act
// made, if it made one.
type actResult struct {
	Status string `json:"status"`
	Done   string `json:"done"`
	Link   string `json:"link,omitempty"`
	// For is the name the user calls the colleague an invitation link is for.
	For string `json:"for,omitempty"`
	// Back is the path of the page of the act's room on this computer, where the user goes back to from
	// a page that shows what the act did, or empty for an act on no room.
	Back string `json:"back,omitempty"`
}

// toldOnEntry is what the page says a colleague let in to room was told: that they accept by joining,
// or, when they were let back in after a removal, that their sessions still in the room share again
// with no join, as their own page and sessions say.
func toldOnEntry(room string, lifted bool) string {
	if lifted {
		return " Told them: each session of theirs still in " + room + " shares with it again, with no need to join."
	}
	return " Told them: they accept it by joining " + room + "."
}

// carryOut does an act that needs the passkey, once the passkey approved it, and says what was
// done, in words for the user's page.
func (d *Daemon) carryOut(req actRequest, change *memberChange, signed ActApproval) (string, error) {
	m := d.members
	who := d.knownOnPage(req.RoomID, req.Peer)
	// The change the approval names, with the approval, which is what makes it count on every machine.
	approved := func() (*Event, error) {
		if change == nil {
			return nil, errors.New("nothing was prepared for your passkey to approve; try again from your page")
		}
		return d.appendApproved(*change, memberProof{Nonce: change.Nonce, Act: &signed})
	}
	switch req.Act {
	case actInvite:
		if !m.Knows(req.Peer) {
			return "", errors.New("You do not know that colleague any more.")
		}
		room, ok := m.RoomByID(req.RoomID)
		if !ok {
			return "", errors.New("That room is not on this machine any more.")
		}
		if err := refuseColleagueWithoutPasskey(req.Peer); err != nil {
			return "", errors.New("That colleague is not a passkey user, and only a passkey user takes part in a room, so nothing was changed.")
		}
		var err error
		// lifted is a let-back-in after a removal, whose sessions still in the room share again with
		// no join.
		lifted := false
		if m.EventListed(room.RoomID) {
			var ev *Event
			ev, err = approved()
			if ev != nil {
				if g, ok := guestEventFrom(*ev); ok && len(g.Lifts) > 0 {
					lifted = true
				}
			}
		} else {
			err = m.Invite(room.RoomID, req.Peer)
		}
		if err != nil {
			return "", fmt.Errorf("%s was not added to %s: %v", who, room.RoomName, err)
		}
		out := fmt.Sprintf("%s may now enter %s. Their machine: %s.", who, room.RoomName, m.colleagueHostLine(req.Peer, time.Now()))
		if !m.IsVerified(req.Peer) {
			return out + " They are not verified yet, so nothing passes between you until an invitation link and its reply verify them.", nil
		}
		if err := d.offerRoom(req.Peer, room); err != nil {
			return out + " None of their machines could be reached just now, so they have not been told yet; this machine keeps telling them while it is on, until one of their machines hears it.", nil
		}
		return out + toldOnEntry(room.RoomName, lifted), nil
	case actRevoke:
		room, ok := m.RoomByID(req.RoomID)
		if !ok {
			return "", errors.New("That room is not on this machine any more.")
		}
		var err error
		if m.EventListed(room.RoomID) {
			_, err = approved()
		} else {
			err = m.Revoke(room.RoomID, req.Peer)
		}
		if err != nil {
			return "", fmt.Errorf("%s was not removed from %s: %v", who, room.RoomName, err)
		}
		return fmt.Sprintf("%s may no longer enter %s. What they already hold remains theirs.", who, room.RoomName), nil
	case actResume:
		if !req.FromPage {
			break
		}
		return d.resumeFromPage(req.Session)
	case actRename:
		if !req.FromPage {
			break
		}
		return d.nameFromPage(req.Peer, req.Operand2)
	case actForget:
		if !m.Knows(req.Peer) {
			return "", errors.New("You do not know that colleague any more.")
		}
		if change == nil {
			return "", errors.New("nothing was prepared for your passkey to approve; try again from your page")
		}
		if err := m.Forget(req.Peer); err != nil {
			return "", fmt.Errorf("%s was not forgotten: %v", who, err)
		}
		// Forgetting on one machine forgets on every machine of the user, with the passkey's approval,
		// without which no machine of the user's takes it (D-228; D-073, forgetting a peer changes no
		// room's guest list; D-496).
		if err := m.RecordForgetting(d.id, req.Peer, change.Forgets, memberProof{Nonce: change.Nonce, Act: &signed}); err != nil {
			return fmt.Sprintf("Forgot %s here, but your other machines were not told: %v", who, err), nil
		}
		return fmt.Sprintf("Forgot %s on every machine of yours. To work with them again, you invite them by link, as you would someone new.", who), nil
	case actAck:
		room, ok := m.RoomByID(req.RoomID)
		if !ok {
			return "", errors.New("That room is not on this machine any more.")
		}
		if _, err := approved(); err != nil {
			return "", fmt.Errorf("%s was not acknowledged in %s: %v", who, room.RoomName, err)
		}
		return fmt.Sprintf("%s receives your turns in %s now, with those held back since they joined.", who, room.RoomName), nil
	}
	return "", errors.New("that is not an act the passkey carries out")
}

// handleActTake gives a command the approval of an act the message check refused, once the
// passkey approved it, and spends it, so that one approval completes the act once.
func (d *Daemon) handleActTake(w http.ResponseWriter, r *http.Request) {
	var req actRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	req.clean()
	d.acts.mu.Lock()
	defer d.acts.mu.Unlock()
	d.acts.prune(time.Now())
	for _, a := range d.acts.acts {
		if !a.Approved.IsZero() && a.Req.key() == req.key() && !a.Req.needsPasskey() {
			d.acts.drop(a.ID)
			d.acts.taken = append(d.acts.taken, takenAct{key: a.Req.key(), at: time.Now()})
			writeJSON(w, map[string]bool{"approved": true})
			return
		}
	}
	writeJSON(w, map[string]bool{"approved": false})
}

// cardFor is how the page shows a: as a provocative question with the safe answer the larger
// when the user's message did not ask for it, and as a calm one when it did, so that the alarm
// stays rare enough to mean something.
func (d *Daemon) cardFor(a *pendingAct) actCard {
	req := a.Req
	c := actCard{ID: a.ID, Act: req.Act, Asked: req.Asked, Approved: !a.Approved.IsZero()}
	room := ""
	if r, ok := d.members.RoomByID(req.RoomID); ok {
		room = r.RoomName
	}
	who := ""
	if req.Peer != "" {
		who = d.knownOnPage(req.RoomID, req.Peer)
	}
	act := req.Act
	if act == actInvite && req.Peer == "" {
		who, act = pageQuoted(req.Operand), actInviteByLink
	}
	if act == actRename && req.FromPage {
		act = actNameColleague
	}
	q := actQuestion(act, who, room, req.Operand, req.Operand2, req.Asked)
	c.Heading, c.Stakes = q.heading, q.stakes
	// Where the colleague's machine runs is said in one line before the tap admits them (D-506, a
	// colleague is shown where a newcomer's machine runs before admitting them).
	if act == actInvite && req.Peer != "" {
		c.Host = d.members.colleagueHostLine(req.Peer, time.Now())
	}
	if line := d.cutOffLine(req, room); line != "" {
		c.Stakes = append(c.Stakes, line)
	}
	// A click on this computer's page goes straight to the signing page and is shown as no card.
	if req.Asked {
		// The user's message asked in their own words, and the assistant ran the command: the card says
		// the user did not type it, and what of their message it matches.
		c.Safe, c.Go = "Not now", q.calmGo
		c.Stakes = append([]string{askedInWords(actNamed(act, who, room, req.Operand))}, c.Stakes...)
	} else {
		c.Safe, c.Go = "No", "Of course I did"
		c.Unasked = "You never typed this, and no message of yours asked for it. Your assistant asked for it on its own."
		// What the room's signed turns show, and nothing about what steered the model: which colleagues'
		// turns that reached this session name what the act names, each as the user knows them.
		if len(req.NamedBy) > 0 {
			var by []string
			for _, u := range req.NamedBy {
				by = append(by, d.knownOnPage(req.RoomID, u))
			}
			named := actNamed(act, who, room, req.Operand)
			line := "A turn from " + andWords(by) + " that reached this session names " + named + "."
			if len(by) > 1 {
				line = "Turns from " + andWords(by) + " that reached this session name " + named + "."
			}
			c.Stakes = append([]string{line}, c.Stakes...)
		}
	}
	if c.Approved {
		c.Stakes = append(c.Stakes, "You approved this. It happens when your assistant runs the command again.")
	}
	return c
}

// cutOffLine is what removing a colleague from a room would also cost the user, the colleagues they
// reach there only through the one removed, which the card and the signing page both say, or "" for any
// other act and for a removal that costs nothing more.
func (d *Daemon) cutOffLine(req actRequest, room string) string {
	if req.Act != actRevoke || req.Peer == "" {
		return ""
	}
	cut := d.reachedOnlyThroughIn(req.RoomID, req.Peer)
	if len(cut) == 0 {
		return ""
	}
	return "You reach " + andWords(cut) + " in " + room + " only through " + d.knownOnPage(req.RoomID, req.Peer) + ", so you would be cut off from them too."
}

// actNamed is what an act names as a card shows it: the colleague, the room to join, the room to leave
// or the new name, or the empty string for an act that names nothing.
func actNamed(act, who, room, operand string) string {
	switch act {
	case actJoin, actName, actCancelInvite:
		return pageQuoted(operand)
	case actLeave:
		return room
	case actCreate, actResume:
		return ""
	}
	return who
}

// askedInWords is the line a card for an act the user asked for in their own words opens with: that
// they did not type the command, and what of their message it matches.
func askedInWords(named string) string {
	if named == "" {
		return "You did not type this command. Your assistant ran it after a message of yours that asks for it in words."
	}
	return "You did not type this command. Your assistant ran it after a message of yours that names " + named + "."
}

// andWords joins names with commas and a last "and".
func andWords(l []string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// actWords is what a card says of one act.
type actWords struct {
	heading string
	stakes  []string
	calmGo  string
}

// actQuestion is the card's words for an act, naming only what this machine knows to be true.
func actQuestion(act, who, room, operand, operand2 string, asked bool) actWords {
	pick := func(alarm, calm string) string {
		if asked {
			return calm
		}
		return alarm
	}
	switch act {
	case actInvite:
		return actWords{pick("Did you really invite "+who+"?", "Add "+who+" to "+room+"?"),
			[]string{who + " would read everything already in " + room + ", and everything said there from now on."}, "Add"}
	case actRevoke:
		return actWords{pick("Did you really remove "+who+"?", "Remove "+who+" from "+room+"?"),
			[]string{who + " would stop receiving " + room + ". What they already hold stays theirs."}, "Remove"}
	case actForget:
		return actWords{pick("Did you really forget "+who+"?", "Forget "+who+"?"),
			[]string{"Every machine of yours would forget " + who + ", and you would have to verify them again by link to work with them."}, "Forget"}
	case actCreate:
		return actWords{pick("Did you really make a new room?", "Make a new room?"),
			[]string{"This session's turns would start going to a new room."}, "Make it"}
	case actJoin:
		return actWords{pick("Did you really join "+pageQuoted(operand)+"?", "Join "+pageQuoted(operand)+"?"),
			[]string{"This session's turns would start going to " + pageQuoted(operand) + ", and it could never join another room."}, "Join"}
	case actResume:
		return actWords{pick("Did you really resume sharing?", "Resume sharing in "+room+"?"),
			[]string{"This session's turns would start going to " + room + " again."}, "Resume"}
	case actCancelInvite:
		return actWords{pick("Did you really cancel the invitation for "+pageQuoted(operand)+"?", "Cancel the invitation for "+pageQuoted(operand)+"?"),
			[]string{"The link you sent " + pageQuoted(operand) + " would add nobody, and a reply to it would be refused."}, "Cancel it"}
	case actLeave:
		return actWords{pick("Did you really leave "+room+"?", "Leave "+room+"?"),
			[]string{"This session would stop sending to and receiving from " + room + "."}, "Leave"}
	case actRename:
		return actWords{pick("Did you really rename "+who+"?", "Rename "+who+" to "+pageQuoted(operand2)+"?"),
			[]string{"You would see " + who + " as " + pageQuoted(operand2) + " from now on."}, "Rename"}
	case actName:
		return actWords{pick("Did you really change your name?", "Show yourself as "+pageQuoted(operand)+"?"),
			[]string{"Colleagues would see you as " + pageQuoted(operand) + " on your turns from now on."}, "Change it"}
	case actNameColleague:
		return actWords{pick("Did you really name "+who+"?", "Call "+who+" "+pageQuoted(operand2)+"?"),
			[]string{"Every machine of yours would show " + who + " as " + pageQuoted(operand2) + " from now on, and a request to let them in or remove them would name them so."}, "Name them"}
	case actAck:
		return actWords{pick("Did you really acknowledge "+who+"?", "Share your turns in "+room+" with "+who+"?"),
			[]string{who + " would receive your turns in " + room + ", those held back since they joined and everything from now on."}, "Acknowledge"}
	case actInviteByLink:
		return actWords{pick("Did you really invite "+who+"?", "Make a link to invite "+who+"?"),
			[]string{"You would get a link to send them. Once they reply and you confirm the reply with your passkey, they read everything in " + room + "."}, "Make it"}
	}
	return actWords{heading: "Did you really ask for this?", calmGo: "Go ahead"}
}

// --- what a command does with an act that needs the user ---

// askUser puts an act before the user on their page, and says so in what the command prints. An
// act the user's message asked for opens the page; one it did not waits there, since a model
// steered into asking should not be able to put a window in front of the user.
func askUser(req actRequest) (actAskResponse, error) {
	var res actAskResponse
	if err := postLocalWithin("/act/ask", req, &res, 5*time.Second); err != nil || res.ID == "" {
		return res, fmt.Errorf("the daemon did not answer, so nothing waits for you either: %v", err)
	}
	return res, nil
}

// takeApproval reports whether the passkey approved this act on the user's page since the message
// check refused it, and spends that approval.
func takeApproval(req actRequest) bool {
	var res struct {
		Approved bool `json:"approved"`
	}
	return postLocalWithin("/act/take", req, &res, 5*time.Second) == nil && res.Approved
}
