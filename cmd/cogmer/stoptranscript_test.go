package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// confirmAtStop does what a stop does for delivery: it reads the session's transcript from the
// session's cursor, confirms what it finds, and moves the cursor when that is recorded.
func confirmAtStop(d *Daemon, s *Store, req stopReq, host Host) {
	t := stopTranscriptFor(s, req.SessionID, req.TranscriptPath)
	defer t.Close()
	if d.confirmDelivery(s, req, host, t) {
		keepTranscriptCursor(s, req.SessionID, t)
	}
}

func userLine(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "user", "promptSource": "typed", "isSidechain": false,
		"message": map[string]any{"role": "user", "content": text}})
	return string(b) + "\n"
}

func assistantLine(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "isSidechain": false,
		"message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": text}}}})
	return string(b) + "\n"
}

func attachmentLine(block string) string {
	b, _ := json.Marshal(map[string]any{"type": "attachment", "attachment": map[string]any{
		"type": "hook_success", "hookName": "UserPromptSubmit", "hookEvent": "UserPromptSubmit", "content": block}})
	return string(b) + "\n"
}

// stopHarness is a room in which session "a" speaks and session "mine" is given a's turns,
// with mine's transcript in a file the test writes.
type stopHarness struct {
	t     *testing.T
	d     *Daemon
	room  string
	path  string
	turns int
}

func newStopHarness(t *testing.T) *stopHarness {
	m := testMembership(t)
	id := testMachine(t)
	room, _ := createTestRoom(m, id.Peer(), false)
	for _, sid := range []string{"a", "mine"} {
		if err := m.BindSession(sid, room.RoomID); err != nil {
			t.Fatal(err)
		}
	}
	d := &Daemon{id: id, members: m}
	d.versions.lookup = func(Host) string { return "unknown" }
	t.Cleanup(d.closeStores)
	t.Cleanup(d.background.Wait)
	h := &stopHarness{t: t, d: d, room: room.RoomID, path: filepath.Join(t.TempDir(), "mine.jsonl")}
	if err := os.WriteFile(h.path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *stopHarness) post(endpoint string, payload any) map[string]any {
	h.t.Helper()
	b, _ := json.Marshal(payload)
	r := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	r.Header.Set(localGuardHeader, localGuardValue)
	proveTestRequest(r)
	w := httptest.NewRecorder()
	h.d.LocalRoutes().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		h.t.Fatalf("%s: %d %s", endpoint, w.Code, w.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

// colleague has session a say something, which mine has not been given yet.
func (h *stopHarness) colleague(text string) {
	h.turns++
	h.post("/hook/prompt", promptReq{Host: "claude", SessionID: "a", PromptID: fmt.Sprintf("a%d", h.turns), Prompt: text})
}

// prompt is mine's prompt, and returns the block mine was given.
func (h *stopHarness) prompt(id string) string {
	text, _ := h.post("/hook/prompt", promptReq{Host: "claude", SessionID: "mine", PromptID: id, Prompt: "prompt " + id})["context"].(string)
	return text
}

func (h *stopHarness) stop(id, reply string) {
	h.post("/hook/stop", stopReq{Host: "claude", SessionID: "mine", PromptID: id, TranscriptPath: h.path, LastAssistantMessage: reply})
}

func (h *stopHarness) appendTranscript(s string) {
	h.t.Helper()
	f, err := os.OpenFile(h.path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		h.t.Fatal(err)
	}
}

// turn is one turn of mine whose block reached the transcript, with a stop that arrives.
func (h *stopHarness) turn(id string) {
	block := h.prompt(id)
	h.appendTranscript(userLine("prompt " + id))
	if block != "" {
		h.appendTranscript(attachmentLine(block))
	}
	h.appendTranscript(assistantLine("reply " + id))
	h.stop(id, "reply "+id)
}

func (h *stopHarness) store() *Store {
	s, err := h.d.storeFor(h.room)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func (h *stopHarness) cursor() transcriptCursor {
	c, err := h.store().TranscriptCursor("mine")
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

func (h *stopHarness) undelivered() int {
	left, err := h.store().UndeliveredFor(h.room, "mine")
	if err != nil {
		h.t.Fatal(err)
	}
	n := 0
	for _, e := range left {
		if e.OriginSessionID == "a" {
			n++
		}
	}
	return n
}

// A block a stop did not record is found by a later stop: one whose stop never arrived, and
// one whose stop read it and failed to record its delivery, which leaves the cursor before it.
func TestALaterStopConfirmsABlockAnEarlierStopDidNotRecord(t *testing.T) {
	t.Run("the stop never arrived", func(t *testing.T) {
		h := newStopHarness(t)
		h.colleague("FIRST")
		h.turn("m1")
		if h.undelivered() != 0 || h.cursor().Offset == 0 {
			t.Fatalf("the first stop did not confirm its block or keep a cursor: %d undelivered, cursor %+v", h.undelivered(), h.cursor())
		}
		h.colleague("SECOND")
		block := h.prompt("m2")
		h.appendTranscript(userLine("prompt m2") + attachmentLine(block) + assistantLine("reply m2"))
		// m2's stop is lost. m3's injection never reaches the transcript.
		h.prompt("m3")
		h.appendTranscript(userLine("prompt m3") + assistantLine("reply m3"))
		h.stop("m3", "reply m3")
		if n := h.undelivered(); n != 0 {
			t.Errorf("the block of a turn whose stop was lost was not confirmed at the next stop: %d undelivered", n)
		}
	})

	t.Run("the stop failed to record what it read", func(t *testing.T) {
		h := newStopHarness(t)
		h.turn("m0")
		before := h.cursor()
		h.colleague("FIRST")
		if _, err := h.store().db.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON session_delivered BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
			t.Fatal(err)
		}
		h.turn("m1")
		if h.undelivered() != 1 {
			t.Fatal("the delivery was recorded although the store refused it")
		}
		if got := h.cursor(); got != before {
			t.Fatalf("the cursor moved past a block whose delivery was not recorded: %+v, was %+v", got, before)
		}
		if _, err := h.store().db.Exec(`DROP TRIGGER refuse`); err != nil {
			t.Fatal(err)
		}
		h.prompt("m2")
		h.appendTranscript(userLine("prompt m2") + assistantLine("reply m2"))
		h.stop("m2", "reply m2")
		if n := h.undelivered(); n != 0 {
			t.Errorf("a block before the cursor's position at the failed stop was not confirmed later: %d undelivered", n)
		}
	})
}

// A transcript that is not the one the cursor was taken from is read from the start: one
// shorter than the cursor, and one longer whose bytes before the cursor differ.
func TestARewrittenTranscriptIsReadFromTheStart(t *testing.T) {
	for _, c := range []struct {
		name   string
		filler string
	}{
		{"shorter than the cursor", ""},
		{"longer than the cursor, with other bytes before it", strings.Repeat(assistantLine("a different history"), 200)},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newStopHarness(t)
			for i := range 40 {
				h.turn(fmt.Sprintf("m%d", i))
			}
			before := h.cursor()
			h.colleague("FIRST")
			block := h.prompt("r1")
			body := c.filler + userLine("prompt r1") + attachmentLine(block) + assistantLine("reply r1")
			if c.filler == "" && int64(len(body)) >= before.Offset {
				t.Fatalf("the rewritten transcript is not shorter: %d bytes, cursor at %d", len(body), before.Offset)
			}
			if c.filler != "" && int64(len(body)) <= before.Offset {
				t.Fatalf("the rewritten transcript is not longer: %d bytes, cursor at %d", len(body), before.Offset)
			}
			if err := os.WriteFile(h.path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			h.stop("r1", "reply r1")
			if n := h.undelivered(); n != 0 {
				t.Errorf("a block in a rewritten transcript was not confirmed: %d undelivered", n)
			}
			if got := h.cursor(); got.Offset != int64(len(body)) {
				t.Errorf("the cursor is at %d, want the end of the rewritten transcript, %d", got.Offset, len(body))
			}
		})
	}
}

// A line still being written when a stop reads is read whole by the next stop, so a block that
// straddles the end of what one stop read is confirmed by the next.
func TestAPartlyWrittenLastLineIsReadAgain(t *testing.T) {
	h := newStopHarness(t)
	h.turn("m0")
	h.colleague("FIRST")
	block := h.prompt("m1")
	h.appendTranscript(userLine("prompt m1") + assistantLine("reply m1"))
	partStart := mustSize(t, h.path)
	line := attachmentLine(block)
	h.appendTranscript(line[:len(line)/2])
	h.stop("m1", "reply m1")
	if h.undelivered() != 1 {
		t.Fatal("half a line was taken for a block")
	}
	if got := h.cursor().Offset; got != partStart {
		t.Fatalf("the cursor is at %d, want the start of the partly written line, %d", got, partStart)
	}
	h.appendTranscript(line[len(line)/2:])
	h.prompt("m2")
	h.appendTranscript(userLine("prompt m2") + assistantLine("reply m2"))
	h.stop("m2", "reply m2")
	if n := h.undelivered(); n != 0 {
		t.Errorf("a block finished after the stop that read half of it was not confirmed: %d undelivered", n)
	}
}

func mustSize(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

// A stop reads what follows the cursor and no more, so the bytes it reads are the same for a
// turn after a short history and after one a hundred times as long.
func TestAStopReadsOnlyWhatFollowsTheLastStop(t *testing.T) {
	turn := userLine("the new prompt") + attachmentLine("a block") + assistantLine("ALPHA")
	for _, hosts := range []struct {
		name    string
		host    Host
		history func(n int) string
		turn    string
		id      string
	}{
		{"claude", claudeHost{}, func(n int) string {
			return strings.Repeat(userLine("old")+assistantLine(strings.Repeat("x", 4000)), n)
		}, turn, ""},
		{"codex", codexHost{}, func(n int) string {
			return strings.Repeat(codexTaskStarted("old")+codexAssistant("old", strings.Repeat("x", 4000)), n)
		}, codexTaskStarted("new") + codexAssistant("new", "ALPHA"), "new"},
	} {
		t.Run(hosts.name, func(t *testing.T) {
			read := map[int]int64{}
			for _, n := range []int{10, 1000} {
				path := filepath.Join(t.TempDir(), "t.jsonl")
				if err := os.WriteFile(path, []byte(hosts.history(n)), 0o600); err != nil {
					t.Fatal(err)
				}
				first := newStopTranscript(path, transcriptCursor{})
				if _, err := first.reader(); err != nil {
					t.Fatal(err)
				}
				cursor, ok := first.next()
				first.Close()
				if !ok || cursor.Offset != mustSize(t, path) {
					t.Fatalf("the first read ended at %+v, want the end of the file", cursor)
				}
				f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
				f.WriteString(hosts.turn)
				f.Close()

				st := newStopTranscript(path, cursor)
				got, err := hosts.host.ReassembleTurn(st, "", hosts.id)
				if err != nil || got.Text != "ALPHA" {
					t.Fatalf("the turn after the cursor is %+v (%v), want ALPHA", got, err)
				}
				if _, err := hosts.host.InjectedBlocks(st); err != nil {
					t.Fatal(err)
				}
				read[n] = st.to - st.from
				st.Close()
			}
			if read[10] != int64(len(hosts.turn)) || read[1000] != read[10] {
				t.Errorf("a stop read %d bytes after 10 turns and %d after 1000, want the %d bytes of its own turn each time", read[10], read[1000], len(hosts.turn))
			}
		})
	}
}

// A turn that began before the cursor is read from the whole transcript, as when the stop
// after a prompt was lost and a later stop of the same turn arrives.
func TestATurnThatBeganBeforeTheCursorIsReadWhole(t *testing.T) {
	for _, c := range []struct {
		name         string
		host         Host
		before, then string
		id           string
	}{
		{"claude", claudeHost{}, userLine("go") + assistantLine("ALPHA"), assistantLine("OMEGA"), ""},
		{"codex", codexHost{}, codexTaskStarted("turn") + codexAssistant("turn", "ALPHA"), codexAssistant("turn", "OMEGA"), "turn"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.jsonl")
			if err := os.WriteFile(path, []byte(c.before), 0o600); err != nil {
				t.Fatal(err)
			}
			first := newStopTranscript(path, transcriptCursor{})
			first.reader()
			cursor, _ := first.next()
			first.Close()
			if err := os.WriteFile(path, []byte(c.before+c.then), 0o600); err != nil {
				t.Fatal(err)
			}
			st := newStopTranscript(path, cursor)
			defer st.Close()
			got, err := c.host.ReassembleTurn(st, "", c.id)
			if err != nil || got.Text != "ALPHA\n\nOMEGA" {
				t.Errorf("the turn is %+v (%v), want ALPHA and OMEGA", got, err)
			}
		})
	}
}

func codexTaskStarted(turn string) string {
	return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"task_started","turn_id":%q}}`, turn) + "\n"
}

func codexAssistant(turn, text string) string {
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": text}},
		"internal_chat_message_metadata_passthrough": map[string]any{"turn_id": turn}}})
	return string(b) + "\n"
}

// BenchmarkAStopAfterALongSession reads one turn after histories of different lengths. The time
// per stop is the same for each, since a stop reads from the session's cursor.
func BenchmarkAStopAfterALongSession(b *testing.B) {
	turn := userLine("the new prompt") + attachmentLine("a block") + assistantLine("ALPHA")
	for _, n := range []int{100, 10000} {
		b.Run(fmt.Sprintf("%d turns before", n), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "t.jsonl")
			history := strings.Repeat(userLine("old")+attachmentLine("old block")+assistantLine(strings.Repeat("x", 2000)), n)
			if err := os.WriteFile(path, []byte(history+turn), 0o600); err != nil {
				b.Fatal(err)
			}
			first := newStopTranscript(path, transcriptCursor{})
			first.reader()
			first.to = int64(len(history)) // where the previous stop finished
			cursor, _ := first.next()
			first.Close()
			b.ResetTimer()
			for range b.N {
				st := newStopTranscript(path, cursor)
				if _, err := (claudeHost{}).ReassembleTurn(st, "", ""); err != nil {
					b.Fatal(err)
				}
				if _, err := (claudeHost{}).InjectedBlocks(st); err != nil {
					b.Fatal(err)
				}
				st.Close()
			}
		})
	}
}

// A subagent's rollout is refused when the stop reads from a cursor, which starts past the
// session_meta line that names the subagent.
func TestACodexSubagentRolloutIsRefusedWhenReadFromACursor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	meta := `{"type":"session_meta","payload":{"source":{"subagent":{"thread_spawn":{}}}}}` + "\n"
	if err := os.WriteFile(path, []byte(meta+codexTaskStarted("one")+codexAssistant("one", "FIRST")), 0o600); err != nil {
		t.Fatal(err)
	}
	first := newStopTranscript(path, transcriptCursor{})
	if _, err := first.reader(); err != nil {
		t.Fatal(err)
	}
	cursor, ok := first.next()
	first.Close()
	if !ok || cursor.Offset <= int64(len(meta)) {
		t.Fatalf("no cursor past the session_meta line: %+v", cursor)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(codexTaskStarted("two") + codexAssistant("two", "SECOND"))
	f.Close()

	st := newStopTranscript(path, cursor)
	defer st.Close()
	turn, err := (codexHost{}).ReassembleTurn(st, "SECOND", "two")
	if !errors.Is(err, errCodexSubagent) {
		t.Errorf("a subagent's rollout read from a cursor gave %+v (%v), want it refused", turn, err)
	}
	if st.whole() {
		t.Error("the test read the whole rollout, so it does not show the refusal from a cursor")
	}
}

// A stop says there was no evidence only when its own prompt was offered turns, and says
// nothing at a stop whose prompt was offered nothing while an older injection is pending.
func TestNoEvidenceIsReportedOnlyForTheStopsOwnPrompt(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	s := testStore(t)
	seedTeammate(t, s, 1)
	events, _ := s.UndeliveredFor("test", "mine")
	if err := s.RecordPending("lost", "mine", events, "a block that never arrived"); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{}
	d.versions.lookup = func(Host) string { return "3.0" }
	t.Cleanup(d.background.Wait)
	path := write(t, userLine("quiet")+assistantLine("reply"))

	confirmAtStop(d, s, stopReq{SessionID: "mine", PromptID: "quiet", TranscriptPath: path}, claudeHost{})
	if strings.Contains(logged.String(), "no injection evidence") {
		t.Errorf("a stop whose prompt was offered nothing reported missing evidence: %q", logged.String())
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(userLine("again") + assistantLine("reply"))
	f.Close()
	confirmAtStop(d, s, stopReq{SessionID: "mine", PromptID: "lost", TranscriptPath: path}, claudeHost{})
	if !strings.Contains(logged.String(), "no injection evidence") {
		t.Errorf("a stop whose prompt's injection is missing said nothing: %q", logged.String())
	}
}

// A turn the block's limits left out was never given to the session, so it is not counted delivered
// with the block, and the session's next prompt brings it, as the block's note says (§21).
func TestATurnTheLimitsLeftOutComesAtTheNextPrompt(t *testing.T) {
	t.Setenv("COGMER_MAX_EVENTS", "3")
	h := newStopHarness(t)
	for _, w := range []string{"ONE", "TWO", "THREE", "FOUR", "FIVE"} {
		h.colleague("turn " + w)
	}
	block := h.prompt("m1")
	if !strings.Contains(block, "2 earlier room events were left out") || !strings.Contains(block, "turn FIVE") || strings.Contains(block, "turn ONE") {
		t.Fatalf("the first block does not hold the newest three turns with a note about the two left out:\n%s", block)
	}
	if !strings.Contains(block, "at a later prompt") || !strings.Contains(block, "/cogmer:room-log") {
		t.Errorf("the note does not say the turns left out come later, or how the user reads them now:\n%s", block)
	}
	h.appendTranscript(userLine("prompt m1") + attachmentLine(block) + assistantLine("reply m1"))
	h.stop("m1", "reply m1")
	if n := h.undelivered(); n != 2 {
		t.Fatalf("%d turns are undelivered after the block was confirmed; the two left out should be", n)
	}
	next := h.prompt("m2")
	if !strings.Contains(next, "turn ONE") || !strings.Contains(next, "turn TWO") || strings.Contains(next, "turn FIVE") {
		t.Errorf("the next prompt did not bring the two turns left out, and only those:\n%s", next)
	}
	if strings.Contains(next, "left out because") {
		t.Errorf("the next block says turns were left out although it holds them all:\n%s", next)
	}
}
