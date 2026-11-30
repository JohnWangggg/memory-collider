package collide

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// Violation feedback is deliberately bounded: the audit ledger is append-only
// memory, while Stage 2 is a prompt. The oldest backlog therefore cannot turn a
// collision run into an unpriced ledger dump; the most recently violated live
// rules come first, and the rest waits for the next patrol.
const (
	maxViolationFeedbackClusters = 5
	maxViolationEvidencePerRule  = 3
)

// ViolatedRule is the model-visible identity of one rule the audit already
// proved was broken. It is evidence metadata, not a citation: the citation still
// has to quote the thread evidence verbatim through evidence_refs.
type ViolatedRule struct {
	Skill       string `json:"skill"`
	RuleHash    string `json:"rule_hash"`
	RuleText    string `json:"rule_text"`
	Threads     int    `json:"threads"`
	Occurrences int    `json:"occurrences"`
	Latest      string `json:"latest,omitempty"`
	Note        string `json:"note,omitempty"`
}

// violationGroup is one live rule's violation rows inside one space. Space is
// part of the key because two spaces must never share one Stage 2 request, even
// when they broke the same rule.
type violationGroup struct {
	skill  string
	hash   string
	space  string
	root   string
	rows   []audit.ViolationRow
	latest string
}

// violationFeedbackClusters turns still-live violated rules into collision
// clusters. The liveness check is load-bearing: a violation row is history, not
// a standing instruction, so once a rewrite removes the rule its old evidence
// must stop asking for another rewrite. Rows whose target rule no longer exists
// are skipped as already-consumed evidence.
func (r *Runner) violationFeedbackClusters(rows []audit.ViolationRow, catalog []skill.Skill, projects []ProjectRoot, defaultSpace string) ([]Cluster, int) {
	groups := map[string]*violationGroup{}
	skipped := 0
	for _, row := range rows {
		if strings.TrimSpace(row.RuleText) == "" || strings.TrimSpace(row.Quote) == "" || strings.TrimSpace(row.ThreadID) == "" {
			skipped++
			continue
		}
		live, root := liveViolationRule(row, catalog, projects)
		if !live {
			skipped++
			continue
		}
		space := strings.TrimSpace(row.SpaceID)
		if space == "" {
			// Rows written before SpaceID existed have no provenance beyond the
			// install's home space. They were already redacted when audited; assigning
			// the run's default keeps them out of every other space's payload.
			space = defaultSpace
		}
		key := row.Skill + "\x00" + row.RuleHash + "\x00" + space
		group := groups[key]
		if group == nil {
			group = &violationGroup{skill: row.Skill, hash: row.RuleHash, space: space, root: root}
			groups[key] = group
		}
		group.rows = append(group.rows, row)
		if row.TS > group.latest {
			group.latest = row.TS
		}
	}

	ordered := make([]*violationGroup, 0, len(groups))
	for _, group := range groups {
		ordered = append(ordered, group)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].latest != ordered[j].latest {
			return ordered[i].latest > ordered[j].latest
		}
		if ordered[i].skill != ordered[j].skill {
			return ordered[i].skill < ordered[j].skill
		}
		return ordered[i].hash < ordered[j].hash
	})
	if len(ordered) > maxViolationFeedbackClusters {
		// Recency alone lets whichever skill happened to be audited last monopolize
		// the whole cap: six violated rules in one noisy skill would starve the one
		// project rule the feedback loop exists to rewrite. Select round-robin by
		// skill+space instead — recency inside each owner, diversity across owners.
		backlogRows := 0
		for _, group := range ordered {
			backlogRows += len(group.rows)
		}
		ordered = fairViolationSelection(ordered, maxViolationFeedbackClusters)
		keptRows := 0
		for _, group := range ordered {
			keptRows += len(group.rows)
		}
		skipped += backlogRows - keptRows
	}

	clusters := make([]Cluster, 0, len(ordered))
	for index, group := range ordered {
		engine := r.engineFor(group.space)
		if engine == nil {
			// A violation cluster is outbound payload like any other. Without the
			// space's engine there is no masked copy to send, so the row waits rather
			// than becoming the one unmasked path through the pipeline.
			skipped += len(group.rows)
			continue
		}
		ruleText := maskText(engine, fullViolationRuleText(group.rows), &r.redactions)
		note := maskText(engine, violationNote(group.rows), &r.redactions)
		threadSet := map[string]bool{}
		messages := []string{ruleText}
		if note != "" {
			messages = append(messages, note)
		}
		evidences := make([]Evidence, 0, maxViolationEvidencePerRule)
		seenEvidence := map[string]bool{}
		// Newest rows first: the most recent violation is the best evidence for
		// the rewrite, while Occurrences still records the whole backlog.
		for rowIndex := len(group.rows) - 1; rowIndex >= 0; rowIndex-- {
			row := group.rows[rowIndex]
			threadSet[row.ThreadID] = true
			key := row.ThreadID + "\x00" + row.Quote
			if len(evidences) < maxViolationEvidencePerRule && !seenEvidence[key] {
				seenEvidence[key] = true
				quote := maskText(engine, row.Quote, &r.redactions)
				evidences = append(evidences, Evidence{
					SourceAdapter: "audit",
					ThreadID:      row.ThreadID,
					Timestamp:     row.TS,
					VerbatimQuote: quote,
				})
				messages = append(messages, quote)
			}
		}
		if len(evidences) == 0 {
			skipped += len(group.rows)
			continue
		}

		projectHint := ""
		localProjectHint := ""
		if group.root != "" {
			// The filesystem root is routing authority, not model context. Sending
			// even a redacted absolute path would disclose the local directory shape
			// while adding nothing Stage 2 needs: the violation identity already says
			// which project scope was broken.
			localProjectHint = group.root
		}
		modelSkill := violationModelSkillIdentity(group.skill)
		cluster := Cluster{
			ClusterID:        fmt.Sprintf("audit_violation_%03d", index+1),
			SpaceID:          group.space,
			ProjectHint:      projectHint,
			LocalProjectHint: localProjectHint,
			FrictionCategory: "rule_violated",
			SkillHint:        violationSkillHint(group.skill),
			Tags:             []string{"audit-violation", strings.ToLower(modelSkill)},
			Occurrences:      len(group.rows),
			Severity:         "high",
			Summary:          "审计已在真实会话中验证：一条仍然存在的既有规则被违反。",
			Messages:         messages,
			Evidences:        evidences,
			ViolatedRules: []ViolatedRule{{
				Skill:       modelSkill,
				RuleHash:    group.hash,
				RuleText:    ruleText,
				Threads:     len(threadSet),
				Occurrences: len(group.rows),
				Latest:      group.latest,
				Note:        note,
			}},
		}
		clusters = append(clusters, cluster)
	}
	return clusters, skipped
}

// fairViolationSelection caps feedback without letting one skill monopolize the
// prompt. Input groups are already newest-first. The first pass takes each
// owner’s newest violated rule; later passes refill owners that still have
// backlog, so a noisy skill can use spare capacity but cannot starve the others.
func fairViolationSelection(groups []*violationGroup, cap int) []*violationGroup {
	if cap <= 0 || len(groups) <= cap {
		return groups
	}
	type ownerQueue struct {
		owner   string
		latest  string
		backlog []*violationGroup
	}
	queues := map[string]*ownerQueue{}
	for _, group := range groups {
		owner := group.skill + "\x00" + group.space
		queue := queues[owner]
		if queue == nil {
			queue = &ownerQueue{owner: owner, latest: group.latest}
			queues[owner] = queue
		}
		queue.backlog = append(queue.backlog, group)
		if group.latest > queue.latest {
			queue.latest = group.latest
		}
	}
	owners := make([]*ownerQueue, 0, len(queues))
	for _, queue := range queues {
		owners = append(owners, queue)
	}
	sort.SliceStable(owners, func(i, j int) bool {
		if owners[i].latest != owners[j].latest {
			return owners[i].latest > owners[j].latest
		}
		return owners[i].owner < owners[j].owner
	})
	selected := make([]*violationGroup, 0, cap)
	for len(selected) < cap {
		progressed := false
		for _, owner := range owners {
			if len(selected) >= cap {
				break
			}
			if len(owner.backlog) == 0 {
				continue
			}
			selected = append(selected, owner.backlog[0])
			owner.backlog = owner.backlog[1:]
			progressed = true
		}
		if !progressed {
			break
		}
	}
	return selected
}

// violationModelSkillIdentity keeps filesystem-shaped project identities out of
// the outbound payload. A configured scope (`project:alpha`) is already a
// privacy-reviewed name; a historical identity of the form `project:/abs/path`
// only needs to say "this is a project rule" for Stage 2 to choose supersede.
func violationModelSkillIdentity(identity string) string {
	if !strings.HasPrefix(identity, "project:") {
		return identity
	}
	rest := strings.TrimPrefix(identity, "project:")
	if strings.ContainsAny(rest, `/\\`) {
		return "project:local"
	}
	return identity
}

func violationSkillHint(name string) string {
	if strings.HasPrefix(name, "project:") {
		return ProjectRulesSkillName
	}
	return name
}

func fullViolationRuleText(rows []audit.ViolationRow) string {
	best := ""
	for _, row := range rows {
		if len([]rune(row.RuleText)) > len([]rune(best)) {
			best = row.RuleText
		}
	}
	return strings.TrimSpace(best)
}

func violationNote(rows []audit.ViolationRow) string {
	for index := len(rows) - 1; index >= 0; index-- {
		if note := strings.TrimSpace(rows[index].Note); note != "" {
			return note
		}
	}
	return ""
}

// liveViolationRule answers whether the exact violated rule is still present in
// the target the rewrite would edit. Project rules live only inside the owned
// marker block; skill rules live in the skill body the audit extracted them
// from. A row that fails this test is history about a rule already rewritten,
// not evidence demanding another proposal.
func liveViolationRule(row audit.ViolationRow, catalog []skill.Skill, projects []ProjectRoot) (bool, string) {
	needle := violationRuleNeedle(row.RuleText)
	if needle == "" {
		return false, ""
	}
	if strings.HasPrefix(row.Skill, "project:") {
		root := violationProjectRoot(row.Skill, projects)
		if root == "" {
			return false, ""
		}
		target := resolveRuleTarget(root, projects)
		if !target.Exists || target.Err != nil {
			return false, ""
		}
		return strings.Contains(audit.NormalizeRuleText(MarkerBlockRules(target.Content)), needle), root
	}
	for _, entry := range catalog {
		if entry.Name != row.Skill {
			continue
		}
		body := entry.Target()
		if _, parsed, err := skill.Parse(body); err == nil {
			body = parsed
		}
		return strings.Contains(audit.NormalizeRuleText(body), needle), ""
	}
	return false, ""
}

func violationRuleNeedle(text string) string {
	needle := audit.NormalizeRuleText(text)
	// Violation rows written before the full-text lookup existed carry a
	// hundred-rune summary ending in an ellipsis. The summary is still a prefix
	// of the live rule, so it can prove presence; it just cannot be the rewrite
	// text itself.
	needle = strings.TrimSuffix(needle, "…")
	needle = strings.TrimSuffix(needle, "...")
	return strings.TrimSpace(needle)
}

// violationProjectRoot maps the audit ledger's project identity back to a
// filesystem root without trusting model text: configured project scopes come
// from the local registry, while E4a's unconfigured form already is the local
// absolute path. Anything else is not a destination.
func violationProjectRoot(identity string, projects []ProjectRoot) string {
	for _, project := range projects {
		if project.Scope == identity {
			root := config.ExpandPath(project.Root)
			if absolute, err := filepath.Abs(root); err == nil {
				root = absolute
			}
			if resolved, err := filepath.EvalSymlinks(root); err == nil {
				root = resolved
			}
			return filepath.Clean(root)
		}
	}
	rest := strings.TrimPrefix(identity, "project:")
	root := config.ExpandPath(rest)
	if !filepath.IsAbs(root) {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return filepath.Clean(root)
}

// hasViolationFeedback reports whether a cluster is audit-derived rather than
// an ordinary Stage 1 friction cluster. Project-rule feedback must be allowed
// to reach Stage 2 even when no catalog skill was recalled, because its output
// is a new_rule supersede proposal, not a skill patch.
func hasViolationFeedback(clusters []Cluster) bool {
	for _, cluster := range clusters {
		if len(cluster.ViolatedRules) > 0 {
			return true
		}
	}
	return false
}

// forceViolationSkillSelection puts a violated catalog skill into its cluster's
// recall set even when BM25 finds no lexical overlap. BM25 is a recall heuristic;
// a violated rule is direct evidence about which skill must be examined, so the
// heuristic must not be allowed to filter it out.
func forceViolationSkillSelection(selection map[string][]string, clusters []Cluster, catalog []skill.Skill, topK int) {
	if topK <= 0 {
		topK = Defaults().TopK
	}
	known := map[string]bool{}
	for _, entry := range catalog {
		known[entry.Name] = true
	}
	for _, cluster := range clusters {
		if cluster.ClusterID == "" {
			continue
		}
		for _, violated := range cluster.ViolatedRules {
			name := violated.Skill
			if strings.HasPrefix(name, "project:") || !known[name] {
				continue
			}
			hits := selection[cluster.ClusterID]
			already := false
			for _, hit := range hits {
				if hit == name {
					already = true
					break
				}
			}
			if already {
				continue
			}
			hits = append([]string{name}, hits...)
			if len(hits) > topK {
				hits = hits[:topK]
			}
			selection[cluster.ClusterID] = hits
		}
	}
}
