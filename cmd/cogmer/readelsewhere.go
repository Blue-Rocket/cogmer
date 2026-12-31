package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Blue-Rocket/cogmer/web"
	"github.com/coder/websocket"
)

// --- reading a room from another of the user's machines (D-375) ---
//
// Every page of a user's view lists every room on the user's room list, and reads an ordinary room
// its own machine does not hold from a machine of the user's that joined it. The page dials that
// machine through the relay with the Noise handshake of D-341 (a page uses the same relay and dial,
// with a Noise handshake to the machine key's X25519 form), asks its own machine to sign a request
// bound to that session's handshake hash, and opens the session with "read <request>". The machine
// it reads from then answers that one room's reads and nothing else. The page's own machine signs
// and carries no turn: the session is sealed between the page and the machine read from.
//
// An enclave is never read this way (D-374, an enclave is a room type fixed at creation, which
// admits only machines on computers their users control or hosted by operators it allows): the page's
// machine refuses to sign for one, and the machine that holds it refuses a request for it.

const (
	// roomReadTag separates a read request's signature from anything else a machine key signs.
	roomReadTag = protocolNamespace + "/read-room/v1"
	// roomReadFor is how long a read request counts after it is signed. The page sends it as soon as
	// it has it, and the session it opens lasts as long as the page keeps it open.
	roomReadFor = time.Minute
	// roomReadMaxLine is the longest first line a session here sends, which a hosted machine's page
	// session also allows, so that an accepted invitation carrying its sender's records and the first
	// run's assertion fits.
	roomReadMaxLine = hostedMaxLine
)

// roomReadRequest is what the page's machine signs to say that the page holding the Noise session
// whose handshake hash is Session acts for its user, to read Room from Machine until Expires.
type roomReadRequest struct {
	User string `json:"user"`
	// Signer is the page's machine, which must be a current machine of User.
	Signer string `json:"signer"`
	// Machine is the machine the page reads from.
	Machine string `json:"machine"`
	Room    string `json:"room"`
	// Session is the handshake hash of the page's session with Machine, in base64url, which no
	// other session has, so the request opens no session but that one.
	Session   string `json:"session"`
	Expires   string `json:"expires"`
	Signature string `json:"signature"`
}

func (q roomReadRequest) signingBytes() []byte {
	var b idBytes
	b.str(roomReadTag)
	b.str(q.User)
	b.str(q.Signer)
	b.str(q.Machine)
	b.str(q.Room)
	b.str(q.Session)
	b.str(q.Expires)
	return b
}

// roomReadAsk is what the page sends its own machine: the room, the machine it reached, as its
// relay key, and the handshake hash of the session it opened, in base64url.
type roomReadAsk struct {
	Room    string `json:"room"`
	Machine string `json:"machine"`
	Session string `json:"session"`
}

type roomReadAnswer struct {
	Request *roomReadRequest `json:"request,omitempty"`
	Error   string           `json:"error,omitempty"`
}

// enclaveReadRefusal is what both machines say of an enclave a page asks to read from another
// machine.
const enclaveReadRefusal = "this room is an enclave, which a page shows only where the machine serving it holds the enclave"

// cloudPageOnly reports whether this daemon is a cloud session's, whose page is the session's own
// and reads only the rooms its daemon holds (D-382, a passkey user's cloud session's link opens a
// page on their domain that reads the room and signs the session's joining).
func (d *Daemon) cloudPageOnly() bool {
	return d.isTask() || d.id.HasUser() && d.id.Chain.IsTask()
}

// signRoomRead signs a read request for the page's session with another machine of the user's, for
// an ordinary room on the user's room list that the machine keeps the turns of, having joined it or
// as the user's default (roomKeepers).
func (d *Daemon) signRoomRead(ask roomReadAsk, now time.Time) (*roomReadRequest, error) {
	if !d.id.HasUser() {
		return nil, errors.New("this machine has no user identity yet")
	}
	if d.cloudPageOnly() {
		return nil, errors.New("a cloud session's page reads only the rooms its session holds")
	}
	roomID, v, ok := d.members.RoomOnList(d.id.User, ask.Room)
	if !ok {
		return nil, errors.New("no room of that name or identifier is on your room list")
	}
	if v.Enclave != nil || d.members.IsEnclave(roomID) {
		return nil, errors.New(enclaveReadRefusal)
	}
	raw, err := base64.RawURLEncoding.DecodeString(ask.Machine)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("the machine is named by its key in base64url")
	}
	machine := PeerIDFromPublic(ed25519.PublicKey(raw))
	if machine == d.id.PeerID {
		return nil, errors.New("that is this machine")
	}
	if !slices.Contains(d.roomKeepers(roomID, v), machine) {
		return nil, errors.New("that machine of yours has not joined the room")
	}
	if h, err := base64.RawURLEncoding.DecodeString(ask.Session); err != nil || len(h) != 32 {
		return nil, errors.New("the session is named by its handshake hash in base64url")
	}
	q := roomReadRequest{User: d.id.User, Signer: d.id.PeerID, Machine: machine, Room: roomID, Session: ask.Session,
		Expires: now.Add(roomReadFor).UTC().Format(time.RFC3339)}
	q.Signature = signID(d.id.private, q.signingBytes())
	return &q, nil
}

// handleRoomRead answers the page's ask for a read request. It is an action, guarded on loopback
// (D-087, the local API requires a header that a web page cannot send), since the request it
// signs reads a room.
func (d *Daemon) handleRoomRead(w http.ResponseWriter, r *http.Request) {
	var ask roomReadAsk
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&ask); err != nil {
		writeJSON(w, roomReadAnswer{Error: "the ask does not read"})
		return
	}
	q, err := d.signRoomRead(ask, time.Now())
	if err != nil {
		writeJSON(w, roomReadAnswer{Error: err.Error()})
		return
	}
	writeJSON(w, roomReadAnswer{Request: q})
}

// checkRoomRead establishes that a current machine of this machine's user signed q, unexpired, for
// the session whose handshake hash is hash, to read an ordinary room this machine holds, and gives
// the room.
func (d *Daemon) checkRoomRead(q roomReadRequest, hash [32]byte, now time.Time) (Room, error) {
	if !d.id.HasUser() || q.User != d.id.User {
		return Room{}, errors.New("the request is not from a machine of this machine's user")
	}
	if d.cloudPageOnly() {
		return Room{}, errors.New("a cloud session's room is read only on its own page")
	}
	if q.Machine != d.id.PeerID {
		return Room{}, errors.New("the request is for another machine")
	}
	if q.Session != base64.RawURLEncoding.EncodeToString(hash[:]) {
		return Room{}, errors.New("the request was signed for another session")
	}
	exp, err := time.Parse(time.RFC3339, q.Expires)
	if err != nil {
		return Room{}, errors.New("the request carries no expiry")
	}
	if !now.Before(exp) {
		return Room{}, errors.New("the request has expired")
	}
	if exp.Sub(now) > roomReadFor+authTolerance {
		return Room{}, errors.New("the request lasts longer than a read request may")
	}
	pub, err := PublicFromPeerID(q.Signer)
	if err != nil {
		return Room{}, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(q.Signature)
	if err != nil || !ed25519.Verify(pub, q.signingBytes(), sig) {
		return Room{}, errors.New("the request's signature does not verify")
	}
	// Only a machine whose custody record the user's records hold, and that no removal names, speaks
	// for the user, as for the exchange of the user's lists (D-445, a machine's certificate is the
	// custody record its user's passkey signs, and a user has no shared key).
	if _, ok := d.members.countingMachines(d.id.User)[q.Signer]; !ok {
		return Room{}, errors.New("the request is not from a machine of this machine's user")
	}
	room, err := d.members.FindRoom(q.Room)
	if err != nil || room.RoomID != q.Room {
		return Room{}, errors.New("this machine does not hold the room")
	}
	if d.members.IsEnclave(room.RoomID) {
		return Room{}, errors.New(enclaveReadRefusal)
	}
	return room, nil
}

// roomReadMux is the reads a session opened with a read request reaches: the room's state and its
// pasted images, for that room alone.
func (d *Daemon) roomReadMux(room Room) http.Handler {
	this := func(nameOrID string) bool {
		r, err := d.members.FindRoom(nameOrID)
		return err == nil && r.RoomID == room.RoomID
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/snapshot", sessionRead(func(w http.ResponseWriter, r *http.Request) {
		if !this(r.URL.Query().Get("room")) {
			http.Error(w, "this session reads one room", http.StatusNotFound)
			return
		}
		d.handleSnapshot(w, r)
	}))
	mux.HandleFunc("/image/", sessionRead(func(w http.ResponseWriter, r *http.Request) {
		name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/image/"), "/")
		if !this(name) {
			http.NotFound(w, r)
			return
		}
		d.handleImage(w, r)
	}))
	return mux
}

// serveRoomRead serves a session whose first line was "read <request>": it refuses a request that
// does not check, and otherwise answers the room's reads until the session ends.
func (d *Daemon) serveRoomRead(c net.Conn, r *bufio.Reader, request string, hash [32]byte) {
	var q roomReadRequest
	room, err := Room{}, json.Unmarshal([]byte(request), &q)
	if err == nil {
		room, err = d.checkRoomRead(q, hash, time.Now())
	} else {
		err = errors.New("the read request does not read")
	}
	if err != nil {
		_ = writeViewReply(c, http.StatusUnauthorized, "text/plain", []byte(err.Error()+"\n"))
		return
	}
	if writeViewReply(c, http.StatusOK, "text/plain", []byte("ok\n")) != nil {
		return
	}
	mux := d.roomReadMux(room)
	for {
		_ = c.SetReadDeadline(time.Now().Add(viewIdle))
		req, err := readSessionRequest(r)
		if errors.Is(err, errBadSessionRequest) {
			_ = writeViewReply(c, http.StatusBadRequest, "text/plain", []byte(err.Error()+"\n"))
			return
		}
		if err != nil {
			return
		}
		reply := &viewReply{header: http.Header{}, status: http.StatusOK}
		mux.ServeHTTP(reply, req)
		if reply.over {
			reply = &viewReply{header: http.Header{"Content-Type": {"text/plain"}}, status: http.StatusRequestEntityTooLarge}
			reply.body.WriteString("the answer is too large for the page\n")
		}
		mediaType := strings.TrimSpace(strings.SplitN(reply.header.Get("Content-Type"), ";", 2)[0])
		if writeViewReply(c, reply.status, mediaType, reply.body.Bytes()) != nil {
			return
		}
	}
}

// ServeReads serves the page sessions that reach a machine serving no page of its own: a session
// that opens with a read request reads one room, one that opens with a room lookup is told the
// identifier of the user's room of that name (D-403), and any other is refused.
func (d *Daemon) ServeReads(l net.Listener) {
	slots := make(chan struct{}, viewMaxConns)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		nc, ok := c.(*noiseConn)
		if !ok {
			c.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				defer nc.Close()
				r := bufio.NewReaderSize(nc, roomReadMaxLine)
				_ = nc.SetReadDeadline(time.Now().Add(viewIdle))
				line, err := readViewLine(r)
				if err != nil {
					return
				}
				verb, rest, _ := strings.Cut(line, " ")
				switch verb {
				case "room":
					d.serveRoomNamed(nc, rest)
					return
				case "link":
					// A link's page has the user's passkey confirm an invitation or a reply here
					// (D-404).
					d.serveLink(nc, r, rest)
					return
				case "accepted":
					d.serveLinkAccepted(nc, rest)
					return
				}
				if verb != "read" {
					_ = writeViewReply(nc, http.StatusUnauthorized, "text/plain", []byte("this machine serves no page; a page of its user's reads a room here with a request another machine of the user's signs\n"))
					return
				}
				d.serveRoomRead(nc, r, rest, nc.hash)
			}()
		default:
			nc.Close()
		}
	}
}

// handleRelayDial carries a WebSocket from the daemon's own page to the relay, at /relay/dial, for
// the page's Noise session with another machine of the user's. The page's policy lets it contact
// only the daemon (D-212, the room page's security policy allows only the daemon's own images and
// requests), and the daemon carries the session's sealed messages, none of which it can open. Only
// the daemon's own page may open it, and only for a page's dial of one machine key.
func (d *Daemon) handleRelayDial(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); !isOwnOrigin(origin) {
		http.Error(w, "only this daemon's own page dials through it", http.StatusForbidden)
		return
	}
	key := r.URL.Query().Get("key")
	if raw, err := base64.RawURLEncoding.DecodeString(key); err != nil || len(raw) != ed25519.PublicKeySize {
		http.Error(w, "a dial names a machine key in base64url", http.StatusBadRequest)
		return
	}
	base := relayBaseURL(d.domain())
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	q := url.Values{"key": {key}, "proto": {relayProtoNoise}}
	up, resp, err := websocket.Dial(ctx, base+"/dial?"+q.Encode(), &websocket.DialOptions{HTTPClient: relayHTTPClient})
	cancel()
	if err != nil {
		status := http.StatusBadGateway
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			status = http.StatusNotFound
		}
		http.Error(w, fmt.Sprintf("the relay at %s: %v", relayHostOf(base), err), status)
		return
	}
	defer up.CloseNow()
	page, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer page.CloseNow()
	up.SetReadLimit(noiseMaxMessage)
	page.SetReadLimit(noiseMaxMessage)
	done := make(chan struct{}, 2)
	carry := func(from, to *websocket.Conn) {
		defer func() { done <- struct{}{} }()
		for {
			typ, msg, err := from.Read(context.Background())
			if err != nil {
				return
			}
			if err := to.Write(context.Background(), typ, msg); err != nil {
				return
			}
		}
	}
	go carry(page, up)
	go carry(up, page)
	<-done
}

// handlePageScript serves, at /script/<name>, the view's scripts that the daemon's page loads to
// read a room another machine of the user's holds. They are the files the hosted page's build
// copies, embedded with the binary as the page is.
func handlePageScript(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/script/")
	if strings.Contains(name, "/") || !strings.HasSuffix(name, ".js") {
		http.NotFound(w, r)
		return
	}
	b, err := web.View.ReadFile("view/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
}

// fontTypes is the content type of each font the daemon serves, by the name's extension.
var fontTypes = map[string]string{".ttf": "font/ttf", ".woff2": "font/woff2"}

// handlePageFont serves, at /font/<name>, the typefaces the identity page and the room page name,
// from the daemon's own origin, which is the only one those pages' policies load a font from (D-430,
// pages load the brand's typefaces from their own origin). They are the files a domain serves beside
// the signing page, embedded with the binary as the pages are.
func handlePageFont(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/font/")
	typ, ok := fontTypes[path.Ext(name)]
	if strings.Contains(name, "/") || !ok {
		http.NotFound(w, r)
		return
	}
	b, err := web.Fonts.ReadFile("sign/fonts/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
}
