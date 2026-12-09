package synthesize

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

type stubStage struct {
	calls       int
	lastPayload string
	lastSpace   string
	response    string
	err         error
}

func (s *stubStage) Call(_ context.Context, _, userPayload, spaceID string) (json.RawMessage, error) {
	s.calls++
	s.lastPayload = userPayload
	s.lastSpace = spaceID
	if s.err != nil {
		return nil, s.err
	}
	return json.RawMessage(s.response), nil
}

func multiProjectFixture() mem.GraphSnapshot {
	return mem.GraphSnapshot{
		SpaceID: "engineering",
		Communities: []mem.Community{
			{
				ID:          "comm-aurora",
				Name:        "aurora-ios",
				Summary:     "Mobile client work: atomic preference writes, fail-closed auth checks, and brand palette #1A2B3C.",
				MemberCount: 14,
				KeyMembers:  []string{"atomic-write", "fail-closed-auth", "com.aurora.ios.app"},
			},
			{
				ID:          "comm-borealis",
				Name:        "borealis-api",
				Summary:     "Backend billing service: transactional config/manifest commits, fail-closed permission predicates, and /api/v2/borealis/invoices.",
				MemberCount: 19,
				KeyMembers:  []string{"transactional-manifest", "fail-closed-auth", "invoice-tax"},
			},
			{
				ID:          "comm-cobalt",
				Name:        "cobalt-cli",
				Summary:     "Local CLI tool: atomic temp-file rename with backup manifest and strict flag validation.",
				MemberCount: 11,
				KeyMembers:  []string{"atomic-write", "cli-flags"},
			},
		},
		Crystals: []mem.Crystal{
			{
				ID:      "crys-atomic-1",
				Title:   "Stage file mutations through temp-file rename with rollback manifest",
				SpaceID: "engineering",
				Body:    "Across aurora-ios and cobalt-cli, writing config/state directly caused partial corruption on crash. Stage writes to a temp file, fsync, rename atomically, and record pre-image hashes in a single manifest.",
				Sources: []mem.CrystalSource{{ID: "mem-101", Title: "crash recovery"}},
			},
			{
				ID:      "crys-failclosed-1",
				Title:   "Never discard fail-closed boundary predicate results",
				SpaceID: "engineering",
				Body:    "In aurora-ios and borealis-api, ignoring the boolean decision of a privacy/auth boundary check silently bypassed protection. Enforce non-discarded checks and default deny on missing metadata.",
				Sources: []mem.CrystalSource{{ID: "mem-202", Title: "boundary check"}},
			},
			{
				ID:      "crys-aurora-brand",
				Title:   "Aurora iOS bundle and brand hex rules",
				SpaceID: "engineering",
				Body:    "Always keep bundle id com.aurora.ios.app and primary accent color #1A2B3C.",
				Sources: []mem.CrystalSource{{ID: "mem-303", Title: "ios branding"}},
			},
			{
				ID:      "crys-borealis-tax",
				Title:   "Borealis invoice tax path",
				SpaceID: "engineering",
				Body:    "Tax calculation lives in /Users/dev/borealis/internal/billing/tax.go behind /api/v2/borealis/invoices.",
				Sources: []mem.CrystalSource{{ID: "mem-404", Title: "tax endpoint"}},
			},
		},
		Bridges: []mem.BridgeNode{
			{ID: "bridge-atomic", Name: "atomic-write", CommunitiesBridged: 3, BridgeStrength: 0.91},
			{ID: "bridge-failclosed", Name: "fail-closed-auth", CommunitiesBridged: 2, BridgeStrength: 0.87},
		},
	}
}

func TestRunMultiProjectFixturePortabilityGate(t *testing.T) {
	snap := multiProjectFixture()
	stage := &stubStage{
		response: `{
			"candidates": [
				{
					"slug": "atomic-manifest-writes",
					"title": "Transactional Atomic File Writes With Rollback Manifest",
					"description": "Stage multi-file state mutations atomically with pre-image hashes so interrupted runs can roll back cleanly.",
					"scope": "global",
					"tags": ["reliability", "storage"],
					"triggers": ["When mutating configuration or generated artifacts across multiple files"],
					"hard_checks": ["Write to a temporary file and atomically rename into place", "Record pre-image hashes in a single rollback manifest"],
					"failure_modes": ["Direct in-place overwrites leave half-applied state on crash or interrupt"],
					"confidence": 0.93,
					"provenance": [
						{"project": "aurora-ios", "community_id": "comm-aurora", "crystal_id": "crys-atomic-1", "evidence": "Atomic preference writes prevented crash corruption"},
						{"project": "cobalt-cli", "community_id": "comm-cobalt", "crystal_id": "crys-atomic-1", "evidence": "Atomic rename + backup manifest for CLI state"}
					]
				},
				{
					"slug": "fail-closed-boundary-predicates",
					"title": "Fail-Closed Boundary Predicate Enforcement",
					"description": "Default to deny when boundary metadata is missing and never discard the decision returned by a security or privacy gate.",
					"scope": "global",
					"tags": ["security", "privacy"],
					"triggers": ["When implementing privacy, authorization, or network egress checks"],
					"hard_checks": ["Default to deny when classification metadata is absent", "Verify callers consume the predicate return value"],
					"failure_modes": ["Discarded predicate results silently bypass egress or authorization boundaries"],
					"confidence": 0.91,
					"provenance": [
						{"project": "aurora-ios", "community_id": "comm-aurora", "crystal_id": "crys-failclosed-1", "evidence": "Auth checks default deny"},
						{"project": "borealis-api", "community_id": "comm-borealis", "crystal_id": "crys-failclosed-1", "evidence": "Permission predicates enforced by lint"}
					]
				},
				{
					"slug": "leaked-brand-bundle-rule",
					"title": "Keep Mobile Bundle ID and Accent Color Consistent",
					"description": "Ensure com.aurora.ios.app always uses #1A2B3C as its primary color.",
					"scope": "global",
					"triggers": ["When editing mobile UI themes"],
					"hard_checks": ["Verify #1A2B3C matches brand guidelines"],
					"provenance": [
						{"project": "aurora-ios", "community_id": "comm-aurora", "crystal_id": "crys-aurora-brand"},
						{"project": "borealis-api", "community_id": "comm-borealis", "crystal_id": "crys-aurora-brand"}
					]
				},
				{
					"slug": "leaked-api-path-rule",
					"title": "Validate Billing Endpoint",
					"description": "Always test /api/v2/borealis/invoices after editing /Users/dev/borealis/internal/billing/tax.go.",
					"scope": "global",
					"triggers": ["When changing tax logic"],
					"hard_checks": ["Run integration test against /api/v2/borealis/invoices"],
					"provenance": [
						{"project": "borealis-api", "community_id": "comm-borealis", "crystal_id": "crys-borealis-tax"},
						{"project": "cobalt-cli", "community_id": "comm-cobalt", "crystal_id": "crys-borealis-tax"}
					]
				},
				{
					"slug": "single-project-cli-flags",
					"title": "CLI Flag Naming Convention",
					"description": "Use kebab-case flag names without backticks in usage text.",
					"scope": "global",
					"triggers": ["When adding CLI flags"],
					"hard_checks": ["Check flag usage strings for backticks"],
					"provenance": [
						{"project": "cobalt-cli", "community_id": "comm-cobalt", "crystal_id": "crys-atomic-1"}
					]
				}
			]
		}`,
	}

	report, err := Run(context.Background(), stage, snap, Options{
		MinProjects:   2,
		KnownProjects: []string{"aurora-ios", "borealis-api", "cobalt-cli"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Exactly the 2 portable cross-project principles pass into global output.
	if len(report.GlobalCandidates) != 2 {
		t.Fatalf("expected 2 global candidates, got %d: %+v", len(report.GlobalCandidates), report.GlobalCandidates)
	}
	for _, cand := range report.GlobalCandidates {
		if cand.Scope != "global" {
			t.Errorf("candidate %s scope = %q, want global", cand.Slug, cand.Scope)
		}
		if len(cand.Provenance) < 2 {
			t.Errorf("candidate %s has %d provenance links, want >= 2", cand.Slug, len(cand.Provenance))
		}
		// Rendered SKILL.md must parse and pass frontmatter validation cleanly.
		md := RenderSkillMarkdown(cand)
		meta, body, err := skill.Parse(md)
		if err != nil {
			t.Fatalf("skill.Parse(%s): %v", cand.Slug, err)
		}
		entry := skill.Skill{
			Name:        meta.Name,
			Scope:       "global",
			Description: meta.Description,
			Tags:        meta.Tags,
			Local:       md,
			Body:        body,
			HasLocal:    true,
		}.WithFrontmatter(meta)
		if err := compile.ValidateFrontmatter(entry); err != nil {
			t.Fatalf("compile.ValidateFrontmatter(%s): %v", cand.Slug, err)
		}
		// Confirm zero leaks in rendered global markdown (excluding provenance labels).
		bodyBeforeProv := strings.Split(md, "## Provenance")[0]
		if leaks := DetectProjectLeaks(bodyBeforeProv, []string{"aurora-ios", "borealis-api", "cobalt-cli"}); len(leaks) != 0 {
			t.Errorf("global skill %s leaked project-private tokens: %v", cand.Slug, leaks)
		}
	}

	// Single-project rule routed to project scope.
	if len(report.ProjectCandidates) != 1 || report.ProjectCandidates[0].Scope != "project:cobalt-cli" {
		t.Fatalf("expected 1 project candidate routed to project:cobalt-cli, got %+v", report.ProjectCandidates)
	}

	// 3 rejected from global: 2 leaks + 1 single-project scope.
	if len(report.Rejected) != 3 {
		t.Fatalf("expected 3 rejections, got %d: %+v", len(report.Rejected), report.Rejected)
	}
	reasons := map[string]string{}
	for _, rej := range report.Rejected {
		reasons[rej.Slug] = rej.Reason
	}
	if reasons["leaked-brand-bundle-rule"] != "project_private_leak" {
		t.Errorf("leaked-brand-bundle-rule reason = %q, want project_private_leak", reasons["leaked-brand-bundle-rule"])
	}
	if reasons["leaked-api-path-rule"] != "project_private_leak" {
		t.Errorf("leaked-api-path-rule reason = %q, want project_private_leak", reasons["leaked-api-path-rule"])
	}
	if reasons["single-project-cli-flags"] != "single_project_scope" {
		t.Errorf("single-project-cli-flags reason = %q, want single_project_scope", reasons["single-project-cli-flags"])
	}
}

func TestRunPrivacyFailClosed(t *testing.T) {
	snap := multiProjectFixture()
	snap.SpaceID = "private-vault"
	stage := &stubStage{response: `{"candidates":[]}`}

	_, err := Run(context.Background(), stage, snap, Options{
		PrivacySpaces: []string{"private-vault"},
		Remote:        true,
	})
	if !errors.Is(err, llm.ErrPrivacy) {
		t.Fatalf("expected llm.ErrPrivacy, got %v", err)
	}
	if stage.calls != 0 {
		t.Fatalf("privacy gate failed open: stage.Call invoked %d times", stage.calls)
	}

	// Same privacy space with a local gateway is allowed.
	if _, err := Run(context.Background(), stage, snap, Options{
		PrivacySpaces: []string{"private-vault"},
		Remote:        false,
	}); err != nil {
		t.Fatalf("local gateway should be allowed for privacy space: %v", err)
	}
	if stage.calls != 1 {
		t.Fatalf("expected 1 local call, got %d", stage.calls)
	}
}

func TestRunRedactsBeforeRemoteCall(t *testing.T) {
	snap := multiProjectFixture()
	secret := "sk-proj-abcdefghijklmnopqrstuvwxyz1234567890"
	snap.Crystals[0].Body += " token=" + secret

	engine, err := redact.New(redact.Options{})
	if err != nil {
		t.Fatalf("redact.New: %v", err)
	}
	stage := &stubStage{response: `{"candidates":[]}`}
	report, err := Run(context.Background(), stage, snap, Options{
		RedactionEngine: engine,
		Remote:          true,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(stage.lastPayload, secret) {
		t.Fatalf("raw secret reached LLM payload")
	}
	if report.Redaction.Total() == 0 {
		t.Fatalf("expected redaction stats > 0")
	}
}

func TestGateRejectsFabricatedProvenance(t *testing.T) {
	snap := multiProjectFixture()
	raw := []Candidate{
		{
			Slug:        "hallucinated-rule",
			Title:       "Hallucinated Rule",
			Description: "Claims provenance that does not exist in snapshot.",
			Scope:       "global",
			Triggers:    []string{"When deploying"},
			HardChecks:  []string{"Check everything"},
			Provenance: []Provenance{
				{Project: "proj-a", CommunityID: "comm-does-not-exist"},
				{Project: "proj-b", CrystalID: "crys-does-not-exist"},
			},
		},
	}
	global, project, rejected := ApplyGate(raw, snap, GateOptions{MinProjects: 2})
	if len(global) != 0 || len(project) != 0 {
		t.Fatalf("expected fabricated provenance to be rejected, got global=%d project=%d", len(global), len(project))
	}
	if len(rejected) != 1 || rejected[0].Reason != "invalid_provenance" {
		t.Fatalf("expected invalid_provenance rejection, got %+v", rejected)
	}
}
