package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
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
	// peer-room/act-approval/v19. A later format takes a new number, and this one is never edited.
	actApprovalScheme = 19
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
var passkeyActs = map[string]bool{actInvite: true, actRevoke: true, actForget: true}

// actInviteByLink is how a card names an invitation of a name no colleague has, which makes a link.
const actInviteByLink = "invite-by-link"

// ActApproval is the record the user's passkey signs to approve one act: what the act is, the
// user, the room it changes or the empty string, what it names (a colleague's key, a room's name,
// a new name or a link) and a challenge from this machine, so that each approval acts once.
// RoomName, SubjectName and Unasked are what the page shows beside the record and are not signed.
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
	Unasked     bool       `json:"unasked,omitempty"`
}

func (r ActApproval) signingBytes() ([]byte, error) {
	if r.Scheme != actApprovalScheme {
		return nil, unknownScheme("act approval", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/act-approval/v19")
	b.num(actApprovalScheme)
	b.str(r.Act)
	b.str(r.User)
	b.str(r.Room)
	b.str(r.Subject)
	b.str(r.Challenge)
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
	// Asked is whether the user's own message asked for the act. It changes only how the card
	// reads: an act that needs the passkey needs it either way.
	Asked bool `json:"asked,omitempty"`
	// FromPage is a resume a click on the computer's own page asked for, which the daemon carries
	// out once the passkey approves it. Only the daemon sets it.
	FromPage bool `json:"-"`
	// SessionShown is how the card names the session a page's resume is for: this machine and the
	// start of the last prompt the session shared, which the daemon reads from the room.
	SessionShown string `json:"-"`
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
}

// actCard is how the page shows an act: the question, the facts that make the stakes plain, and
// the two answers, the safe one first and larger.
type actCard struct {
	ID      string   `json:"id"`
	Act     string   `json:"act"`
	Asked   bool     `json:"asked"`
	Heading string   `json:"heading"`
	Stakes  []string `json:"stakes"`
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
	mu   sync.Mutex
	acts []*pendingAct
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
	mux.HandleFunc("/act/typed", guardLocal(d.handleTyped))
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
	// A card names only what this machine knows: a colleague the user knows, a room on this machine,
	// and a room to join that is offered, on the user's list or recorded here.
	if req.Peer != "" && !d.members.Knows(req.Peer) {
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
	writeJSON(w, map[string]string{"id": d.putAct(req)})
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
	log.Printf("act: %s waits for the user on their page (asked in their message: %v)", req.Act, req.Asked)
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
// carried out once the passkey signs: inviting a colleague the user knows, revoking and forgetting.
// An invitation of a name no colleague has makes a link, which admits nobody until the user
// confirms the colleague's reply with their passkey, so it waits on the message check instead.
func (r actRequest) needsPasskey() bool {
	return (passkeyActs[r.Act] && !(r.Act == actInvite && r.Peer == "")) || r.FromPage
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
	d.acts.mu.Lock()
	d.acts.prune(time.Now())
	a := d.acts.byID(req.ID)
	if a == nil || !a.Approved.IsZero() {
		d.acts.mu.Unlock()
		writeJSON(w, passkeyPage{Error: "Nothing is waiting for that any more. Ask your assistant again if you still want it."})
		return
	}
	a.Challenge = randomActValue()
	rec := d.approvalRecord(a)
	actID := a.ID
	d.acts.mu.Unlock()
	act := &passkeyAct{created: time.Now(), queue: []any{rec}, finish: func(signed []any) (any, error) {
		return d.finishAct(actID, signed[0].(ActApproval))
	}}
	page, err := d.awaitPasskey(act, id.Passkey)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	// The room's page knows no signing page, so it is given the address to send the user to, which
	// brings them back to the identity page with the passkey's answer.
	if raw, err := json.Marshal(page.Record); err == nil {
		v := url.Values{"mode": {"sign"}, "record": {base64.RawURLEncoding.EncodeToString(raw)}, "return": {"http://" + addr() + "/identity"}}
		if page.Credential != "" {
			v.Set("id", page.Credential)
		}
		page.SignURL = "https://sign." + d.domain() + "/sign/#" + v.Encode()
	}
	writeJSON(w, page)
}

// approvalRecord is the record the passkey signs to approve a, with the names the page shows.
func (d *Daemon) approvalRecord(a *pendingAct) ActApproval {
	rec := ActApproval{Scheme: actApprovalScheme, Act: a.Req.Act, User: d.id.User, Room: a.Req.RoomID,
		Challenge: a.Challenge, Unasked: !a.Req.Asked}
	if room, ok := d.members.RoomByID(a.Req.RoomID); ok {
		rec.RoomName = room.RoomName
	}
	switch {
	case a.Req.FromPage:
		rec.Subject, rec.SubjectName = d.sessionHandle(a.Req.Session), a.Req.SessionShown
	case a.Req.Peer != "":
		rec.Subject, rec.SubjectName = a.Req.Peer, d.knownAs(a.Req.Peer)
		if a.Req.Operand2 != "" {
			rec.Subject += " " + a.Req.Operand2
			rec.SubjectName += " → " + a.Req.Operand2
		}
	default:
		rec.Subject, rec.SubjectName = a.Req.Operand, a.Req.Operand
	}
	return rec
}

// knownAs is how a card names a colleague: by the name the user gave them with the name derived from
// their key beside it, or by the derived name alone, and never by a name they claim. The derived name
// tells the user which key the name they gave belongs to.
func (d *Daemon) knownAs(peer string) string {
	if l := d.members.Label(peer); l != "" {
		return l + " (" + PeerName(peer) + ")"
	}
	return PeerName(peer)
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
	if want.Hash() != signed.Hash() {
		d.acts.mu.Unlock()
		return nil, errors.New("The approval names something other than what is waiting.")
	}
	req := a.Req
	a.Challenge = ""
	if !req.needsPasskey() {
		a.Approved = time.Now()
		d.acts.mu.Unlock()
		d.notify()
		return actResult{Status: "act", Done: "Approved. Tell your assistant to go ahead, and it does this once, now."}, nil
	}
	d.acts.drop(id)
	d.acts.mu.Unlock()
	done, err := d.carryOut(req)
	d.notify()
	if err != nil {
		return nil, err
	}
	return actResult{Status: "act", Done: done}, nil
}

// actResult is what the page shows once the passkey approved an act.
type actResult struct {
	Status string `json:"status"`
	Done   string `json:"done"`
}

// carryOut does an act that needs the passkey, once the passkey approved it, and says what was
// done, in words for the user's page.
func (d *Daemon) carryOut(req actRequest) (string, error) {
	m := d.members
	who := d.knownAs(req.Peer)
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
		if m.EventListed(room.RoomID) {
			err = d.InviteUser(room.RoomID, req.Peer)
		} else {
			err = m.Invite(room.RoomID, req.Peer)
		}
		if err != nil {
			return "", fmt.Errorf("%s was not added to %s: %v", who, room.RoomName, err)
		}
		out := fmt.Sprintf("%s may now enter %s.", who, room.RoomName)
		if !m.IsVerified(req.Peer) {
			return out + " They are not verified yet, so nothing passes between you until an invitation link and its reply verify them.", nil
		}
		if err := d.deliverOffer(req.Peer, room); err != nil {
			log.Printf("act: the offer of %s to %s waits until their machine can be reached: %v", room.RoomName, PeerName(req.Peer), err)
			return out + " Their machine could not be reached just now, so they were not told; ask your assistant to invite them again once they are online, which only tells them.", nil
		}
		return out + " Told them: they accept it by joining " + room.RoomName + ".", nil
	case actRevoke:
		room, ok := m.RoomByID(req.RoomID)
		if !ok {
			return "", errors.New("That room is not on this machine any more.")
		}
		var err error
		if m.EventListed(room.RoomID) {
			err = d.RevokeUser(room.RoomID, req.Peer)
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
	case actForget:
		if !m.Knows(req.Peer) {
			return "", errors.New("You do not know that colleague any more.")
		}
		if err := m.Forget(req.Peer); err != nil {
			return "", fmt.Errorf("%s was not forgotten: %v", who, err)
		}
		// Forgetting on one machine forgets on every machine of the user (D-228; D-073, forgetting
		// a peer changes no room's guest list).
		if err := m.RecordColleague(d.id, req.Peer); err != nil {
			return fmt.Sprintf("Forgot %s here, but your other machines were not told: %v", who, err), nil
		}
		return fmt.Sprintf("Forgot %s. A later meeting will be a first meeting.", who), nil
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
		who = d.knownAs(req.Peer)
	}
	act := req.Act
	if act == actInvite && req.Peer == "" {
		who, act = quotedName(req.Operand), actInviteByLink
	}
	q := actQuestion(act, who, room, req.Operand, req.Operand2, req.Asked)
	c.Heading, c.Stakes = q.heading, q.stakes
	if req.FromPage {
		// A click on this computer's page, which any program on it can also make.
		c.Stakes = append([]string{"This is for " + req.SessionShown + "."}, c.Stakes...)
		c.Unasked = "This was asked from your room's page on this computer, or by a program running on it."
		c.Safe, c.Go = "Not now", q.calmGo
	} else if req.Asked {
		c.Safe, c.Go = "Not now", q.calmGo
	} else {
		c.Safe, c.Go = "No", "Of course I did"
		c.Unasked = "You never typed this. Your assistant asked for it while answering a message of yours that did not ask for it."
	}
	if c.Approved {
		c.Stakes = append(c.Stakes, "You approved this. It happens when your assistant runs the command again.")
	}
	return c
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
		return actWords{pick("Did you really join "+quotedName(operand)+"?", "Join "+quotedName(operand)+"?"),
			[]string{"This session's turns would start going to " + quotedName(operand) + ", and it could never join another room."}, "Join"}
	case actResume:
		return actWords{pick("Did you really resume sharing?", "Resume sharing in "+room+"?"),
			[]string{"This session's turns would start going to " + room + " again."}, "Resume"}
	case actLeave:
		return actWords{pick("Did you really leave "+room+"?", "Leave "+room+"?"),
			[]string{"This session would stop sending to and receiving from " + room + "."}, "Leave"}
	case actRename:
		return actWords{pick("Did you really rename "+who+"?", "Rename "+who+" to "+quotedName(operand2)+"?"),
			[]string{"You would see " + who + " as " + quotedName(operand2) + " from now on."}, "Rename"}
	case actName:
		return actWords{pick("Did you really change your name?", "Show yourself as "+quotedName(operand)+"?"),
			[]string{"Colleagues would see you as " + quotedName(operand) + " on your turns from now on."}, "Change it"}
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
func askUser(req actRequest) (string, error) {
	var res struct {
		ID string `json:"id"`
	}
	if err := postLocalWithin("/act/ask", req, &res, 5*time.Second); err != nil || res.ID == "" {
		return "", fmt.Errorf("the daemon did not answer, so nothing waits for you either: %v", err)
	}
	return res.ID, nil
}

// takeApproval reports whether the passkey approved this act on the user's page since the message
// check refused it, and spends that approval.
func takeApproval(req actRequest) bool {
	var res struct {
		Approved bool `json:"approved"`
	}
	return postLocalWithin("/act/take", req, &res, 5*time.Second) == nil && res.Approved
}
