package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

func writeContributeReport(t *testing.T, home string, item collide.Accepted, clusters []collide.Cluster) string {
	t.Helper()
	dir := filepath.Join(home, "reports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "collide-contribute.json")
	raw, err := json.Marshal(collide.Report{Version: "1", Accepted: []collide.Accepted{item}, Clusters: clusters})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func contributionFixture() (collide.Accepted, []collide.Cluster) {
	clusters := []collide.Cluster{{
		ClusterID:        "fc_001",
		SpaceID:          "space_private",
		ProjectHint:      "acme-billing",
		FrictionCategory: "tool_error_loop",
		TechStack:        []string{"go"},
		Occurrences:      3,
		Evidences: []collide.Evidence{{
			ThreadID:      "omp-01a17bef-76b1-7489-81ba-98c02a507474",
			VerbatimQuote: "别猜了，先看日志，我已经说第三遍了",
		}},
	}}
	item := collide.Accepted{
		ID: "col_001",
		Candidate: collide.Candidate{
			SkillName:     "systematic-debugging",
			CollisionType: "missing_guardrail",
			Confidence:    0.9,
			Rationale:     "The local body never asks for the failing output before editing.",
			EvidenceRefs:  []collide.EvidenceRef{{ClusterID: "fc_001", ThreadID: "omp-01a17bef-76b1-7489-81ba-98c02a507474", VerbatimQuote: "别猜了，先看日志，我已经说第三遍了"}},
		},
		BaseHash: "6e54ce8bb38579d1fc71875ee68413630dca382620b0414ced315e65d3b27302",
		Diff:     "--- base\n+++ patched\n@@ 1 -> 2 @@\n ## Core Rules\n+- Read the failing output verbatim before editing.\n",
	}
	return item, clusters
}

func TestContributeWritesPatchAndBodyWithNoEvidence(t *testing.T) {
	home := setupHome(t)
	item, clusters := contributionFixture()
	reportPath := writeContributeReport(t, home, item, clusters)
	outDir := filepath.Join(home, "contrib")

	out, _, err := runCLI(t, "--home", home, "contribute", reportPath, "--dir", outDir, "--repo", "git@example.com:team/skills.git")
	if err != nil {
		t.Fatalf("contribute: %v\n%s", err, out)
	}
	if !strings.Contains(out, "2 contribution(s)") && !strings.Contains(out, "1 contribution(s)") {
		t.Fatalf("output = %q", out)
	}
	patch, err := os.ReadFile(filepath.Join(outDir, "systematic-debugging", "SKILL.patch"))
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(outDir, "systematic-debugging", "PULL_REQUEST.md"))
	if err != nil {
		t.Fatalf("body: %v", err)
	}
	combined := string(patch) + string(body)
	for _, leaked := range []string{"别猜了", "omp-01a17bef", "acme-billing", "space_private"} {
		if strings.Contains(combined, leaked) {
			t.Fatalf("contribution leaked %q:\n%s", leaked, combined)
		}
	}
	if !strings.Contains(string(body), "Read the failing output verbatim") {
		t.Fatalf("the rule must travel:\n%s", body)
	}
	info, err := os.Stat(filepath.Join(outDir, "systematic-debugging", "PULL_REQUEST.md"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("a contribution is a public artifact, perm = %o", info.Mode().Perm())
	}
}

func TestContributeRefusesWhenTheRationaleLeaksAThread(t *testing.T) {
	home := setupHome(t)
	item, clusters := contributionFixture()
	item.Rationale = "the loop in omp-01a17bef-76b1-7489-81ba-98c02a507474 repeated"
	reportPath := writeContributeReport(t, home, item, clusters)

	outDir := filepath.Join(home, "contrib")
	_, _, err := runCLI(t, "--home", home, "contribute", reportPath, "--dir", outDir)
	if err == nil {
		t.Fatal("a leaking contribution must be refused")
	}
	if !strings.Contains(err.Error(), "still contains") {
		t.Fatalf("refusal must say why: %v", err)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Fatal("a refused run must not leave artifacts behind")
	}
}

func TestContributeSaysWhenThereIsNothingToContribute(t *testing.T) {
	home := setupHome(t)
	dir := filepath.Join(home, "reports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	raw, _ := json.Marshal(collide.Report{Version: "1"})
	if err := os.WriteFile(filepath.Join(dir, "collide-empty.json"), raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, _, err := runCLI(t, "--home", home, "contribute", filepath.Join(dir, "collide-empty.json"))
	if err != nil {
		t.Fatalf("an empty report is not an error: %v", err)
	}
	if !strings.Contains(out, "nothing to contribute") {
		t.Fatalf("output = %q", out)
	}
}

func TestContributeIDNarrowsAndUnknownIDFails(t *testing.T) {
	home := setupHome(t)
	item, clusters := contributionFixture()
	reportPath := writeContributeReport(t, home, item, clusters)

	_, _, err := runCLI(t, "--home", home, "contribute", reportPath, "--id", "col_404", "--dir", filepath.Join(home, "c2"))
	if err == nil || !strings.Contains(err.Error(), "no collision") {
		t.Fatalf("an unknown id must fail with the available list, got %v", err)
	}
	out, _, err := runCLI(t, "--home", home, "contribute", reportPath, "--id", "col_001", "--dir", filepath.Join(home, "c3"))
	if err != nil {
		t.Fatalf("selecting by id: %v\n%s", err, out)
	}
	if _, statErr := os.Stat(filepath.Join(home, "c3", "systematic-debugging", "SKILL.patch")); statErr != nil {
		t.Fatalf("the selected collision must be written: %v", statErr)
	}
}

func TestContributeDryRunWritesNothing(t *testing.T) {
	home := setupHome(t)
	item, clusters := contributionFixture()
	reportPath := writeContributeReport(t, home, item, clusters)
	outDir := filepath.Join(home, "c4")

	out, _, err := runCLI(t, "--home", home, "contribute", reportPath, "--dir", outDir, "--dry-run")
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if !strings.Contains(out, "nothing was written") {
		t.Fatalf("output = %q", out)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Fatal("dry-run must not create the output directory")
	}
}
