package retro

import (
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/patch"
)

func TestComputeThreeWayUpgradesPreserveZoneAndNegativeControl(t *testing.T) {
	baseSkill := `---
name: release-discipline
description: Release checklist.
---

# Release Discipline

## Checks

- Run unit tests before tagging.
`
	upstreamV2 := `---
name: release-discipline
description: Release checklist.
---

# Release Discipline

## Checks

- Run unit tests before tagging.
- Verify deterministic cross-compile builds across target platforms before tagging.
`
	localWithPreserve := `---
name: release-discipline
description: Release checklist.
---

# Release Discipline

## Checks

- Run unit tests before tagging.

<!-- memory-collider:preserve:start -->
- Internal release signing key stays offline on hardware token.
<!-- memory-collider:preserve:end -->
`

	tracked := []TrackedSkill{{
		Name:         "release-discipline",
		Scope:        "global",
		Upstream:     "engineering-pack",
		LocalPath:    "/tmp/canonical/global/release-discipline/SKILL.md",
		Base:         baseSkill,
		UpstreamBody: upstreamV2,
		Local:        localWithPreserve,
	}}

	// 1. Positive case: local graph/sessions do NOT practice cross-compile checks -> emit preserve-zone-intact upstream_upgrade.
	snapLacking := mem.GraphSnapshot{
		SpaceID:  "eng",
		Crystals: []mem.Crystal{{ID: "c1", Title: "Unit test habit", Body: "Always run local unit tests on laptop."}},
	}
	sessionsLacking := []SessionSummary{
		{ThreadID: "s1", Outcome: "smooth", Summary: "Ran go test locally and pushed tag immediately.", ErrorCount: 0},
	}

	proposals := ComputeThreeWayUpgrades(tracked, snapLacking, sessionsLacking)
	if len(proposals) != 1 {
		t.Fatalf("expected 1 upstream_upgrade proposal, got %d", len(proposals))
	}
	prop := proposals[0]
	if prop.CollisionType != "upstream_upgrade" {
		t.Fatalf("collision_type = %q, want upstream_upgrade", prop.CollisionType)
	}
	if !strings.Contains(prop.Patched, "Verify deterministic cross-compile builds across target platforms before tagging.") {
		t.Fatalf("patched body missing new upstream check:\n%s", prop.Patched)
	}
	// Preserve zone MUST remain byte-identical.
	beforePreserved := patch.PreservedBlocks(localWithPreserve)
	afterPreserved := patch.PreservedBlocks(prop.Patched)
	if len(beforePreserved) != 1 || len(afterPreserved) != 1 || beforePreserved[0] != afterPreserved[0] {
		t.Fatalf("preserve zone was altered: before=%v after=%v", beforePreserved, afterPreserved)
	}

	// 2. Negative control: local graph/sessions ALREADY practice cross-compile checks -> 0 spurious churn.
	snapPracticing := mem.GraphSnapshot{
		SpaceID: "eng",
		Crystals: []mem.Crystal{{
			ID:    "c2",
			Title: "Cross-platform release builds",
			Body:  "We already verify deterministic cross-compile builds across target platforms before tagging every release.",
		}},
	}
	none := ComputeThreeWayUpgrades(tracked, snapPracticing, nil)
	if len(none) != 0 {
		t.Fatalf("expected 0 proposals when local graph already practices the upstream check, got %d: %+v", len(none), none)
	}

	// 3. Cross-lingual semantic negative control: Chinese local crystal matches English upstream rule -> 0 churn!
	snapChinese := mem.GraphSnapshot{
		SpaceID: "eng",
		Crystals: []mem.Crystal{{
			ID:    "c3",
			Title: "发版前四端交叉编译",
			Body:  "每次打 tag 发版前都会执行 linux/darwin/windows 确定性交叉编译校验。",
		}},
	}
	semanticStage := &stubStage{response: `{"already_practiced_ids":["r1"]}`}
	crossLingual := ComputeThreeWayUpgradesWithStage(t.Context(), tracked, snapChinese, nil, semanticStage)
	if len(crossLingual) != 0 {
		t.Fatalf("expected cross-lingual semantic match to suppress spurious churn, got %d proposals", len(crossLingual))
	}
	if semanticStage.calls != 1 {
		t.Fatalf("expected 1 semantic matcher call, got %d", semanticStage.calls)
	}
}

func TestComputeThreeWayUpgradesSkipsChineseAndColonOverrideSections(t *testing.T) {
	tracked := []TrackedSkill{{
		Name:         "golang-concurrency",
		Scope:        "global",
		Upstream:     "golang-skills",
		LocalPath:    "/tmp/canonical/global/golang-concurrency/SKILL.md",
		Base:         "---\nname: golang-concurrency\ndescription: Go concurrency.\n---\n\n# Go Concurrency\n\n## Rules\n\n- Tie every goroutine lifetime to a context.\n",
		UpstreamBody: "---\nname: golang-concurrency\ndescription: Go concurrency.\n---\n\n# Go Concurrency\n\n## Rules\n\n- Tie every goroutine lifetime to a context.\n- Bound worker pool queues to avoid unbounded memory growth under backpressure.\n",
		Local:        "---\nname: golang-concurrency\ndescription: Go concurrency.\n---\n\n# Go Concurrency\n\n## 本地覆盖：\n\n### 私有约束\n\n- Internal daemon uses custom soak harness.\n\n## Rules\n\n- Tie every goroutine lifetime to a context.\n",
	}}
	proposals := ComputeThreeWayUpgrades(tracked, mem.GraphSnapshot{SpaceID: "default"}, nil)
	if len(proposals) != 1 {
		t.Fatalf("expected 1 upgrade proposal, got %d", len(proposals))
	}
	if !strings.Contains(proposals[0].Patched, "Internal daemon uses custom soak harness.") {
		t.Fatalf("Chinese override section damaged:\n%s", proposals[0].Patched)
	}
	if !strings.Contains(proposals[0].Patched, "Bound worker pool queues to avoid unbounded memory growth under backpressure.") {
		t.Fatalf("upstream rule missing from patched skill:\n%s", proposals[0].Patched)
	}
}
