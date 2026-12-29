//go:build chrome

package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A cloud task prints a link that opens its page on the user's domain in Chrome,
// which reaches the task through the domain's relay and asks the user to approve it and the room its
// create founds. One tap of the user's passkey, Chrome's own navigator.credentials.get, certifies the
// task's key, approves the room and signs the browser in: the task then speaks for the user, the
// create the user asked for runs, the page opens the room it created with no second tap, and the
// user's laptop takes the task in that room (D-388, a command in a cloud task with no identity runs
// once the user approves the task on the link it prints; D-386, a cloud task is certified by one
// passkey assertion that also approves it for its first room; D-460, one passkey tap approves a cloud
// task and signs in the browser that approves it).
func TestChromeApprovesACloudTaskAndItsRoomWithOneTap(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	user := a.d.id.User
	c := pendingTask(t)
	_, _, base := useTestRelay(t)
	l := listenRelay(base, c.d.id.private, true)
	t.Cleanup(func() { _ = l.Close() })
	c.d.viewKey = l.key
	go c.d.ServeView(l.View())
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the task did not register with the relay")
	}
	realLookup, realRun := taskLookup, runTaskCommand
	t.Cleanup(func() { taskLookup, runTaskCommand = realLookup, realRun })
	credential := b64Strict.EncodeToString([]byte("the user's passkey"))
	taskLookup = func(_ *Daemon, cred string) ([]filedChain, error) {
		if cred != credential {
			return nil, errNoFiling
		}
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	// The daemon runs the user's create as the command would, which founds the room with the nonce
	// the passkey's record names.
	runTaskCommand = func(in taskIntent, env []string) (string, error) {
		nonce, _ := base64.RawURLEncoding.DecodeString(in.Founds)
		room, err := c.d.foundRoom(false, false, nonce, nil)
		if err != nil {
			return err.Error(), err
		}
		if err := c.d.members.BindSession(in.Session, room.RoomID); err != nil {
			return err.Error(), err
		}
		return "created " + room.RoomName, nil
	}

	var res taskIntentResponse
	const back = "https://claude.ai/code/session_016Ntj2bJW4V6zcN36dYFFMU"
	c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "create", Session: "the-session", Host: "claude", Back: back}}, &res)
	if res.Error != "" || !strings.HasPrefix(res.URL, signBase(testDomain)+cloudPagePath+"#") {
		t.Fatalf("the command was answered %+v", res)
	}
	site := newCloudPageSite(t, base)
	// The steps for a computer of one's own name the marketplace the domain publishes (D-468, each
	// domain publishes the distribution its users install from beside the newest release's version).
	serveReleaseDocument(t, testReleaseDocument)
	b := openChrome(t, site)
	b.importPasskey(p.key, credential, "cloud-user")
	b.open(res.URL)
	b.waitFor("the panel asking to approve the task and its room",
		`document.body.innerText.includes("This cloud session asks to speak for you, and to create a new room.")`+
			` && document.body.innerText.includes("Approve only a link that your own session printed for you.")`+
			` && document.body.innerText.includes("This browser shows your cloud session’s rooms, with no tap of its own")`+
			` && document.body.innerText.includes("signed together with one tap") && !document.body.innerText.includes("two taps")`+
			// The heading says the room is new, so the task's card has no room line.
			` && !/(^|\n)Room(:|\n)/.test(document.body.innerText)`)
	// A browser that remembers no user leads with a hosted machine, and a computer of the user's own
	// is a smaller link beneath it that says what changes (D-390).
	b.waitFor("the hosted machine as the main button and a computer of one's own beneath it",
		`document.body.innerText.includes("Get a hosted machine") && document.body.innerText.includes("Use a computer of my own")`+
			` && document.body.innerText.includes("no operator holds your rooms")`)
	b.click("the link for a computer of one's own", `//a[normalize-space()="Use a computer of my own"]`)
	b.waitFor("the steps for a computer of one's own, naming the domain's marketplace",
		`document.body.innerText.includes(`+jsString("/plugin marketplace add "+testMarketplace+"\n/plugin install cogmer@blue-rocket")+`)`)
	b.click("the panel's button", `//button[normalize-space()="I have a cogmer passkey: approve with it"]`)
	// The one tap signed this browser in, so the page opens the room the task created and says in its
	// own words, not the command's, that it is ready, with the way back to the task.
	b.waitFor("the room the task created, open with the line that it is ready",
		`location.hash.includes("r=") && document.body.innerText.includes("Done. Your room ") && document.body.innerText.includes("is ready, and this session is in it.")`+
			` && !document.body.innerText.includes("created ") && !document.body.innerText.includes("Sign in with my passkey")`+
			` && !!document.querySelector('a[href="`+back+`"]') && document.body.innerText.includes("Go back to your session in Claude to carry on.")`+
			` && document.body.innerText.includes("Invite a colleague by link") && !document.body.innerText.includes("Pick a room from the list")`)

	c.d.mu.Lock()
	id := *c.d.id
	c.d.mu.Unlock()
	if id.User != user || id.Chain.Task == nil || id.Chain.Task.Founds == "" {
		t.Fatalf("the task's identity is %+v", id)
	}
	cd, _ := b64Strict.DecodeString(id.Chain.Task.Assertion.ClientDataJSON)
	var client struct{ Type, Origin string }
	if json.Unmarshal(cd, &client) != nil || client.Type != "webauthn.get" || client.Origin != signBase(testDomain) {
		t.Errorf("Chrome's client data for the task's certificate is %s", cd)
	}
	if held, err := webauthnUses(b); err != nil || held != 1 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 1, the approval that signs the browser in (%v)", held, err)
	}
	if id.Chain.Task.Assertion.Approval == nil {
		t.Error("the task's certificate was signed with no approval record naming the browser's sign-in")
	}
	nonce, _ := base64.RawURLEncoding.DecodeString(id.Chain.Task.Founds)
	room := RoomIDFor(user, nonce)
	if _, err := c.d.members.FindRoom(room); err != nil {
		t.Fatalf("the task holds no room it created: %v", err)
	}
	link, err := a.d.members.checkLiveChain(user, id.PeerID, *id.Chain, time.Now())
	if err != nil {
		t.Fatalf("the user's laptop refused the task: %v", err)
	}
	if err := a.d.members.checkJoined(user, link, id.Chain, room); err != nil {
		t.Errorf("the user's laptop refused the task in the room it created: %v", err)
	}
}

// A task that joins a room by its name is approved for that room with one tap in Chrome when the
// browser remembers the user: the page asks the user's laptop, which it remembers, for the room's
// identifier through the relay before the tap, shows the room, and the one assertion names it (D-403,
// a task's page that joins a room by its name reads the room's identifier from one of the user's
// machines before the tap).
func TestChromeApprovesATaskThatJoinsARoomByItsNameWithOneTap(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	user := a.d.id.User
	const room, name = "room-of-blue-fox", "blue-fox"
	if err := a.d.members.RecordRoomOnList(a.d.id, room, name, withMachine(a.d.id.PeerID)); err != nil {
		t.Fatal(err)
	}
	c := pendingTask(t)
	_, _, base := useTestRelay(t)
	for _, m := range []*machine{a, c} {
		l := listenRelay(base, m.d.id.private, true)
		t.Cleanup(func() { _ = l.Close() })
		if m == c {
			c.d.viewKey = l.key
			go c.d.ServeView(l.View())
		} else {
			go a.d.ServeReads(l.View())
		}
		select {
		case <-l.first:
		case <-time.After(5 * time.Second):
			t.Fatal("a machine did not register with the relay")
		}
	}
	realLookup, realRun := taskLookup, runTaskCommand
	t.Cleanup(func() { taskLookup, runTaskCommand = realLookup, realRun })
	credential := a.d.id.Passkey
	taskLookup = func(_ *Daemon, cred string) ([]filedChain, error) {
		if cred != credential {
			return nil, errNoFiling
		}
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	ran := make(chan []string, 1)
	runTaskCommand = func(in taskIntent, env []string) (string, error) {
		select {
		case ran <- env:
		default:
		}
		return "joined " + name, nil
	}

	var res taskIntentResponse
	c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "join", Args: []string{name}, RoomName: name, Session: "the-session", Host: "claude"}}, &res)
	if res.Error != "" {
		t.Fatalf("the command was answered %+v", res)
	}
	site := newCloudPageSite(t, base)
	b := openChrome(t, site)
	b.importPasskey(p.key, credential, "cloud-user")
	b.open(res.URL)
	known, _ := json.Marshal(map[string]any{"user": user, "credential": credential, "machines": []string{a.d.id.PeerID}})
	if _, err := eval[any](b, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	b.waitFor("the panel asking to approve the task for the room it found",
		`document.body.innerText.includes("This cloud session asks to speak for you, and to join the room `+name+`.")`+
			` && document.body.textContent.includes("`+room+`") && !document.body.innerText.includes("`+room+`")`+
			` && document.body.innerText.includes("Room: `+name+`") && document.body.innerText.includes("Technical details")`)
	b.click("the panel's button", `//button[normalize-space()="Approve this session with my passkey"]`)
	b.waitFor("the page saying the task is approved, with no second tap asked for",
		`document.body.innerText.includes("Approved.") && !document.body.innerText.includes("Sign in with my passkey")`)

	c.d.mu.Lock()
	id := *c.d.id
	c.d.mu.Unlock()
	if id.User != user || id.Chain.Task == nil || id.Chain.Task.Room != room {
		t.Fatalf("the task's identity is %+v", id)
	}
	if held, err := webauthnUses(b); err != nil || held != 1 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 1, the one tap (%v)", held, err)
	}
	link, err := a.d.members.checkLiveChain(user, id.PeerID, *id.Chain, time.Now())
	if err != nil {
		t.Fatalf("the user's laptop refused the task: %v", err)
	}
	if err := a.d.members.checkJoined(user, link, id.Chain, room); err != nil {
		t.Errorf("the user's laptop refused the task in the room the one tap approved: %v", err)
	}
}

// A browser that remembers a passkey its authenticator no longer holds names that passkey to Chrome
// on the first press of the task's button, which fails, and the page says in plain words to press
// again. The second press names no passkey, so Chrome's authenticator offers the passkey it holds,
// whose one assertion approves the task, and the browser then remembers that passkey (D-389, a task
// finds its user and the user's machines from the domain's copy of chains and from what the browser
// on the domain remembers).
func TestChromeApprovesACloudTaskOnTheSecondPressWhenTheRememberedPasskeyIsGone(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	user := a.d.id.User
	c := pendingTask(t)
	_, _, base := useTestRelay(t)
	l := listenRelay(base, c.d.id.private, true)
	t.Cleanup(func() { _ = l.Close() })
	c.d.viewKey = l.key
	go c.d.ServeView(l.View())
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the task did not register with the relay")
	}
	realLookup, realRun := taskLookup, runTaskCommand
	t.Cleanup(func() { taskLookup, runTaskCommand = realLookup, realRun })
	credential := b64Strict.EncodeToString([]byte("the user's passkey"))
	gone := b64Strict.EncodeToString([]byte("a passkey this phone lost"))
	taskLookup = func(_ *Daemon, cred string) ([]filedChain, error) {
		if cred != credential {
			return nil, errNoFiling
		}
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	runTaskCommand = func(in taskIntent, env []string) (string, error) { return "", nil }

	var res taskIntentResponse
	c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "start", Session: "the-session", Host: "claude"}}, &res)
	if res.Error != "" || !strings.HasPrefix(res.URL, signBase(testDomain)+cloudPagePath+"#") {
		t.Fatalf("the command was answered %+v", res)
	}
	site := newCloudPageSite(t, base)
	b := openChrome(t, site)
	b.importPasskey(p.key, credential, "cloud-user")
	b.open(res.URL)
	known, _ := json.Marshal(map[string]any{"user": user, "credential": gone, "machines": []string{}})
	if _, err := eval[any](b, `localStorage.setItem("cogmer.known", `+jsString(string(known))+`); location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	const button = `//button[normalize-space()="Approve this session with my passkey"]`
	b.waitFor("the panel asking to approve the task", `[...document.querySelectorAll("button")].some((x) => x.innerText.trim() === "Approve this session with my passkey" && !x.disabled && x.offsetParent)`)
	b.click("the panel's button", button)
	b.waitFor("the line that the passkey did not answer, with no error's own words",
		`document.body.innerText.includes("your passkey did not answer. Press the button again to choose your cogmer passkey.")`+
			` && !document.body.innerText.includes("NotAllowedError")`)
	if held, err := webauthnUses(b); err != nil || held != 0 {
		t.Fatalf("Chrome's authenticator gave %d assertions for a passkey it does not hold (%v)", held, err)
	}
	b.waitFor("the button ready for a second press", `[...document.querySelectorAll("button")].some((x) => x.innerText.trim() === "Approve this session with my passkey" && !x.disabled)`)
	b.click("the panel's button again", button)
	b.waitFor("the page saying the task is approved", `document.body.innerText.includes("Approved.")`)

	c.d.mu.Lock()
	id := *c.d.id
	c.d.mu.Unlock()
	if id.User != user || id.Chain.Task == nil {
		t.Fatalf("the task's identity is %+v", id)
	}
	if held, err := webauthnUses(b); err != nil || held != 1 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 1, the second press (%v)", held, err)
	}
	kept, err := eval[string](b, `localStorage.getItem("cogmer.known")`)
	if err != nil || !strings.Contains(kept, `"credential":"`+strings.TrimRight(strings.NewReplacer("+", "-", "/", "_").Replace(credential), "=")+`"`) || strings.Contains(kept, "unanswered") {
		t.Errorf("the browser remembers %s after the passkey it holds answered (%v)", kept, err)
	}
}
