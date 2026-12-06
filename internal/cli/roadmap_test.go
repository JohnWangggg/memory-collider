package cli

import (
	"regexp"
	"strings"
	"testing"
)

// docs/ROADMAP.md is the loop's operating record: a block's heading carries either the
// version that shipped it or an explicit "open". Twelve shipped items sat unticked
// because the tick lived only in a PR body — so the record claimed work was outstanding
// that had already been released four versions earlier.
//
// Two states, both stated: a block is closed with `✅ shipped x.y.z` or it is `⏳ open`.
// A bare heading is the case that lied, so it is the case this test refuses.
func TestRoadmapBlocksAreTickedWithAVersion(t *testing.T) {
	body := readRepoFile(t, "docs/ROADMAP.md")
	heading := regexp.MustCompile(`(?m)^## P\d`)
	tick := regexp.MustCompile(`^## P\d[^\n]*(✅ shipped \d+\.\d+\.\d+|⏳ open)`)
	var unticked []string
	for _, line := range strings.Split(body, "\n") {
		if heading.MatchString(line) && !tick.MatchString(line) {
			unticked = append(unticked, line)
		}
	}
	if len(unticked) > 0 {
		t.Fatalf("roadmap blocks that are neither shipped-with-a-version nor explicitly open: %s", strings.Join(unticked, " | "))
	}
}
