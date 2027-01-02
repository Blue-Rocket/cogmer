package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// --- a typed command that finds no daemon ---
//
// A command's shell line takes what the user typed from the daemon, which the prompt hook hands it
// as the user submits the command (D-511, a typed command's arguments reach the program from what its
// prompt hook heard, and never through a shell). A session whose daemon is not running, such as a
// Cowork cloud session in no room, whose session start starts nothing, or one whose sandbox slept and
// stopped its daemon, would then never have the command heard, however often it was sent. So the
// prompt hook of a typed command starts the daemon and hands it the command once it listens (D-522,
// a typed command that finds no daemon starts one and waits for it to hear the command).

// typedStartWaitDefault is how long a typed command's prompt hook waits for a daemon it started to
// listen. A daemon listened within a second of its start in a Cowork cloud session, and the command
// line that follows the hook waits on the daemon in any case, so the wait costs the user nothing the
// command would not.
const typedStartWaitDefault = 10 * time.Second

// typedStartWaitVar sets that wait in seconds, so that a test need not sit through it.
const typedStartWaitVar = "COGMER_TYPED_START_WAIT"

func typedStartWait() time.Duration {
	if s := os.Getenv(typedStartWaitVar); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			return time.Duration(n) * time.Second
		}
	}
	return typedStartWaitDefault
}

// startTypedDaemon starts the daemon for a typed command, which a test replaces.
var startTypedDaemon = startDaemon

// daemonStarting says whether a daemon was started recently enough that it may not listen yet, so
// that a second one is not started beside it.
func daemonStarting(now time.Time) bool {
	st, err := os.Stat(startingMarker())
	return err == nil && now.Sub(st.ModTime()) <= spoolMarkerFresh
}

// postOnceStarted starts a daemon unless one is being started, and posts body to url until one
// listens or wait has passed. It gives the last answer or error, and stops at once at an error that
// is not a refused connection, since a request that reached a daemon may have been handled.
func postOnceStarted(client *http.Client, url string, body []byte, wait time.Duration, now func() time.Time) (*http.Response, error) {
	if !daemonStarting(now()) {
		if err := startTypedDaemon(); err != nil {
			return nil, err
		}
	}
	deadline := now().Add(wait)
	for {
		time.Sleep(200 * time.Millisecond)
		resp, err := localPost(client, url, body)
		if err == nil || !isDialError(err) || !now().Before(deadline) {
			return resp, err
		}
	}
}

// hookSessionInRoom says whether the session a hook's payload names has its file among the bound
// sessions, which is what the hook script reads to tell a session in a room (D-284).
func hookSessionInRoom(payload map[string]any, host Host) bool {
	id, _ := payload["session_id"].(string)
	if host.Name() == "codex" {
		id = "codex:" + id
	}
	name := markerName(id)
	if name == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(boundDir(), name))
	return err == nil
}

// catchingUpNotice tells the assistant of a session in a room that the daemon has just started and
// has not yet heard from every colleague's machine, so that it never tells its user nothing new has
// come from a colleague when the turns have not arrived yet (D-523, a prompt answered before the
// daemon has caught up with the room says so).
const catchingUpNotice = "<cogmer-notice>\ncogmer started again moments ago, as it does after this session was idle, and has not yet heard from every colleague's machine in this room, " +
	"so turns colleagues sent meanwhile may not be in this message. They arrive with a later message. If the user asks what is new, say that cogmer is still catching up, " +
	"and do not say that nothing new has come.\n</cogmer-notice>\n"

// keptPromptContext is what the prompt hook of an ordinary prompt that found no daemon listening
// gives its session. A session in no room is given nothing and starts nothing (D-284). A session in a
// room starts a daemon unless one is being started, since nothing else may start one: a Cowork cloud
// sandbox that slept stopped its daemon, and the session's start, when the host runs it again at all,
// may run after this prompt's hook. The prompt is then kept for that daemon, and the session is told
// that colleagues' turns may not be in this message, so that its assistant does not say nothing new
// came (D-523, a prompt answered before the daemon has caught up with the room says so). Nothing waits
// for the daemon to listen (D-294, a prompt that finds no daemon listening just after one was started
// is held for it).
func keptPromptContext(payload map[string]any, body []byte, host Host, now func() time.Time) string {
	if !hookSessionInRoom(payload, host) {
		// Kept only for a daemon already being started, whose replay drops a prompt of a session in
		// no room, since the session's file may be written a moment after the daemon binds it.
		spoolPrompt(body, now())
		return ""
	}
	if !daemonStarting(now()) {
		if err := startTypedDaemon(); err != nil {
			return ""
		}
	}
	if !spoolPrompt(body, now()) {
		return ""
	}
	return catchingUpNotice
}

// typedNotHeard is what a typed command says when the daemon did not hear what the user typed. It
// starts the daemon when none answers, and tells the user to send the command again only once a
// daemon answers, since a command sent again to no daemon fails the same way.
func typedNotHeard() string {
	if _, ok := daemonAnswers(); !ok {
		if !daemonStarting(time.Now()) {
			_ = startTypedDaemon()
		}
		deadline := time.Now().Add(typedStartWait())
		for {
			if _, ok := daemonAnswers(); ok || !time.Now().Before(deadline) {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	if _, ok := daemonAnswers(); ok {
		return typedNotHeardLine + " " + typedRunningNowLine
	}
	return typedNotHeardLine + " " + fmt.Sprintf(typedNotStartedLine, commandText("/cogmer:self-restart"))
}

// typedRunningNowLine follows typedNotHeardLine once a daemon answers.
const typedRunningNowLine = "cogmer is running now, so sending the same command again carries it out."

// typedNotStartedLine follows typedNotHeardLine when no daemon answers even after this command
// started one; it names the restart command, which starts cogmer and says why it could not.
const typedNotStartedLine = "cogmer did not start when this command started it. %s starts it and says why it could not."
