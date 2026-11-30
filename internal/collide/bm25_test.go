package collide

import (
	"reflect"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/skill"
)

// bm25Catalog gives each skill a vocabulary no other skill shares, so a cluster
// that talks about one domain can only match its own skill.
func bm25Catalog() []skill.Skill {
	return []skill.Skill{
		{
			Name:        "systematic-debugging",
			Description: "Read the failing build output before proposing a fix",
			Tags:        []string{"debugging"},
			Base:        "# Systematic Debugging\n\nRead the failing output verbatim.",
		},
		{
			Name:        "database-migration-safety",
			Description: "Every schema migration ships with a reversible rollback",
			Tags:        []string{"migration", "schema", "rollback"},
			Base:        "# Database Migration Safety\n\nA migration without a rollback is a one-way door.",
		},
		{
			Name:        "react-performance-audit",
			Description: "Profile react renders before memoising components",
			Tags:        []string{"react", "render"},
			Base:        "# React Performance Audit\n\nMeasure renders first.",
		},
	}
}

// TestSelectCandidatesRanksEachClusterOnItsOwnText is the Stage 1.5 regression:
// the run used to recall one skill set from every cluster's text and hand that
// same set to every cluster. Two clusters about different domains therefore got
// the same candidates, and the loud one decided for the quiet one.
func TestSelectCandidatesRanksEachClusterOnItsOwnText(t *testing.T) {
	clusters := []Cluster{
		{
			ClusterID: "fc_debug",
			Summary:   "Agent guessed a fix before reading the build error",
			Tags:      []string{"debugging"},
			Messages:  []string{"go build fails with undefined Memory Collider"},
		},
		{
			ClusterID: "fc_migrate",
			Summary:   "schema migration shipped without a rollback",
			Messages:  []string{"the migration broke production and there is no rollback path"},
		},
	}

	selected := selectCandidates(clusters, bm25Catalog(), 1)

	if got := selected["fc_debug"]; !reflect.DeepEqual(got, []string{"systematic-debugging"}) {
		t.Fatalf("debugging cluster selected %v, want only systematic-debugging", got)
	}
	if got := selected["fc_migrate"]; !reflect.DeepEqual(got, []string{"database-migration-safety"}) {
		t.Fatalf("migration cluster selected %v, want only database-migration-safety", got)
	}
}

// TestSelectCandidatesLeavesAnUnrelatedClusterEmpty is the other half of Stage 1.5:
// a cluster that shares no term with any skill must select nothing, not the least
// bad match. A single global recall could not express "nothing", so an unrelated
// cluster always collided against whatever was recalled at all.
func TestSelectCandidatesLeavesAnUnrelatedClusterEmpty(t *testing.T) {
	clusters := []Cluster{{
		ClusterID: "fc_weather",
		Summary:   "今天天气不错",
		Messages:  []string{"出门散步，公园里人很多"},
	}}

	selected := selectCandidates(clusters, bm25Catalog(), 3)

	if got, ok := selected["fc_weather"]; ok {
		t.Fatalf("unrelated cluster selected %v; it must select no skill at all", got)
	}
}

// TestSelectCandidatesCapsTopKAndIsStable covers the two properties the payload
// depends on: never more than top-k names, and the same input ranked the same way
// twice, or a rerun would diff against itself for no reason.
func TestSelectCandidatesCapsTopKAndIsStable(t *testing.T) {
	catalog := append(bm25Catalog(),
		skill.Skill{Name: "test-driven-development", Description: "Write the failing test first", Tags: []string{"testing", "build"}})
	clusters := []Cluster{{
		ClusterID: "fc_mixed",
		Summary:   "build fix without a test",
		Messages:  []string{"the build fails, read the output, write a test"},
	}}

	first := selectCandidates(clusters, catalog, 2)
	second := selectCandidates(clusters, catalog, 2)

	if len(first["fc_mixed"]) != 2 {
		t.Fatalf("top-k not respected: %v", first["fc_mixed"])
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("selection is not deterministic: %v vs %v", first, second)
	}
}

// TestBM25TermsKeepsCJKBigrams covers the tokenizer the Chinese recall depends on:
// without a segmenter, a two-character term like 死锁 must still become one token.
func TestBM25TermsKeepsCJKBigrams(t *testing.T) {
	terms := bm25Terms("协程死锁，goroutine dump")

	has := func(want string) bool {
		for _, term := range terms {
			if term == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"协程", "程死", "死锁", "goroutine", "dump"} {
		if !has(want) {
			t.Fatalf("terms %v missing %q", terms, want)
		}
	}
	if has("，") {
		t.Fatalf("punctuation must not become a term: %v", terms)
	}
}
