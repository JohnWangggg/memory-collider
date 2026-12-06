package collide

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/friction"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/projects"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

const baseSkill = `---
name: systematic-debugging
description: Debug by evidence, not by guessing
tags: [debugging]
---

# Systematic Debugging

## Core Rules

- Never propose a fix before you have read the failing output.
- Reproduce the failure before changing code.

## Local Constraints

<!-- memory-collider:preserve:start -->
- Python: use uv, never pip.
<!-- memory-collider:preserve:end -->
`

const frictionQuote = "别猜了，先看日志，我已经说第三遍"

func evidenceThread() trace.Thread {
	return trace.Thread{
		ID:     "omp-1",
		Source: "omp",
		Messages: []trace.Message{
			{Index: 0, Role: "user", Content: "build 一直失败"},
			{Index: 1, Role: "assistant", Content: "[tool_call:bash] go build ./..."},
			{Index: 2, Role: "tool", Content: "undefined: Memory Collider", ToolName: "bash", IsError: true},
			{Index: 3, Role: "assistant", Content: "[tool_call:bash] go test ./..."},
			{Index: 4, Role: "tool", Content: "FAIL memory-collider/internal/cli", ToolName: "bash", IsError: true},
			{Index: 5, Role: "user", Content: frictionQuote},
		},
	}
}

func fakeStage(t *testing.T, wantKey string, reply any) llm.Stage {
	t.Helper()
	return StageFunc(func(_ context.Context, systemPrompt, userPayload, _ string) (json.RawMessage, error) {
		if !strings.Contains(userPayload, wantKey) {
			t.Fatalf("payload missing %q", wantKey)
		}
		if strings.TrimSpace(systemPrompt) == "" {
			t.Fatal("system prompt was empty")
		}
		return json.Marshal(reply)
	})
}

func skillCatalog(t *testing.T) []skill.Skill {
	t.Helper()
	_, body, err := skill.Parse(baseSkill)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return []skill.Skill{{
		Name:        "systematic-debugging",
		Scope:       "global",
		Upstream:    "fixture",
		Description: "Debug by evidence, not by guessing",
		Tags:        []string{"debugging"},
		Base:        body,
		HasLocal:    false,
	}}
}

func goodCluster() Cluster {
	return Cluster{
		ClusterID:        "fc_001",
		FrictionCategory: "blind_guessing",
		SkillHint:        "systematic-debugging",
		Tags:             []string{"debugging"},
		Summary:          "Agent guessed fixes before reading the build error",
		Evidences:        []Evidence{{ThreadID: "omp-1", VerbatimQuote: frictionQuote, MessageRange: []int{3, 5}}},
	}
}

func TestPipelineAcceptsVerifiableCollisionAndProducesApplicablePatch(t *testing.T) {
	runner := &Runner{
		Stage1: fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{goodCluster()}}),
		Stage2: fakeStage(t, `"skills"`, map[string]any{"collisions": []Candidate{{
			SkillName:     "systematic-debugging",
			CollisionType: "missing_guardrail",
			Confidence:    0.86,
			EvidenceRefs:  []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: "别猜了，先看日志"}},
			Rationale:     "local skill has no read-the-output-first rule",
			PatchOps:      []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the failing output verbatim before proposing a fix."}},
		}}}),
		Options:  Options{MinConfidence: 0.75, MaxSuggestions: 8, MaxSkillTokens: 2500, TopK: 3, ReplayMessages: 80, MinScore: 1.0, MaxTraces: 5},
		Redactor: testEngine(t),
	}

	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Selected != 1 {
		t.Fatalf("expected the thread to be selected: %+v", report)
	}
	if len(report.Clusters) != 1 {
		t.Fatalf("expected one cluster: %+v", report.Clusters)
	}
	if len(report.Accepted) != 1 || len(report.Rejected) != 0 {
		t.Fatalf("expected one acceptance, got accepted=%+v rejected=%+v", report.Accepted, report.Rejected)
	}
	item := report.Accepted[0]
	if !strings.Contains(item.Patched, "Read the failing output verbatim") {
		t.Fatalf("patch not applied: %s", item.Patched)
	}
	if !strings.Contains(item.Patched, "use uv, never pip") {
		t.Fatalf("preserve block lost: %s", item.Patched)
	}
	if item.BaseHash == "" || item.Diff == "" {
		t.Fatalf("missing hash/diff: %+v", item)
	}
}

func TestGatekeeperRejectsUnverifiableAndMalformedCandidates(t *testing.T) {
	runner := &Runner{
		Stage1: fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{goodCluster()}}),
		Stage2: fakeStage(t, `"skills"`, map[string]any{"collisions": []Candidate{
			{
				SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9,
				EvidenceRefs: []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: "这句引用在证据里根本不存在"}},
				PatchOps:     []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- x"}},
			},
			{
				SkillName: "systematic-debugging", CollisionType: "made_up_type", Confidence: 0.95,
				EvidenceRefs: []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
				PatchOps:     []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- y"}},
			},
			{
				SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.10,
				EvidenceRefs: []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
				PatchOps:     []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- z"}},
			},
			{
				SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9,
				EvidenceRefs: []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
				PatchOps:     []patch.Op{{Op: "append_to_section", SectionHeading: "## Local Constraints", Content: "- use pip"}},
			},
		}}),
		Options:  Options{MinConfidence: 0.75, MaxSuggestions: 8, MaxSkillTokens: 2500, TopK: 3, ReplayMessages: 80, MinScore: 1.0, MaxTraces: 5},
		Redactor: testEngine(t),
	}

	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Accepted) != 0 {
		t.Fatalf("nothing should be accepted: %+v", report.Accepted)
	}
	if len(report.Rejected) != 4 {
		t.Fatalf("expected 4 rejections, got %d: %+v", len(report.Rejected), report.Rejected)
	}
	joined := ""
	for _, item := range report.Rejected {
		joined += strings.Join(item.Reasons, ",") + "\n"
	}
	for _, want := range []string{"unverified_citation", "invalid_collision_type", "below_confidence_threshold", "preserve block"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing reason %q in:\n%s", want, joined)
		}
	}
}

func TestCapSuppressesExtras(t *testing.T) {
	gate := Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 1,
		MaxSkillTokens: 2500,
		Catalog:        map[string]skill.Skill{"systematic-debugging": catalogEntry(t)},
		Clusters:       []Cluster{goodCluster()},
	}
	candidate := Candidate{
		SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9,
		EvidenceRefs: []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
		PatchOps:     []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- a"}},
	}
	accepted, rejected, suppressed := gate.Verify([]Candidate{candidate, candidate})
	if len(accepted) != 1 || len(rejected) != 1 || suppressed != 0 {
		t.Fatalf("duplicate skill must be rejected, not suppressed: accepted=%d rejected=%d suppressed=%d", len(accepted), len(rejected), suppressed)
	}

	other := candidate
	other.SkillName = "systematic-debugging"
	gate.Catalog["other-skill"] = catalogEntry(t)
	other.SkillName = "other-skill"
	accepted, _, suppressed = gate.Verify([]Candidate{candidate, other})
	if len(accepted) != 1 || suppressed != 1 {
		t.Fatalf("second distinct skill must be suppressed by cap: accepted=%d suppressed=%d", len(accepted), suppressed)
	}
}

func catalogEntry(t *testing.T) skill.Skill {
	t.Helper()
	_, body, err := skill.Parse(strings.Replace(baseSkill, "systematic-debugging", "other-skill", 1))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return skill.Skill{Name: "other-skill", Base: body, BasePath: "x/SKILL.md"}
}

func TestNoSelectedThreadsIsNotAnError(t *testing.T) {
	runner := &Runner{Stage1: nil, Stage2: nil, Options: Options{MinConfidence: 0.75, MaxSuggestions: 8, MinScore: 1.0}, Redactor: testEngine(t)}
	report, err := runner.Run(context.Background(), []trace.Thread{{
		ID: "clean", Messages: []trace.Message{{Index: 0, Role: "user", Content: "add a flag"}},
	}}, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Selected != 0 || len(report.Warnings) == 0 {
		t.Fatalf("expected a warning and no selection: %+v", report)
	}
}

func TestStageOneOnlyStopsBeforeCollide(t *testing.T) {
	runner := &Runner{
		Stage1: fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{goodCluster()}}),
		Stage2: StageFunc(func(context.Context, string, string, string) (json.RawMessage, error) {
			t.Fatal("stage 2 must not run")
			return nil, nil
		}),
		Options:  Options{MinConfidence: 0.75, MaxSuggestions: 8, TopK: 3, ReplayMessages: 80, MinScore: 1.0, Stage1Only: true},
		Redactor: testEngine(t),
	}
	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Clusters) != 1 || len(report.Accepted) != 0 {
		t.Fatalf("stage1-only must stop after clusters: %+v", report)
	}
}

func TestWriteReportUsesPrivatePermissions(t *testing.T) {
	home := t.TempDir()
	path, err := WriteReport(home, "r.json", Report{Version: "1", Screened: 3})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o600)
	if filepath.Dir(path) != filepath.Join(home, "reports") {
		t.Fatalf("unexpected dir %s", filepath.Dir(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(raw), `"threads_screened": 3`) {
		t.Fatalf("unexpected body:\n%s", raw)
	}
}

func TestPromptsCarryTheDiscriminator(t *testing.T) {
	for _, want := range []string{"(New)", "（新增）", "Added in", "missing_guardrail", "upstream_upgrade"} {
		if !strings.Contains(stage2Prompt, want) {
			t.Fatalf("stage 2 prompt lost %q", want)
		}
	}
	for _, want := range []string{"blind_guessing", "tool_error_loop", "verbatim_quote"} {
		if !strings.Contains(stage1Prompt, want) {
			t.Fatalf("stage 1 prompt lost %q", want)
		}
	}
}

func TestPromptOverridesIncludeTheEmptyPrompt(t *testing.T) {
	var runner Runner
	if runner.stage1SystemPrompt() != stage1Prompt || runner.stage2SystemPrompt() != stage2Prompt {
		t.Fatal("nil overrides must keep the embedded prompts")
	}

	custom := "custom extraction contract"
	empty := ""
	runner.Stage1Prompt = &custom
	runner.Stage2Prompt = &empty
	if runner.stage1SystemPrompt() != custom {
		t.Fatalf("stage 1 override = %q", runner.stage1SystemPrompt())
	}
	if runner.stage2SystemPrompt() != "" {
		t.Fatalf("an empty stage 2 ablation arm must stay empty, got %q", runner.stage2SystemPrompt())
	}
}

func TestRecallPrefersTaggedSkills(t *testing.T) {
	catalog := skillCatalog(t)
	ranked := skill.Recall("debugging a build failure", []string{"debugging"}, catalog, 3)
	if len(ranked) != 1 || ranked[0].Name != "systematic-debugging" {
		t.Fatalf("recall missed the only skill: %+v", ranked)
	}
	if ranked := skill.Recall("zzz unrelated", nil, catalog, 3); len(ranked) != 0 {
		t.Fatalf("recall must not invent matches: %+v", ranked)
	}
}

// secretThread runs a step whose output carries a real credential shape: the model
// must never see it.
func secretThread() trace.Thread {
	return trace.Thread{
		ID:     "omp-secret",
		Source: "omp",
		Messages: []trace.Message{
			{Index: 0, Role: "user", Content: "curl 挂了"},
			{Index: 1, Role: "assistant", Content: "[tool_call:bash] curl -H 'Authorization: Bearer sk-proj-abcdefghijklmnopqrstuvwxyz012345' https://10.4.5.6/internal.corp/x"},
			{Index: 2, Role: "tool", Content: "curl: (7) Failed to connect to 10.4.5.6 port 443", ToolName: "bash", IsError: true},
			{Index: 3, Role: "assistant", Content: "[tool_call:bash] make test"},
			{Index: 4, Role: "tool", Content: "FAIL: TestBind", ToolName: "bash", IsError: true},
			{Index: 5, Role: "user", Content: "别猜了，先看日志"},
		},
	}
}

func TestRunnerRedactsBeforeAnyGatewaySeesThePayload(t *testing.T) {
	var seen string
	capture := func(_ context.Context, _ string, userPayload, _ string) (json.RawMessage, error) {
		seen += userPayload
		if strings.Contains(userPayload, `"threads"`) {
			return json.Marshal(map[string]any{"clusters": []Cluster{goodCluster()}})
		}
		return json.Marshal(map[string]any{"collisions": []Candidate{}})
	}
	engine, err := redact.New(redact.Options{EntropyEnabled: true})
	if err != nil {
		t.Fatalf("redact.New: %v", err)
	}
	runner := &Runner{
		Stage1:   StageFunc(capture),
		Stage2:   StageFunc(capture),
		Options:  Defaults(),
		Redactor: engine,
	}
	report, err := runner.Run(context.Background(), []trace.Thread{secretThread()}, skillCatalog(t), "default", "fake")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, leaked := range []string{"sk-proj-abcdefghijklmnopqrstuvwxyz012345", "10.4.5.6", "internal.corp"} {
		if strings.Contains(seen, leaked) {
			t.Fatalf("%q reached the gateway payload", leaked)
		}
	}
	// encoding/json escapes `<`, so match the placeholder body, not its brackets.
	if !strings.Contains(seen, "REDACTED_API_KEY") || !strings.Contains(seen, "REDACTED_INTERNAL_IP") {
		t.Fatalf("no placeholder in the payload: %s", seen)
	}
	if report.Redactions.Total() < 3 {
		t.Fatalf("report undercounts redactions: %+v", report.Redactions)
	}
}

func TestNilRedactorRefusesToRun(t *testing.T) {
	// A wiring mistake used to be indistinguishable from a decision to leak: the
	// runner just sent the raw trace. There is no legitimate unmasked send.
	calls := 0
	runner := &Runner{
		Stage1: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			calls++
			return json.RawMessage(`{"clusters":[]}`), nil
		}),
		Options: Defaults(),
	}
	_, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake")
	if err == nil {
		t.Fatal("a runner with no redactor must refuse to run")
	}
	if !strings.Contains(err.Error(), "unmasked") || !strings.Contains(err.Error(), "Redactor") {
		t.Fatalf("the error must say what is missing and why it blocks: %v", err)
	}
	if calls != 0 {
		t.Fatalf("stage 1 was called %d time(s) with no redaction configured", calls)
	}
}

func TestProjectHintAndToolNameAreMaskedBeforeAnyGateway(t *testing.T) {
	// The hint is an absolute path and the tool name is free text from the
	// adapter; both used to travel verbatim because only message content was masked.
	var seen string
	stage1 := StageFunc(func(_ context.Context, _, userPayload, _ string) (json.RawMessage, error) {
		seen = userPayload
		return json.Marshal(map[string]any{"clusters": []Cluster{goodCluster()}})
	})
	engine, err := redact.New(redact.Options{CustomTerms: map[string]string{"acme-pay": "<COMPANY_NAME>", "bash-secret-runner": "<TOOL_NAME>"}})
	if err != nil {
		t.Fatalf("redact.New: %v", err)
	}
	thread := evidenceThread()
	thread.ProjectHint = "/Users/alice/work/acme-pay/repo"
	thread.Messages[2].ToolName = "bash-secret-runner"
	runner := &Runner{
		Stage1:   stage1,
		Stage2:   fakeStage(t, `"skills"`, map[string]any{"collisions": []Candidate{}}),
		Options:  Defaults(),
		Redactor: engine,
	}
	report, err := runner.Run(context.Background(), []trace.Thread{thread}, skillCatalog(t), "default", "fake")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, leaked := range []string{"acme-pay", "bash-secret-runner"} {
		if strings.Contains(seen, leaked) {
			t.Fatalf("%q reached the stage 1 payload", leaked)
		}
	}
	if !strings.Contains(seen, "COMPANY_NAME") || !strings.Contains(seen, "TOOL_NAME") {
		t.Fatalf("the masked fields are missing from the payload: %s", seen)
	}
	if report.Redactions.CustomTerm == 0 {
		t.Fatalf("the masked hint is not in the report: %+v", report.Redactions)
	}
	preview := PreviewRedaction([]trace.Thread{thread}, Defaults(), engine)
	if len(preview) != 1 {
		t.Fatalf("preview selected %d thread(s), want the evidence thread", len(preview))
	}
	if strings.Contains(preview[0].ProjectHint, "acme-pay") {
		t.Fatalf("the inspect preview shows the unmasked hint: %q", preview[0].ProjectHint)
	}
}

func TestStage1CheckpointRoundTripsWithoutCallingStage1(t *testing.T) {
	dir := t.TempDir()
	checkpoint := filepath.Join(dir, "stage1.json")
	body, err := json.Marshal(map[string]any{"clusters": []Cluster{goodCluster()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkpoint, body, 0o600); err != nil {
		t.Fatal(err)
	}
	stage1Called := false
	runner := &Runner{
		Stage1: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			stage1Called = true
			return nil, nil
		}),
		Stage2:   fakeStage(t, `"skills"`, map[string]any{"collisions": []Candidate{}}),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}
	runner.Options.FromStage1 = checkpoint
	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if stage1Called {
		t.Fatal("--from-stage1 must not call Stage 1")
	}
	if len(report.Clusters) != 1 {
		t.Fatalf("clusters not reloaded: %+v", report.Clusters)
	}
	found := false
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "reloaded from") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the refusal to re-run Stage 1 must be visible: %v", report.Warnings)
	}
}

// The sentinel is the only way a cluster with no project hint is ever gated: if
// SendableClusters treated an empty hint as exempt, a cursor cluster could leave
// the machine having never been confirmed.
func TestSendableClustersSettlesHintlessClustersUnderTheSentinel(t *testing.T) {
	clusters := []Cluster{
		{ClusterID: "locked", ProjectHint: "/Users/dev/client-work"},
		{ClusterID: "hintless"},
		{ClusterID: "open", ProjectHint: "/Users/dev/oss-work/"},
	}
	kept, dropped := SendableClusters(clusters, map[string]bool{
		"/Users/dev/client-work": true,
		projects.Unattributed:    true,
	})
	if len(kept) != 1 || kept[0].ClusterID != "open" {
		t.Fatalf("only the unlocked, attributed cluster may survive: %+v", kept)
	}
	if dropped["/Users/dev/client-work"] != 1 || dropped[projects.Unattributed] != 1 {
		t.Fatalf("the hintless cluster must be counted under the sentinel: %+v", dropped)
	}
	// A run with nothing locked must not copy the slice it was handed: the caller
	// owns that memory and a shallow rewrite here would be invisible to it.
	same, none := SendableClusters(clusters, nil)
	if len(none) != 0 || len(same) != len(clusters) {
		t.Fatalf("no lock means no filtering: %+v %+v", same, none)
	}
}

// A checkpoint cut before a human locked a project down must not carry that
// project's clusters remote on the resume: a resume reads no threads, so the
// withheld decision can only arrive as an option, and Stage 2 must never see the
// text. The count travels too — a lock that hides itself reads as a quiet run.
func TestFromStage1ResumeKeepsAWithheldProjectsClustersHome(t *testing.T) {
	checkpoint := filepath.Join(t.TempDir(), "stage1.json")
	locked := goodCluster()
	locked.ClusterID = "fc_locked"
	locked.ProjectHint = "/Users/dev/client-work"
	shared := goodCluster()
	shared.ClusterID = "fc_shared"
	shared.ProjectHint = "/Users/dev/oss-work"
	body, err := json.Marshal(map[string]any{"clusters": []Cluster{locked, shared}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkpoint, body, 0o600); err != nil {
		t.Fatal(err)
	}

	var stage2Payloads []string
	runner := &Runner{
		Stage1: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			t.Fatal("--from-stage1 must not call Stage 1")
			return nil, nil
		}),
		Stage2: StageFunc(func(_ context.Context, _, userPayload, _ string) (json.RawMessage, error) {
			stage2Payloads = append(stage2Payloads, userPayload)
			return json.Marshal(map[string]any{"collisions": []Candidate{}})
		}),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}
	runner.Options.FromStage1 = checkpoint
	runner.Options.WithheldProjects = map[string]bool{"/Users/dev/client-work": true}

	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Clusters) != 1 || report.Clusters[0].ClusterID != "fc_shared" {
		t.Fatalf("only the confirmed-remote cluster may survive the resume: %+v", report.Clusters)
	}
	for _, payload := range stage2Payloads {
		if strings.Contains(payload, "client-work") {
			t.Fatalf("a locked project's cluster reached Stage 2: %s", payload)
		}
	}
	if len(report.WithheldLocalProjects) != 1 {
		t.Fatalf("the lock must be disclosed, not only applied: %+v", report.WithheldLocalProjects)
	}
	if got := report.WithheldLocalProjects[0]; got.Project != "/Users/dev/client-work" || got.Clusters != 1 {
		t.Fatalf("the disclosure must name the project and the count: %+v", got)
	}
	warned := false
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "withheld 1 cluster(s)") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("withholding must not read as a quiet run: %v", report.Warnings)
	}
}

func TestFromStage1RejectsAbsentOrClusterlessFile(t *testing.T) {
	runner := &Runner{Stage1: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) { return nil, nil }), Options: Defaults(), Redactor: testEngine(t)}
	runner.Options.FromStage1 = filepath.Join(t.TempDir(), "absent.json")
	if _, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake"); err == nil {
		t.Fatal("a missing checkpoint must be an error")
	}

	empty := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(empty, []byte(`{"version":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.Options.FromStage1 = empty
	if _, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake"); err == nil {
		t.Fatal("a checkpoint without clusters must be an error")
	}
}

// A run that stops before Stage 2 still produced a redacted payload, so the report
// must carry the masking count: "masked nothing" after masking is a false audit.
func TestRedactionStatsSurviveAnEarlyReturn(t *testing.T) {
	engine, err := redact.New(redact.Options{EntropyEnabled: true})
	if err != nil {
		t.Fatalf("redact.New: %v", err)
	}
	runner := &Runner{
		Stage1: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			return json.Marshal(map[string]any{"clusters": []Cluster{}})
		}),
		Stage2: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			t.Fatal("Stage 2 must not run without clusters")
			return nil, nil
		}),
		Options:  Defaults(),
		Redactor: engine,
	}
	report, err := runner.Run(context.Background(), []trace.Thread{secretThread()}, skillCatalog(t), "default", "fake")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Redactions.Total() == 0 {
		t.Fatalf("redactions lost on the early return: %+v", report.Redactions)
	}
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "redaction masked nothing") {
			t.Fatalf("report claims nothing was masked: %v", report.Warnings)
		}
	}
}

// testEngine is the L1 engine with no custom dictionary, which is what a run
// without redaction.yaml gets.
func testEngine(t *testing.T) *redact.Engine {
	t.Helper()
	engine, err := redact.New(redact.Options{EntropyEnabled: true})
	if err != nil {
		t.Fatalf("redact.New: %v", err)
	}
	return engine
}

// meteredStage answers like a gateway and accounts for the tokens it "spent".
type meteredStage struct {
	reply string
	usage llm.Usage
	calls int
}

func (m *meteredStage) Call(context.Context, string, string, string) (json.RawMessage, error) {
	m.calls++
	return json.RawMessage(m.reply), nil
}

func (m *meteredStage) UsageReport() llm.Usage { return m.usage }

func TestReportCarriesTheSpendFromBothStages(t *testing.T) {
	// A run that calls two gateways must say so; `calls: 0` hides a bill.
	stage1 := &meteredStage{
		reply: `{"clusters":[{"cluster_id":"fc_001","friction_category":"tool_error_loop","summary":"debugging loop","skill_hint":"systematic-debugging","tech_stack":["go"],"evidences":[{"thread_id":"t1","verbatim_quote":"make: *** [all] Error 2"}]}]}`,
		usage: llm.Usage{Calls: 1, InTokens: 900, OutTokens: 120, CostUSD: 0.004, CostKnown: true},
	}
	stage2 := &meteredStage{
		reply: `{"collisions":[]}`,
		usage: llm.Usage{Calls: 1, InTokens: 1500, OutTokens: 60, CostUSD: 0.008, CostKnown: true},
	}
	runner := &Runner{Stage1: stage1, Stage2: stage2, Options: Defaults(), Redactor: testEngine(t)}
	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "test-model")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Usage.Calls != 2 || report.Usage.InTokens != 2400 || report.Usage.OutTokens != 180 {
		t.Fatalf("usage = %+v, want 2 calls / 2400 in / 180 out", report.Usage)
	}
	if math.Abs(report.Usage.CostUSD-0.012) > 1e-9 {
		t.Fatalf("cost = %v, want 0.012", report.Usage.CostUSD)
	}
	if !report.Usage.CostKnown {
		t.Fatalf("two priced stages must produce a known total: %+v", report.Usage)
	}
}

func TestUsageCostIsUnknownWhenAnyMeteredStageCannotPriceItself(t *testing.T) {
	if !(&Runner{}).Usage().CostKnown {
		t.Fatal("a run with no metered calls has a known zero cost")
	}
	runner := &Runner{reporters: []llm.UsageReporter{
		&meteredStage{usage: llm.Usage{Calls: 1, InTokens: 100, CostUSD: 0.001, CostKnown: true}},
		&meteredStage{usage: llm.Usage{Calls: 1, InTokens: 200}},
	}}
	usage := runner.Usage()
	if usage.CostKnown {
		t.Fatalf("one unpriced stage makes the run total unknown: %+v", usage)
	}
	if usage.CostUSD != 0.001 {
		t.Fatalf("the priced portion must still be disclosed as a lower bound: %+v", usage)
	}
}

func TestProgressHookSeesEveryPhase(t *testing.T) {
	var seen []string
	runner := &Runner{
		Stage1:   fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{goodCluster()}}),
		Stage2:   fakeStage(t, `"skills"`, map[string]any{"collisions": []Candidate{}}),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}
	runner.SetProgress(func(stage string) { seen = append(seen, stage) })
	if _, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake-model"); err != nil {
		t.Fatalf("run: %v", err)
	}
	// Screening, Stage 1 and Stage 2 each take long enough to look like a hang.
	if len(seen) != 3 {
		t.Fatalf("progress = %v", seen)
	}
	if !strings.Contains(seen[1], "stage 1") || !strings.Contains(seen[2], "stage 2") {
		t.Fatalf("progress = %v", seen)
	}
}

func TestCancelledContextStopsBeforeStage2(t *testing.T) {
	threads := []trace.Thread{evidenceThread()}
	ctx, cancel := context.WithCancel(context.Background())
	stage2Calls := 0
	runner := &Runner{
		// Cancelled while Stage 1 was in flight: a Ctrl+C must not buy another
		// remote call just because the previous answer arrived first.
		Stage1: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			cancel()
			return json.Marshal(map[string]any{"clusters": []Cluster{goodCluster()}})
		}),
		Stage2: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			stage2Calls++
			return json.Marshal(map[string]any{"collisions": []Candidate{}})
		}),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}
	report, err := runner.Run(ctx, threads, skillCatalog(t), "default", "fake-model")
	if err == nil {
		t.Fatalf("a cancelled run must say so instead of reporting success: %+v", report)
	}
	if stage2Calls != 0 {
		t.Fatalf("stage 2 ran %d time(s) after cancellation", stage2Calls)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestPromptShapedStage1ReplyDecodes is the regression guard for the defect the live
// run exposed: the prompt asks for `evidences` (plural) and each item carries the
// thread/message coordinates, so a struct that expects `evidence` decodes to null and
// silently starves recall of the only text a gatekeeper can verify.
func TestPromptShapedStage1ReplyDecodes(t *testing.T) {
	reply := `{"clusters":[{"cluster_id":"fc_001","space_id":"default",
		"project_hint":"/Users/dev/project","friction_category":"blind_guessing",
		"tech_stack":["go","concurrency"],"occurrences":2,"severity":"high",
		"summary":"猜模块路径连撞 ImportError。",
		"evidences":[{"source_adapter":"nowledge_mem","thread_id":"omp-1",
			"message_range":[3,5],"timestamp":"2026-11-21T14:20:00Z","tool_error_count":4,
			"verbatim_quote":"别再猜模块路径了，先读 __init__ 再 import"}]}]}`
	var out struct {
		Clusters []Cluster `json:"clusters"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Clusters) != 1 {
		t.Fatalf("clusters = %d", len(out.Clusters))
	}
	cluster := out.Clusters[0]
	if len(cluster.Evidences) != 1 {
		t.Fatalf("evidences = %+v", cluster.Evidences)
	}
	evidence := cluster.Evidences[0]
	if evidence.VerbatimQuote != "别再猜模块路径了，先读 __init__ 再 import" {
		t.Fatalf("quote = %q", evidence.VerbatimQuote)
	}
	if evidence.ThreadID != "omp-1" || evidence.ToolErrorCount != 4 || len(evidence.MessageRange) != 2 {
		t.Fatalf("evidence coordinates = %+v", evidence)
	}
	if len(cluster.TechStack) != 2 || cluster.Occurrences != 2 {
		t.Fatalf("cluster metadata = %+v", cluster)
	}
}

// TestPromptShapedStage2EvidenceRefsDecode guards the same drift on the other side:
// the prompt specifies evidence_refs as objects, and a []string field makes the
// decoder reject the entire reply, losing every collision in it.
func TestPromptShapedStage2EvidenceRefsDecode(t *testing.T) {
	reply := `{"collisions":[{"id":"col_001","skill_name":"systematic-debugging",
		"target_scope":"global","collision_type":"missing_guardrail","confidence":0.9,
		"scores":{"evidence_strength":0.9,"causal_relevance":0.9,"patch_specificity":0.9},
		"evidence_refs":[{"cluster_id":"fc_001","thread_id":"omp-1","message_range":[3,5],
			"timestamp":"2026-11-21T14:20:00Z","verbatim_quote":"别再猜模块路径了，先读 __init__ 再 import"}],
		"upstream_reference":{"source":"superpowers","path":"skills/systematic-debugging/SKILL.md"},
		"patch_ops":[{"op":"append_to_section","file":"SKILL.md","section_heading":"## Core Rules",
			"content":"- Read the module's __init__ before importing it."}],
		"rationale":"上游基线要求先读接口，本地缺失。"}]}`
	var out struct {
		Collisions []Candidate `json:"collisions"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Collisions) != 1 {
		t.Fatalf("collisions = %d", len(out.Collisions))
	}
	refs := out.Collisions[0].EvidenceRefs
	if len(refs) != 1 || refs[0].ThreadID != "omp-1" || refs[0].ClusterID != "fc_001" {
		t.Fatalf("refs = %+v", refs)
	}
	if len(out.Collisions[0].PatchOps) != 1 || out.Collisions[0].PatchOps[0].Op != "append_to_section" {
		t.Fatalf("ops = %+v", out.Collisions[0].PatchOps)
	}
}

// The runner wraps its clients in StageFunc, which is not accountable for tokens, so
// TestReportCarriesTheSpendFromBothStages would still pass with the gap present: it
// injects accountable stages. This drives the wiring the CLI actually builds.
func TestNewRunnerReportsTheRealSpend(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		reply := `{"clusters":[]}`
		if strings.Contains(string(body), `"threads"`) {
			reply = `{"clusters":[{"cluster_id":"fc_001","friction_category":"tool_error_loop","summary":"debugging loop"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + strconv.Quote(reply) + `}}],"usage":{"prompt_tokens":1200,"completion_tokens":90}}`))
	}))
	defer server.Close()

	cfg := &config.Config{Routing: config.Routing{
		TraceExtractor:  "local_mlx",
		CollisionEngine: "local_mlx",
		Budgets:         config.Budgets{MinConfidence: 0.75, MaxSuggestionsPerReport: 8, MaxTokensPerRun: 100000},
	}}
	gateway := config.Gateway{Provider: "openai_compatible", BaseURL: server.URL, Model: "m", IsLocal: true, TimeoutSec: 10}
	runner := NewRunner(gateway, gateway, cfg)
	runner.Redactor = testEngine(t)
	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "m")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Usage.Calls == 0 {
		t.Fatalf("a run that reached a gateway must report its calls: %+v", report.Usage)
	}
	if report.Usage.InTokens == 0 {
		t.Fatalf("token accounting is lost between the client and the report: %+v", report.Usage)
	}
	if !report.Usage.CostKnown {
		t.Fatalf("two metered local stages must make the zero-dollar cost explicit: %+v", report.Usage)
	}
}

// rule_bloat_prune exists because the merge mechanism only ever added. Accepting
// a "prune" that appends would reintroduce the exact failure it was added for.
func TestRuleBloatPruneMustShrinkTheBody(t *testing.T) {
	list := skillCatalog(t)
	byName := map[string]skill.Skill{}
	for _, entry := range list {
		byName[entry.Name] = entry
	}
	cluster := Cluster{
		ClusterID:        "fc_001",
		FrictionCategory: "verification_skipped",
		// Two threads: a removal is the one operation a single session cannot
		// justify, so the fixture corroborates the friction in a second thread.
		Evidences: []Evidence{
			{ThreadID: "omp-1", VerbatimQuote: frictionQuote},
			{ThreadID: "omp-2", VerbatimQuote: frictionQuote},
		},
	}
	gate := Gatekeeper{
		MinConfidence:  0.75,
		MaxSuggestions: 8,
		Catalog:        byName,
		Clusters:       []Cluster{cluster},
		ThreadIDs:      map[string]bool{"omp-1": true, "omp-2": true},
	}
	ref := EvidenceRef{ClusterID: "fc_001", ThreadID: "omp-1", VerbatimQuote: frictionQuote}

	appending := Candidate{
		SkillName:     "systematic-debugging",
		CollisionType: "rule_bloat_prune",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{ref},
		PatchOps:      []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- read the log"}},
	}
	_, rejected, _ := gate.Verify([]Candidate{appending})
	if len(rejected) != 1 || !strings.Contains(strings.Join(rejected[0].Reasons, " "), "bloat_without_prune_op") {
		t.Fatalf("appending prune must be rejected: %+v", rejected)
	}

	pruning := Candidate{
		SkillName:     "systematic-debugging",
		CollisionType: "rule_bloat_prune",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{ref},
		PatchOps:      []patch.Op{{Op: "replace_block", Search: "- Never propose a fix before you have read the failing output.", Replace: "- Read the log first."}},
	}
	accepted, rejected, _ := gate.Verify([]Candidate{pruning})
	if len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("shrinking prune must be accepted: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

func TestUncitedThreadsAreReportedWithTheirSignals(t *testing.T) {
	// Stage 1 answering nothing is indistinguishable from Stage 1 never running
	// unless the report names the threads it ignored and why they were chosen.
	stage1 := StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
		return json.RawMessage(`{"clusters": []}`), nil
	})
	engine, err := redact.New(redact.Options{})
	if err != nil {
		t.Fatalf("redact: %v", err)
	}
	runner := Runner{Stage1: stage1, Redactor: engine, Options: Defaults()}
	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "test")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Clusters) != 0 || len(report.Accepted) != 0 {
		t.Fatalf("the fake said nothing: %+v", report)
	}
	var warning string
	for _, candidate := range report.Warnings {
		if strings.Contains(candidate, "cited none of") {
			warning = candidate
		}
	}
	if warning == "" {
		t.Fatalf("a silent extractor must be named: %v", report.Warnings)
	}
	if !strings.Contains(warning, "consecutive_tool_errors") && !strings.Contains(warning, "multiple_tool_errors") &&
		!strings.Contains(warning, "extended_turns") && !strings.Contains(warning, "user_corrections") {
		t.Fatalf("the warning must carry the signal that selected the thread: %q", warning)
	}
	if !strings.Contains(warning, evidenceThread().ID) {
		t.Fatalf("the warning must name the thread: %q", warning)
	}
}

func TestAProductiveRunCarriesNoUncitedWarning(t *testing.T) {
	// A run that cites one thread of several is ordinary work, not a disagreement.
	stage1 := StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
		return json.RawMessage(clusterReply()), nil
	})
	stage2 := StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
		return json.RawMessage(`{"collisions": []}`), nil
	})
	engine, err := redact.New(redact.Options{})
	if err != nil {
		t.Fatalf("redact: %v", err)
	}
	short := trace.Thread{ID: "th-quiet", Source: "nowledge_mem", SpaceID: "default",
		Messages: []trace.Message{
			{Index: 0, Role: trace.RoleUser, Content: "别猜了，先看日志"},
			{Index: 1, Role: trace.RoleAssistant, Content: "好"},
			{Index: 2, Role: trace.RoleTool, ToolName: "bash", IsError: true, Content: "boom"},
			{Index: 3, Role: trace.RoleTool, ToolName: "bash", IsError: true, Content: "boom"},
			{Index: 4, Role: trace.RoleUser, Content: "别再重试了"},
			{Index: 5, Role: trace.RoleAssistant, Content: "明白"},
			{Index: 6, Role: trace.RoleUser, Content: "继续"},
			{Index: 7, Role: trace.RoleAssistant, Content: "好的"},
			{Index: 8, Role: trace.RoleUser, Content: "再继续"},
			{Index: 9, Role: trace.RoleAssistant, Content: "嗯"},
			{Index: 10, Role: trace.RoleUser, Content: "还有"},
			{Index: 11, Role: trace.RoleAssistant, Content: "在"},
			{Index: 12, Role: trace.RoleUser, Content: "继续做"},
			{Index: 13, Role: trace.RoleAssistant, Content: "做"},
			{Index: 14, Role: trace.RoleUser, Content: "好"},
			{Index: 15, Role: trace.RoleAssistant, Content: "完成"},
			{Index: 16, Role: trace.RoleUser, Content: "谢谢"},
		}}
	runner := Runner{Stage1: stage1, Stage2: stage2, Redactor: engine, Options: Defaults()}
	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread(), short}, skillCatalog(t), "default", "test")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Clusters) == 0 {
		t.Fatalf("this run should have produced the cluster: %+v", report)
	}
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "cited none of") {
			t.Fatalf("a cited run must not carry the silence warning: %q", warning)
		}
	}
}

func TestAWeaklySelectedThreadDoesNotRaiseTheSilenceWarning(t *testing.T) {
	// A thread that only earned the extended-turn bonus is a thread the extractor may
	// legitimately dismiss; warning there would train the operator to ignore it.
	decisions := map[string]friction.Decision{
		"th-weak": {ThreadID: "th-weak", Passed: true, Score: 1.0, Signals: []string{"extended_turns:16"}},
	}
	if warning := uncitedWarning([]trace.Thread{{ID: "th-weak"}}, decisions); warning != "" {
		t.Fatalf("a weak selection is not a disagreement: %q", warning)
	}
	decisions["th-strong"] = friction.Decision{ThreadID: "th-strong", Passed: true, Score: 1.5,
		Signals: []string{"consecutive_tool_errors:2"}}
	warning := uncitedWarning([]trace.Thread{{ID: "th-weak"}, {ID: "th-strong"}}, decisions)
	if !strings.Contains(warning, "th-strong") || strings.Contains(warning, "th-weak") {
		t.Fatalf("only the strong thread belongs in the warning: %q", warning)
	}
	if !strings.Contains(warning, "1.5") || !strings.Contains(warning, "consecutive_tool_errors:2") {
		t.Fatalf("the warning must carry the score and signal: %q", warning)
	}
}

func TestUncitedSignalNamesMatchWhatTheScreenEmits(t *testing.T) {
	// The warning is only useful if its filter tracks the real signal vocabulary: a
	// rename in stage0.go would silently make every disagreement a weak one.
	thread := trace.Thread{ID: "th", Messages: []trace.Message{
		{Index: 0, Role: trace.RoleUser, Content: "改一下"},
		{Index: 1, Role: trace.RoleTool, ToolName: "bash", IsError: true, Content: "boom"},
		{Index: 2, Role: trace.RoleTool, ToolName: "bash", IsError: true, Content: "boom"},
		{Index: 3, Role: trace.RoleUser, Content: "别猜了，先看日志"},
		{Index: 4, Role: trace.RoleUser, Content: "git checkout ."},
	}}
	decision := friction.Screen(thread, friction.Options{MinScore: 1.0})
	if !decision.Passed {
		t.Fatalf("fixture must pass the screen: %+v", decision)
	}
	if !strongFriction(decision) {
		t.Fatalf("a thread with consecutive errors, a correction and a revert must count as strong: %+v", decision)
	}
}

// 设计规格:239 promises `reports/<run>.{json,md}`. The two files must describe the
// same run: the JSON is what `collider apply` loads, the Markdown is what a person reads,
// so a reviewer must never be able to read a collision that apply cannot find.
func TestWriteReportWritesAMarkdownSiblingOfTheSameRun(t *testing.T) {
	home := t.TempDir()
	report := Report{
		Version:     "1",
		GeneratedAt: "2026-11-27T04:00:00Z",
		Model:       "manual",
		Screened:    9,
		Selected:    2,
		Accepted: []Accepted{{
			ID: "col_001", Severity: "high", TargetScope: "project:crawler", Project: "/tmp/crawler",
			Candidate: Candidate{
				SkillName: "my-debug", CollisionType: "missing_guardrail", Confidence: 0.91,
				Rationale: "证据优先。",
				EvidenceRefs: []EvidenceRef{{
					ThreadID: "omp-1", MessageRange: []int{3, 5}, Timestamp: "2026-11-26T05:00:00Z",
					VerbatimQuote: "别猜了\n先看日志",
				}},
			},
			Upstream: "superpowers", TokensAfter: 120, Warnings: []string{"near the token budget"},
			Diff: "--- a/SKILL.md\n+++ b/SKILL.md\n@@\n+- Never guess.\n",
		}},
		Rejected:           []Rejected{{SkillName: "deploy", CollisionType: "local_conflict", Confidence: 0.4, Reasons: []string{"unverified_citation:"}}},
		SuppressedByReview: []Suppressed{{Skill: "deploy", CollisionType: "trigger_mismatch", Confidence: 0.8, Reason: "ignored globally"}},
		Redactions:         redact.Stats{Secrets: 2},
		Warnings:           []string{"stage 1 returned no cluster for one thread"},
	}
	jsonPath, mdPath, err := WriteReportWithMarkdown(home, "r.json", report)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if mdPath != filepath.Join(home, "reports", "r.md") {
		t.Fatalf("markdown path = %q", mdPath)
	}
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read markdown: %v", err)
	}
	body := string(raw)
	for _, want := range []string{
		"# Memory Collider collision report",
		"- generated: 2026-11-27T04:00:00Z",
		"1 verified collision(s), 1 rejected",
		"### my-debug — missing_guardrail",
		"- id: `col_001`", "- severity: high", "- scope: project:crawler",
		"> 别猜了\n> 先看日志", "omp-1, messages 3-5", "```diff",
		"## Recurrences", "## Suppressed by an earlier review decision", "## Rejected", "## Warnings",
	} {
		if want == "## Recurrences" {
			continue // an empty section must not appear at all
		}
		if !strings.Contains(body, want) {
			t.Fatalf("markdown lost %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "## Recurrences") {
		t.Fatalf("an empty recurrences section is noise:\n%s", body)
	}
	// Same run, not two: the markdown names the JSON a reviewer must pass to apply.
	if !strings.Contains(body, "`collider apply") || !strings.Contains(body, ".json") {
		t.Fatalf("markdown must point at its JSON:\n%s", body)
	}
	// Both files are private: a quote from a session is not world-readable.
	for _, path := range []string{jsonPath, mdPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		testutil.ExpectMode(t, info, 0o600)
	}
	// Rendering twice from the same bytes must give the same text, or a diff of two
	// runs would show clock noise instead of what changed.
	if again := report.Markdown(); again != body {
		t.Fatal("the markdown is not deterministic for the same report")
	}
}

func TestReportMarkdownDistinguishesKnownCostFromMissingPricing(t *testing.T) {
	unknown := Report{Usage: llm.Usage{Calls: 1, InTokens: 100, OutTokens: 20}}.Markdown()
	if !strings.Contains(unknown, "cost unknown") || strings.Contains(unknown, "$0.0000") {
		t.Fatalf("unpriced cost must not render as zero dollars:\n%s", unknown)
	}
	known := Report{Usage: llm.Usage{Calls: 1, InTokens: 100, OutTokens: 20, CostKnown: true}}.Markdown()
	if !strings.Contains(known, "$0.0000") {
		t.Fatalf("a known zero cost may render as zero dollars:\n%s", known)
	}
}

// The two prompt directories are one contract read by two implementations: the Go
// runner embeds internal/collide/prompts, and the Python prototype reads
// phase0/prompts. A rule added to one side and not the other is a silent behaviour
// difference between the reference pipeline and the shipped binary.
func TestPromptsMatchThePhase0Copy(t *testing.T) {
	for _, name := range []string{"stage1_extractor.md", "stage2_collider.md"} {
		embedded := map[string]string{
			"stage1_extractor.md": stage1Prompt,
			"stage2_collider.md":  stage2Prompt,
		}[name]
		path := filepath.Join("..", "..", "phase0", "prompts", name)
		onDisk, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("phase0 reference missing: %v", err)
		}
		if string(onDisk) != string(embedded) {
			t.Fatalf("%s differs from %s; copy the edited file so both pipelines read the same rules", name, path)
		}
	}
}

func TestSelectionRanksByFrictionScoreNotLength(t *testing.T) {
	// A long thread with one correction (score 1.2) must not outrank a short
	// thread with a dead loop and a correction (score >= 2.7): before the fix,
	// selection sorted by raw message count and the longest thread always won.
	long := trace.Thread{ID: "long-quiet", Source: "omp"}
	long.Messages = append(long.Messages, trace.Message{Index: 0, Role: "user", Content: "别猜了，先看日志"})
	for i := 1; i <= 40; i++ {
		long.Messages = append(long.Messages, trace.Message{Index: i, Role: "assistant", Content: "uneventful work"})
	}
	short := trace.Thread{
		ID:     "short-brutal",
		Source: "omp",
		Messages: []trace.Message{
			{Index: 0, Role: "user", Content: "fix the build"},
			{Index: 1, Role: "tool", Content: "undefined: x", ToolName: "bash", IsError: true},
			{Index: 2, Role: "tool", Content: "undefined: x", ToolName: "bash", IsError: true},
			{Index: 3, Role: "user", Content: "别猜了，先看日志"},
		},
	}

	var payload string
	capture := StageFunc(func(_ context.Context, _, userPayload, _ string) (json.RawMessage, error) {
		payload = userPayload
		return json.Marshal(map[string]any{"clusters": []Cluster{}})
	})
	runner := &Runner{
		Stage1:   capture,
		Stage2:   fakeStage(t, `"skills"`, map[string]any{"collisions": []Candidate{}}),
		Options:  Options{MinConfidence: 0.75, MaxSuggestions: 8, MaxSkillTokens: 2500, TopK: 3, ReplayMessages: 80, MinScore: 1.0, MaxTraces: 1},
		Redactor: testEngine(t),
	}
	if _, err := runner.Run(context.Background(), []trace.Thread{long, short}, skillCatalog(t), "default", "fake-model"); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(payload, "short-brutal") {
		t.Fatalf("the higher-friction thread must win the replay slot: %s", payload)
	}
	if strings.Contains(payload, "long-quiet") {
		t.Fatalf("MaxTraces=1 must drop the long quiet thread: %s", payload)
	}
}

// "skill recall returned nothing" was said for two different states: a run whose
// clusters recalled no skill, and a run that had no clusters to recall against. The
// second state sent the reader to check `collider sync` over a catalog that was fine —
// most often on a resumed checkpoint that carried no clusters.
func TestAnEmptyClusterSetIsNotBlamedOnTheCatalog(t *testing.T) {
	checkpoint := filepath.Join(t.TempDir(), "stage1.json")
	body, err := json.Marshal(map[string]any{"clusters": []Cluster{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkpoint, body, 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &Runner{
		Stage1:   StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) { return nil, nil }),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}
	runner.Options.FromStage1 = checkpoint
	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	joined := strings.Join(report.Warnings, "\n")
	if strings.Contains(joined, "collider sync") {
		t.Fatalf("an empty checkpoint must not blame the catalog:\n%s", joined)
	}
	if !strings.Contains(joined, "carried no clusters") {
		t.Fatalf("the warning must name the state that produced it:\n%s", joined)
	}
}
