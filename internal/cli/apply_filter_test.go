package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

// stubFlags is the smallest flag reader parseApplyFilters accepts. Using it keeps
// these tests about the parser instead of about cobra wiring.
type stubFlags struct {
	slice map[string][]string
	str   map[string]string
}

func (s stubFlags) GetStringSlice(name string) ([]string, error) { return s.slice[name], nil }
func (s stubFlags) GetString(name string) (string, error)        { return s.str[name], nil }

func filterFlags(pairs ...string) stubFlags {
	return stubFlags{slice: map[string][]string{"filter": pairs}, str: map[string]string{}}
}

func acceptedFor(skill, collisionType, severity, project string) collide.Accepted {
	return collide.Accepted{
		Severity:  severity,
		Project:   project,
		Candidate: collide.Candidate{SkillName: skill, CollisionType: collisionType},
	}
}

func TestParseApplyFiltersRejectsTyposThatWouldWidenSelection(t *testing.T) {
	cases := []struct {
		name  string
		flags stubFlags
		want  string
	}{
		{"keyless", filterFlags("high"), "wants key=value"},
		{"unknown key", filterFlags("serveity=high"), "unknown --filter key"},
		{"empty value", filterFlags("severity="), "has no value"},
		{"unknown severity", filterFlags("severity=critical"), "unknown severity"},
		{"unknown type", filterFlags("type=make_it_better"), "unknown collision type"},
		{"unknown threshold", stubFlags{str: map[string]string{"min-severity": "urgent"}}, "unknown --min-severity"},
	}
	for _, tc := range cases {
		if _, err := parseApplyFilters(tc.flags); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}

// The no-flag case must be a filter that matches everything, not a branch the
// caller has to remember.
func TestEmptyFilterMatchesEverythingAndIsInactive(t *testing.T) {
	filter, err := parseApplyFilters(stubFlags{})
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if filter.active() {
		t.Fatal("an empty filter must not report itself as constraining")
	}
	if !filter.matches(acceptedFor("s", "missing_guardrail", "", "")) {
		t.Fatal("an empty filter must match a collision with no severity and no project")
	}
}

func TestFilterNarrowsOnEachKey(t *testing.T) {
	high := acceptedFor("systematic-debugging", "missing_guardrail", "high", "/work/alpha")
	low := acceptedFor("deploy", "trigger_mismatch", "low", "/work/beta")

	filter, err := parseApplyFilters(filterFlags("severity=high"))
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if !filter.matches(high) || filter.matches(low) {
		t.Fatal("severity=high must select only the high collision")
	}

	filter, err = parseApplyFilters(filterFlags("type=trigger_mismatch"))
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if filter.matches(high) || !filter.matches(low) {
		t.Fatal("type must select by collision type")
	}

	filter, err = parseApplyFilters(filterFlags("project=/work/alpha"))
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if !filter.matches(high) || filter.matches(low) {
		t.Fatal("project must select by project directory")
	}

	filter, err = parseApplyFilters(filterFlags("skill=deploy"))
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if filter.matches(high) || !filter.matches(low) {
		t.Fatal("skill must select by skill name")
	}
}

// Several values of one key are alternatives; different keys are constraints
// that must all hold.
func TestFilterComposesValuesWithOrAndKeysWithAnd(t *testing.T) {
	high := acceptedFor("systematic-debugging", "missing_guardrail", "high", "/work/alpha")
	low := acceptedFor("deploy", "trigger_mismatch", "low", "/work/beta")
	medium := acceptedFor("deploy", "missing_guardrail", "medium", "/work/alpha")

	filter, err := parseApplyFilters(filterFlags("severity=high", "severity=low"))
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if !filter.matches(high) || !filter.matches(low) || filter.matches(medium) {
		t.Fatal("repeated severity values must be alternatives")
	}

	filter, err = parseApplyFilters(filterFlags("severity=medium", "project=/work/alpha"))
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if !filter.matches(medium) || filter.matches(high) || filter.matches(low) {
		t.Fatal("different keys must all hold")
	}
}

func TestMinSeverityIsAThresholdAndComposesWithSeverity(t *testing.T) {
	high := acceptedFor("s", "missing_guardrail", "high", "")
	medium := acceptedFor("s", "missing_guardrail", "medium", "")
	low := acceptedFor("s", "missing_guardrail", "low", "")

	filter, err := parseApplyFilters(stubFlags{str: map[string]string{"min-severity": "medium"}})
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if !filter.matches(high) || !filter.matches(medium) || filter.matches(low) {
		t.Fatal("--min-severity=medium must select medium and high")
	}

	filter, err = parseApplyFilters(stubFlags{
		slice: map[string][]string{"filter": {"severity=low"}},
		str:   map[string]string{"min-severity": "medium"},
	})
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if filter.matches(low) || filter.matches(medium) || filter.matches(high) {
		t.Fatal("--filter severity=low with --min-severity=medium must select nothing, not one or the other")
	}
}

// An unknown severity is a miss under any threshold. Ranking it as `low` would
// let a prompt change widen a CI filter without anyone noticing.
func TestUnknownSeverityNeverPassesAThreshold(t *testing.T) {
	filter, err := parseApplyFilters(stubFlags{str: map[string]string{"min-severity": "low"}})
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	if filter.matches(acceptedFor("s", "missing_guardrail", "critical", "")) {
		t.Fatal("a severity the prompt does not define must not pass --min-severity")
	}
	if filter.matches(acceptedFor("s", "missing_guardrail", "", "")) {
		t.Fatal("a collision with no severity must not pass --min-severity")
	}
}

func TestFilterDescribeNamesEveryConstraint(t *testing.T) {
	filter, err := parseApplyFilters(filterFlags("severity=high", "skill=deploy"))
	if err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	description := filter.describe()
	for _, want := range []string{"severity=high", "skill=deploy"} {
		if !strings.Contains(description, want) {
			t.Fatalf("describe() = %q, missing %q", description, want)
		}
	}
	if _, err := parseApplyFilters(stubFlags{str: map[string]string{"min-severity": "high"}}); err != nil {
		t.Fatalf("parseApplyFilters: %v", err)
	}
	threshold, _ := parseApplyFilters(stubFlags{str: map[string]string{"min-severity": "high"}})
	if !strings.Contains(threshold.describe(), "min-severity=high") {
		t.Fatalf("describe() = %q, missing the threshold", threshold.describe())
	}
}

// End to end: a filter that selects nothing must fail loudly instead of writing
// an empty run that looks like a clean one.
func TestApplyFilterThatMatchesNothingFails(t *testing.T) {
	home := setupHome(t)
	dest := filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(dest, []byte(localSkill), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	path := writeReport(t, home, collide.Accepted{
		Severity:  "high",
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest,
		BaseHash:  hashText(localSkill),
		Patched:   strings.Replace(localSkill, "- Reproduce the failure.", "- Reproduce the failure.\n- Read the error verbatim.", 1),
	})
	_, stderr, err := runCLI(t, "apply", "--report", path, "--yes", "--filter", "severity=low")
	if err == nil {
		t.Fatal("a filter that selects nothing must fail")
	}
	if !strings.Contains(stderr+err.Error(), "severity=low") {
		t.Fatalf("the error must name the filter, got %v (stderr %s)", err, stderr)
	}
	if written, readErr := os.ReadFile(dest); readErr != nil || string(written) != localSkill {
		t.Fatalf("a refused run must leave the skill untouched (%v)", readErr)
	}
}
