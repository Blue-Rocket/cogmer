package main

import (
	"strings"
	"testing"
	"time"
)

// A user's machine tells a cloud task's page the identifier of the user's one ordinary room of a
// name, only for a lookup that names the user's passkey credential, and the task takes a record that
// names that room for a join by name, so that one tap approves the task for the room; the join then
// runs only for that room (D-403, a task's page that joins a room by its name reads the room's
// identifier from one of the user's machines before the tap).
func TestOneTapApprovesATaskThatJoinsARoomByItsName(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	id := a.d.id
	const room = "room-of-blue-fox"
	if err := a.d.members.RecordRoomOnList(id, room, "blue-fox", withMachine(id.PeerID)); err != nil {
		t.Fatal(err)
	}
	got, err := a.d.roomNamed(roomNamedLine{Credential: id.Passkey, Name: "blue-fox"})
	if err != nil || got.Room != room {
		t.Fatalf("the machine answered %+v, %v", got, err)
	}
	if _, err := a.d.roomNamed(roomNamedLine{Credential: "another-credential", Name: "blue-fox"}); err == nil {
		t.Error("a lookup naming another passkey was answered")
	}
	if _, err := a.d.roomNamed(roomNamedLine{Credential: id.Passkey, Name: "no-such-room"}); err == nil {
		t.Error("a lookup of a name no room has was answered")
	}
	if err := a.d.members.RecordRoomOnList(id, "another-room", "twin", withMachine(id.PeerID)); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.RecordRoomOnList(id, "a-third-room", "twin", withMachine(id.PeerID)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.roomNamed(roomNamedLine{Credential: id.Passkey, Name: "twin"}); err == nil {
		t.Error("a name two rooms carry was answered")
	}

	c := pendingTask(t)
	var res taskIntentResponse
	c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "join", Args: []string{"blue-fox"}, RoomName: "blue-fox", Session: "s", Host: "claude"}}, &res)
	if res.Error != "" {
		t.Fatal(res.Error)
	}
	ask := taskAskOf(t, c)
	if ask.Record == nil || ask.Record.Room != "" || ask.Op != "join" || ask.RoomName != "blue-fox" {
		t.Fatalf("the task asks for %+v", ask)
	}
	user := id.User
	taskLookup = func(_ *Daemon, _ string) ([]filedChain, error) {
		return []filedChain{{User: user, Stamp: id.Chain.Stamp}}, nil
	}
	ran := make(chan []string, 1)
	realRun := runTaskCommand
	runTaskCommand = func(in taskIntent, env []string) (string, error) {
		select {
		case ran <- env:
		default:
		}
		return "joined blue-fox", nil
	}
	t.Cleanup(func() {
		taskLookup = func(d *Daemon, credential string) ([]filedChain, error) {
			return newHTTPDirectory(chainsURL(d.domain())).Lookup(credential)
		}
		runTaskCommand = realRun
	})
	rec := taskRecord(t, p, c.d.id.PeerID, time.Now().Add(time.Hour), got.Room, "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: id.Passkey, Machines: []string{id.PeerID}}, time.Now()); err != nil {
		t.Fatalf("the task did not take a record naming the room it joins by name: %v", err)
	}
	if in := c.d.loadTask().Intent; in == nil || in.Approved != room {
		t.Fatalf("the task keeps the intent %+v", in)
	}
	link, err := a.d.members.checkLiveChain(user, c.d.id.PeerID, *c.d.id.Chain, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.checkJoined(user, link, c.d.id.Chain, room); err != nil {
		t.Errorf("the user's machine refused the task in the room the one tap approved: %v", err)
	}
	// The join waits for the lists, which this test's task never fetches, so they are said to have come.
	c.d.cloud.mu.Lock()
	c.d.cloud.answered = true
	c.d.cloud.mu.Unlock()
	select {
	case env := <-ran:
		if !strings.Contains(strings.Join(env, " "), taskRoomVar+"="+room) {
			t.Errorf("the join ran with %v", env)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the join the user approved did not run")
	}
}

// A machine answers a few room lookups a minute and an hour for its user's credential, answers
// one over the limit as a name it does not find, and keeps the count across a restart, so that
// whoever knows the credential cannot try room names in bulk (D-403).
func TestRoomLookupsAreLimitedAndTheLimitOutlivesARestart(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	id := a.d.id
	if err := a.d.members.RecordRoomOnList(id, "room-of-blue-fox", "blue-fox", withMachine(id.PeerID)); err != nil {
		t.Fatal(err)
	}
	perMinute := roomLookupLimits[0].most
	for i := 0; i < perMinute; i++ {
		if _, err := a.d.roomNamed(roomNamedLine{Credential: id.Passkey, Name: "blue-fox"}); err != nil {
			t.Fatalf("lookup %d within the limit was refused: %v", i+1, err)
		}
	}
	_, over := a.d.roomNamed(roomNamedLine{Credential: id.Passkey, Name: "blue-fox"})
	if over == nil {
		t.Fatal("a lookup over the limit found the room")
	}
	_, missing := a.d.roomNamed(roomNamedLine{Credential: id.Passkey, Name: "no-such-room"})
	if over.Error() != missing.Error() {
		t.Errorf("a lookup over the limit answers %q where a missing name answers %q", over, missing)
	}
	a.d.roomLookups = usageLog{}
	if _, err := a.d.roomNamed(roomNamedLine{Credential: id.Passkey, Name: "blue-fox"}); err == nil {
		t.Error("a restart reset the count of lookups")
	}
}
