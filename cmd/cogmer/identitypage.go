package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// --- the identity page: where a user identity is made and given machines ---
//
// The user identity is made in a page the daemon serves, the first time the user does
// something that needs it (D-230, a user identity is made in the daemon's page the
// first time the user needs one). The page is where the user sends their passkey to sign:
// a command's arguments and output pass through the model, and the page does not.
//
// Every route below is guarded
// (D-087, the local API requires a header that a web page cannot send), since each
// either writes the identity or reads what only the user's own page should.

//go:embed identity.html
var identityPageRaw string

var identityPageSrc = strings.Replace(identityPageRaw, string(actCardMarker), string(actCardSrc), 1)

// selfFlows holds the identity page's work in progress.
type selfFlows struct {
	mu sync.Mutex
	// passkey is each act waiting for the passkey to sign its next record, by that
	// record's hash; passkeyCreate is an identity waiting for its passkey to be made,
	// and passkeyUser the user that passkey is, once it is made.
	passkey       map[string]*passkeyAct
	passkeyCreate *pendingPasskeyCreate
	passkeyUser   string
	// passkeyAlone is a machine whose custody record the passkey signed and that none of the user's
	// machines added, waiting for the user to go on without them (D-398, a machine is added with the
	// user's passkey alone).
	passkeyAlone *pendingAlone
	// keptShown is the command kept for the identity, as it stood when the page sent the user to make
	// the passkey, which the identity page named as what the tap also does; the tap authorizes that
	// command alone (D-478; D-479).
	keptShown *pendingCommand
	// custody is the custody record a hosted page's "custody" line was given to sign, which the
	// line that carries the passkey's assertion signs (serveCustody).
	custody *MachineCustody
	// retires is the retirement of a restored machine's old key that the same line was given beside
	// custody, which the same assertion signs (serveCustody).
	retires *Removal
	// acked is, for each of the user's other machines, the hashes of the records it
	// has acknowledged, so a record is sent to each until it has (D-222, a machine
	// sends its list to every machine it knows until each has acknowledged). It is in
	// memory, so a restarted daemon sends everything once more.
	acked map[string]map[string]bool
}

func (d *Daemon) advertised() string {
	if d.advertise != "" {
		return d.advertise
	}
	return AdvertisedEndpoint()
}

func (d *Daemon) homeDirectory() string {
	if d.home != "" {
		return d.home
	}
	return homeDir()
}

func (d *Daemon) selfLocalRoutes(mux *http.ServeMux) {
	// The page itself is a GET a person navigated to, and holds nothing until its
	// script asks the guarded routes below.
	mux.HandleFunc("/identity", d.handleIdentityPage)
	mux.HandleFunc("/identity/state", guardLocal(d.handleIdentityState))
	// The daemon opens its own identity page for a command that could not, such as one Codex runs in
	// its sandbox, since the daemon runs outside it (D-082, the daemon opens the view itself).
	mux.HandleFunc("/identity/open", guardLocal(d.handleIdentityOpen))
	// A command typed before the identity exists, which the daemon runs once it is made (D-394).
	mux.HandleFunc("/identity/pending", guardLocal(d.handlePendingCommand))
	mux.HandleFunc("/machines/rename", guardLocal(d.handleMachineRename))
	mux.HandleFunc("/machines/default", guardLocal(d.handleDesignateDefault))
	// Removing a machine (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
	mux.HandleFunc("/machines/remove", guardLocal(d.handleRemove))
	mux.HandleFunc("/machines/remove/propose", guardLocal(d.handleRemovePropose))
	mux.HandleFunc("/machines/end-session", guardLocal(d.handleEndSession))
	mux.HandleFunc("/identity/passkey/create", guardLocal(d.handlePasskeyCreate))
	mux.HandleFunc("/identity/custody", guardLocal(d.handleCustodySign))
	mux.HandleFunc("/identity/passkey/created", guardLocal(d.handlePasskeyCreated))
	mux.HandleFunc("/identity/passkey/joined", guardLocal(d.handlePasskeyJoined))
	mux.HandleFunc("/identity/passkey/signed", guardLocal(d.handlePasskeySigned))
	mux.HandleFunc("/identity/passkey/alone", guardLocal(d.handlePasskeyAlone))
}

func (d *Daemon) selfPeerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/self/join", d.handleSelfJoin)
	mux.HandleFunc("/self/custody", d.handleSelfCustody)
	mux.HandleFunc("/self/lists", d.handleSelfLists)
	mux.HandleFunc("/self/fetch", d.handleSelfFetch)
	mux.HandleFunc("/self/retire", d.handleSelfRetire)
	mux.HandleFunc("/self/erase", d.handleEraseHandOff)
}

func (d *Daemon) handleIdentityPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", identityPagePolicy)
	_, _ = w.Write([]byte(identityPageSrc))
}

// identityPagePolicy lets the identity page load a font only from this daemon, which serves the
// brand's typefaces at /font/ (D-430, pages load the brand's typefaces from their own origin),
// and lets no page show it in a frame.
const identityPagePolicy = "font-src 'self'; " + framedByNone

// --- what the page shows ---

type machineView struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
	Self    bool   `json:"self,omitempty"`
	// Default is true for the user's default machine (D-443, the user's first machine is their
	// default machine until the user designates another).
	Default bool `json:"default,omitempty"`
	// Hosted is true for a machine whose custody record says it is hosted, which serves the user's
	// rooms while every computer of theirs is off, and false for a computer, which serves them only
	// while it is awake (D-443).
	Hosted bool `json:"hosted,omitempty"`
	// Reach is "reachable", "not reachable", "not tried" or "checking", as this
	// machine last found it.
	Reach  string `json:"reach,omitempty"`
	Trying string `json:"trying,omitempty"`
	// Renaming is the new name of a rename from this machine's page that the machine renamed has
	// not confirmed yet, sent again until its answer or the user's records show it (D-447, a
	// machine renamed from another machine's page signs its new custody record at that machine's
	// signed request).
	Renaming string `json:"renaming,omitempty"`
}

type identityState struct {
	// Codex says the session this daemon heard from last runs in Codex, so that the page names
	// commands in Codex's form first.
	Codex       bool   `json:"codex,omitempty"`
	HasUser     bool   `json:"hasUser"`
	User        string `json:"user,omitempty"`
	UserName    string `json:"userName,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	Hostname    string `json:"hostname"`
	Machine     string `json:"machine"`
	// Domain is the domain whose signing page the page sends the user to, which is the
	// user's once a passkey user exists (D-368, a user's identifier names the domain their
	// passkey belongs to).
	Domain string `json:"domain"`
	// Kind is the kind of computer this machine is, as the page names it to the user, such as
	// "Mac", and empty in a cloud session, on a hosted machine and on a system it does not name.
	Kind string `json:"kind,omitempty"`
	// WakeHost and RelayHost are the hosts this machine asks to start a colleague's hosted
	// machine, which the page names among those that see this machine's network address: the
	// wake host of an operator at this machine's domain, and the relay that passes the request on
	// for an operator at another (D-408, a daemon reaches a machine on another domain through its
	// own domain's relay, which forwards to that domain's relay).
	WakeHost  string `json:"wakeHost"`
	RelayHost string `json:"relayHost"`
	// Install is the line that installs cogmer on another computer from the distribution the user's
	// domain publishes, and empty when this machine knows none (D-437, the machines page gives the
	// line that installs the plugin from its own distribution repository).
	Install string `json:"install,omitempty"`
	// OfferHosted is true when the page offers a hosted machine, at AccountPage, the account service
	// of the user's domain: for a passkey user none of whose machines is hosted, on a machine that is
	// not a cloud session, of a domain whose hosting service says it offers hosting (D-287, a user with
	// a computer of their own can also have a machine hosted).
	OfferHosted bool `json:"offerHosted,omitempty"`
	// HostedWaitlist says the domain's waitlist is on, so that the button puts the user on it.
	HostedWaitlist bool   `json:"hostedWaitlist,omitempty"`
	AccountPage    string `json:"accountPage,omitempty"`
	// Passkey is true for a user whose master key is a passkey (D-309, a user's master
	// key is a passkey for their domain's site), whose page signs on the signing page.
	Passkey bool `json:"passkey,omitempty"`
	// Cloud is true in a cloud session, whose page lists the user's machines and removes them, and
	// adds, renames, certifies and makes the default none of them (D-230, a cloud task or a cloud
	// session is never a machine of the user's own; D-220, a removal is a notice, and each room's
	// cutoff is an event the user's machines post).
	Cloud    bool          `json:"cloud,omitempty"`
	Machines []machineView `json:"machines,omitempty"`
	// Sessions is every cloud session that speaks for the user, which the page lists with a button
	// that ends it, and empty in a cloud session (D-502, a user sees every cloud session that speaks
	// for them and ends any of them with their passkey).
	Sessions []cloudSessionView `json:"sessions,omitempty"`
	// NeedsCustody is true for a passkey user's machine whose chain carries no custody
	// record, which colleagues refuse until the passkey signs one, as after it was given a new key
	// (D-419, a machine given a new key after a restore waits for its user's passkey to sign where it
	// runs).
	NeedsCustody bool `json:"needsCustody,omitempty"`
	// Restored is true for a machine `cogmer rekey` gave a new key after a restore, while it needs
	// the custody record, so that the page says why it asks (D-367, a machine restored from a copy
	// taken while it ran is given a new key).
	Restored bool `json:"restored,omitempty"`
	// Statement is where the operator of the user's own domain departs from cogmer's
	// commitments, which the user's colleagues are shown too (D-380). It is empty for an
	// operator that departs from none.
	Statement string `json:"statement,omitempty"`
	// Pending is the command typed before the identity existed, which runs once it is made
	// (D-394), and what it printed once it has run.
	Pending *pendingCommandView `json:"pending,omitempty"`
	// Next is where the user stands in the steps the page shows once the identity is made, and
	// the one name the step shows (D-429).
	Next *nextStepView `json:"next,omitempty"`
}

// nextStepView is the step the identity page shows open once the identity is made, from this
// machine's rooms, its invitations by link and its rooms' guests and machines: "room" before any
// room, "invite" with a room and nobody invited, "reply" while an invitation by link awaits its
// reply, "joining" once a colleague is on a room's guest list, and "together" once a machine of a
// colleague has joined a room (D-429, with no command waiting, the identity page shows the next
// step of making a room, inviting a colleague and letting them in). Before any room, a room a
// colleague has offered the user is "offered" instead of "room", and an invitation the user accepted by
// link here, whose room the colleague has not offered yet, is "accepted" (D-464, accepting an
// invitation by link is a pending join). Name is whom the invitation is
// for, or the colleague, as the user sees them, and Room is the offered room's name, which the
// command to join it needs, at "joining" the name of the room the colleague was let in to, which the
// command a session of theirs joins with names, or at "invite" the name of the room the page invites to. It says nothing
// else about the rooms, so that the page is given only what it shows and what it acts on.
type nextStepView struct {
	Step string `json:"step"`
	Name string `json:"name,omitempty"`
	Room string `json:"room,omitempty"`
	// RoomID is, at "invite", the identifier of the room the page makes an invitation link to, which
	// it sends with the name the user calls the colleague, as the room's page does.
	RoomID string `json:"roomId,omitempty"`
	// Invited is whether, at "together", the colleague named invited this machine's user to the
	// room, so that the page lists the steps the user took rather than the colleague's.
	Invited bool `json:"invited,omitempty"`
	// Kept is whether, at "offered", this machine keeps the offered room as the user's default with no
	// session here, so that its page shows the room, and, at "joining", whether a machine of the
	// colleague's has joined the room with no session of theirs in it yet (D-464, accepting an
	// invitation by link is a pending join).
	Kept bool `json:"kept,omitempty"`
	// Runs is, at "joining", where the colleague's machine runs when this machine knows it, "hosted"
	// or "computer", so that the page names the one way they bring Claude in, and "" when it does not
	// (D-465, a reply link says when the replier's machine is hosted, and the inviting user is told
	// before admitting them).
	Runs string `json:"runs,omitempty"`
	// Session is, at "offered" and "accepted", where the session here that sent the join command with
	// the invitation stands, and SessionRoom the room it has been in when that is another, as an
	// accepted invitation's page says (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in).
	Session     string `json:"session,omitempty"`
	SessionRoom string `json:"sessionRoom,omitempty"`
}

// colleagueRuns is where colleague u's machine runs as far as this machine knows: "hosted" when a
// certificate of an operator for a machine of theirs counts here or their reply's line showed it
// hosted, "computer" when their reply's line showed it self-hosted, and "" when no reply of theirs
// whose line was known is on record (D-506, a colleague is shown where a newcomer's machine runs before
// admitting them).
func (d *Daemon) colleagueRuns(u string, now time.Time) string {
	if len(d.members.HostedBy(u, now)) > 0 {
		return "hosted"
	}
	claim, known := d.hostClaim(u)
	switch {
	case !known:
		return ""
	case claim != "":
		return "hosted"
	}
	return "computer"
}

// distributionVar names the repository the plugin is published from, which the plugin sets from
// its distribution.txt (D-393, a release is published as the one commit of a distribution
// repository), so that a staging plugin's page names the staging repository.
const distributionVar = "COGMER_DISTRIBUTION"

// distributionRepo is a GitHub repository written as owner/name.
var distributionRepo = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)

// installLine is the line that runs the install script published at the root of repo (D-427, the
// install script is published at the root of the distribution repository with each release), or
// "" when repo is not a repository's name.
func installLine(repo string) string {
	if !distributionRepo.MatchString(repo) {
		return ""
	}
	return "curl -fsSL https://raw.githubusercontent.com/" + repo + "/main/install.sh | sh"
}

// domainDistribution is the distribution the user's domain publishes, as this daemon last read its
// release document (D-468, each domain publishes the distribution its users install from beside the
// newest release's version), and otherwise the repository this machine's plugin is published from,
// when the plugin named one. A hosted machine has no plugin, so it names a distribution only once it
// has read its domain's document.
func (d *Daemon) domainDistribution() distribution {
	if dist := d.newest.distribution(); dist.Marketplace != "" {
		return dist
	}
	repo := os.Getenv(distributionVar)
	if installLine(repo) == "" {
		return distribution{}
	}
	return distribution{Marketplace: repo, Installer: "https://raw.githubusercontent.com/" + repo + "/main/install.sh"}
}

// install is the line that installs cogmer on another computer of the user's from dist, or "" when
// dist names none.
func (dist distribution) install() string {
	if dist.Installer == "" {
		return ""
	}
	return "curl -fsSL " + dist.Installer + " | sh"
}

// machineKind names the kind of computer a machine on the system goos is, for the identity page's
// heading, and "" for a machine that is not on a computer its user sits at, a cloud session's or
// a hosted one, and for a system it does not name, which the page calls "this computer".
func machineKind(goos string, elsewhere bool) string {
	if elsewhere {
		return ""
	}
	switch goos {
	case "darwin":
		return "Mac"
	case "windows":
		return "Windows PC"
	case "linux":
		return "Linux machine"
	}
	return ""
}

func hostname() string {
	h, _ := os.Hostname()
	return sanitizeName(h)
}

// codexLast reports whether the session this daemon heard a prompt from last runs in Codex.
func (d *Daemon) codexLast() bool {
	h, _ := d.lastHost.Load().(string)
	return h == "codex"
}

func (d *Daemon) handleIdentityState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.identityState())
}

func (d *Daemon) identityState() identityState {
	id := d.id
	st := identityState{Hostname: hostname(), Machine: id.PeerID, Domain: d.domain(), Cloud: d.isTask(), Codex: d.codexLast()}
	st.Kind = machineKind(runtime.GOOS, st.Cloud || hostingStamp(d.homeDirectory()) != "")
	st.WakeHost, st.RelayHost = wakeHostOf(d.domain()), relayHostOf(relayBaseURL(d.domain()))
	st.Install = d.domainDistribution().install()
	if !st.Cloud {
		st.Pending = d.pendingView()
	}
	if !id.HasUser() {
		return st
	}
	st.HasUser, st.User, st.UserName, st.DisplayName = true, id.User, PeerName(id.User), id.UserDisplayName
	st.Passkey = IsP256ID(id.User)
	if !st.Cloud {
		next := d.identitySteps(time.Now())
		st.Next = &next
	}
	if d.offersHosted(st) {
		st.OfferHosted, st.AccountPage, st.HostedWaitlist = true, accountPage(d.domain()), d.hostingWaitlist.Load()
	}
	st.Machines = d.machineViews()
	st.Sessions = d.cloudSessionViews()
	st.NeedsCustody = st.Passkey && !st.Cloud && awaitsCustody(id)
	st.Restored = st.NeedsCustody && d.restoredAwaiting()
	if id.Chain != nil && id.Chain.Domain != nil {
		st.Statement = id.Chain.Domain.Statement
	}
	return st
}

// identitySteps is where this machine's user stands in making a room, inviting a colleague and letting
// them in. A colleague counts once their user is on the guest list of one of this machine's rooms,
// whether a link or pairing put them there, and has joined once a machine of theirs has, which this
// machine records when that machine's request for the room passes admission (D-103, an address belongs to a machine and is stored in one place).
func (d *Daemon) identitySteps(now time.Time) nextStepView {
	// A room the default keeps with no session here is no step the user took on this machine
	// (D-443, the user's first machine is their default machine until the user designates another).
	rooms, err := d.members.SessionRooms()
	if err != nil || len(rooms) == 0 {
		// A user a colleague has invited and admitted joins that colleague's room rather than making
		// one of their own, so a room offered to them is the step until a session here joins a room.
		if offers := d.members.Offers(); err == nil && len(offers) > 0 {
			sort.Slice(offers, func(i, j int) bool { return offers[i].RoomName < offers[j].RoomName })
			o := offers[0]
			r, held := d.members.RoomByID(o.RoomID)
			v := nextStepView{Step: "offered", Name: d.members.ShownAs(o.Host), Room: o.RoomName, Kept: held && r.kept()}
			v.Session, v.SessionRoom = d.waitingSessionState(o.RoomID, o.Host, now)
			return v
		}
		// A user who accepted a colleague's invitation by link here waits for the colleague to let them
		// in (D-464, accepting an invitation by link is a pending join).
		if _, confirmed := d.linksWaiting(now); err == nil && len(confirmed) > 0 {
			sort.Slice(confirmed, func(i, j int) bool { return confirmed[i].RoomName < confirmed[j].RoomName })
			v := nextStepView{Step: "accepted", Name: confirmed[0].From, Room: confirmed[0].RoomName}
			v.Session, v.SessionRoom = d.waitingSessionState(confirmed[0].Room, "", now)
			return v
		}
		return nextStepView{Step: "room"}
	}
	own := map[string]bool{d.id.User: true, d.id.PeerID: true}
	var admitted, kept, admittedRoom, keptRoom string
	for _, r := range rooms {
		for _, u := range d.members.RoomMachineUsers(r.RoomID) {
			if own[u] {
				continue
			}
			// A colleague's default machine joins a room whose invitation the colleague accepted on
			// it, with no session there, so the two work together only once a session of the
			// colleague's is in it (D-464, accepting an invitation by link is a pending join).
			if d.colleagueInSession(r.RoomID, u) {
				return nextStepView{Step: "together", Name: d.members.shownAs([]string{u})[u], Invited: d.invitedBy(r.RoomID, u, own, now)}
			}
			if kept == "" {
				kept, keptRoom = u, r.RoomName
			}
		}
		if admitted == "" {
			guests, _ := d.members.Guests(r.RoomID)
			for _, g := range guests {
				if !own[g] {
					admitted, admittedRoom = g, r.RoomName
					break
				}
			}
		}
	}
	if kept != "" {
		return nextStepView{Step: "joining", Name: d.members.shownAs([]string{kept})[kept], Room: keptRoom, Kept: true, Runs: d.colleagueRuns(kept, now)}
	}
	if admitted != "" {
		return nextStepView{Step: "joining", Name: d.members.shownAs([]string{admitted})[admitted], Room: admittedRoom, Runs: d.colleagueRuns(admitted, now)}
	}
	if made, _ := d.linksWaiting(now); len(made) > 0 {
		sort.Slice(made, func(i, j int) bool { return made[i].Invitation < made[j].Invitation })
		return nextStepView{Step: "reply", Name: made[0].For}
	}
	// The page invites to the room made last, which is the one the step before had the user make, and
	// to the first by name among rooms made at the same moment, so that each look at the page picks the
	// same one.
	sort.Slice(rooms, func(i, j int) bool {
		if rooms[i].CreatedAt != rooms[j].CreatedAt {
			return rooms[i].CreatedAt > rooms[j].CreatedAt
		}
		return rooms[i].RoomName < rooms[j].RoomName
	})
	return nextStepView{Step: "invite", Room: rooms[0].RoomName, RoomID: rooms[0].RoomID}
}

// colleagueInSession is whether a session of colleague's has been in roomID: one of their machines
// wrote a turn there, or one that answers says, in the report that also carries pauses, that a
// session of theirs is in it (D-462, pausing makes a session's turns private while the session goes
// on receiving its room).
func (d *Daemon) colleagueInSession(roomID, colleague string) bool {
	for _, k := range d.members.roomMachinesOf(roomID, colleague) {
		if r, ok := d.reportedSessions(roomID, k); ok && r.InRoom > 0 {
			return true
		}
	}
	store, err := d.storeFor(roomID)
	if err != nil {
		return false
	}
	signers, err := store.turnSigners(roomID)
	if err != nil {
		return false
	}
	for _, k := range signers {
		if k[1] == colleague {
			return true
		}
	}
	return false
}

// invitedBy is whether colleague invited this machine's user to roomID, with own the user's
// identifiers. The room's guest list says so once its events are here: a counted invitation of the
// user by the colleague, in a room the user did not found. Before the inviting machine's events
// arrive, the invitation this machine confirmed by link and still keeps says so.
func (d *Daemon) invitedBy(roomID, colleague string, own map[string]bool, now time.Time) bool {
	if g := d.guestList(roomID); g != nil {
		invited := false
		for _, c := range g.Changes {
			if c.Kind != GuestInvite {
				continue
			}
			if c.Author == c.Subject && own[c.Author] {
				return false
			}
			if own[c.Subject] && c.Author == colleague {
				invited = true
			}
		}
		if invited {
			return true
		}
	}
	d.links.mu.Lock()
	defer d.links.mu.Unlock()
	for _, a := range d.linkAwaitingLocked(now) {
		if a.Room == roomID && a.Inviter == colleague {
			return true
		}
	}
	return false
}

// machineViews is the user's machines as this machine knows them, this one first and the rest by
// name, with whether each can be reached from here (D-231, a user's machines are managed from
// one command that opens the view).
func (d *Daemon) machineViews() []machineView {
	id := d.id
	var out []machineView
	def := d.members.defaultMachine(id.User)
	counting := d.members.countingMachines(id.User)
	for key, c := range counting {
		v := machineView{Machine: key, Name: c.Name, Self: key == id.PeerID, Default: key == def,
			Hosted:   c.Where == CustodyHosted || (key == id.PeerID && id.Chain != nil && id.Chain.Hosting != nil),
			Renaming: d.unconfirmedName(key, counting)}
		if !v.Self {
			v.Reach = "not tried"
			if ep, _ := d.members.MachineEndpoint(key); ep != "" {
				p := d.statusOf([]string{ep})[0]
				switch {
				case p.Online:
					v.Reach = "reachable"
				case p.Trying != "":
					v.Reach, v.Trying = "not reachable", p.Trying
				default:
					v.Reach = p.Since
				}
			}
		}
		out = append(out, v)
	}
	sortMachineViews(out)
	return out
}

// designateRequest names the machine the user chose as their default.
type designateRequest struct {
	Machine string `json:"machine"`
}

// handleDesignateDefault records the machine the user chose on the machines page as their default,
// as an entry of the user's lists one more than the highest counter seen for it, so that it
// outranks every designation this machine holds (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines) (D-443, the user's first machine is their default machine until the user designates another). Any machine of the user's that counts can be chosen, a hosted machine
// the user declined as the default when it was added among them, and a cloud session, which is none
// of the user's machines, cannot (D-230, a cloud task or a cloud session is never a machine of the
// user's own). The user's other machines take the designation at the next exchange of the lists,
// which this machine starts at once.
func (d *Daemon) handleDesignateDefault(w http.ResponseWriter, r *http.Request) {
	var req designateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := d.id
	if !id.HasUser() || d.isTask() || id.Chain.IsTask() {
		writeJSON(w, identityResult{Error: "A cloud session chooses no default machine. Choose it on one of your own machines."})
		return
	}
	if _, ok := d.members.countingMachines(id.User)[req.Machine]; !ok {
		writeJSON(w, identityResult{Error: "That is not one of your machines."})
		return
	}
	if d.members.defaultMachine(id.User) != req.Machine {
		if err := d.members.designateDefault(id, req.Machine); err != nil {
			writeJSON(w, identityResult{Error: err.Error()})
			return
		}
		d.settleDefault()
		d.notify()
		d.inBackground(d.exchangeSelfLists)
	}
	writeJSON(w, identityResult{Status: "designated"})
}

// countingMachines is, for each machine of user that counts, its custody record that prevails,
// whose name is shown and carried: a machine counts while a custody record of it
// verifies and no removal notice names it (D-445, a machine's certificate is the custody record its
// user's passkey signs, and a user has no shared key), and the highest serial is the latest renaming
// (D-224, a conflict between identity records goes to the higher serial, then to the lowest hash).
func (m *Membership) countingMachines(user string) map[string]MachineCustody {
	out := map[string]MachineCustody{}
	rs, _, err := m.IdentityRecords(user)
	if err != nil {
		return out
	}
	for k, ms := range Resolve(user, rs).Machines {
		if !ms.Removed {
			out[k] = ms.Custody
		}
	}
	return out
}

// --- creating a user: the phrase, its confirmation, and the first machine ---

// createRequest is the name colleagues will see and this machine's name, asked for
// before a passkey is made.
type createRequest struct {
	DisplayName string `json:"displayName"`
	MachineName string `json:"machineName"`
	// Kept is the digest of the command kept for the identity as the page showed it, so that the tap
	// approves that command alone and not one kept since (D-479).
	Kept string `json:"kept,omitempty"`
}

type identityResult struct {
	Status string `json:"status,omitempty"`
	User   string `json:"user,omitempty"`
	Error  string `json:"error,omitempty"`
}

// cloudNoPhrase is the page's answer, in a cloud task, to anything that would make an identity
// or add a machine, since a task speaks for its user only once the user's passkey approves it
// (D-386, a cloud task is certified by one passkey assertion that also approves it for its first
// room).
const cloudNoPhrase = "This is a cloud session, which speaks for you once you approve it with your passkey on the link a cogmer command prints there, and never makes an identity."

// becomeUser makes this machine one of user's: the chain in identity.json and membership.db, and the
// daemon presenting the chain from its next handshake. It is the last step of creating a user and of
// adding a machine.
func (d *Daemon) becomeUser(user, display string, chain Chain) error {
	d.withStamp(&chain)
	if _, err := chain.Verify(user, d.id.PeerID); err != nil {
		return fmt.Errorf("the records made for this machine do not verify: %w", err)
	}
	home := d.homeDirectory()
	if err := d.members.StoreChain(chain); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	next.User, next.Chain = user, &chain
	if display != "" {
		next.UserDisplayName, next.NameChosen = display, true
	}
	// A turn carries the machine's name as the user gave it (D-233, every turn carries
	// the name of the machine it came from).
	next.MachineID = chain.MachineName()
	if err := saveIdentityIn(home, &next); err != nil {
		return err
	}
	// A hosted machine's new chain carries its operator's certificates, which are kept
	// beside identity.json and never in it (D-357).
	attachHosting(&next, home)
	attachDomainCert(&next, home)
	d.hostingStamp = hostingStamp(home)
	d.id = &next
	d.tls.reset()
	// A command typed before the identity existed runs now, once the lock this holds is let go
	// (D-394, a command typed on a computer before the identity exists runs once the identity is
	// made). A first run that also accepted an invitation drops a kept create first, so that the
	// create is dropped only once the identity is made and kept whenever making it fails
	// (dropKeptCreate).
	if !d.isTask() {
		accepts := chain.Custody != nil && chain.Custody.Assertion != nil && chain.Custody.Assertion.FirstRun != nil &&
			chain.Custody.Assertion.FirstRun.Accepts != ""
		d.flows.mu.Lock()
		shown := d.flows.keptShown
		d.flows.keptShown = nil
		d.flows.mu.Unlock()
		go func() {
			if accepts {
				d.dropKeptCreate()
			}
			// The tap that made the identity also approves the command the page named before it, for
			// the session that typed it, once.
			approved := d.authorizeKeptCommand(shown)
			d.completePendingCommand()
			if approved != nil {
				d.dropApprovedAct(*approved)
			}
		}()
	}
	return nil
}

// storeOwnChain keeps this machine's own chain with its user's records. Creating a
// user, adding a machine and recovering keep it in becomeUser; this is for a daemon
// starting with a chain already in identity.json.
func (d *Daemon) storeOwnChain() {
	// The hosting file is read again whenever the chain is kept, so that it carries the
	// operator's newest certificates (D-357, a hosted machine is marked by a certificate
	// from its operator's key).
	d.reloadHosting(true)
	if !d.id.HasUser() {
		return
	}
	if err := d.members.StoreChain(*d.id.Chain); err != nil {
		log.Printf("identity: this machine's own certificates were not kept: %v", err)
	}
}

// saveIdentityIn writes identity.json into dir. The private key is never in it.
func saveIdentityIn(dir string, id *Identity) error {
	buf, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return err
	}
	if err := ensureDir(dir); err != nil {
		return err
	}
	// Written beside and renamed into place, so that a command reading the identity while the daemon
	// writes it, such as the command a first run runs for its session, never reads half a file.
	tmp := filepath.Join(dir, "identity.json.tmp")
	if err := os.WriteFile(tmp, buf, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "identity.json"))
}

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// --- renaming a machine ---

type renameRequest struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
}

// handleMachineRename has the user's passkey sign a new custody record of one of the user's
// machines, under its key, with the new name and the next serial of that machine's counter, which
// that machine signs as well (D-445, a machine's certificate is the custody record its user's
// passkey signs; D-231, a user's machines are managed from one command that opens the view). The
// page is sent to the signing page, and once the passkey signs, the renamed machine signs the
// record and takes it into its chain, and its turns carry the new name from then (D-233, every turn
// carries the name of the machine it came from).
func (d *Daemon) handleMachineRename(w http.ResponseWriter, r *http.Request) {
	var req renameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	name := sanitizeName(req.Name)
	if name == "" {
		writeJSON(w, passkeyPage{Error: "Give the machine a name."})
		return
	}
	page, err := d.startRename(req.Machine, name)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, page)
}

// startRename builds the custody record that renames machine and has the act wait for the
// passkey's signature: this machine's own record takes the next serial of its counter and its
// signature now, and another machine's takes serial, or one more than the highest serial this
// machine holds for it, and that machine's signature once the passkey has signed.
func (d *Daemon) startRename(machine, name string) (passkeyPage, error) {
	id := d.id
	if !id.HasUser() || !IsP256ID(id.User) || id.Chain.IsTask() {
		return passkeyPage{}, errors.New("Only a machine of a user whose identity is a passkey renames a machine.")
	}
	held, ok := d.members.countingMachines(id.User)[machine]
	if !ok {
		return passkeyPage{}, errors.New("That is not one of your machines.")
	}
	var rec MachineCustody
	if machine == id.PeerID {
		var err error
		if rec, err = d.ownCustody(id.User, name, held.Where); err != nil {
			return passkeyPage{}, err
		}
	} else {
		rec = NewCustody(id.User, machine, name, held.Serial+1, held.Where)
	}
	act := &passkeyAct{created: time.Now(), queue: []any{rec}, finish: func(signed []any) (any, error) {
		return d.finishRename(signed[0].(MachineCustody))
	}}
	return d.awaitPasskey(act, id.Passkey)
}

// finishRename takes a renaming custody record the passkey signed: this machine's own into its
// chain, and another machine's to that machine, to sign and take. A machine that has given the
// record's serial already answers with its next, and the page is sent to have the passkey sign the
// record again with that serial (D-445, a machine's certificate is the custody record its user's
// passkey signs). A rename that gets no answer is kept and sent again at each exchange of the
// user's records, since the machine signs again the record it was handed and signed last, and the
// page says it is not confirmed yet (D-447, a machine renamed from another machine's page signs
// its new custody record at that machine's signed request).
func (d *Daemon) finishRename(c MachineCustody) (any, error) {
	if c.Machine == d.id.PeerID {
		if err := d.setOwnCustody(c); err != nil {
			return nil, err
		}
		d.custodySigned()
		return identityResult{Status: "renamed"}, nil
	}
	signed, err := d.askToSignCustody(c)
	var lower errCustodySerial
	if errors.As(err, &lower) && lower.got < lower.next {
		again := NewCustody(d.id.User, c.Machine, c.Name, lower.next, c.Where)
		act := &passkeyAct{created: time.Now(), queue: []any{again}, finish: func(signed []any) (any, error) {
			return d.finishRename(signed[0].(MachineCustody))
		}}
		return d.awaitPasskey(act, d.id.Passkey)
	}
	var lost errNoCustodyAnswer
	if errors.As(err, &lost) {
		log.Printf("custody: no answer to the rename of %s, sent again at the next exchange — %v", PeerName(c.Machine), err)
		d.renames.keep(c)
		d.notify()
		return identityResult{Status: "unconfirmed"}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("The machine did not take its new name: %v", err)
	}
	d.renames.drop(c.Machine, nil)
	if err := d.fileRenamed(signed); err != nil {
		return nil, err
	}
	return identityResult{Status: "renamed"}, nil
}

// fileRenamed files among the user's identity records the custody record another machine of the
// user's signed at this machine's request.
func (d *Daemon) fileRenamed(signed MachineCustody) error {
	body, err := json.Marshal(signed)
	if err != nil {
		return err
	}
	if _, _, err := d.members.PutIdentityRecord(RecordCustody, d.id.User, body); err != nil {
		return err
	}
	d.notify()
	return nil
}

// unconfirmedRenames is each rename of another machine of the user's that got no answer, by the
// machine renamed: the custody record the passkey signed, which only that machine's signature
// makes count. It is held in memory, so a restart forgets it, and the renamed machine's record
// then reaches this one by the exchange of the user's records if the machine took it.
type unconfirmedRenames struct {
	mu      sync.Mutex
	byKey   map[string]MachineCustody
	sending bool
}

func (u *unconfirmedRenames) keep(c MachineCustody) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.byKey == nil {
		u.byKey = map[string]MachineCustody{}
	}
	u.byKey[c.Machine] = c
}

// drop forgets the rename of machine, or only the record c when c is given, so that a rename the
// user made meanwhile is kept.
func (u *unconfirmedRenames) drop(machine string, c *MachineCustody) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if kept, ok := u.byKey[machine]; ok && (c == nil || kept.Hash() == c.Hash()) {
		delete(u.byKey, machine)
	}
}

func (u *unconfirmedRenames) all() []MachineCustody {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]MachineCustody, 0, len(u.byKey))
	for _, c := range u.byKey {
		out = append(out, c)
	}
	return out
}

// renameSettled reports whether the rename c needs sending no more: the machine no longer counts, or
// this machine holds a custody record of it at c's serial or above, which is c with the machine's
// signature or a record that outranks it (D-224, a conflict between identity records goes to the
// higher serial, then to the lowest hash).
func (d *Daemon) renameSettled(c MachineCustody, counting map[string]MachineCustody) bool {
	held, ok := counting[c.Machine]
	return !ok || held.Serial >= c.Serial
}

// unconfirmedName is the name a rename of machine that got no answer gives it, while the rename is
// not settled.
func (d *Daemon) unconfirmedName(machine string, counting map[string]MachineCustody) string {
	for _, c := range d.renames.all() {
		if c.Machine == machine && !d.renameSettled(c, counting) {
			return c.Name
		}
	}
	return ""
}

// resendRenames sends again each rename that got no answer, the same record the passkey signed, so
// that the machine signs it again with no second tap of the passkey (D-445, a machine's certificate
// is the custody record its user's passkey signs, and a user has no shared key). A rename that is
// settled is forgotten, and one the machine refuses is forgotten with a line in the log, since only
// a user at the page can have the passkey sign again.
func (d *Daemon) resendRenames() {
	u := &d.renames
	u.mu.Lock()
	if u.sending || len(u.byKey) == 0 {
		u.mu.Unlock()
		return
	}
	u.sending = true
	u.mu.Unlock()
	defer func() { u.mu.Lock(); u.sending = false; u.mu.Unlock() }()
	if !d.id.HasUser() {
		return
	}
	for _, c := range u.all() {
		if d.renameSettled(c, d.members.countingMachines(d.id.User)) {
			u.drop(c.Machine, &c)
			continue
		}
		signed, err := d.askToSignCustody(c)
		var lost errNoCustodyAnswer
		if errors.As(err, &lost) {
			continue
		}
		if err == nil {
			err = d.fileRenamed(signed)
		}
		if err != nil {
			log.Printf("custody: the rename of %s to %s was refused — %v", PeerName(c.Machine), c.Name, err)
		}
		u.drop(c.Machine, &c)
		d.notify()
	}
}

// custodyOf is the custody record of machine that counts among those this machine keeps for user:
// of those that verify, the one with the highest serial, then the lowest hash (D-224, a conflict
// between identity records goes to the higher serial, then to the lowest hash).
func (m *Membership) custodyOf(user, machine string) (MachineCustody, bool) {
	var best MachineCustody
	found := false
	for _, c := range m.custodyRecords(user, machine) {
		if c.VerifyFor(user, machine) != nil {
			continue
		}
		if !found || Prevails(Claim{Serial: c.Serial, Hash: c.Hash()}, Claim{Serial: best.Serial, Hash: best.Hash()}) {
			best, found = c, true
		}
	}
	return best, found
}

// refreshOwnChain takes as this machine's chain the custody record of its own key that prevails
// among those its user's records hold, when that is not the one it presents, as after a renaming
// this machine signed at another machine's request (D-447, a machine renamed from another machine's
// page signs its new custody record at that machine's signed request).
func (d *Daemon) refreshOwnChain() {
	id := d.id
	if !id.HasUser() || id.Chain == nil || id.Chain.IsTask() {
		return
	}
	held, ok := d.members.custodyOf(id.User, id.PeerID)
	if !ok || (id.Chain.Custody != nil && held.Hash() == id.Chain.Custody.Hash()) {
		return
	}
	if cur := id.Chain.Custody; cur != nil && !Prevails(Claim{Serial: held.Serial, Hash: held.Hash()}, Claim{Serial: cur.Serial, Hash: cur.Hash()}) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	chain := next.Chain.withCustody(next.User, held)
	next.Chain = &chain
	next.MachineID = chain.MachineName()
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return
	}
	d.id = &next
	d.tls.reset()
}

// userHasHosted reports whether one of this machine's user's machines, this one among them, runs on
// a computer the user's domain hosts, as the custody record the user's passkey signed for it says
// (D-373, the user's passkey attests where each of their machines runs).
func (d *Daemon) userHasHosted() bool {
	id := d.id
	if !id.HasUser() {
		return false
	}
	if id.Chain != nil && (id.Chain.Hosting != nil || (id.Chain.Custody != nil && id.Chain.Custody.Where == CustodyHosted)) {
		return true
	}
	return len(d.members.HostedMachines(id.User)) > 0
}

// identityPageSections are the parts of the identity page a command opens it at.
var identityPageSections = map[string]bool{"": true, "machines": true, "acts": true}

// handleIdentityOpen opens the identity page in the browser for a command whose own attempt failed.
// Codex's sandbox refuses a command the system's opener, and the daemon, which a hook started outside
// the sandbox, keeps the person's screen (D-082, the daemon opens the view itself, from a detached
// process). The request names a section of the page, never an address, so the daemon opens only its
// own page, and the route is guarded like every route that acts (D-087, the local API requires a
// header that a web page cannot send), so a web page cannot make it open even that.
func (d *Daemon) handleIdentityOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Section string `json:"section"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "the request is not JSON", http.StatusBadRequest)
		return
	}
	if !identityPageSections[req.Section] {
		http.Error(w, "the identity page has no such section", http.StatusBadRequest)
		return
	}
	open := d.opener
	if open == nil {
		open = openInBrowser
	}
	if err := open(identityPageURL(req.Section)); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, struct {
		Opened bool `json:"opened"`
	}{true})
}
