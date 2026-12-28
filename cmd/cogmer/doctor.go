package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ClaudeVersion reports the installed Claude Code version. The verification
// cache is keyed on it, because that -- not the room -- is what determines
// whether the relied-on behaviors still hold.
func ClaudeVersion() string {
	out, err := exec.Command("claude", "--version").Output()
	if err != nil {
		return "unknown"
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return "unknown"
	}
	return fields[0]
}

type verification struct {
	Version  string            `json:"version"`
	When     string            `json:"when"`
	Deep     bool              `json:"deep"`
	Failures map[string]string `json:"failures,omitempty"`
}

func verifyPath() string { return filepath.Join(homeDir(), "verified.json") }

func loadVerifications() map[string]verification {
	m := map[string]verification{}
	if b, err := os.ReadFile(verifyPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func saveVerification(v verification) {
	m := loadVerifications()
	m[v.Version] = v
	if err := ensureStateDir(); err != nil {
		return
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	_ = os.WriteFile(verifyPath(), b, 0o600)
	logVerificationFailures(v)
}

// logVerificationFailures appends one line to daemon.log for each failure a recorded result
// holds, and for a probe that could not run, written by the process that ran the check and
// not through the daemon, which may not be running (D-283, a recorded behavior-check failure
// is also written to daemon.log by the process that ran the check). It is called when a
// result is recorded, so a later reminder that the version had failed writes none.
func logVerificationFailures(v verification) {
	host, version := "claude", v.Version
	if h, rest, ok := strings.Cut(v.Version, ":"); ok {
		host, version = h, rest
	}
	ids := make([]string, 0, len(v.Failures))
	for id := range v.Failures {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		why := v.Failures[id]
		if id == probeCouldNotRun {
			appendDaemonLogLine("check: %s %s could not run its probe: %s", host, version, failureLine(why))
			continue
		}
		appendDaemonLogLine("check: %s %s failed %s (%s): %s", host, version, id, registeredBehaviorTitle(id), failureLine(why))
	}
}

// registeredBehaviorTitle is the title of the behavior with this identifier in any host's registry,
// or "" for one that is in none.
func registeredBehaviorTitle(id string) string {
	for _, list := range [][]Behavior{Behaviors, CodexBehaviors} {
		for _, b := range list {
			if b.ID == id {
				return b.Title
			}
		}
	}
	return ""
}

// failureLine makes s a single line of at most 400 characters, so a log line holds one fact.
func failureLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return s
}

// BehaviorKnownBroken reports whether a behavior is recorded as FAILING for this
// Claude Code version.
//
// This gates the delivery fallback. "No evidence" must not be read as "the
// format changed" -- it is equally consistent with the injection never having
// arrived, which is the failure the evidence-derived design exists to catch.
// Only a check that actually failed justifies committing on trust.
func BehaviorKnownBroken(version, id string) bool {
	v, ok := loadVerifications()[version]
	if !ok {
		return false
	}
	_, failed := v.Failures[id]
	return failed
}

// Result is one behavior's outcome.
type Result struct {
	B   Behavior
	Err error
}

// RunChecks runs every behavior at or below the requested tier.
func RunChecks(deep bool) ([]Result, error) {
	maxTier := TierSession
	if deep {
		maxTier = TierCompaction
	}

	var results []Result
	// Offline checks need no session, so run them even if the probe fails.
	for _, b := range Behaviors {
		if b.Tier == TierOffline {
			results = append(results, Result{B: b, Err: b.Check(nil)})
		}
	}

	probe, err := RunProbe(deep)
	if err != nil {
		return results, err
	}
	for _, b := range Behaviors {
		if b.Tier == TierOffline || b.Tier > maxTier {
			continue
		}
		results = append(results, Result{B: b, Err: b.Check(probe)})
	}
	return results, nil
}

// runDoctor checks Claude Code and says whether every check ran and passed. A probe that could
// not run checked nothing about Claude Code, so it is no pass, or a run whose login has ended
// would report success to whatever reads the exit status.
func runDoctor(deep bool) bool {
	version := ClaudeVersion()
	tier := "session"
	if deep {
		tier = "session + compaction"
	}
	fmt.Printf("cogmer doctor — Claude Code %s (%s checks)\n\n", version, tier)
	if deep {
		fmt.Println("Driving a real session and a compaction; this takes a minute.")
	} else {
		fmt.Println("Driving two real Claude turns.")
	}
	fmt.Println()

	results, err := runChecks(deep)
	if err != nil {
		fmt.Fprintf(os.Stderr, "probe failed: %v\n", err)
	}

	failures := map[string]string{}
	for _, r := range results {
		if r.Err != nil {
			fmt.Printf("  FAIL  %s  %s\n        %v\n        relied on for: %s\n\n", r.B.ID, r.B.Title, r.Err, r.B.Reliance)
			failures[r.B.ID] = r.Err.Error()
		} else {
			fmt.Printf("  ok    %s  %s\n", r.B.ID, r.B.Title)
		}
	}

	fmt.Printf("\n%d checked, %d failed\n", len(results), len(failures))
	if err == nil {
		saveVerification(verification{Version: version, When: time.Now().UTC().Format(time.RFC3339), Deep: deep, Failures: failures})
	}
	if len(failures) > 0 {
		fmt.Println("\nA failure means Claude Code changed under an assumption this project depends on.")
		fmt.Println("Read the failing behavior in docs/relied-on-behaviors.md before trusting the room.")
		return false
	}
	if err != nil {
		fmt.Println("\nThe checks that need a Claude Code session did not run, so this says nothing about them.")
		return false
	}
	return true
}

// probeCouldNotRun is the failure recorded when a host's behavior probe could not be
// run at all, which says nothing about the host.
const probeCouldNotRun = "probe"

// probeRetry is how long a probe that could not run is left alone. Without it, every
// room command on such a machine ran the probe again, with a model turn and a wait
// each time.
const probeRetry = time.Hour

// probeDue reports whether a recorded attempt should be made again: only one that could
// not run, and only after the retry window. A result about a host, passing or failing,
// is never repeated by itself.
func probeDue(v verification, now time.Time) bool {
	if len(v.Failures) != 1 {
		return false
	}
	if _, couldNotRun := v.Failures[probeCouldNotRun]; !couldNotRun {
		return false
	}
	when, err := time.Parse(time.RFC3339, v.When)
	return err != nil || now.Sub(when) >= probeRetry
}

// recordProbeNotRun records an attempt that could not run, with the first line of why.
func recordProbeNotRun(key string, err error) {
	why := strings.SplitN(err.Error(), "\n", 2)[0]
	if len(why) > 200 {
		why = why[:200] + "…"
	}
	saveVerification(verification{Version: key, When: time.Now().UTC().Format(time.RFC3339),
		Failures: map[string]string{probeCouldNotRun: why}})
}

// inCloudContainer reports whether this process runs in a Cowork cloud task or another Claude
// Code cloud session, where the Claude Code is the one Anthropic runs and holds no login the
// probe session could use. The behavior checks are of the Claude Code on a user's own computer
// (D-297), so a cloud container records no result and says nothing.
func inCloudContainer() bool {
	return os.Getenv("CLAUDE_CODE_REMOTE") == "true"
}

// runChecks is RunChecks, as a variable so a test can stand in for real Claude turns.
var runChecks = RunChecks

// EnsureVerified runs the session-tier checks the first time a room is formed on a
// Claude Code version this machine has not checked (D-129).
//
// One Claude turn is a second or two and the session checks make two, so this adds
// about thirteen seconds to forming a room, once per version. The cost is paid at
// the moment a person has just asked for a room, which is when a failure would
// otherwise go unseen.
//
// Set COGMER_PREFLIGHT=off to skip, which is what CI and the test suite do.
func EnsureVerified(room string) {
	if strings.EqualFold(os.Getenv("COGMER_PREFLIGHT"), "off") || inCloudContainer() {
		return
	}
	version := ClaudeVersion()
	if version == "unknown" {
		return // no Claude Code to check
	}
	if v, ok := loadVerifications()[version]; ok && !probeDue(v, time.Now()) {
		if why, couldNotRun := v.Failures[probeCouldNotRun]; couldNotRun && len(v.Failures) == 1 {
			fmt.Fprintf(os.Stderr, "cogmer: the Claude Code behavior check could not run on %s (%s); it is tried again after an hour, or run /cogmer:self-doctor extended\n", version, why)
		} else if len(v.Failures) > 0 {
			fmt.Fprintf(os.Stderr, "cogmer: WARNING — Claude Code %s previously failed %d behavior check(s): %s\n",
				version, len(v.Failures), strings.Join(keysOfStr(v.Failures), ", "))
			fmt.Fprintln(os.Stderr, "cogmer: run /cogmer:self-doctor for detail.")
		}
		return
	}

	// Nothing is printed while the checks run or when they pass: a user who joined a room needs only
	// what to do, and a check that passed asks nothing of them. A check that failed, or could not run,
	// is reported, since what it found is the user's to act on (D-009, a failed behavior check never
	// blocks the room).
	results, err := runChecks(false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cogmer: preflight could not run (%v); collaboration continues unverified\n", err)
		// Recorded, so that the next room command does not run another two turns.
		recordProbeNotRun(version, err)
		return
	}
	failures := map[string]string{}
	for _, r := range results {
		if r.Err != nil {
			failures[r.B.ID] = r.Err.Error()
		}
	}
	saveVerification(verification{Version: version, When: time.Now().UTC().Format(time.RFC3339), Failures: failures})

	if len(failures) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "cogmer: checked how Claude Code %s behaves, the first time a room was used under it, with two Claude turns\n", version)
	for _, r := range results {
		if r.Err != nil {
			fmt.Fprintf(os.Stderr, "cogmer: FAILED %s (%s): %v\n", r.B.ID, r.B.Title, r.Err)
		}
	}
	fmt.Fprintln(os.Stderr, "cogmer: the room still works, but the failed assumptions above do not hold. Run /cogmer:self-doctor extended.")
}

func keysOfStr(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
