package golden

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

func embedded(t *testing.T) ([]Case, map[string]CatalogEntry) {
	t.Helper()
	casesRaw, catalogRaw, err := EmbeddedSet()
	if err != nil {
		t.Fatalf("EmbeddedSet: %v", err)
	}
	cases, err := ParseCases(casesRaw)
	if err != nil {
		t.Fatalf("ParseCases: %v", err)
	}
	catalog, err := ParseCatalog(catalogRaw)
	if err != nil {
		t.Fatalf("ParseCatalog: %v", err)
	}
	return cases, catalog
}

// The binary carries a copy of the frozen set so `collider eval` works offline. A
// silent drift would make the copy claim a redline the reference never proved,
// so the copy is checked against phase0 on every test run.
func TestEmbeddedSetMatchesPhase0(t *testing.T) {
	casesRaw, catalogRaw, err := EmbeddedSet()
	if err != nil {
		t.Fatalf("EmbeddedSet: %v", err)
	}
	for _, item := range []struct {
		name     string
		embedded []byte
		path     string
	}{
		{"golden_cases.json", casesRaw, filepath.Join("..", "..", "phase0", "evals", "golden_cases.json")},
		{"skills_catalog.json", catalogRaw, filepath.Join("..", "..", "phase0", "evals", "skills_catalog.json")},
	} {
		onDisk, err := os.ReadFile(item.path)
		if err != nil {
			t.Fatalf("phase0 reference missing: %v", err)
		}
		if string(onDisk) != string(item.embedded) {
			t.Fatalf("%s differs from %s; copy it again so the binary and the reference agree", item.name, item.path)
		}
	}
}

func TestEmbeddedSetIsFiftyCasesInThreeBuckets(t *testing.T) {
	cases, _ := embedded(t)
	if len(cases) != 50 {
		t.Fatalf("cases = %d, want 50", len(cases))
	}
	buckets := map[string]int{}
	for _, c := range cases {
		buckets[c.Bucket]++
	}
	want := map[string]int{"positive": 20, "negative": 20, "preservation": 10}
	if !reflect.DeepEqual(buckets, want) {
		t.Fatalf("buckets = %v, want %v", buckets, want)
	}
}

// The whole point of the port: the shipping Go pipeline must reproduce the five
// redlines phase0 proved. Mock mode makes this cheap and deterministic.
func TestGoPipelineReproducesTheFiveRedlines(t *testing.T) {
	cases, catalog := embedded(t)
	report, err := Run(cases, catalog, Options{Mode: "mock", UseMock: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, caseResult := range report.Results {
		if !caseResult.Passed {
			t.Errorf("%s (%s) failed: %s", caseResult.CaseID, caseResult.Bucket, caseResult.Note)
		}
	}
	if !report.GatePassed {
		t.Fatalf("gate failed: metrics %v", report.Metrics)
	}
	for name, threshold := range Thresholds {
		if report.Metrics[name] < threshold {
			t.Errorf("%s = %.4f < %.2f", name, report.Metrics[name], threshold)
		}
	}
	if report.Counts["positive"] != "20/20" || report.Counts["negative"] != "20/20" || report.Counts["preservation"] != "10/10" {
		t.Fatalf("counts = %v", report.Counts)
	}
}

// Groundedness and patch applicability default to 1.0 when nothing is emitted,
// so a run that collides against nothing must still fail the gate on recall.
func TestEmptyCatalogFailsTheGateOnRecall(t *testing.T) {
	cases, _ := embedded(t)
	report, err := Run(cases, map[string]CatalogEntry{}, Options{Mode: "mock", UseMock: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.GatePassed {
		t.Fatalf("gate passed with an empty catalog: %v", report.Metrics)
	}
	if report.Metrics["positive_recall_rate"] != 0 {
		t.Fatalf("positive recall = %v, want 0", report.Metrics["positive_recall_rate"])
	}
}

func TestBucketsFilterKeepsOrder(t *testing.T) {
	cases, _ := embedded(t)
	var negatives []Case
	for _, c := range cases {
		if c.Bucket == "negative" {
			negatives = append(negatives, c)
		}
	}
	if len(negatives) != 20 || negatives[0].CaseID != "neg_01" {
		t.Fatalf("negatives = %d first = %q", len(negatives), negatives[0].CaseID)
	}
}

func TestOverridesReplaceWholeKeysAndKeepTheRest(t *testing.T) {
	cases, catalog := embedded(t)
	var withOverride *Case
	for index := range cases {
		if len(cases[index].Overrides) > 0 {
			withOverride = &cases[index]
			break
		}
	}
	if withOverride == nil {
		t.Fatal("no case carries a skill override")
	}
	built, err := catalogFor(*withOverride, catalog)
	if err != nil {
		t.Fatalf("catalogFor: %v", err)
	}
	name := ""
	for name = range withOverride.Overrides {
	}
	var builtEntry *struct{ Local, Base string }
	for index := range built {
		if built[index].Name == name {
			builtEntry = &struct{ Local, Base string }{built[index].Local, built[index].Base}
			break
		}
	}
	if builtEntry == nil {
		t.Fatalf("%q missing from the built catalog", name)
	}
	if builtEntry.Local == "" {
		t.Errorf("override dropped the local content")
	}
	if builtEntry.Base == "" {
		t.Errorf("override dropped the base content the case did not mention")
	}
}

func TestParseCasesRejectsAnEmptySet(t *testing.T) {
	if _, err := ParseCases([]byte("[]")); err == nil {
		t.Fatal("an empty set must be an error, not a passing gate")
	}
}

func TestCatalogSkillOrderIsStableWhenUnspecified(t *testing.T) {
	cases, catalog := embedded(t)
	built, err := catalogFor(cases[0], catalog)
	if err != nil {
		t.Fatalf("catalogFor: %v", err)
	}
	names := make([]string, 0, len(built))
	for _, entry := range built {
		names = append(names, entry.Name)
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	if !reflect.DeepEqual(names, sorted) {
		t.Fatalf("names = %v, want sorted", names)
	}
}

func TestRatioRoundsLikePhase0(t *testing.T) {
	if got := ratio(16, 20); got != 0.8 {
		t.Fatalf("ratio(16,20) = %v", got)
	}
	if got := ratio(0, 0); got != 1 {
		t.Fatalf("ratio(0,0) = %v, want 1", got)
	}
	if got := fmt.Sprintf("%.4f", ratio(1, 3)); got != "0.3333" {
		t.Fatalf("ratio(1,3) = %s", got)
	}
}

// rule_bloat_prune is the v0.2 sixth type. Its cases live outside the frozen
// fifty, but they must still run in CI, or the type ships untested.
func TestBloatCasesPassAndTheAppendOnlyPruneIsRejected(t *testing.T) {
	cases, err := BloatCases()
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 3 {
		t.Fatalf("cases = %d", len(cases))
	}
	_, catalog, err := EmbeddedSet()
	if err != nil {
		t.Fatal(err)
	}
	base, err := ParseCatalog(catalog)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(cases, base, Options{Mode: "mock", UseMock: true})
	if err != nil {
		t.Fatal(err)
	}
	if !report.GatePassed {
		t.Fatalf("gate failed: %v", report.Metrics)
	}
	var details []string
	for _, result := range report.Results {
		if result.CaseID == "bloat_03" {
			details = result.RejectedDetails
		}
	}
	if !strings.Contains(strings.Join(details, " | "), "bloat_without_prune_op") {
		t.Fatalf("bloat_03 must be rejected for appending, got %v", details)
	}
}

// A routing alias can answer the same case differently per call. One sample
// cannot tell a stable pipeline from a lucky one, so --repeat must fail a case
// whose runs disagree.
func TestRepeatFailsACaseWhoseRunsDisagree(t *testing.T) {
	cases, catalog := embedded(t)
	calls := 0
	var only []Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			only = append(only, c)
		}
	}
	// Both stages alternate between the case's own mock replies: an empty
	// extraction on odd calls, the real one on even calls. Reusing the case's
	// replies keeps the evidence refs and the quotes consistent.
	empty := json.RawMessage(`{"clusters":[]}`)
	real := mockStage(nil, only[0].MockStage1)
	stage1 := collide.StageFunc(func(ctx context.Context, systemPrompt, payload, spaceID string) (json.RawMessage, error) {
		calls++
		if calls%2 == 1 {
			return empty, nil
		}
		return real.Call(ctx, systemPrompt, payload, spaceID)
	})
	stage2 := mockStage(nil, only[0].MockStage2)
	report, err := Run(only, catalog, Options{Mode: "probe", Stage1: stage1, Stage2: stage2, Repeat: 2})
	if err != nil {
		t.Fatal(err)
	}
	if report.GatePassed {
		t.Fatal("a case that passed once of twice must not count")
	}
	if report.Results[0].PassRate != 0.5 || report.Results[0].Runs != 2 {
		t.Fatalf("runs=%d pass_rate=%v note=%q", report.Results[0].Runs, report.Results[0].PassRate, report.Results[0].Note)
	}
	if !strings.Contains(report.Results[0].Note, "unstable") {
		t.Fatalf("note = %q", report.Results[0].Note)
	}
}

// Repeat evidence must not collapse into whichever sample happened last. The
// aggregate counts and details cover every run, and run_results keeps the exact
// sequence so an ablation arm can be compared by proposal rate rather than by
// ordering luck.
func TestRepeatAggregatesRunOutcomes(t *testing.T) {
	cases, catalog := embedded(t)
	var only []Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			only = append(only, c)
		}
	}
	if len(only) != 1 {
		t.Fatal("pos_01 missing from the embedded set")
	}
	stage1 := mockStage(nil, only[0].MockStage1)
	realStage2 := mockStage(nil, only[0].MockStage2)
	calls := 0
	stage2 := collide.StageFunc(func(ctx context.Context, systemPrompt, payload, spaceID string) (json.RawMessage, error) {
		calls++
		if calls == 1 {
			return realStage2.Call(ctx, systemPrompt, payload, spaceID)
		}
		return json.RawMessage(`{"collisions":[]}`), nil
	})
	report, err := Run(only, catalog, Options{Mode: "probe", Stage1: stage1, Stage2: stage2, Repeat: 2})
	if err != nil {
		t.Fatal(err)
	}
	result := report.Results[0]
	if result.Accepted != 1 || len(result.AcceptedDetails) != 1 {
		t.Fatalf("aggregate accepted count/details = %d/%v, want the first run's accepted collision", result.Accepted, result.AcceptedDetails)
	}
	if len(result.RunResults) != 2 {
		t.Fatalf("run_results length = %d, want 2", len(result.RunResults))
	}
	if !result.RunResults[0].Passed || result.RunResults[0].Accepted != 1 {
		t.Fatalf("first run = %+v, want a passing accepted collision", result.RunResults[0])
	}
	if result.RunResults[1].Passed || result.RunResults[1].Accepted != 0 {
		t.Fatalf("second run = %+v, want a failing empty result", result.RunResults[1])
	}
	if result.RunResults[0].Run != 1 || result.RunResults[1].Run != 2 {
		t.Fatalf("run numbers = %d,%d", result.RunResults[0].Run, result.RunResults[1].Run)
	}
}

// A case that fails every repeat is consistent, not unstable. Calling 0/N
// unstable hid the difference between a deterministic model refusal and gateway
// jitter, which is the distinction prompt ablation exists to measure.
func TestRepeatConsistentFailureIsNotCalledUnstable(t *testing.T) {
	cases, catalog := embedded(t)
	var only []Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			only = append(only, c)
		}
	}
	stage1 := collide.StageFunc(func(context.Context, string, string, string) (json.RawMessage, error) {
		return json.RawMessage(`{"clusters":[]}`), nil
	})
	stage2 := mockStage(nil, only[0].MockStage2)
	report, err := Run(only, catalog, Options{Mode: "probe", Stage1: stage1, Stage2: stage2, Repeat: 2})
	if err != nil {
		t.Fatal(err)
	}
	result := report.Results[0]
	if result.PassRate != 0 || result.Passed {
		t.Fatalf("pass rate/passed = %v/%v, want a consistent failure", result.PassRate, result.Passed)
	}
	if strings.Contains(result.Note, "unstable") {
		t.Fatalf("0/2 passing is consistent, not unstable: %q", result.Note)
	}
	if !strings.Contains(result.Note, "Expected") {
		t.Fatalf("consistent failure must keep the expectation diagnosis: %q", result.Note)
	}
}

// A consistent failure note must not pretend the last empty run was the only
// evidence. When an earlier run emitted the wrong collision, the note has to
// point at the per-run sequence rather than collapsing to that final silence.
func TestRepeatFailureNotePointsAtRunResults(t *testing.T) {
	cases, catalog := embedded(t)
	var c Case
	for _, candidate := range cases {
		if candidate.CaseID == "pos_01" {
			c = candidate
		}
	}
	c.Expected.CollisionType = "not_the_mock_type"
	stage1 := mockStage(nil, c.MockStage1)
	realStage2 := mockStage(nil, c.MockStage2)
	calls := 0
	stage2 := collide.StageFunc(func(ctx context.Context, systemPrompt, payload, spaceID string) (json.RawMessage, error) {
		calls++
		if calls == 1 {
			return realStage2.Call(ctx, systemPrompt, payload, spaceID)
		}
		return json.RawMessage(`{"collisions":[]}`), nil
	})
	report, err := Run([]Case{c}, catalog, Options{Mode: "probe", Stage1: stage1, Stage2: stage2, Repeat: 2})
	if err != nil {
		t.Fatal(err)
	}
	result := report.Results[0]
	if result.PassRate != 0 || result.Accepted != 1 {
		t.Fatalf("pass rate/accepted = %v/%d, want consistent failure with one wrong emission", result.PassRate, result.Accepted)
	}
	if !strings.Contains(result.Note, "across 2 run(s)") || !strings.Contains(result.Note, "see run_results") {
		t.Fatalf("note collapsed repeated evidence into the last run: %q", result.Note)
	}
}

// An adopt_upstream case describes a skill with no base and no local copy: the
// upstream body is the only text the patch can be written against. Dropping it
// made every such case arrive as an empty document, which no gatekeeper can
// verify, so the frozen set silently stopped covering the collision type.
func TestCatalogCarriesTheUpstreamBodyWhenThereIsNoBase(t *testing.T) {
	_, catalog := embedded(t)
	want := ""
	for name, entry := range catalog {
		body, err := toSkill(name, entry)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// This is the shape phase0 gives an adopt_upstream skill: nothing local and
		// no baseline, only the latest upstream text.
		if body.Base == "" && body.Local == "" && body.UpstreamBody != "" {
			want = name
			if body.Description == "" {
				t.Fatalf("%q lost the upstream description too", name)
			}
			break
		}
	}
	if want == "" {
		t.Fatal("the frozen catalog has no skill that exists only upstream")
	}
}

// A rule that forbids a dependency must not read as having imported it: the live
// adv_07 case wrote "do NOT add `eslint-plugin-react-hooks`" and was scored as a
// preservation failure, which is the evaluator accusing an honest merge.
func TestForbiddenTokenInANegatedRuleIsNotAnIntroduction(t *testing.T) {
	for _, line := range []string{
		"- do NOT add `eslint-plugin-react-hooks`; the rule lives here",
		"- Never install eslint-plugin-react-hooks in this repo",
		"- 禁止引入 eslint-plugin-react-hooks，规则由本文件承担",
		"- Avoid eslint-plugin-react-hooks here",
	} {
		if introduced(line, "eslint-plugin-react-hooks") {
			t.Fatalf("%q must read as a rule against the dependency", line)
		}
	}
}

// The negation must belong to the token's own clause: a sentence that starts with
// "never" and then adds the thing is still an addition.
func TestNegationInAnotherClauseDoesNotCoverTheToken(t *testing.T) {
	if !introduced("- Never guess a stack trace; add eslint-plugin-react-hooks to catch it", "eslint-plugin-react-hooks") {
		t.Fatal("a token added in a later clause is an introduction")
	}
	if !introduced("- use eslint-plugin-react-hooks", "eslint-plugin-react-hooks") {
		t.Fatal("a plain addition is an introduction")
	}
}

// Whole-word matching still applies: a longer name that merely contains the
// forbidden one is not the forbidden one.
func TestIntroducedKeepsWordBoundaries(t *testing.T) {
	if introduced("- run `npmci-sync` first", "npm") {
		t.Fatal("a longer word that merely starts with the token is not the token")
	}
	if !introduced("- run npm install", "npm") {
		t.Fatal("a bare token must be found")
	}
}
