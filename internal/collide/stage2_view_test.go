package collide

import (
	"strings"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

func TestStage2ViewCarriesAllThreeTextSides(t *testing.T) {
	view := stage2View([]skill.Skill{{
		Name:         "api-security-review",
		Upstream:     "superpowers",
		Base:         "# base baseline\n",
		UpstreamBody: "# upstream newest\n",
		Local:        "# local rules\n",
	}}, nil, nil)
	if len(view) != 1 {
		t.Fatalf("view = %+v", view)
	}
	got := view[0]
	if got["base"] != "# base baseline\n" {
		t.Fatalf("base = %v", got["base"])
	}
	if got["upstream_body"] != "# upstream newest\n" {
		t.Fatalf("upstream_body = %v", got["upstream_body"])
	}
	if got["upstream_source"] != "fetched" {
		t.Fatalf("upstream_source = %v", got["upstream_source"])
	}
	if got["local"] != "# local rules\n" {
		t.Fatalf("local = %v", got["local"])
	}
}

// An install that predates the split has no cache/fetched: sending an empty
// upstream side would read as "the upstream deleted everything", which is the
// strongest possible claim to make from missing data.
func TestStage2ViewFallsBackToBaseWhenNoFetchExists(t *testing.T) {
	view := stage2View([]skill.Skill{{Name: "solo", Base: "# only base\n"}}, nil, nil)
	got := view[0]
	if got["upstream_body"] != "# only base\n" || got["upstream_source"] != "base" {
		t.Fatalf("fallback = %v / %v", got["upstream_body"], got["upstream_source"])
	}
}

func TestStage2ViewCapsEveryBodyItSends(t *testing.T) {
	huge := strings.Repeat("x", stage2BodyLimit+500)
	view := stage2View([]skill.Skill{{Name: "big", Base: huge, UpstreamBody: huge, Local: huge}}, nil, nil)
	got := view[0]
	for _, key := range []string{"base", "upstream_body", "local"} {
		body, _ := got[key].(string)
		if runes := []rune(body); len(runes) > stage2BodyLimit+2 {
			t.Fatalf("%s kept %d runes (limit %d)", key, len(runes), stage2BodyLimit)
		}
		if !strings.HasSuffix(body, "…") {
			t.Fatalf("%s has no truncation marker", key)
		}
	}
}

// The price of a request must cover what stage2View actually sends; pricing one
// body for a request that carries three under-bills by up to 3x.
func TestStage2SkillViewPricesEveryBody(t *testing.T) {
	single := stage2SkillViewTokens(skill.Skill{Base: strings.Repeat("word ", 400)})
	all := stage2SkillViewTokens(skill.Skill{
		Base:         strings.Repeat("word ", 400),
		UpstreamBody: strings.Repeat("word ", 400),
		Local:        strings.Repeat("word ", 400),
	})
	if all < single*2 {
		t.Fatalf("three bodies cost %d, one body %d: the estimate is not seeing them", all, single)
	}
}

// A skill whose guardrail came back is the one case where the model must not
// write the same patch again. The note has to reach the payload, and it must be
// absent — not empty, not false — for every other skill, so the two states cannot
// be confused by a reader of the JSON.
func TestStage2ViewCarriesTheRecurrenceNote(t *testing.T) {
	view := stage2View(
		[]skill.Skill{{Name: "Systematic-Debugging", Base: "# b\n"}, {Name: "other", Base: "# b\n"}},
		map[string]string{"systematic-debugging": "the same friction came back 6 days after the patch (2 newer threads)"},
		nil,
	)
	if note, ok := view[0]["recurred_after_fix"]; !ok || note == "" {
		t.Fatalf("recurrence note missing: %+v", view[0])
	}
	if _, ok := view[1]["recurred_after_fix"]; ok {
		t.Fatalf("a clean skill must not carry the key: %+v", view[1])
	}
}

// The ledger remembers rules even after a human deletes or rewrites them. Only a
// rule still present in the body can be pruned from that body; stale rows must
// not become instructions to chase ghosts.
func TestStage2ViewInjectsOnlyUnobservedRulesStillInTheBody(t *testing.T) {
	body := "---\nname: systematic-debugging\ndescription: debug\n---\n\n## Core Rules\n\n- Never   propose a fix before reading the failing output.\n- Reproduce the failure before changing code.\n"
	first := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	last := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	view := stage2View(
		[]skill.Skill{{Name: "Systematic-Debugging", Base: body}},
		nil,
		map[string][]audit.NoiseRule{"systematic-debugging": {
			{RuleText: "Never propose a fix   before reading the failing output.", Runs: 3, First: first, Last: last},
			{RuleText: "Use the retired ./scripts/checker before commit.", Runs: 4, First: first, Last: last},
		}},
	)
	raw, ok := view[0]["unobserved_rules"]
	if !ok {
		t.Fatalf("the surviving rule must reach the payload: %+v", view[0])
	}
	items, ok := raw.([]map[string]any)
	if !ok || len(items) != 1 {
		t.Fatalf("stale ledger rows must not be injected: %#v", raw)
	}
	item := items[0]
	if item["rule"] != "Never propose a fix   before reading the failing output." || item["audit_runs"] != 3 || item["first"] != "2026-11-01" || item["last"] != "2026-11-28" {
		t.Fatalf("unobserved payload lost its audit provenance: %+v", item)
	}
}
