package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/ledger"
)

func TestSplitIdentityRejectsUnknownTypesAndMissingParts(t *testing.T) {
	skillName, collisionType, err := splitIdentity("my-debug:missing_guardrail")
	if err != nil || skillName != "my-debug" || collisionType != "missing_guardrail" {
		t.Fatalf("got %q %q %v", skillName, collisionType, err)
	}
	if _, _, err := splitIdentity("my-debug:make_it_better"); err == nil {
		t.Fatal("an unknown collision type must be rejected; the sets are closed")
	}
	if _, _, err := splitIdentity("my-debug"); err == nil {
		t.Fatal("an identity without a type must be rejected")
	}
	if _, _, err := splitIdentity(":missing_guardrail"); err == nil {
		t.Fatal("an empty skill must be rejected")
	}
}

func TestIgnoreCommandRecordsAndLists(t *testing.T) {
	home := setupHome(t)

	stdout, stderr, err := runCLI(t, "--home", home, "ignore", "my-debug:missing_guardrail", "--reason", "already in CLAUDE.md")
	if err != nil {
		t.Fatalf("ignore: %v (stderr %s)", err, stderr)
	}
	if !strings.Contains(stdout, "ignored my-debug:missing_guardrail") {
		t.Fatalf("stdout = %q", stdout)
	}

	stdout, _, err = runCLI(t, "--home", home, "ignore", "--list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(stdout, "ignored   my-debug:missing_guardrail") || !strings.Contains(stdout, "already in CLAUDE.md") {
		t.Fatalf("list stdout = %q", stdout)
	}

	if _, _, err := runCLI(t, "--home", home, "ignore", "my-debug:missing_guardrail", "--remove"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	stdout, _, err = runCLI(t, "--home", home, "ignore", "--list")
	if err != nil {
		t.Fatalf("list after remove: %v", err)
	}
	if !strings.Contains(stdout, "lifted    my-debug:missing_guardrail") {
		t.Fatalf("a lifted identity must say so, got %q", stdout)
	}

	if _, _, err := runCLI(t, "--home", home, "ignore", "my-debug:make_it_better"); err == nil {
		t.Fatal("an unknown type must fail")
	}
}

// A collision the reviewer already rejected must not come back, and the report
// must still name it: a silent absence would look like a clean run.
func TestSuppressReviewedHidesDecidedCollisionsButKeepsThemInTheReport(t *testing.T) {
	home := setupHome(t)
	if _, stderr, err := runCLI(t, "--home", home, "ignore", "systematic-debugging:missing_guardrail"); err != nil {
		t.Fatalf("ignore: %v (stderr %s)", err, stderr)
	}
	report := collide.Report{Accepted: []collide.Accepted{
		{Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9}},
		{Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "trigger_mismatch", Confidence: 0.8}},
	}}
	withheld, err := suppressReviewed(home, &report)
	if err != nil {
		t.Fatalf("suppressReviewed: %v", err)
	}
	if withheld != 1 {
		t.Fatalf("withheld = %d, want 1", withheld)
	}
	if len(report.Accepted) != 1 || report.Accepted[0].CollisionType != "trigger_mismatch" {
		t.Fatalf("accepted = %+v, want only trigger_mismatch", report.Accepted)
	}
	if len(report.SuppressedByReview) != 1 {
		t.Fatalf("suppressed_by_review = %+v", report.SuppressedByReview)
	}
	reason := report.SuppressedByReview[0].Reason
	if !strings.Contains(reason, "ignored globally") {
		t.Fatalf("reason = %q", reason)
	}
}

// End to end: the second collide run with the same fixture must report the
// collision once, then withhold it after `collider ignore`, while the JSON still names it.
func TestCollideWithholdsIgnoredCollisionsEndToEnd(t *testing.T) {
	home := setupHome(t)
	// LoadBases reads cache/bases/<upstream>/<skill>; seeding the base directly
	// keeps this test about the ledger instead of about sync.
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	session := writeFrictionSession(t, home)
	// A citation has to name the thread it came from and actually appear in it,
	// so the stub quotes the id the loader derives from this file.
	quoted := sessionThreadID(t, session)

	grantAll := `{
  "clusters": [{
    "cluster_id": "fc_001",
    "friction_category": "tool_error_loop",
    "skill_hint": "systematic-debugging",
    "tech_stack": ["go"],
    "occurrences": 2,
    "severity": "high",
    "summary": "debugging loop over a build error",
    "evidences": [{"source_adapter": "claude_code", "thread_id": "%THREAD%", "message_range": [1, 3], "verbatim_quote": "别猜了，先看日志"}]
  }]
}`
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		// Stage 1 receives {"threads": …}, stage 2 receives {"skills": …}; the
		// prompts differ but matching the payload keys is what the code owns.
		sent := ""
		for _, message := range body.Messages {
			sent += message.Content
		}
		reply := grantAll
		if strings.Contains(sent, `"skills"`) {
			reply = `{"collisions":[{"skill_name":"systematic-debugging","collision_type":"missing_guardrail","confidence":0.91,"evidence_refs":[{"thread_id":"%THREAD%","verbatim_quote":"别猜了，先看日志"}],"rationale":"rule exists upstream","patch_ops":[{"op":"append_to_section","file":"SKILL.md","section_heading":"## Core Rules","content":"Read the log before proposing a fix."}]}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, string(mustJSON(t, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": strings.ReplaceAll(reply, "%THREAD%", quoted)}}},
		})))
	}))
	defer gateway.Close()
	pointGateways(t, home, gateway.URL)

	stdout, stderr, err := runCLI(t, "--home", home, "collide", "--session", session, "--json")
	if err != nil {
		t.Fatalf("collide: %v (stderr %s)", err, stderr)
	}
	if !strings.Contains(stdout, `"missing_guardrail"`) {
		t.Fatalf("first run must propose it, got %s", stdout)
	}

	if _, stderr, err := runCLI(t, "--home", home, "ignore", "systematic-debugging:missing_guardrail"); err != nil {
		t.Fatalf("ignore: %v (stderr %s)", err, stderr)
	}

	// --all re-reads the consumed thread; it must not overturn the human decision.
	stdout, stderr, err = runCLI(t, "--home", home, "collide", "--session", session, "--all", "--json")
	if err != nil {
		t.Fatalf("second collide: %v (stderr %s)", err, stderr)
	}
	var report collide.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(report.Accepted) != 0 {
		t.Fatalf("accepted = %+v, want none after the ignore", report.Accepted)
	}
	if len(report.SuppressedByReview) != 1 || report.SuppressedByReview[0].Skill != "systematic-debugging" {
		t.Fatalf("suppressed_by_review = %+v; rejected = %+v; warnings = %+v; recalled = %+v", report.SuppressedByReview, report.Rejected, report.Warnings, report.Recalled)
	}
	if !strings.Contains(stderr, "withheld by an earlier review decision") {
		t.Fatalf("stderr = %q, want the withholding notice", stderr)
	}
}

// P0-10: `collider apply` used to write the compact directory stamp
// ("20060102T150405Z") into the ledger's `at` field, which Suppressed parses with
// time.RFC3339. Every [s] skip was therefore unreadable, and the 14-day cooldown
// never held: the next patrol re-proposed the same rule.
func TestDeclinedDecisionRecordsAnRFC3339StampThatCoolsDown(t *testing.T) {
	home := setupHome(t)
	item := collide.Accepted{
		Candidate:    collide.Candidate{SkillName: "my-debug", CollisionType: "missing_guardrail"},
		UpstreamHash: "aaaa",
	}
	entry := declinedDecision(item, reviewChoice{
		state: reviewSkipState, reason: "skipped in review; cooling down",
	})
	if entry.At != "" {
		t.Fatalf("the caller must not stamp the entry, got %q", entry.At)
	}
	if err := recordDecisions(home, []ledger.Entry{entry}); err != nil {
		t.Fatalf("recordDecisions: %v", err)
	}

	raw, err := os.ReadFile(ledger.FilePath(home))
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	var line struct {
		At     string `json:"at"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(strings.Split(strings.TrimSpace(string(raw)), "\n")[0]), &line); err != nil {
		t.Fatalf("decode ledger line: %v", err)
	}
	if _, err := time.Parse(time.RFC3339, line.At); err != nil {
		t.Fatalf("at = %q must be RFC3339, otherwise the cooldown cannot be read: %v", line.At, err)
	}
	if line.Action != ledger.ActionSkipped {
		t.Fatalf("action = %q, want skipped", line.Action)
	}

	store, err := ledger.Load(home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	identity := ledger.For("my-debug", "missing_guardrail", "")
	now := time.Now().UTC()
	if suppressed, _ := store.Suppressed(identity, "", now, ledger.DefaultCooldown); !suppressed {
		t.Fatal("a just-skipped collision must be held back")
	}
	later := now.Add(ledger.DefaultCooldown + time.Minute)
	if suppressed, _ := store.Suppressed(identity, "", later, ledger.DefaultCooldown); suppressed {
		t.Fatal("the cooldown must end after 14 days; otherwise [s] is a permanent mute")
	}
}

// An ignore chosen in the review screen keeps the upstream fingerprint it was
// recorded with, so the decision re-opens when that upstream moves.
func TestDeclinedDecisionKeepsTheHashOnlyForAnUpstreamExpiry(t *testing.T) {
	item := collide.Accepted{
		Candidate:    collide.Candidate{SkillName: "my-debug", CollisionType: "upstream_upgrade"},
		UpstreamHash: "aaaa",
	}
	permanent := declinedDecision(item, reviewChoice{state: reviewIgnoreState, scope: ledger.ScopeGlobal})
	if permanent.UpstreamHash != "" {
		t.Fatalf("a permanent ignore must not carry an expiry anchor, got %q", permanent.UpstreamHash)
	}
	watched := declinedDecision(item, reviewChoice{state: reviewIgnoreState, scope: ledger.ScopeGlobal, until: ledger.UntilUpstreamChange})
	if watched.UpstreamHash != "aaaa" {
		t.Fatalf("upstream_hash = %q, want aaaa", watched.UpstreamHash)
	}
}
