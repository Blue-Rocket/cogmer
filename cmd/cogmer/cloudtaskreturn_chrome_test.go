//go:build chrome

package main

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

// cloudTaskForChrome is a cloud task with no identity, registered with a test relay, whose page is
// served by a site that reaches it through that relay, and whose create founds the room with the
// nonce its passkey's record names, as the command would. It gives the task, the site and the link
// the task's command printed, whose way back is back.
func cloudTaskForChrome(t *testing.T, back string) (*machine, *chromeSite, string) {
	t.Helper()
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
	// The domain's copy of chains holds nothing for a user who has just made their passkey.
	taskLookup = func(*Daemon, string) ([]filedChain, error) { return nil, errNoFiling }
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
	c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "create", Session: "the-session", Host: "claude", Back: back}}, &res)
	if res.Error != "" || !strings.HasPrefix(res.URL, signBase(testDomain)+cloudPagePath+"#") {
		t.Fatalf("the command was answered %+v", res)
	}
	return c, newCloudPageSite(t, base), res.URL
}

// A user new to cogmer opens their cloud task's link in a private window, chooses a hosted machine,
// and makes their passkey on the signing page, whose first run signs the task's approval and this
// browser's sign-in in the same tap that signs their new machine (D-390, the cloud task's page offers
// a user with no passkey a hosted machine or a computer of their own, and returns to the task after a
// hosted sign-up), as one tap approves a task and signs in the browser that approves it (D-460, one
// passkey tap approves a cloud task and signs in the browser that approves it). The task's page opened
// again at #resume, after the task has named a later expiry, sends the
// task that approval with no tap, opens the room the task created and is signed in: the passkey was
// made once and used once (D-386, a cloud task is certified by one passkey assertion that also
// approves it for its first room).
func TestChromeAHostedSignUpApprovesTheTaskItLeftWithNoFurtherTap(t *testing.T) {
	const back = "https://claude.ai/code/session_016Ntj2bJW4V6zcN36dYFFMU"
	c, site, link := cloudTaskForChrome(t, back)
	b := openChrome(t, site)
	b.open(link)
	b.waitFor("the hosted machine as the page's main button", `[...document.querySelectorAll("button")].some((x) => x.innerText.trim() === "Get a hosted machine" && x.offsetParent)`)
	b.click("the hosted machine's button", `//button[normalize-space()="Get a hosted machine"]`)
	account := "https://account." + testDomain
	b.waitFor("the account service's sign-up", `location.origin === `+jsString(account))
	frag, err := eval[string](b, `location.hash.slice(1)`)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery(frag)
	resume := signBase(testDomain) + cloudPagePath + "#resume"
	if q.Get("return") != resume {
		t.Fatalf("the page sent the sign-up the return %q, want %q", q.Get("return"), resume)
	}

	// The new hosted machine's page sends the user to the signing page to make the passkey, with the
	// custody record of the machine for the first run to sign.
	h := newMachine(t)
	templates, _ := json.Marshal([]any{NewCustody("", h.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted)})
	machinePage := "https://abc." + testDomain + "/"
	b.open(signBase(testDomain) + "/sign/#" + url.Values{"mode": {"create"}, "name": {"Ada"}, "return": {machinePage},
		"templates": {base64.RawURLEncoding.EncodeToString(templates)}}.Encode())
	b.click("the signing page's button", `//button[@id="go" and normalize-space()="Make my passkey"]`)
	b.waitFor("the first run's cards, with the task and this browser among them",
		`document.body.innerText.includes("your cloud session with its new room") && document.body.innerText.includes("this browser showing the session’s rooms")`)
	b.click("the signing page's button", `//button[@id="go" and normalize-space()="Sign with my passkey"]`)
	b.waitFor("the new machine's page", `location.origin === `+jsString(strings.TrimSuffix(machinePage, "/")))

	// The task names a new expiry each time the page asks, a second apart at the least.
	time.Sleep(1100 * time.Millisecond)
	b.open(resume)
	b.waitFor("the room the task created, open with the line that it is ready, with no tap asked for",
		atTheRoomsAddress+` && document.body.innerText.includes("Done. Your room ") && document.body.innerText.includes("is ready, and this session is in it.")`+
			` && !document.body.innerText.includes("Sign in with my passkey") && !document.body.innerText.includes("Approve this session with my passkey")`)

	c.d.mu.Lock()
	id := *c.d.id
	c.d.mu.Unlock()
	if id.User == "" || id.Chain.Task == nil || id.Chain.Task.Founds == "" || id.Chain.Task.Assertion == nil || id.Chain.Task.Assertion.FirstRun == nil {
		t.Fatalf("the task does not hold the first run's approval: %+v", id)
	}
	if signedIn, err := eval[bool](b, `window.cogmerView && typeof window.cogmerView.connDown === 'function' && !document.body.innerText.includes("Sign in with my passkey")`); err != nil || !signedIn {
		t.Errorf("the page is not signed in (%v)", err)
	}
	kept, err := eval[string](b, `localStorage.getItem("cogmer.pendingApproval") || ""`)
	if err != nil || kept != "" {
		t.Errorf("the browser still keeps the approval it sent: %q (%v)", kept, err)
	}
	b.mu.Lock()
	made, used := b.made, b.used
	b.mu.Unlock()
	if made != 1 || used != 1 {
		t.Errorf("Chrome's authenticator made %d passkeys and gave %d assertions, want 1 and 1: the passkey and the first run's one tap", made, used)
	}
}

// atTheRoomsAddress is a page expression that is true once the task's page has loaded again at the
// address of the room the task created. The page that saw the command complete moves its address to
// the room's, which changes only the fragment, and loads again from the hashchange, so until then it
// still shows the line that the room is ready, and a check made on it meanwhile reads a page that is
// going away.
const atTheRoomsAddress = `(!!window.cogmerView && window.cogmerView.room !== "" && location.hash.includes("r="))`

// asleepNote is a page expression that is true when the task's page says calmly that the user
// approved and the session is asleep, with no red text, no error's own words and no banner.
var asleepNote = noteSaying("Approved.")

// noteSaying is a page expression that is true when the session's page says calmly, after first, the
// word for the step the passkey signed, that the session is asleep and the page finishes by itself,
// with no red text, no error's own words and no banner.
func noteSaying(first string) string {
	return `(() => {
	const text = document.body.innerText;
	const note = [...document.querySelectorAll("p")].find((p) => p.offsetParent && p.innerText.startsWith(` + jsString(first+" Your session is asleep, as sessions are when they’re idle. Send it any message in Claude, such as “continue”, and this page finishes by itself.") + `));
	const banner = document.getElementById("cogmerCloudBanner");
	return !!note && getComputedStyle(note).color !== "rgb(164, 0, 0)" && (!banner || banner.hidden) &&
		!/connection closed|Error|did not answer|404|not approved|not signed in/.test(text);
})()`
}

// wake has the relay take dials to the task again, as when its container resumes.
func wake(site *chromeSite) {
	site.mu.Lock()
	site.asleep = false
	site.mu.Unlock()
}

// A user new to cogmer whose cloud task falls asleep before they finish making their passkey returns
// to the task's page, which says calmly that the task is approved and asleep, and sends the approval
// the first run signed by itself once the task wakes, with no tap of its own (D-386, a cloud task is
// certified by one passkey assertion that also approves it for its first room). The relay refuses a
// dial to the task meanwhile (D-337, the relay refuses a dial to a key no machine has registered at
// once, and holds no dial).
func TestChromeAFirstRunsApprovalReachesATaskThatWasAsleepWithNoFurtherTap(t *testing.T) {
	c, site, link := cloudTaskForChrome(t, "")
	b := openChrome(t, site)
	b.open(link)
	b.waitFor("the hosted machine as the page's main button", `[...document.querySelectorAll("button")].some((x) => x.innerText.trim() === "Get a hosted machine" && x.offsetParent)`)
	b.click("the hosted machine's button", `//button[normalize-space()="Get a hosted machine"]`)
	b.waitFor("the account service's sign-up", `location.origin === `+jsString("https://account."+testDomain))
	h := newMachine(t)
	templates, _ := json.Marshal([]any{NewCustody("", h.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted)})
	machinePage := "https://abc." + testDomain + "/"
	b.open(signBase(testDomain) + "/sign/#" + url.Values{"mode": {"create"}, "name": {"Ada"}, "return": {machinePage},
		"templates": {base64.RawURLEncoding.EncodeToString(templates)}}.Encode())
	b.click("the signing page's button", `//button[@id="go" and normalize-space()="Make my passkey"]`)
	b.waitFor("the first run's cards, with the task among them", `document.body.innerText.includes("your cloud session with its new room")`)
	site.pause()
	b.click("the signing page's button", `//button[@id="go" and normalize-space()="Sign with my passkey"]`)
	b.waitFor("the new machine's page", `location.origin === `+jsString(strings.TrimSuffix(machinePage, "/")))

	b.open(signBase(testDomain) + cloudPagePath + "#resume")
	b.waitFor("the note that the task is approved and asleep", asleepNote)
	wake(site)
	b.waitFor("the room the task created, open with the line that it is ready",
		atTheRoomsAddress+` && document.body.innerText.includes("Done. Your room ") && document.body.innerText.includes("is ready, and this session is in it.")`)
	c.d.mu.Lock()
	id := *c.d.id
	c.d.mu.Unlock()
	if id.User == "" || id.Chain.Task == nil || id.Chain.Task.Assertion == nil || id.Chain.Task.Assertion.FirstRun == nil {
		t.Fatalf("the task does not hold the first run's approval: %+v", id)
	}
	b.mu.Lock()
	made, used := b.made, b.used
	b.mu.Unlock()
	if made != 1 || used != 1 {
		t.Errorf("Chrome's authenticator made %d passkeys and gave %d assertions, want 1 and 1: the passkey and the first run's one tap", made, used)
	}
}

// returningUserTask is a task whose page a returning user opened in Chrome, holding their passkey,
// with the panel asking to approve it shown.
func returningUserTask(t *testing.T) (*machine, *chromeSite, *chromeBrowser, string) {
	t.Helper()
	a := newMachine(t)
	p := newCloudUser(t, a)
	user := a.d.id.User
	credential := b64Strict.EncodeToString([]byte("the user's passkey"))
	c, site, link := cloudTaskForChrome(t, "")
	taskLookup = func(_ *Daemon, cred string) ([]filedChain, error) {
		if cred != credential {
			return nil, errNoFiling
		}
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	b := openChrome(t, site)
	b.importPasskey(p.key, credential, "cloud-user")
	b.open(link)
	b.waitFor("the panel asking to approve the task", `[...document.querySelectorAll("button")].some((x) => x.innerText.trim() === "I have a cogmer passkey: approve with it" && !x.disabled && x.offsetParent)`)
	return c, site, b, user
}

// approvedBy checks that the task speaks for user after one assertion of Chrome's authenticator.
func approvedBy(t *testing.T, c *machine, b *chromeBrowser, user string) {
	t.Helper()
	c.d.mu.Lock()
	id := *c.d.id
	c.d.mu.Unlock()
	if id.User != user || id.Chain.Task == nil {
		t.Fatalf("the task's identity is %+v", id)
	}
	b.mu.Lock()
	used := b.used
	b.mu.Unlock()
	if used != 1 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 1, the one tap", used)
	}
}

// A returning user who approves a task while it is asleep taps once: the page says calmly that the
// task is approved and asleep, keeps what the passkey signed, and sends it by itself once the task
// wakes (D-337).
func TestChromeApprovingATaskThatIsAsleepTakesOneTapAndFinishesWhenItWakes(t *testing.T) {
	c, site, b, user := returningUserTask(t)
	site.pause()
	b.click("the panel's button", `//button[normalize-space()="I have a cogmer passkey: approve with it"]`)
	b.waitFor("the note that the task is approved and asleep", asleepNote)
	c.d.mu.Lock()
	early := c.d.id.HasUser()
	c.d.mu.Unlock()
	if early {
		t.Fatal("the task was approved while the relay had no task at its key")
	}
	wake(site)
	b.waitFor("the room the task created, open with the line that it is ready", `document.body.innerText.includes("Done. Your room ")`)
	approvedBy(t, c, b, user)
}

// A task's page opened again while the task is still asleep, after the user approved it, asks no tap
// and says the same calm note, and sends the approval it kept once the task wakes (D-337).
func TestChromeATaskPageOpenedAgainWhileTheTaskSleepsSendsTheKeptApprovalWithNoTap(t *testing.T) {
	c, site, b, user := returningUserTask(t)
	site.pause()
	b.click("the panel's button", `//button[normalize-space()="I have a cogmer passkey: approve with it"]`)
	b.waitFor("the note that the task is approved and asleep", asleepNote)
	if _, err := eval[bool](b, `location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	b.waitFor("the same note on the page opened again, with nothing to press", asleepNote+
		` && ![...document.querySelectorAll("button")].some((x) => /approve/i.test(x.innerText) && x.offsetParent)`)
	// The task's daemon starts again while asleep, and the challenge its approval answers is one the
	// task keeps across a wake (D-460, one passkey tap approves a cloud task and signs in the browser
	// that approves it).
	restart(t, c, true)
	wake(site)
	b.waitFor("the room the task created, open with the line that it is ready", `document.body.innerText.includes("Done. Your room ")`)
	approvedBy(t, c, b, user)
}

// A task whose relay registration drops between the page's load and the press, and comes back before
// the press, is approved by that one press, which finds the page's connection dead and dials again.
func TestChromeApprovingATaskWhoseRelayRegistrationCameBackDialsAgain(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	user := a.d.id.User
	credential := b64Strict.EncodeToString([]byte("the user's passkey"))
	c, site, link := cloudTaskForChrome(t, "")
	taskLookup = func(_ *Daemon, cred string) ([]filedChain, error) {
		if cred != credential {
			return nil, errNoFiling
		}
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	b := openChrome(t, site)
	b.importPasskey(p.key, credential, "cloud-user")
	b.open(link)
	b.waitFor("the panel asking to approve the task", `[...document.querySelectorAll("button")].some((x) => x.innerText.trim() === "I have a cogmer passkey: approve with it" && !x.disabled && x.offsetParent)`)
	site.pause()
	site.mu.Lock()
	site.asleep = false
	site.mu.Unlock()
	b.click("the panel's button", `//button[normalize-space()="I have a cogmer passkey: approve with it"]`)
	b.waitFor("the page saying the task is approved", `document.body.innerText.includes("Approved.") || document.body.innerText.includes("Done. Your room ")`)
	c.d.mu.Lock()
	id := *c.d.id
	c.d.mu.Unlock()
	if id.User != user || id.Chain.Task == nil {
		t.Fatalf("the task's identity is %+v", id)
	}
	if held, err := webauthnUses(b); err != nil || held != 1 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 1, the one press (%v)", held, err)
	}
}
