package collide

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// hashOf is the fingerprint facts must produce, written independently of the
// implementation so the test fails if either side drifts.
func hashOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// factCluster builds a Stage 1 cluster shaped only by the three facts the
// assertion cares about.
func factCluster(id, severity, project, thread string) Cluster {
	return Cluster{
		ClusterID:        id,
		Severity:         severity,
		ProjectHint:      project,
		FrictionCategory: "blind_guessing",
		Evidences:        []Evidence{{ThreadID: thread, VerbatimQuote: frictionQuote}},
	}
}

func factRef(clusterID, thread, quote string) EvidenceRef {
	return EvidenceRef{ClusterID: clusterID, ThreadID: thread, VerbatimQuote: quote}
}

// TestGatekeeperDerivesStage1Facts covers the three facts Accepted carries but
// Candidate cannot: severity, project and the upstream fingerprint. Each case is a
// rule from facts' comments, so a regression names the rule it broke.
func TestGatekeeperDerivesStage1Facts(t *testing.T) {
	const (
		baseBody    = "---\nname: systematic-debugging\n---\n\n- rule one\n"
		changedBody = baseBody + "- rule two\n"
	)

	catalogWith := func(body string) map[string]skill.Skill {
		return map[string]skill.Skill{"systematic-debugging": {Name: "systematic-debugging", Base: body}}
	}

	cases := []struct {
		name     string
		clusters []Cluster
		catalog  map[string]skill.Skill
		refs     []EvidenceRef
		probe    EvidenceRef

		wantSeverity     string
		wantProject      string
		wantUpstreamHash string
		wantCluster      string
		wantFound        bool
	}{
		{
			name: "strongest severity wins over evidence order",
			clusters: []Cluster{
				factCluster("fc_low", "low", "work", "omp-1"),
				factCluster("fc_high", "high", "work", "omp-1"),
			},
			catalog:          catalogWith(baseBody),
			refs:             []EvidenceRef{factRef("fc_low", "omp-1", frictionQuote), factRef("fc_high", "omp-1", frictionQuote)},
			probe:            factRef("fc_low", "omp-1", frictionQuote),
			wantSeverity:     "high",
			wantProject:      "work",
			wantUpstreamHash: hashOf(baseBody),
			wantCluster:      "fc_low",
			wantFound:        true,
		},
		{
			name: "strongest severity wins when the high cluster is cited first",
			clusters: []Cluster{
				factCluster("fc_high", "high", "", "omp-1"),
				factCluster("fc_low", "low", "", "omp-1"),
			},
			refs:         []EvidenceRef{factRef("fc_high", "", frictionQuote), factRef("fc_low", "", frictionQuote)},
			probe:        factRef("fc_high", "", frictionQuote),
			wantSeverity: "high",
			wantCluster:  "fc_high",
			wantFound:    true,
		},
		{
			name:     "missing cluster id falls back to the citing thread",
			clusters: []Cluster{factCluster("fc_002", "medium", "work", "omp-2")},
			refs:     []EvidenceRef{factRef("", "omp-2", frictionQuote)},
			probe:    factRef("", "omp-2", frictionQuote),

			wantSeverity: "medium",
			wantProject:  "work",
			wantCluster:  "fc_002",
			wantFound:    true,
		},
		{
			name:     "unknown severity never upgrades the result",
			clusters: []Cluster{factCluster("fc_odd", "Critical", "personal", "omp-1")},
			refs:     []EvidenceRef{factRef("fc_odd", "omp-1", frictionQuote)},
			probe:    factRef("fc_odd", "omp-1", frictionQuote),

			wantSeverity: "",
			wantProject:  "personal",
			wantCluster:  "fc_odd",
			wantFound:    true,
		},
		{
			name: "a candidate that cites no cluster carries nothing",
			clusters: []Cluster{
				factCluster("fc_001", "high", "work", "omp-1"),
			},
			refs: []EvidenceRef{
				factRef("fc_missing", "omp-404", frictionQuote),
				factRef("", "", frictionQuote),
			},
			probe: factRef("fc_missing", "omp-404", frictionQuote),

			wantSeverity: "",
			wantProject:  "",
			wantCluster:  "",
			wantFound:    false,
		},
		{
			name:     "citing nothing still fingerprints the upstream body",
			clusters: []Cluster{factCluster("fc_001", "high", "work", "omp-1")},
			catalog:  catalogWith(baseBody),
			refs:     nil,
			probe:    factRef("", "", frictionQuote),

			wantUpstreamHash: hashOf(baseBody),
			wantCluster:      "",
			wantFound:        false,
		},
		{
			name:     "no skill in the catalog means no upstream fingerprint",
			clusters: []Cluster{factCluster("fc_001", "low", "", "omp-1")},
			refs:     []EvidenceRef{factRef("fc_001", "omp-1", frictionQuote)},
			probe:    factRef("fc_001", "omp-1", frictionQuote),

			wantSeverity: "low",
			wantCluster:  "fc_001",
			wantFound:    true,
		},
		{
			name:     "an empty upstream body has no fingerprint to give",
			clusters: []Cluster{factCluster("fc_001", "low", "", "omp-1")},
			catalog:  catalogWith(""),
			refs:     []EvidenceRef{factRef("fc_001", "omp-1", frictionQuote)},
			probe:    factRef("fc_001", "omp-1", frictionQuote),

			wantSeverity: "low",
			wantCluster:  "fc_001",
			wantFound:    true,
		},
		{
			name:     "upstream hash tracks the upstream body it was written against",
			clusters: []Cluster{factCluster("fc_001", "medium", "", "omp-1")},
			catalog:  catalogWith(changedBody),
			refs:     []EvidenceRef{factRef("fc_001", "omp-1", frictionQuote)},
			probe:    factRef("fc_001", "omp-1", frictionQuote),

			wantSeverity:     "medium",
			wantUpstreamHash: hashOf(changedBody),
			wantCluster:      "fc_001",
			wantFound:        true,
		},
		{
			name: "two projects keep the first non-empty hint and never join",
			clusters: []Cluster{
				factCluster("fc_blank", "low", "", "omp-1"),
				factCluster("fc_work", "medium", "work", "omp-1"),
				factCluster("fc_personal", "high", "personal", "omp-1"),
			},
			refs: []EvidenceRef{
				factRef("fc_blank", "", frictionQuote),
				factRef("fc_work", "", frictionQuote),
				factRef("fc_personal", "", frictionQuote),
			},
			probe: factRef("fc_personal", "", frictionQuote),

			wantSeverity: "high",
			wantProject:  "work",
			wantCluster:  "fc_personal",
			wantFound:    true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			gate := &Gatekeeper{Clusters: testCase.clusters, Catalog: testCase.catalog}
			candidate := Candidate{SkillName: "systematic-debugging", EvidenceRefs: testCase.refs}

			severity, project, upstreamHash, category := gate.facts(candidate)
			if severity != testCase.wantSeverity {
				t.Fatalf("severity = %q, want %q", severity, testCase.wantSeverity)
			}
			if project != testCase.wantProject {
				t.Fatalf("project = %q, want %q", project, testCase.wantProject)
			}
			if upstreamHash != testCase.wantUpstreamHash {
				t.Fatalf("upstreamHash = %q, want %q", upstreamHash, testCase.wantUpstreamHash)
			}
			_ = category

			cluster, found := gate.ClusterFor(testCase.probe)
			if found != testCase.wantFound {
				t.Fatalf("ClusterFor found = %v, want %v (cluster %+v)", found, testCase.wantFound, cluster)
			}
			if found && cluster.ClusterID != testCase.wantCluster {
				t.Fatalf("ClusterFor returned %q, want %q", cluster.ClusterID, testCase.wantCluster)
			}
		})
	}
}

// TestVerifyStampsFactsOnAccepted proves the derivation runs on the real path, not
// only when facts is called directly: a reviewer reads the report, so the values
// must be set on the Accepted Verify builds.
func TestVerifyStampsFactsOnAccepted(t *testing.T) {
	entry := catalogSkill(t)
	cluster := factCluster("fc_001", "high", "work", "omp-1")
	gate := &Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		MaxSkillTokens: 2500,
		Catalog:        map[string]skill.Skill{"systematic-debugging": entry},
		Clusters:       []Cluster{cluster},
		ThreadIDs:      map[string]bool{"omp-1": true},
	}

	accepted, rejected, _ := gate.Verify([]Candidate{acceptableCandidate(t)})
	if len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("expected one acceptance: accepted=%+v rejected=%+v", accepted, rejected)
	}
	item := accepted[0]
	if item.Severity != "high" {
		t.Fatalf("severity = %q, want high", item.Severity)
	}
	if item.Project != "work" {
		t.Fatalf("project = %q, want work", item.Project)
	}
	if want := hashOf(entry.Base); item.UpstreamHash != want {
		t.Fatalf("upstream_hash = %q, want %q", item.UpstreamHash, want)
	}
}

// The friction category travels to the outcome record so a guardrail that fails
// to hold can say which kind of friction it missed. It is the first cited cluster
// that names one, because a candidate may cite clusters of two kinds and the pair
// cannot be expressed in one field.
func TestGatekeeperDerivesTheFrictionCategory(t *testing.T) {
	catalog := map[string]skill.Skill{"systematic-debugging": {Name: "systematic-debugging", Base: "# body\n"}}
	quiet := Cluster{ClusterID: "fc_quiet", Evidences: []Evidence{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}}}
	loud := Cluster{ClusterID: "fc_loud", FrictionCategory: "repeated_tool_failures", Evidences: []Evidence{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}}}
	gate := &Gatekeeper{Clusters: []Cluster{quiet, loud}, Catalog: catalog}

	_, _, _, category := gate.facts(Candidate{
		SkillName:    "systematic-debugging",
		EvidenceRefs: []EvidenceRef{factRef("fc_quiet", "omp-1", frictionQuote), factRef("fc_loud", "omp-1", frictionQuote)},
	})
	if category != "repeated_tool_failures" {
		t.Fatalf("category = %q, want repeated_tool_failures", category)
	}

	_, _, _, category = gate.facts(Candidate{SkillName: "systematic-debugging"})
	if category != "" {
		t.Fatalf("a candidate citing nothing must have no category: %q", category)
	}
}

// create_file means create. A reference document the skill already carries would
// be silently replaced, and the reviewer was told the patch adds a file.
func TestGatekeeperRefusesToReplaceAnExistingCompanion(t *testing.T) {
	existing := skill.Skill{
		Name:     "sysdbg",
		Scope:    "global",
		Base:     baseSkill,
		Assets:   skill.AssetSet{"references/debugging.md": {Body: "mine\n", Mode: 0o644}},
		HasLocal: true,
	}
	candidate := Candidate{
		SkillName:     "sysdbg",
		CollisionType: "missing_guardrail",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{factRef("fc_high", "omp-1", frictionQuote)},
		PatchOps: []patch.Op{
			{Op: "append_to_section", SectionHeading: "Core Rules", Content: "- State the hypothesis first.\n"},
			{Op: "create_file", File: "references/debugging.md", Content: "# Debugging\n"},
		},
	}
	gate := Gatekeeper{
		Catalog:        map[string]skill.Skill{"sysdbg": existing},
		Clusters:       []Cluster{factCluster("fc_high", "high", "", "omp-1")},
		ThreadIDs:      map[string]bool{"omp-1": true},
		ThreadMessages: map[string][]string{"omp-1": {frictionQuote}},
		MaxSuggestions: 5,
	}
	accepted, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(accepted) != 0 {
		t.Fatalf("a patch that replaces a reference document must be rejected: %+v", accepted)
	}
	if len(rejected) != 1 || !strings.Contains(strings.Join(rejected[0].Reasons, ","), "companion_file_exists:references/debugging.md") {
		t.Fatalf("reasons = %v", rejected)
	}
}

// And a companion the skill does not have yet goes through.
func TestGatekeeperAcceptsANewCompanion(t *testing.T) {
	fresh := skill.Skill{Name: "sysdbg", Scope: "global", Base: strings.Replace(baseSkill, "name: systematic-debugging", "name: sysdbg", 1), HasLocal: true}
	candidate := Candidate{
		SkillName:     "sysdbg",
		CollisionType: "missing_guardrail",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{factRef("fc_high", "omp-1", frictionQuote)},
		PatchOps: []patch.Op{
			{Op: "append_to_section", SectionHeading: "Core Rules", Content: "- State the hypothesis first.\n"},
			{Op: "create_file", File: "references/debugging.md", Content: "# Debugging\n"},
		},
	}
	gate := Gatekeeper{
		Catalog:        map[string]skill.Skill{"sysdbg": fresh},
		Clusters:       []Cluster{factCluster("fc_high", "high", "", "omp-1")},
		ThreadIDs:      map[string]bool{"omp-1": true},
		ThreadMessages: map[string][]string{"omp-1": {frictionQuote}},
		MaxSuggestions: 5,
	}
	accepted, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(rejected) != 0 {
		t.Fatalf("unexpected rejection: %+v", rejected)
	}
	if len(accepted) != 1 || accepted[0].Files["references/debugging.md"] == "" {
		t.Fatalf("the companion did not reach the accepted patch: %+v", accepted)
	}
}
