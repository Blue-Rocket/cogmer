package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Reading a room from another of the user's machines (D-375, a user's page reads each ordinary room
// of theirs from a machine of theirs that holds it, and an enclave only where the page's machine
// holds it).

// heldElsewhere is a passkey user's two machines: holder founded a room and said a turn in it, and
// page, the machine whose page reads it, holds the room only on the user's room list.
func heldElsewhere(t *testing.T) (holder, page *machine, room Room) {
	t.Helper()
	holder, page, _ = twoPasskeyMachines(t)
	room = foundAndSay(t, holder, "SAID ON THE MACHINE THAT HOLDS THE ROOM")
	holder.d.exchangeSelfLists()
	page.d.exchangeSelfLists()
	if _, ok := page.d.members.RoomByID(room.RoomID); ok {
		t.Fatal("the page's machine holds the room")
	}
	return holder, page, room
}

func machineKeyOf(m *machine) string { return relayKey(m.d.id.private.Public().(ed25519.PublicKey)) }

func sessionOf(hash [32]byte) string { return base64.RawURLEncoding.EncodeToString(hash[:]) }

// readSignedBy signs q with m's machine key, as signRoomRead does, whatever q says.
func readSignedBy(m *machine, q roomReadRequest) roomReadRequest {
	q.Signature = signID(m.d.id.private, q.signingBytes())
	return q
}

func TestAReadRequestOpensOnlyItsSessionAndOnlyUntilItExpires(t *testing.T) {
	holder, page, room := heldElsewhere(t)
	now := time.Now()
	hash := [32]byte{1, 2, 3}
	q, err := page.d.signRoomRead(roomReadAsk{Room: room.RoomName, Machine: machineKeyOf(holder), Session: sessionOf(hash)}, now)
	if err != nil {
		t.Fatalf("the page's machine did not sign a read of a room its user's other machine holds: %v", err)
	}
	if exp, _ := time.Parse(time.RFC3339, q.Expires); exp.Sub(now) > roomReadFor+time.Second {
		t.Fatalf("the request lasts until %s, more than %s", q.Expires, roomReadFor)
	}
	holder.use(t)
	if got, err := holder.d.checkRoomRead(*q, hash, now); err != nil || got.RoomID != room.RoomID {
		t.Fatalf("the machine that holds the room refused the request: %v", err)
	}
	if _, err := holder.d.checkRoomRead(*q, [32]byte{9}, now); err == nil {
		t.Error("a request signed for one session opened another")
	}
	if _, err := holder.d.checkRoomRead(*q, hash, now.Add(roomReadFor)); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("an expired request was answered with %v", err)
	}
	longer := *q
	longer.Expires = now.Add(time.Hour).UTC().Format(time.RFC3339)
	if _, err := holder.d.checkRoomRead(longer, hash, now); err == nil {
		t.Error("a request whose expiry was moved after signing was taken")
	}
	if _, err := holder.d.checkRoomRead(readSignedBy(page, longer), hash, now); err == nil || !strings.Contains(err.Error(), "longer") {
		t.Errorf("a request signed to last an hour was answered with %v", err)
	}
	other := readSignedBy(page, roomReadRequest{User: q.User, Signer: q.Signer, Machine: q.Machine, Room: "no-such-room",
		Session: q.Session, Expires: q.Expires})
	if _, err := holder.d.checkRoomRead(other, hash, now); err == nil {
		t.Error("a request for a room the machine does not hold was taken")
	}
	if _, err := page.d.signRoomRead(roomReadAsk{Room: room.RoomName, Machine: machineKeyOf(page), Session: sessionOf(hash)}, now); err == nil {
		t.Error("the page's machine signed a read of itself")
	}
}

func TestAnEnclaveIsNeitherSignedForNorReadFromAnotherMachine(t *testing.T) {
	holder, page, _ := heldElsewhere(t)
	holder.use(t)
	enclave, err := holder.d.FoundRoom(false, true)
	if err != nil {
		t.Fatal(err)
	}
	holder.d.exchangeSelfLists()
	page.d.exchangeSelfLists()
	now := time.Now()
	hash := [32]byte{4}
	if _, err := page.d.signRoomRead(roomReadAsk{Room: enclave.RoomName, Machine: machineKeyOf(holder), Session: sessionOf(hash)}, now); err == nil || !strings.Contains(err.Error(), "enclave") {
		t.Fatalf("the page's machine answered a read of an enclave with %v", err)
	}
	q := readSignedBy(page, roomReadRequest{User: page.d.id.User, Signer: page.d.id.PeerID, Machine: holder.d.id.PeerID,
		Room: enclave.RoomID, Session: sessionOf(hash), Expires: now.Add(roomReadFor).UTC().Format(time.RFC3339)})
	holder.use(t)
	if _, err := holder.d.checkRoomRead(q, hash, now); err == nil || !strings.Contains(err.Error(), "enclave") {
		t.Fatalf("the machine that holds an enclave answered a read of it with %v", err)
	}
	page.use(t)
	list, err := page.d.roomSummaries()
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, s := range list {
		if s.RoomID == enclave.RoomID {
			listed = true
			if !s.Elsewhere || !s.Enclave || len(s.Machines) != 1 || s.Machines[0].Name != "laptop" {
				t.Errorf("the page lists the enclave as %+v, not as an enclave on the laptop", s)
			}
		}
	}
	if !listed {
		t.Error("the page does not list the enclave its user's other machine holds")
	}
	if page.d.readsElsewhere(enclave.RoomName) {
		t.Error("the page's machine serves a page that reads the enclave")
	}
}

func TestAReadRequestFromAMachineNotOfTheUserIsRefused(t *testing.T) {
	holder, page, room := heldElsewhere(t)
	stranger := newMachine(t)
	makePasskeyUser(t, stranger, newSoftPasskey(t))
	now := time.Now()
	hash := [32]byte{5}
	base := roomReadRequest{User: holder.d.id.User, Machine: holder.d.id.PeerID, Room: room.RoomID,
		Session: sessionOf(hash), Expires: now.Add(roomReadFor).UTC().Format(time.RFC3339)}
	holder.use(t)
	for _, c := range []struct {
		what string
		q    roomReadRequest
	}{
		{"another user's machine, naming this user", func() roomReadRequest { q := base; q.Signer = stranger.d.id.PeerID; return readSignedBy(stranger, q) }()},
		{"another user's machine, naming its own user", func() roomReadRequest {
			q := base
			q.User, q.Signer = stranger.d.id.User, stranger.d.id.PeerID
			return readSignedBy(stranger, q)
		}()},
		{"a key the user never certified", func() roomReadRequest {
			pub, priv, _ := ed25519.GenerateKey(nil)
			q := base
			q.Signer = PeerIDFromPublic(pub)
			q.Signature = signID(priv, q.signingBytes())
			return q
		}()},
	} {
		if _, err := holder.d.checkRoomRead(c.q, hash, now); err == nil {
			t.Errorf("a request from %s was taken", c.what)
		}
	}
	if _, err := holder.d.checkRoomRead(readSignedBy(page, func() roomReadRequest { q := base; q.Signer = page.d.id.PeerID; return q }()), hash, now); err != nil {
		t.Fatalf("the same request from the user's own machine was refused: %v", err)
	}
}

// A cloud session's page reads only the rooms its daemon holds (D-382, a passkey user's cloud
// session's link opens a page on their domain that reads the room and signs the session's joining),
// so its daemon signs no read of a room held elsewhere.
func TestACloudSessionsDaemonSignsNoReadOfARoomHeldElsewhere(t *testing.T) {
	holder, page, room := heldElsewhere(t)
	ask := roomReadAsk{Room: room.RoomName, Machine: machineKeyOf(holder), Session: sessionOf([32]byte{6})}
	if _, err := page.d.signRoomRead(ask, time.Now()); err != nil {
		t.Fatalf("the page's machine did not sign the read before it was a cloud session's: %v", err)
	}
	page.d.cloudEnv = true
	if _, err := page.d.signRoomRead(ask, time.Now()); err == nil || !strings.Contains(err.Error(), "cloud session") {
		t.Fatalf("a cloud session's daemon answered a read of a room held elsewhere with %v", err)
	}
}

// A cloud session's daemon is never read from, so it refuses a read request that would
// otherwise open a session to a room it holds.
func TestACloudSessionsDaemonRefusesARequestToReadItsRoom(t *testing.T) {
	holder, page, room := heldElsewhere(t)
	now := time.Now()
	hash := [32]byte{7}
	q, err := page.d.signRoomRead(roomReadAsk{Room: room.RoomName, Machine: machineKeyOf(holder), Session: sessionOf(hash)}, now)
	if err != nil {
		t.Fatal(err)
	}
	holder.use(t)
	if _, err := holder.d.checkRoomRead(*q, hash, now); err != nil {
		t.Fatalf("the machine that holds the room refused the request before it was a cloud session's: %v", err)
	}
	holder.d.cloudEnv = true
	if _, err := holder.d.checkRoomRead(*q, hash, now); err == nil || !strings.Contains(err.Error(), "cloud session") {
		t.Fatalf("a cloud session's daemon answered a request to read its room with %v", err)
	}
}

// The page's machine lists the room as held on the other machine, and a page reads it there through
// the relay: through its daemon's own dial at /relay/dial, as the daemon's page does, with the
// request its machine signs, and nothing but that room.
func TestAPageReadsARoomItsMachineDoesNotHoldFromTheMachineThatDoes(t *testing.T) {
	_, _, base := useTestRelay(t)
	holder, page, room := heldElsewhere(t)
	second := foundAndSay(t, holder, "SAID IN ANOTHER ROOM")
	holder.use(t)
	rl := listenRelay(base, holder.d.id.private, true)
	t.Cleanup(func() { _ = rl.Close() })
	go holder.d.ServeReads(rl.View())
	<-rl.first

	page.use(t)
	list, err := page.d.roomSummaries()
	if err != nil {
		t.Fatal(err)
	}
	var listed *roomSummary
	for i := range list {
		if list[i].RoomID == room.RoomID {
			listed = &list[i]
		}
	}
	if listed == nil || !listed.Elsewhere || listed.Enclave || len(listed.Machines) != 1 || listed.Machines[0].Key != machineKeyOf(holder) || listed.Machines[0].Name != "laptop" {
		t.Fatalf("the page's machine lists the room as %+v", listed)
	}
	if !page.d.readsElsewhere(room.RoomName) {
		t.Fatal("the page's machine serves no page for the room")
	}

	// The daemon's page reaches the relay only through the daemon, which takes a dial from its own
	// page alone.
	local := freeAddr(t)
	t.Setenv("COGMER_ADDR", local)
	ln, err := net.Listen("tcp", local)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: page.d.LocalHandler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dial := "ws://" + local + "/relay/dial?" + url.Values{"key": {machineKeyOf(holder)}, "proto": {relayProtoNoise}}.Encode()
	if _, _, err := websocket.Dial(ctx, dial, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://elsewhere.example"}}}); err == nil {
		t.Fatal("the daemon carried a dial for a page of another origin")
	}
	ws, _, err := websocket.Dial(ctx, dial, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://" + local}}})
	if err != nil {
		t.Fatalf("the daemon's own page could not dial through it: %v", err)
	}
	s := openPageSession(t, ctx, ws, holder.d.id.private.Public().(ed25519.PublicKey))

	var ans roomReadAnswer
	page.local(t, "/room/read", roomReadAsk{Room: room.RoomName, Machine: machineKeyOf(holder), Session: sessionOf(s.hash)}, &ans)
	if ans.Error != "" || ans.Request == nil {
		t.Fatalf("the page's machine signed no request: %+v", ans)
	}
	line, _ := json.Marshal(ans.Request)
	s.line("read " + string(line))
	if status, body := s.reply(); status != "200" {
		t.Fatalf("the machine that holds the room refused the read: %s %s", status, body)
	}
	if status, body := s.get("/snapshot?room=" + url.QueryEscape(room.RoomName)); status != "200" || !bytes.Contains(body, []byte("SAID ON THE MACHINE THAT HOLDS THE ROOM")) {
		t.Fatalf("the page read the room as %s %.200s", status, body)
	}
	for _, path := range []string{"/snapshot?room=" + url.QueryEscape(second.RoomName), "/rooms", "/export?room=" + url.QueryEscape(room.RoomName)} {
		if status, body := s.get(path); status == "200" {
			t.Errorf("a session that reads one room was answered %s for %s: %.200s", status, path, body)
		}
	}

	// The same request opens no other session.
	other, _, err := websocket.Dial(ctx, base+"/dial?"+url.Values{"key": {machineKeyOf(holder)}, "proto": {relayProtoNoise}}.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s2 := openPageSession(t, ctx, other, holder.d.id.private.Public().(ed25519.PublicKey))
	s2.line("read " + string(line))
	if status, _ := s2.reply(); status == "200" {
		t.Error("a request signed for one session opened another")
	}
}

// The page of a room another machine holds is the room page with the scripts that read it there,
// under a policy that runs the daemon's own scripts and nothing from anywhere else.
func TestTheDaemonServesThePageOfARoomAnotherMachineHolds(t *testing.T) {
	_, page, room := heldElsewhere(t)
	r := httptest.NewRequest(http.MethodGet, "/room/"+url.PathEscape(room.RoomName), nil)
	w := httptest.NewRecorder()
	page.d.LocalRoutes().ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `<script src="/script/elsewhere-page.js"></script>`) {
		t.Fatalf("the page of the room is %d %.200s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Security-Policy"); got != roomElsewherePolicy {
		t.Errorf("the page's policy is %q", got)
	}
	for _, name := range []string{"poll.js", "elsewhere-page.js", "elsewhere.js", "relay-client.js"} {
		w := httptest.NewRecorder()
		page.d.LocalRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/script/"+name, nil))
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
			t.Errorf("/script/%s is %d %s", name, w.Code, w.Header().Get("Content-Type"))
		}
	}
	w = httptest.NewRecorder()
	page.d.LocalRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/script/web.go", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("/script/ served a file that is no script: %d", w.Code)
	}
}

// The page's code in web/view/elsewhere.js reads a room held elsewhere in Node, against the daemon of
// the page's machine, which lists the room and signs the request, and the machine that holds it,
// through the relay. It needs Node, which a machine that builds cogmer need not have, and skips
// without it.
func TestThePageReadsARoomHeldElsewhereInNode(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Node")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	base, local, room := servedElsewhere(t)
	cmd := exec.Command(node, "--test", "--test-reporter=tap", "elsewhere.test.mjs")
	cmd.Dir = filepath.Join("..", "..", "web", "view")
	cmd.Env = append(os.Environ(),
		"COGMER_TEST_RELAY="+base,
		"COGMER_TEST_PAGE=http://"+local,
		"COGMER_TEST_ROOM="+room.RoomName,
		"COGMER_TEST_TEXT=SAID ON THE MACHINE THAT HOLDS THE ROOM")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 2") {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// servedElsewhere is heldElsewhere with the machine that holds the room registered with a test relay
// and answering pages' dials there, and the page's machine serving its page on loopback. It gives the
// relay, the page's machine's address and the room.
func servedElsewhere(t *testing.T) (relay, local string, room Room) {
	t.Helper()
	_, _, relay = useTestRelay(t)
	holder, page, room := heldElsewhere(t)
	holder.use(t)
	rl := listenRelay(relay, holder.d.id.private, true)
	t.Cleanup(func() { _ = rl.Close() })
	go holder.d.ServeReads(rl.View())
	<-rl.first
	page.use(t)
	local = freeAddr(t)
	t.Setenv("COGMER_ADDR", local)
	ln, err := net.Listen("tcp", local)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: page.d.LocalHandler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return relay, local, room
}

// A machine of the user's own that is given a cloud value ignores it and stays wholly the machine it
// is, so it still answers a read request for a room it holds and still signs one for its page,
// whether or not the value reads.
func TestAMachineGivenACloudValueStillAnswersAReadOfARoomItHolds(t *testing.T) {
	holder, page, p := twoPasskeyMachines(t)
	cloudPasskeys.Store(holder, p)
	room := foundAndSay(t, holder, "SAID ON THE MACHINE THAT HOLDS THE ROOM")
	holder.d.exchangeSelfLists()
	page.d.exchangeSelfLists()
	value := addCloudEnv(t, holder, "web")
	now, hash := time.Now(), [32]byte{8}
	ask := roomReadAsk{Room: room.RoomName, Machine: machineKeyOf(holder), Session: sessionOf(hash)}
	q, err := page.d.signRoomRead(ask, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, value string }{
		{"a value that does not read", value[:len(value)-20]},
		{"a value that reads", value},
	} {
		page.use(t)
		page.d.startCloud(c.value)
		if _, err := page.d.signRoomRead(ask, now); err != nil {
			t.Errorf("given %s, the page's machine signed no read: %v", c.name, err)
		}
		holder.use(t)
		holder.d.startCloud(c.value)
		if holder.d.isCloudSession() || holder.d.cloudPageOnly() {
			t.Errorf("given %s, a machine of the user's own counts as a cloud session's", c.name)
		}
		if _, err := holder.d.checkRoomRead(*q, hash, now); err != nil {
			t.Errorf("given %s, the machine that holds the room refused a read of it: %v", c.name, err)
		}
	}
}
