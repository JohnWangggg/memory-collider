package retro

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/patch"
)

// TrackedSkill represents a locally adopted skill whose upstream has published
// a newer revision (`Base` != `UpstreamBody`) while `Local` may hold custom
// overrides and preserve zones.
type TrackedSkill struct {
	Name         string `json:"name"`
	Scope        string `json:"scope"`
	Upstream     string `json:"upstream,omitempty"`
	LocalPath    string `json:"local_path,omitempty"`
	Base         string `json:"-"`
	UpstreamBody string `json:"-"`
	Local        string `json:"-"`
}

type sectionBullet struct {
	section string
	line    string
	norm    string
}

// ComputeThreeWayUpgrades closes the Git-style cognitive merge loop:
//
//	(Base + Upstream diff) × (Local Override + Preserve Zones) × (Graph Crystals + Real Sessions)
//
// For every tracked skill where UpstreamBody adds concrete rules over Base:
//   - Checks local GraphSnapshot (communities/crystals) and Sessions (including
//     smooth, zero-error ones). If the user already practices the new check, it
//     produces zero spurious churn.
//   - Otherwise builds preserve-zone-safe patch.Ops, verifies them through
//     patch.Apply (guaranteeing all preserve zones and Local Overrides stay
//     byte-intact), and emits a collide.Accepted proposal that flows directly
//     into `collider apply` and `collider rollback`.
func ComputeThreeWayUpgrades(tracked []TrackedSkill, snap mem.GraphSnapshot, sessions []SessionSummary) []collide.Accepted {
	if len(tracked) == 0 {
		return nil
	}
	practiceDocs := buildPracticeDocs(snap, sessions)

	var proposals []collide.Accepted
	for _, sk := range tracked {
		if strings.TrimSpace(sk.Base) == "" || strings.TrimSpace(sk.UpstreamBody) == "" || strings.TrimSpace(sk.Local) == "" {
			continue
		}
		if sk.Base == sk.UpstreamBody {
			continue
		}

		baseBullets := extractSectionBullets(sk.Base)
		localBullets := extractSectionBullets(sk.Local)
		upstreamBullets := extractSectionBullets(sk.UpstreamBody)

		baseSet := bulletSet(baseBullets)
		localSet := bulletSet(localBullets)
		localSections := sectionNames(sk.Local)

		var ops []patch.Op
		var adoptedRules []string
		for _, ub := range upstreamBullets {
			if baseSet[ub.norm] || localSet[ub.norm] {
				continue
			}
			// Negative control: if local graph crystals or recent sessions already
			// practice this upstream check, do not generate spurious churn.
			if alreadyPracticedLocally(ub.line, practiceDocs) {
				continue
			}

			if ub.section != "" && localSections[strings.ToLower(ub.section)] {
				ops = append(ops, patch.Op{
					Op:             "append_to_section",
					SectionHeading: ub.section,
					Content:        ub.line,
				})
			} else if len(localSections) > 0 {
				// Append a new section before any Local Overrides / preserve tail,
				// anchored after the first non-override section heading.
				anchor := firstSafeHeading(sk.Local)
				heading := ub.section
				if heading == "" {
					heading = "Upstream Guardrails"
				}
				if anchor != "" {
					ops = append(ops, patch.Op{
						Op:           "insert_section_after",
						AfterHeading: anchor,
						Heading:      heading,
						Content:      ub.line,
					})
					localSections[strings.ToLower(heading)] = true
				}
			}
			adoptedRules = append(adoptedRules, strings.TrimSpace(strings.TrimPrefix(ub.line, "- ")))
		}
		if len(ops) == 0 {
			continue
		}

		// Verify patch mechanically against Local (enforces preserve-zone integrity!).
		// If the target section holds a preserve block, patch.Apply refuses
		// append_to_section; fall back to insert_section_after so the preserve
		// block stays completely untouched.
		applied, err := patch.Apply(sk.Local, ops)
		if err != nil {
			anchor := firstSafeHeading(sk.Local)
			if anchor == "" {
				continue
			}
			var lines []string
			for _, op := range ops {
				if strings.TrimSpace(op.Content) != "" {
					lines = append(lines, strings.TrimSpace(op.Content))
				}
			}
			fallbackOps := []patch.Op{{
				Op:           "insert_section_after",
				AfterHeading: anchor,
				Heading:      "Upstream Upgrades",
				Content:      strings.Join(lines, "\n"),
			}}
			applied, err = patch.Apply(sk.Local, fallbackOps)
			if err != nil {
				continue
			}
			ops = fallbackOps
		}
		if applied.Content == sk.Local {
			continue
		}

		scope := sk.Scope
		if scope == "" {
			scope = "global"
		}
		proposals = append(proposals, collide.Accepted{
			Candidate: collide.Candidate{
				SkillName:     sk.Name,
				CollisionType: "upstream_upgrade",
				TargetScope:   scope,
				Confidence:    0.9,
				Rationale: fmt.Sprintf("Upstream %q added %d check(s) not yet practiced in local graph/sessions: %s",
					sk.Upstream, len(adoptedRules), strings.Join(adoptedRules, "; ")),
				PatchOps: ops,
			},
			Path:         sk.LocalPath,
			BaseHash:     patch.Hash(sk.Local),
			UpstreamHash: patch.Hash(sk.UpstreamBody),
			Patched:      applied.Content,
			Diff:         patch.Diff(sk.Local, applied.Content),
			Severity:     "medium",
		})
	}
	return proposals
}

func extractSectionBullets(md string) []sectionBullet {
	// Strip YAML frontmatter if present.
	body := md
	if strings.HasPrefix(body, "---") {
		if idx := strings.Index(body[3:], "\n---"); idx >= 0 {
			body = body[3+idx+4:]
		}
	}
	var out []sectionBullet
	currentSection := ""
	inPreserve := false
	for _, rawLine := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if strings.Contains(trimmed, patch.PreserveStart) {
			inPreserve = true
			continue
		}
		if strings.Contains(trimmed, patch.PreserveEnd) {
			inPreserve = false
			continue
		}
		if inPreserve {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			if strings.EqualFold(heading, patch.OverrideHeading) {
				currentSection = ""
				continue
			}
			currentSection = heading
			continue
		}
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			norm := normalizeRule(trimmed)
			if len(norm) >= 8 {
				out = append(out, sectionBullet{
					section: currentSection,
					line:    "- " + strings.TrimSpace(trimmed[2:]),
					norm:    norm,
				})
			}
		}
	}
	return out
}

func bulletSet(items []sectionBullet) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, it := range items {
		set[it.norm] = true
	}
	return set
}

func sectionNames(md string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			h := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			if h != "" && !strings.EqualFold(h, patch.OverrideHeading) {
				out[strings.ToLower(h)] = true
			}
		}
	}
	return out
}

func firstSafeHeading(md string) string {
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			h := strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			if h != "" && !strings.EqualFold(h, patch.OverrideHeading) {
				return h
			}
		}
	}
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
		}
	}
	return ""
}

func buildPracticeDocs(snap mem.GraphSnapshot, sessions []SessionSummary) []map[string]bool {
	var docs []map[string]bool
	for _, c := range snap.Communities {
		if toks := ruleTokens(c.Name + " " + c.Summary); len(toks) > 0 {
			docs = append(docs, toks)
		}
	}
	for _, c := range snap.Crystals {
		if toks := ruleTokens(c.Title + " " + c.Body); len(toks) > 0 {
			docs = append(docs, toks)
		}
	}
	for _, s := range sessions {
		if toks := ruleTokens(s.Summary + " " + s.Excerpt); len(toks) > 0 {
			docs = append(docs, toks)
		}
	}
	return docs
}

func alreadyPracticedLocally(ruleLine string, practiceDocs []map[string]bool) bool {
	rt := ruleTokens(ruleLine)
	if len(rt) == 0 {
		return false
	}
	for _, doc := range practiceDocs {
		hits := 0
		for tok := range rt {
			if doc[tok] {
				hits++
			}
		}
		if float64(hits)/float64(len(rt)) >= 0.55 {
			return true
		}
	}
	return false
}

var evolveStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true,
	"this": true, "from": true, "into": true, "your": true, "when": true,
	"must": true, "always": true, "never": true, "before": true, "after": true,
	"should": true, "using": true, "every": true, "make": true, "sure": true,
}

func ruleTokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(w) >= 3 && !evolveStopWords[w] {
			out[w] = true
		}
	}
	return out
}

func normalizeRule(line string) string {
	cleaned := strings.TrimSpace(strings.TrimLeft(line, "-* "))
	return strings.ToLower(strings.Join(strings.Fields(cleaned), " "))
}
