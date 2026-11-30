package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ledgerReport() Report {
	return Report{
		Threads: 5,
		Rules: []RuleVerdict{
			{Rule: Rule{Skill: "systematic-debugging", Section: "## Core Rules", Text: "Never propose a fix before reading the failing output."}, Verdict: Unobserved},
			{Rule: Rule{Skill: "systematic-debugging", Section: "## Core Rules", Text: "Reproduce the failure before changing code."}, Verdict: Compliant},
			{Rule: Rule{Skill: "systematic-debugging", Section: "## Core Rules", Text: "Read the failing output before changing the assertion."}, Verdict: Violated},
			{Rule: Rule{Skill: "systematic-debugging", Section: "## Core Rules", Text: "Verify the fix with the narrowest failing test first."}, Verdict: Unverified},
		},
	}
}

// The ledger is the audit's memory across weeks. If rows do not round-trip
// exactly, later corroboration is comparing a different history from the one the
// reviewer saw.
func TestLedgerAppendAndLoadRoundTrip(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 29, 9, 30, 0, 0, time.UTC)
	if err := AppendLedger(home, ledgerReport(), now); err != nil {
		t.Fatalf("append: %v", err)
	}
	rows, err := LoadLedger(home)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %+v, want 4", rows)
	}
	first := rows[0]
	if first.TS != "2026-11-29T09:30:00Z" || first.Run != first.TS {
		t.Fatalf("run id must be the batch timestamp: %+v", first)
	}
	if first.Skill != "systematic-debugging" || first.Section != "## Core Rules" || first.Verdict != Unobserved || first.Threads != 5 {
		t.Fatalf("row lost the verdict context: %+v", first)
	}
	if first.RuleHash != RuleHash(first.RuleText) {
		t.Fatalf("hash does not match its rule text: %+v", first)
	}
	if rows[2].Verdict != Violated || rows[3].Verdict != Unverified {
		t.Fatalf("violated and unverified verdicts are evidence too and must be recorded: %+v", rows)
	}

	if err := AppendLedger(home, ledgerReport(), now.Add(24*time.Hour)); err != nil {
		t.Fatalf("second append: %v", err)
	}
	rows, err = LoadLedger(home)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(rows) != 8 || rows[4].Run == rows[0].Run {
		t.Fatalf("append must add a second batch, not overwrite the first: %+v", rows)
	}
	info, err := os.Stat(filepath.Join(home, "state", "audit_verdicts.jsonl"))
	if err != nil {
		t.Fatalf("stat ledger: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("ledger perm = %o, want 600", perm)
	}
}

func TestRuleHashNormalizationAndEditBoundary(t *testing.T) {
	if RuleHash("  Never   guess.\n\tRead the log. ") != RuleHash("Never guess. Read the log.") {
		t.Fatal("whitespace differences are typography, not a new rule")
	}
	if RuleHash("Never guess. Read the log.") == RuleHash("Never guess. Read the failure log.") {
		t.Fatal("an edited rule is a new rule with a new observation clock")
	}
	if len(RuleHash("anything")) != 16 {
		t.Fatalf("hash length = %d, want 16", len(RuleHash("anything")))
	}
}

func ledgerRow(runDay int, verdict, text string) LedgerRow {
	at := time.Date(2026, 11, runDay, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
	return LedgerRow{
		TS:       at,
		Run:      at,
		Skill:    "systematic-debugging",
		RuleHash: RuleHash(text),
		RuleText: text,
		Verdict:  verdict,
		Threads:  5,
	}
}

// Dead weight needs repetition over time, not one quiet week: a rule exercised
// even once leaves the set, while an unverifiable judge claim says nothing about
// whether the rule was exercised.
func TestUnobservedNoiseQualification(t *testing.T) {
	const text = "Never propose a fix before reading the failing output."

	oneRun := []LedgerRow{ledgerRow(1, Unobserved, text)}
	if noise := UnobservedNoise(oneRun, 2, 7); len(noise) != 0 {
		t.Fatalf("one run is an anecdote, not dead weight: %+v", noise)
	}

	sixDays := []LedgerRow{ledgerRow(1, Unobserved, text), ledgerRow(7, Unobserved, text)}
	if noise := UnobservedNoise(sixDays, 2, 7); len(noise) != 0 {
		t.Fatalf("a six-day span must not qualify for a seven-day floor: %+v", noise)
	}

	eightDays := []LedgerRow{ledgerRow(1, Unobserved, text), ledgerRow(9, Unobserved, text)}
	noise := UnobservedNoise(eightDays, 2, 7)
	rules := noise["systematic-debugging"]
	if len(rules) != 1 {
		t.Fatalf("two runs eight days apart must qualify: %+v", noise)
	}
	if rules[0].Runs != 2 || rules[0].RuleHash != RuleHash(text) || rules[0].First.Day() != 1 || rules[0].Last.Day() != 9 {
		t.Fatalf("noise row lost its provenance: %+v", rules[0])
	}

	for _, verdict := range []string{Compliant, Violated} {
		exercised := append([]LedgerRow{}, eightDays...)
		exercised = append(exercised, ledgerRow(15, verdict, text))
		if noise := UnobservedNoise(exercised, 2, 7); len(noise) != 0 {
			t.Fatalf("one %s verdict means the rule was exercised: %+v", verdict, noise)
		}
	}

	withUnverified := append([]LedgerRow{}, eightDays...)
	withUnverified = append(withUnverified, ledgerRow(15, Unverified, text))
	if noise := UnobservedNoise(withUnverified, 2, 7); len(noise["systematic-debugging"]) != 1 {
		t.Fatalf("unverified is judge noise, not exercise and not absence: %+v", noise)
	}
}

// The same normalized rule in two skills is two separate observation histories:
// deleting it from one skill says nothing about whether another skill uses it.
func TestUnobservedNoiseIsPerSkill(t *testing.T) {
	const text = "Never propose a fix before reading the failing output."
	rows := []LedgerRow{ledgerRow(1, Unobserved, text), ledgerRow(9, Unobserved, text)}
	rows[1].Skill = "other-skill"
	if noise := UnobservedNoise(rows, 2, 7); len(noise) != 0 {
		t.Fatalf("observations must not leak across skills: %+v", noise)
	}
}

func TestLoadLedgerMissingIsEmptyAndCorruptIsAnError(t *testing.T) {
	home := t.TempDir()
	rows, err := LoadLedger(home)
	if err != nil || len(rows) != 0 {
		t.Fatalf("missing ledger must be empty: rows=%+v err=%v", rows, err)
	}
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LedgerPath(home), []byte("{not json}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLedger(home); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("a corrupt ledger must fail closed, not pretend to be empty: %v", err)
	}
}

func violationFixture() ([]Rule, []Verdict) {
	rules := []Rule{
		{Index: 0, Skill: "brand-guidelines", Section: "## Voice", Text: "Never use exclamation marks in user-facing copy."},
		{Index: 1, Skill: "brand-guidelines", Section: "## Voice", Text: "Always write in the second person."},
	}
	verdicts := []Verdict{
		{RuleIndex: 0, Verdict: Violated, ThreadID: "thread-a", Quote: "Great job!", Note: "marketing copy shipped with exclamation marks"},
		{RuleIndex: 0, Verdict: Violated, ThreadID: "thread-b", Quote: "You did it!", Note: "second occurrence"},
		{RuleIndex: 0, Verdict: Compliant, ThreadID: "thread-c", Quote: "second person throughout"},
		{RuleIndex: 1, Verdict: Unverified, ThreadID: "thread-a", Quote: "a quote the thread never said"},
		{RuleIndex: 1, Verdict: Unobserved, ThreadID: "thread-d"},
	}
	return rules, verdicts
}

func loadViolationRows(t *testing.T, home string) []ViolationRow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, "state", "audit_violations.jsonl"))
	if err != nil {
		t.Fatalf("read violation log: %v", err)
	}
	var rows []ViolationRow
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var row ViolationRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("violation log line: %v", err)
		}
		rows = append(rows, row)
	}
	return rows
}

// The violation log is the reviewer's evidence: if a violated verdict's quote,
// note, or thread does not survive the write exactly, the one file that exists
// to let a human recheck the judgement has failed its only job.
func TestAppendViolationsPersistsDetailRows(t *testing.T) {
	home := t.TempDir()
	rules, verdicts := violationFixture()
	now := time.Date(2026, 11, 29, 9, 30, 0, 0, time.UTC)
	if err := AppendViolations(home, rules, verdicts, now); err != nil {
		t.Fatalf("append: %v", err)
	}
	rows := loadViolationRows(t, home)
	if len(rows) != 2 {
		t.Fatalf("only the two violated verdicts may produce detail rows: %+v", rows)
	}
	first := rows[0]
	if first.TS != "2026-11-29T09:30:00Z" || first.Run != first.TS {
		t.Fatalf("run id must be the batch timestamp: %+v", first)
	}
	if first.Skill != "brand-guidelines" {
		t.Fatalf("skill lost: %+v", first)
	}
	if first.RuleHash != RuleHash(rules[0].Text) {
		t.Fatalf("rule hash must match the ledger's hashing: %+v", first)
	}
	if first.ThreadID != "thread-a" || first.Quote != "Great job!" || first.Note != "marketing copy shipped with exclamation marks" {
		t.Fatalf("thread, quote, and note must survive exactly: %+v", first)
	}
	if rows[1].ThreadID != "thread-b" || rows[1].Quote != "You did it!" {
		t.Fatalf("the second violation must be its own row: %+v", rows[1])
	}
}

// Compliant, unobserved, and unverified verdicts are not the reviewer's
// recheck workload: unverified in particular must not produce a detail row,
// because its quote is precisely the evidence the judge failed to prove.
func TestAppendViolationsSkipsNonViolatedVerdicts(t *testing.T) {
	home := t.TempDir()
	rules := []Rule{{Index: 0, Skill: "s", Text: "Never do the thing."}}
	verdicts := []Verdict{
		{RuleIndex: 0, Verdict: Compliant, ThreadID: "t1", Quote: "followed it"},
		{RuleIndex: 0, Verdict: Unobserved, ThreadID: "t2"},
		{RuleIndex: 0, Verdict: Unverified, ThreadID: "t3", Quote: "confabulated"},
	}
	if err := AppendViolations(home, rules, verdicts, time.Now()); err != nil {
		t.Fatalf("append: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "state", "audit_violations.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("a run with no violations must not even create the log: %v", err)
	}
}

// Like the ledger, the violation log is append-only memory: a second run must
// add its rows after the first, never replace them.
func TestAppendViolationsAppendsAcrossRuns(t *testing.T) {
	home := t.TempDir()
	rules, verdicts := violationFixture()
	now := time.Date(2026, 11, 29, 9, 30, 0, 0, time.UTC)
	if err := AppendViolations(home, rules, verdicts, now); err != nil {
		t.Fatalf("first append: %v", err)
	}
	if err := AppendViolations(home, rules, verdicts, now.Add(24*time.Hour)); err != nil {
		t.Fatalf("second append: %v", err)
	}
	rows := loadViolationRows(t, home)
	if len(rows) != 4 {
		t.Fatalf("two runs of two violations must be four rows: %+v", rows)
	}
	if rows[2].Run == rows[0].Run {
		t.Fatalf("the second batch must carry its own run id: %+v", rows)
	}
	info, err := os.Stat(filepath.Join(home, "state", "audit_violations.jsonl"))
	if err != nil {
		t.Fatalf("stat violation log: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("violation log perm = %o, want 600", perm)
	}
}

// The detail row carries a hundred-rune summary, not the full rule: enough to
// recognize it, short enough that the log stays a pointer to evidence rather
// than a copy of the skill.
func TestViolationRowsTruncateLongRuleText(t *testing.T) {
	long := strings.Repeat("a", 150)
	rules := []Rule{{Index: 0, Skill: "s", Text: long}}
	verdicts := []Verdict{{RuleIndex: 0, Verdict: Violated, ThreadID: "t1"}}
	rows := ViolationRows(rules, verdicts, time.Now())
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want 1", rows)
	}
	if got := len([]rune(rows[0].RuleText)); got > 101 {
		t.Fatalf("rule text summary = %d runes, want at most 100 plus the ellipsis", got)
	}
	if !strings.HasPrefix(rows[0].RuleText, strings.Repeat("a", 100)) {
		t.Fatalf("summary must be the rule's first hundred runes: %q", rows[0].RuleText)
	}
}

func TestLoadViolationsMissingIsEmptyAndCorruptIsAnError(t *testing.T) {
	home := t.TempDir()
	rows, err := LoadViolations(home)
	if err != nil || len(rows) != 0 {
		t.Fatalf("missing violation log must be empty: rows=%+v err=%v", rows, err)
	}
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ViolationsPath(home), []byte("{not json}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadViolations(home); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("a corrupt violation log must fail closed, not pretend to be empty: %v", err)
	}
}

// Collision feedback needs the full rule while violation rows deliberately
// store only a summary. The hash join must restore exactly the same skill's
// rule: an identical rule in another skill is a separate lifecycle and must
// never become this row's text.
func TestResolveViolationRuleTextsUsesSkillAndHash(t *testing.T) {
	full := strings.Repeat("read the failing output before editing. ", 8)
	summary := truncateRunes(full, 100)
	row := ViolationRow{Skill: "brand-guidelines", RuleHash: RuleHash(full), RuleText: summary}
	ledger := []LedgerRow{
		{Skill: "other-skill", RuleHash: row.RuleHash, RuleText: "wrong skill text"},
		{Skill: "brand-guidelines", RuleHash: row.RuleHash, RuleText: full},
	}
	resolved := ResolveViolationRuleTexts([]ViolationRow{row}, ledger)
	if len(resolved) != 1 || resolved[0].RuleText != full {
		t.Fatalf("full rule was not restored by skill+hash: %+v", resolved)
	}
	unmatched := ResolveViolationRuleTexts([]ViolationRow{{Skill: "missing", RuleHash: row.RuleHash, RuleText: summary}}, ledger)
	if unmatched[0].RuleText != summary {
		t.Fatalf("an unmatched row must keep its summary rather than borrowing text: %+v", unmatched)
	}
	if row.RuleText != summary {
		t.Fatal("resolution must not mutate the caller's row")
	}
}
