package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"strings"
	"sync"
	"time"
)

//go:embed pair.html
var pairPageSrc string

var pairTemplate = template.Must(template.New("pair").Parse(pairPageSrc))

// --- the pairing ceremony, in the view (D-088) ---
//
// D-055 is unchanged by this and must stay unchanged: two words, from a live
// commit/reveal exchange, compared aloud on a call, by both people at once, with no
// fallback inside the ceremony; links verify by another route (D-404). What moves is the surface. A terminal was never the point -- it was the
// only thing available that was not the model (D-088), and the view is the other.
//
// EVERY PAIRING GETS ITS OWN URL, and that is load-bearing rather than tidy:
//
//   A pairing page is a live ceremony with a deadline, not a dashboard. Two of them
//   must never share a page, and a page left open from an earlier attempt must never
//   quietly become a different one -- the whole security property is that the person
//   knows which key they are vouching for.
//
//   It is also what makes a second pairing visible. A fixed address whose contents
//   we rewrote would, at best, change a tab the person is not looking at. A fresh
//   address is a fresh tab, which the browser raises.
//
// The id is 128 random bits because it is the capability: holding it is what lets a
// page start this exchange, and the guard (D-087) is what stops another site asking.

const pairTTL = 15 * time.Minute

type pendingPair struct {
	peerID  string
	created time.Time
}

type pairRegistry struct {
	mu   sync.Mutex
	byID map[string]*pendingPair
}

// newPairing records an intent to pair and returns the id its page lives at.
func (d *Daemon) newPairing(peerID string) string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		// Never guess an id. A predictable one would let another page start a
		// verification the person never asked for.
		return ""
	}
	id := base64.RawURLEncoding.EncodeToString(raw)

	d.pairs.mu.Lock()
	defer d.pairs.mu.Unlock()
	if d.pairs.byID == nil {
		d.pairs.byID = map[string]*pendingPair{}
	}
	for k, v := range d.pairs.byID {
		if time.Since(v.created) > pairTTL {
			delete(d.pairs.byID, k)
		}
	}
	d.pairs.byID[id] = &pendingPair{peerID: peerID, created: time.Now()}
	return id
}

// peerForPairing resolves a pairing id. Expiry is reported as absence, because to
// the person there is no difference worth explaining: the link no longer works and
// the answer is to start again.
// pairing returns the whole record, for the confirm step which needs more than
// the peer.
func (d *Daemon) pairing(id string) (pendingPair, bool) {
	d.pairs.mu.Lock()
	defer d.pairs.mu.Unlock()
	p, ok := d.pairs.byID[id]
	if !ok || time.Since(p.created) > pairTTL {
		return pendingPair{}, false
	}
	return *p, true
}

func (d *Daemon) peerForPairing(id string) (string, bool) {
	d.pairs.mu.Lock()
	defer d.pairs.mu.Unlock()
	p, ok := d.pairs.byID[id]
	if !ok {
		return "", false
	}
	if time.Since(p.created) > pairTTL {
		delete(d.pairs.byID, id)
		return "", false
	}
	return p.peerID, true
}

type pairNewRequest struct {
	Peer     string `json:"peer"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
}

type pairNewResponse struct {
	// URL is the pairing page's path, which the caller joins to the address it reached the
	// daemon at. A path names the page wherever the page is served, on loopback or behind a
	// proxy, and an address the daemon wrote would name only the listener it guessed.
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// handlePairNew mints the page a pairing happens on. Guarded, because it is the
// daemon agreeing to hold a pairing open.
func (d *Daemon) handlePairNew(w http.ResponseWriter, r *http.Request) {
	var req pairNewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id, problem := d.pairNew(req)
	if problem != "" {
		writeJSON(w, pairNewResponse{Error: problem})
		return
	}
	writeJSON(w, pairNewResponse{URL: "/pair/" + id})
}

// pairNew records the colleague a pairing is with and holds the pairing open, and gives
// its id, or what stopped it.
func (d *Daemon) pairNew(req pairNewRequest) (id, problem string) {
	// Only a passkey user is paired with, since no other carries a stamp (D-370, a passkey
	// user counts only with a stamp from cogmer's stamp service).
	if err := refuseColleagueWithoutPasskey(req.Peer); err != nil {
		return "", err.Error()
	}
	// The colleague is recorded with the name the user gives them now, before the
	// ceremony, and is unverified until the words match (D-313, a colleague has a name
	// only when the user gives one). An unverified
	// colleague exchanges nothing (D-054), so the name names an inert row, and a name
	// another key holds is refused now, for the person here to choose another (D-074).
	// A colleague already recorded keeps their name, unless they have none.
	createdPeer := !d.members.Knows(req.Peer)
	if createdPeer || d.members.Label(req.Peer) == "" {
		name := sanitizeName(req.Name)
		if name == "" && createdPeer {
			return "", "pairing records a colleague under a name, and none was given"
		}
		if name != "" {
			// A name the user gives goes to the user's other machines when it is given
			// (D-228; D-313).
			if err := d.members.RecordGiven(d.id, req.Peer, name, "your pairing with them"); err != nil {
				return "", err.Error()
			}
		}
	}
	// Recorded here, with the row, because SetPeerEndpoint is an UPDATE: run
	// before the peer exists it matches nothing, returns nil, and loses the only
	// address anybody had for them.
	if err := d.members.SetPeerEndpoint(req.Peer, req.Endpoint); err != nil {
		return "", err.Error()
	}
	if id = d.newPairing(req.Peer); id == "" {
		return "", "could not generate a pairing link"
	}
	return id, ""
}

// handlePairPage serves the ceremony. A GET a person navigated to, so it is not
// guarded -- there is nothing here another site could read anyway, and a page it
// cannot obtain the id for it cannot reach.
func (d *Daemon) handlePairPage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/pair/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	refuseFraming(w)
	peerID, ok := d.peerForPairing(id)
	if !ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write(pairExpiredPage())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pairTemplate.Execute(w, struct {
		PairID      string
		PeerName    string
		Fingerprint string
	}{PairID: id, PeerName: d.members.calledOrKey(peerID), Fingerprint: PeerName(peerID)})
}

// pairExpiredPage says the one useful thing. A bare 404 would leave somebody
// staring at a browser error for a link this program gave them ninety seconds ago.
func pairExpiredPage() []byte {
	return []byte(`<!doctype html><meta charset=utf-8>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>pairing link expired</title>
<style>:root{--bg:#faf9f7;--fg:#1c1b19;--dim:#6b6660}
@media (prefers-color-scheme:dark){:root{--bg:#16150f;--fg:#e8e4dc;--dim:#8f8a82}}
body{margin:0;background:var(--bg);color:var(--fg);
font:15px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:34rem;margin:0 auto;padding:4rem 1.5rem}
h1{font-size:15px;letter-spacing:.14em;text-transform:uppercase}
p{color:var(--dim)}code{font:13px ui-monospace,Menlo,monospace}</style>
<main><h1>This pairing link has expired</h1>
<p>Pairing links last a few minutes, because they hold a ceremony open.
Start a new one with <code>/cogmer:peer-pair</code> and this page will be replaced.</p>
<p>Nothing was recorded, and nobody was verified.</p></main>`)
}

type pairOffersRequest struct {
	PairID string `json:"pairId"`
}

// pairOffer is a room the colleague being paired with has offered this machine's user.
type pairOffer struct {
	RoomName string `json:"roomName"`
	// Enclave says, for a room the offer proves an enclave, that it is one, which operators
	// it allows, and what that means for the user's own machines (D-371, a hosted user's
	// cloud session in an enclave syncs with the machines the enclave admits).
	Enclave string `json:"enclave,omitempty"`
}

type pairOffersResponse struct {
	Offers []pairOffer `json:"offers"`
	Error  string      `json:"error,omitempty"`
}

// handlePairOffers answers, for a pairing still open, the rooms the colleague has offered this
// machine's user and that the user has not joined. A host withholds an offer until the two are
// paired (D-106), so the pairing page asks again after the words match, and shows each room
// with what the user is told of it before joining wherever offers are listed.
func (d *Daemon) handlePairOffers(w http.ResponseWriter, r *http.Request) {
	var req pairOffersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p, ok := d.pairing(req.PairID)
	if !ok {
		writeJSON(w, pairOffersResponse{Error: "this pairing link has expired"})
		return
	}
	writeJSON(w, pairOffersResponse{Offers: d.offersFrom(p.peerID)})
}

// offersFrom is each room peer offered this machine's user that is not recorded here as joined.
func (d *Daemon) offersFrom(peer string) []pairOffer {
	out := []pairOffer{}
	host := d.userOf(peer)
	if host == "" {
		host = peer
	}
	user := ""
	if d.id.HasUser() {
		user = d.id.User
	}
	for _, o := range d.members.Offers() {
		if o.Host != peer && o.Host != host && d.userOf(o.Host) != host {
			continue
		}
		if _, joined := d.members.RoomByID(o.RoomID); joined {
			continue
		}
		out = append(out, pairOffer{RoomName: o.RoomName, Enclave: d.members.offerEnclaveNote(user, o.Enclave)})
	}
	return out
}
