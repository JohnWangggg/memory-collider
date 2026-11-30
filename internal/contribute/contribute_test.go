package contribute

import (
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

func fixture() (collide.Report, collide.Accepted) {
	cluster := collide.Cluster{
		ClusterID:        "fc_001",
		SpaceID:          "space_private_9f2a",
		ProjectHint:      "acme-billing-internal",
		FrictionCategory: "tool_error_loop",
		TechStack:        []string{"go", "xml"},
		Occurrences:      3,
		Summary:          "agent kept quoting `panic: xml: Unmarshal: nil pointer` and never read the trace",
		Evidences: []collide.Evidence{{
			ThreadID:       "omp-01a17bef-76b1-7489-81ba-98c02a507474",
			VerbatimQuote:  "别猜了，先看日志，我已经说第三遍了",
			ToolErrorCount: 3,
			MessageRange:   []int{106, 114},
		}},
	}
	item := collide.Accepted{
		ID: "col_001",
		Candidate: collide.Candidate{
			SkillName:     "systematic-debugging",
			CollisionType: "missing_guardrail",
			Confidence:    0.88,
			Rationale:     "The local body has no rule requiring the failing output to be read before editing.",
			EvidenceRefs: []collide.EvidenceRef{{
				ClusterID:     "fc_001",
				ThreadID:      "omp-01a17bef-76b1-7489-81ba-98c02a507474",
				VerbatimQuote: "别猜了，先看日志，我已经说第三遍了",
			}},
		},
		Path:     "/home/me/.memory-collider/cache/bases/upstream/systematic-debugging/SKILL.md",
		BaseHash: "6e54ce8bb38579d1fc71875ee68413630dca382620b0414ced315e65d3b27302",
		Diff:     "--- base\n+++ patched\n@@ 1 -> 2 @@\n ## Core Rules\n+- Read the failing output verbatim before editing.\n",
	}
	report := collide.Report{Version: "1", Clusters: []collide.Cluster{cluster}, Accepted: []collide.Accepted{item}}
	return report, item
}

func TestBuildKeepsTheRuleAndDropsTheSession(t *testing.T) {
	report, item := fixture()
	entry, err := Build(report, item, "", Options{RepoURL: "git@example.com:team/skills.git"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if !strings.Contains(entry.Body, "Read the failing output verbatim") {
		t.Fatalf("the proposed rule must survive:\n%s", entry.Body)
	}
	for _, banned := range []string{
		"别猜了，先看日志",
		"omp-01a17bef",
		"acme-billing-internal",
		"space_private_9f2a",
		"panic: xml: Unmarshal",
	} {
		if strings.Contains(entry.Body, banned) || strings.Contains(entry.Patch, banned) {
			t.Fatalf("contribution leaked %q:\n%s", banned, entry.Body)
		}
	}
	if !strings.Contains(entry.Body, "tool_error_loop") || !strings.Contains(entry.Body, "go, xml") {
		t.Fatalf("the abstracted root cause must keep the frozen vocabulary:\n%s", entry.Body)
	}
	if !strings.Contains(entry.Body, "1 cited transcript(s) were verified locally") {
		t.Fatalf("the body must say how many transcripts were verified, not show them:\n%s", entry.Body)
	}
	if !strings.Contains(entry.Body, "git@example.com:team/skills.git") {
		t.Fatalf("the target repository belongs in the body:\n%s", entry.Body)
	}
}

func TestBuildRefusesAContributionThatStillNamesASession(t *testing.T) {
	report, item := fixture()
	// A rationale is model prose, and a model will happily paste an id into it.
	item.Rationale = "the loop in omp-01a17bef-76b1-7489-81ba-98c02a507474 repeated three times"
	if _, err := Build(report, item, "", Options{}); err == nil {
		t.Fatal("an id inside the rationale must be refused, not quietly published")
	} else if !strings.Contains(err.Error(), "still contains") {
		t.Fatalf("the refusal must say why: %v", err)
	}
}

func TestBuildDropsARationaleThatQuotesTheUser(t *testing.T) {
	report, item := fixture()
	item.Rationale = `the user said "别猜了，先看日志，我已经说第三遍了" and gave up`
	entry, err := Build(report, item, "", Options{})
	if err != nil {
		t.Fatalf("a quoted rationale is dropped, not fatal: %v", err)
	}
	if strings.Contains(entry.Body, "别猜了") {
		t.Fatalf("a quote in the rationale must not reach the body:\n%s", entry.Body)
	}
	if !strings.Contains(entry.Body, "Read the failing output verbatim") {
		t.Fatalf("the rule itself still has to travel:\n%s", entry.Body)
	}
}

func TestBuildRequiresADiff(t *testing.T) {
	report, item := fixture()
	item.Diff = "  \n"
	if _, err := Build(report, item, "", Options{}); err == nil {
		t.Fatal("a collision with no diff has nothing to propose")
	}
}

func TestBuildAllAndFiles(t *testing.T) {
	report, _ := fixture()
	entries, err := BuildAll(report, func(collide.Accepted) string { return "" }, Options{})
	if err != nil {
		t.Fatalf("build all: %v", err)
	}
	if len(entries) != 1 || entries[0].Dir != "systematic-debugging" {
		t.Fatalf("entries = %+v", entries)
	}
	files := Files(entries)
	if len(files) != 2 {
		t.Fatalf("one contribution is a patch plus a body, got %d file(s)", len(files))
	}
	if files[0].Path != "systematic-debugging/SKILL.patch" || files[1].Path != "systematic-debugging/PULL_REQUEST.md" {
		t.Fatalf("unexpected paths: %s %s", files[0].Path, files[1].Path)
	}
	if entries[0].Applicable {
		t.Fatal("with no base body the entry must not claim an applicable patch")
	}
	if !strings.Contains(files[0].Content, "base=6e54ce8bb385") {
		t.Fatalf("the fallback header must still identify the base:\n%s", files[0].Content)
	}
	if Count(entries) != "2 file(s)" {
		t.Fatalf("count = %s", Count(entries))
	}
}

func TestHeadlineCoversEveryCollisionType(t *testing.T) {
	for _, kind := range []string{"missing_guardrail", "trigger_mismatch", "local_conflict", "upstream_upgrade", "adopt_upstream", "rule_bloat_prune"} {
		if got := headline(kind); got == kind {
			t.Fatalf("%s has no reviewer-facing headline", kind)
		}
	}
}

func TestBuildWithABaseEmitsAnApplicableUnifiedDiff(t *testing.T) {
	report, item := fixture()
	base := "---\nname: systematic-debugging\ndescription: Debug by evidence\n---\n## Core Rules\n- Read the failing output first.\n"
	item.Patched = base + "- Read the failing output verbatim before editing.\n"

	entry, err := Build(report, item, base, Options{})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if !entry.Applicable {
		t.Fatalf("a base body must yield a real patch:\n%s", entry.Patch)
	}
	for _, want := range []string{"--- a/SKILL.md", "+++ b/SKILL.md", "@@ -"} {
		if !strings.Contains(entry.Patch, want) {
			t.Fatalf("patch is not a unified diff, missing %q:\n%s", want, entry.Patch)
		}
	}
	// The pull request commits the patched SKILL.md; the patch rides along for a
	// maintainer who prefers to apply it by hand, so the body names both.
	for _, want := range []string{"committed on this branch", "SKILL.patch"} {
		if !strings.Contains(entry.Body, want) {
			t.Fatalf("the body must name how the change travels, missing %q:\n%s", want, entry.Body)
		}
	}
	if strings.Contains(entry.Body, "not applicable") {
		t.Fatalf("an applicable patch must not be labelled a summary:\n%s", entry.Body)
	}
}

func TestBuildWithoutABaseSaysThePatchIsNotApplicable(t *testing.T) {
	report, item := fixture()
	entry, err := Build(report, item, "", Options{})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if entry.Applicable {
		t.Fatal("no base means no applicable patch")
	}
	if !strings.Contains(entry.Body, "not applicable") {
		t.Fatalf("the body must warn the maintainer:\n%s", entry.Body)
	}
}

func TestBuildStripsTheLocalPreserveBlockBeforePublishing(t *testing.T) {
	report, item := fixture()
	base := "---\nname: systematic-debugging\ndescription: Debug by evidence\n---\n## Core Rules\n- Read the failing output first.\n"
	// `Commit` writes Patched verbatim into the upstream repository, so a preserve
	// block left in it is published, not preserved.
	item.Patched = base +
		"\n<!-- memory-collider:preserve:start -->\n- Our staging box is /Users/dev/work/AcmeSecret and deploys reach gjb-internal.corp.\n<!-- memory-collider:preserve:end -->\n" +
		"- Read the failing output verbatim before editing.\n"

	entry, err := Build(report, item, base, Options{})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	for _, leaked := range []string{"AcmeSecret", "gjb-internal", "memory-collider:preserve"} {
		for name, text := range map[string]string{"patched": entry.Patched, "patch": entry.Patch, "body": entry.Body} {
			if strings.Contains(text, leaked) {
				t.Fatalf("%s still carries %q; the commit publishes it:\n%s", name, leaked, text)
			}
		}
	}
	if !strings.Contains(entry.Patched, "Read the failing output verbatim") {
		t.Fatalf("stripping the local block must keep the rule:\n%s", entry.Patched)
	}
	if !entry.Applicable {
		t.Fatal("a real diff against the base is still applicable")
	}
}

func TestBuildRefusesACredentialInThePatchedBody(t *testing.T) {
	report, item := fixture()
	// The skill body is the author's, not the model's: no needle names this token,
	// so only the L1 scan can tell that committing it would publish a credential.
	item.Patched = "---\nname: systematic-debugging\n---\n## Core Rules\n- Export GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz01 before running the suite.\n"

	if _, err := Build(report, item, "", Options{}); err == nil {
		t.Fatal("a credential in the patched body must be refused, not committed upstream")
	} else if !strings.Contains(err.Error(), "credential") {
		t.Fatalf("the refusal must say what it found: %v", err)
	}
}

func TestBuildRefusesAThreeCharacterProjectName(t *testing.T) {
	report, item := fixture()
	report.Clusters[0].ProjectHint = "zq7"
	item.Diff = "--- base\n+++ patched\n@@ 1 -> 2 @@\n ## Core Rules\n- Read the failing output first.\n+- Read the zq7 logs before editing.\n"

	if _, err := Build(report, item, "", Options{}); err == nil {
		t.Fatal("a short project name is still a project name; three characters must be scanned")
	} else if !strings.Contains(err.Error(), "zq7") {
		t.Fatalf("the refusal must name the value found: %v", err)
	}
}

func TestBuildRefusesAPathBasenameInAnyCase(t *testing.T) {
	report, item := fixture()
	report.Clusters[0].ProjectHint = "/Users/dev/work/AcmeSecret"
	// The directory name leaks without ever appearing as the recorded path, and a
	// terminal renders it in whatever case the command was typed in.
	item.Diff = "--- base\n+++ patched\n@@ 1 -> 2 @@\n ## Core Rules\n- Read the failing output first.\n+- Check ACMESECRET/deploy.yaml before editing.\n"

	if _, err := Build(report, item, "", Options{}); err == nil {
		t.Fatal("the last path segment must be scanned, case-insensitively")
	}
}
