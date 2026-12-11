package collide

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// Gatekeeper is Stage 2.5: nothing reaches the report unless it is structurally
// valid, cites text that exists, and produces a patch that applies cleanly.
type Gatekeeper struct {
	MinConfidence  float64
	MaxSuggestions int
	MaxSkillTokens int
	Catalog        map[string]skill.Skill
	Clusters       []Cluster
	ThreadIDs      map[string]bool
	// ThreadMessages is the conversation behind each thread id. A thread id in a
	// citation proves the model saw a thread id; only its text proves the quote came
	// from there. Nil means the caller had no threads to check against — a Stage 1
	// checkpoint replay, a unit test — and the check is skipped rather than failed.
	ThreadMessages map[string][]string
	// Constraints are the human rulings this patch may not erase (设计规格 FR-2
	// step 4). Nil means no ruling was read, which is not the same as "there are
	// none" — but the gate has nothing to enforce either way.
	Constraints []Constraint
	// Projects is the set of configured project scopes ("project:<id>"). A
	// target_scope naming any other project is refused rather than written: the
	// compiler has no destination for it, and silently falling back would apply a
	// patch somewhere the model never named. Nil means "unchecked" (unit tests).
	Projects map[string]bool
	// ProjectRoots maps configured project scopes to their filesystem roots for
	// new_rule target resolution. It is deliberately data, not config access: the
	// gatekeeper stays a pure verifier except for reading the one rules file the
	// resolution names.
	ProjectRoots []ProjectRoot
	// RulesExcerpts carries the exact redacted rules-file excerpt Stage 2 saw,
	// keyed by cluster id. Nil means the caller did not wire prompt context (a
	// unit test or replay), in which case verification falls back to the same
	// truncation of the local file. Keeping the exact excerpt matters because a
	// supersedes quote is evidence about what the model saw, while replacement
	// still has to relocate the unmasked line locally before any write.
	RulesExcerpts map[string]string
	// Unobserved is the audit-ledger noise set keyed by lowercase skill name. The
	// gatekeeper uses it only structurally — "does this prune actually remove a
	// rule the ledger repeatedly failed to observe?" — and never semantically,
	// because deciding whether a protective rule is safe to delete is the human
	// reviewer's job, not a string function's.
	Unobserved map[string][]audit.NoiseRule
	// GlobalRulesPath is the user-level rules file for scope=global proposals
	// (设计规格 §11). Empty means the run never wired one, and a global proposal
	// is then refused: the alternative — writing it somewhere unverified — is
	// the one outcome a promotion mechanism must never produce.
	GlobalRulesPath string
	// GlobalRulesExcerpt is the exact masked excerpt of the global file's marker
	// block Stage 2 was shown, the same contract RulesExcerpts carries for
	// project files. Empty means the model saw no global rules, so a global
	// supersede claim cannot be verified.
	GlobalRulesExcerpt string
}

// clusterIndex answers "which Stage 1 cluster did this citation mean" without a
// linear scan per evidence ref.
type clusterIndex struct {
	byID     map[string]Cluster
	byThread map[string]Cluster
}

func buildClusterIndex(clusters []Cluster) *clusterIndex {
	index := &clusterIndex{
		byID:     make(map[string]Cluster, len(clusters)),
		byThread: make(map[string]Cluster, len(clusters)),
	}
	for _, cluster := range clusters {
		if cluster.ClusterID != "" {
			// First wins: a duplicate id is a Stage 1 defect, and the first cluster
			// is the one whose summary seeded the corpus.
			if _, seen := index.byID[cluster.ClusterID]; !seen {
				index.byID[cluster.ClusterID] = cluster
			}
		}
		for _, evidence := range cluster.Evidences {
			if evidence.ThreadID == "" {
				continue
			}
			if _, seen := index.byThread[evidence.ThreadID]; !seen {
				index.byThread[evidence.ThreadID] = cluster
			}
		}
	}
	return index
}

// clusterLookup answers "which Stage 1 cluster did this citation mean" from one
// index: clusterID first, then the cluster that quoted the same thread. It is a
// free function on the index so Verify can build the index once and every candidate
// reuse it, while ClusterFor stays available to callers outside a run.
func clusterLookup(index *clusterIndex, ref EvidenceRef) (Cluster, bool) {
	if ref.ClusterID != "" {
		cluster, ok := index.byID[ref.ClusterID]
		return cluster, ok
	}
	if ref.ThreadID != "" {
		cluster, ok := index.byThread[ref.ThreadID]
		return cluster, ok
	}
	return Cluster{}, false
}

// ClusterFor resolves one Stage 2 citation back to the Stage 1 cluster that
// produced it. ClusterID is the direct answer; Stage 1 does not always echo the id
// into the candidate, so an empty id falls back to the first cluster that quoted the
// same thread. A ref that names an unknown id, or a thread no cluster used, has no
// cluster, and gets ok=false rather than a zero Cluster that reads like real data.
func (g *Gatekeeper) ClusterFor(ref EvidenceRef) (Cluster, bool) {
	return clusterLookup(buildClusterIndex(g.Clusters), ref)
}

// severityRank orders the three values Stage 1 may emit. An unknown value is absent
// from the map on purpose: a model that invents "critical" must not outrank a
// cluster that honestly said "high", so unknown severities never upgrade the result.
var severityRank = map[string]int{
	"low":    1,
	"medium": 2,
	"high":   3,
}

// facts derives the three Stage 1 facts Accepted carries: the strongest severity the
// candidate cites, the project the proposal belongs to, and the fingerprint of the
// upstream body the patch was written against. It is the single-candidate form;
// Verify calls the indexed variant so one run builds the cluster index only once.
func (g *Gatekeeper) facts(candidate Candidate) (severity, project, upstreamHash, category string) {
	return g.factsFrom(buildClusterIndex(g.Clusters), candidate)
}

// factsFrom is facts over an index the caller already built.
func (g *Gatekeeper) factsFrom(index *clusterIndex, candidate Candidate) (severity, project, upstreamHash, category string) {
	strongest := 0
	for _, ref := range candidate.EvidenceRefs {
		cluster, ok := clusterLookup(index, ref)
		if !ok {
			continue
		}
		// Severity is the strongest cited cluster, not the first: citing a high
		// cluster and a low one is still a high problem, and the reviewer must see
		// the report at its most urgent setting rather than whichever ref the model
		// happened to list first.
		if value := strings.ToLower(strings.TrimSpace(cluster.Severity)); severityRank[value] > strongest {
			strongest = severityRank[value]
			severity = value
		}
		// One project per proposal: the first non-empty hint wins and a second
		// project is never appended. A patch that spans two projects should really be
		// reviewed once per project at that project's stricter severity, but a single
		// field cannot express the pair, and "work,personal" would be a routing key
		// no reviewer or ledger lookup could match. Empty is the honest answer for a
		// cross-project candidate.
		if project == "" {
			project = trustedProjectHint(cluster)
		}
		// The friction category comes from the first cited cluster that names one.
		// It is recorded with the outcome so `collider outcome` can say which kind of
		// friction a guardrail failed to stop, not only that it failed.
		if category == "" {
			category = strings.TrimSpace(cluster.FrictionCategory)
		}
	}

	// The hash is over the upstream-derived body (`collider sync` refreshed it), not the
	// whole file and not one section: when upstream rewrites the skill, an ignore
	// recorded against this fingerprint must re-open, because the rule it suppressed
	// may no longer be the rule upstream ships. Hashing a wider surface than "that
	// section" deliberately errs toward showing the rule again.
	if entry, ok := g.Catalog[candidate.SkillName]; ok && entry.Base != "" {
		sum := sha256.Sum256([]byte(entry.Base))
		upstreamHash = hex.EncodeToString(sum[:])
	}

	return severity, project, upstreamHash, category
}

// pruneMissing enforces what makes rule_bloat_prune a distinct type: it must
// shrink the body. A "prune" that only appends is a missing_guardrail wearing a
// different label, and accepting it would let the rule set grow forever — the
// exact failure the type exists to prevent.
func pruneMissing(candidate Candidate) string {
	if candidate.CollisionType != "rule_bloat_prune" {
		return ""
	}
	for _, op := range candidate.PatchOps {
		switch op.Op {
		case "delete_block":
			return ""
		case "replace_block":
			if len(op.Replace) < len(op.Search) {
				return ""
			}
		}
	}
	return "bloat_without_prune_op"
}

// destructivePatch reports whether the ops remove existing rule text: a
// delete_block, or a replace_block whose replacement is shorter than what it
// removes. Removal is the one operation evidence cannot take back — an appended
// rule is inert when it is wrong, a deleted rule is gone — so it carries the
// strictest evidence requirements.
func destructivePatch(ops []patch.Op) bool {
	for _, op := range ops {
		switch op.Op {
		case "delete_block":
			return true
		case "replace_block":
			if len(op.Replace) < len(op.Search) {
				return true
			}
		}
	}
	return false
}

// IsDestructivePatch is the exported view of destructivePatch. The golden eval
// counts destructive proposals before the gate runs, and an observability
// counter that re-implemented the rule could drift from the verdict the gate
// actually hands down — so the eval reads the same predicate the gatekeeper does.
func IsDestructivePatch(ops []patch.Op) bool {
	return destructivePatch(ops)
}

// containsUnobservedRule is the structural half of the audit exception: the
// removed bytes must contain the rule text the ledger remembers. The comparison
// is the ledger's own whitespace normalization, because audits extract bullet
// text while patches anchor on markdown around that bullet.
func containsUnobservedRule(text string, rules []audit.NoiseRule) bool {
	haystack := audit.NormalizeRuleText(text)
	for _, rule := range rules {
		needle := audit.NormalizeRuleText(rule.RuleText)
		if needle != "" && strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

// replaceRemovesUnobservedRule asks the question per rule, not per block: when a
// search block carries two audited rules and the replacement preserves one while
// dropping the other, the dropped one still counts. Checking merely "does the
// replacement contain any noise rule" would let the survivor hide the deletion.
func replaceRemovesUnobservedRule(search, replace string, rules []audit.NoiseRule) bool {
	before := audit.NormalizeRuleText(search)
	after := audit.NormalizeRuleText(replace)
	for _, rule := range rules {
		needle := audit.NormalizeRuleText(rule.RuleText)
		if needle != "" && strings.Contains(before, needle) && !strings.Contains(after, needle) {
			return true
		}
	}
	return false
}

// unobservedPruneHit reports whether a rule_bloat_prune actually removes one of
// the skill's long-unexercised rules. For replace_block the exact original rule
// must disappear from the replacement: a rewrite that preserves it verbatim has
// not deleted the evidence-bearing text, while a shorter paraphrase has at least
// removed the dead weight the audit measured. Whether that paraphrase preserves a
// protective rule's meaning is semantic review, deliberately outside this gate.
func unobservedPruneHit(candidate Candidate, noise map[string][]audit.NoiseRule) bool {
	if candidate.CollisionType != "rule_bloat_prune" {
		return false
	}
	rules := noise[strings.ToLower(candidate.SkillName)]
	if len(rules) == 0 {
		return false
	}
	for _, op := range candidate.PatchOps {
		switch op.Op {
		case "delete_block":
			if containsUnobservedRule(op.Search, rules) {
				return true
			}
		case "replace_block":
			if len(op.Replace) < len(op.Search) && replaceRemovesUnobservedRule(op.Search, op.Replace, rules) {
				return true
			}
		}
	}
	return false
}

// corroborationThreads counts the distinct threads behind a candidate's evidence:
// the threads its refs name, plus the threads inside every cluster it cites. The
// cluster half matters because Stage 1 clusters friction across the corpus — a
// candidate citing one thread of a three-thread cluster is still standing on
// three observations.
func corroborationThreads(index *clusterIndex, candidate Candidate) map[string]bool {
	threads := map[string]bool{}
	for _, ref := range candidate.EvidenceRefs {
		if ref.ThreadID != "" {
			threads[ref.ThreadID] = true
		}
		if cluster, ok := clusterLookup(index, ref); ok {
			for _, evidence := range cluster.Evidences {
				if evidence.ThreadID != "" {
					threads[evidence.ThreadID] = true
				}
			}
		}
	}
	return threads
}

// removalWithoutHarmEvidence implements the harm/non-compliance split where the
// category is airtight: text the agent never read cannot have caused friction, and
// a still-present rule being violated is evidence that it failed to steer behavior,
// not evidence that the rule itself is harmful. verification_skipped can still mean
// the rule was read and buried, so it is not in this set. The gate fires only when
// every categorized cluster says it: mixed evidence is a judgment call for the
// reviewer, not for a string comparison.
func removalWithoutHarmEvidence(index *clusterIndex, candidate Candidate) string {
	if !destructivePatch(candidate.PatchOps) {
		return ""
	}
	categories := map[string]bool{}
	for _, ref := range candidate.EvidenceRefs {
		cluster, ok := clusterLookup(index, ref)
		if !ok {
			continue
		}
		if category := strings.TrimSpace(cluster.FrictionCategory); category != "" {
			categories[category] = true
		}
	}
	if len(categories) == 1 {
		if categories["skill_not_triggered"] {
			return "removal_needs_harm_evidence:skill_not_triggered"
		}
		if categories["rule_violated"] {
			return "removal_needs_harm_evidence:rule_violated"
		}
	}
	return ""
}

// Verify splits candidates into accepted and rejected. Every rejection lists all
// reasons it found, so a reviewer can see the whole verdict, not just the first.
func (g *Gatekeeper) Verify(candidates []Candidate) ([]Accepted, []Rejected, int) {
	// Build the cluster index once for the whole call: every candidate's facts come
	// from the same cluster set, and no candidate pays for a rebuild.
	clusters := buildClusterIndex(g.Clusters)
	corpus := g.corpus()
	seen := map[string]bool{}
	seenNewRules := map[string]bool{}
	var accepted []Accepted
	var rejected []Rejected
	suppressed := 0

	for _, candidate := range candidates {
		var reasons []string

		if !ValidProposalTypes[candidate.CollisionType] {
			reasons = append(reasons, "invalid_collision_type:"+candidate.CollisionType)
		}
		if candidate.Confidence < g.MinConfidence {
			reasons = append(reasons, fmt.Sprintf("below_confidence_threshold:%.2f<%.2f", candidate.Confidence, g.MinConfidence))
		}
		unobservedHit := unobservedPruneHit(candidate, g.Unobserved)
		if len(candidate.EvidenceRefs) == 0 && !unobservedHit {
			reasons = append(reasons, "missing_evidence_refs")
		}
		// A citation passes only if the thread it names exists, that thread owns the
		// quote in the Stage 1 clusters, and the quote is long enough to be specific.
		// new_rule proposals go through exactly the same verification as patches:
		// the destination changes, the evidence discipline does not.
		reasons = append(reasons, g.evidenceProblems(corpus, candidate.EvidenceRefs, clusters)...)

		isNewRule := candidate.CollisionType == "new_rule"
		entry, ok := g.Catalog[candidate.SkillName]
		if isNewRule {
			reasons = append(reasons, g.newRuleProblems(candidate)...)
		} else if !ok {
			reasons = append(reasons, "unknown_skill:"+candidate.SkillName)
		}
		if !isNewRule && seen[candidate.SkillName] && candidate.SkillName != "" {
			reasons = append(reasons, "duplicate_skill:"+candidate.SkillName)
		}

		if !isNewRule && ok && len(reasons) == 0 {
			if entry.DisableModelInvocation {
				if candidate.CollisionType == "trigger_mismatch" {
					reasons = append(reasons, "manual_invocation_skill:trigger_mismatch")
				}
				if candidate.CollisionType == "rule_bloat_prune" && unobservedHit {
					reasons = append(reasons, "manual_invocation_skill:passive_unobserved_prune")
				}
			}
			if reason := g.scopeProblem(entry, candidate.TargetScope); reason != "" {
				reasons = append(reasons, reason)
			}
		}

		if !isNewRule && ok && len(reasons) == 0 {
			if reason := pruneMissing(candidate); reason != "" {
				reasons = append(reasons, reason)
			}
		}

		// A settled ruling is not up for negotiation: if an op erases text that
		// restates one, the proposal is discarded before it reaches the file. The
		// prompt already told the model; this is the half that cannot be talked
		// around.
		if !isNewRule && ok && len(reasons) == 0 && len(g.Constraints) > 0 {
			if ruling, hit := touchedConstraint(entry, candidate.PatchOps, g.Constraints); hit {
				reasons = append(reasons, "human_ruling_conflict:"+constraintLabel(ruling))
			}
		}

		var result patch.Result
		if !isNewRule && ok && len(reasons) == 0 {
			applied, err := patch.Apply(entry.Target(), candidate.PatchOps)
			if err != nil {
				reasons = append(reasons, "patch_apply_failed:"+err.Error())
			} else {
				result = applied
				// Stage 2 may edit frontmatter, and a patch that blanks the name or
				// renames the skill leaves a file no `collider install` can address. The
				// check runs on the merged text, not on the ops: two ops can each
				// look harmless and still produce a nameless skill together.
				if problem := frontmatterProblem(candidate.SkillName, result.Content); problem != "" {
					reasons = append(reasons, "frontmatter_invalid:"+problem)
				}
				// create_file means create: a reference doc the skill already
				// carries would be silently replaced, and the reviewer was told
				// the patch adds a file.
				for _, rel := range sortedKeys(result.Files) {
					if _, exists := entry.Assets[rel]; exists {
						reasons = append(reasons, "companion_file_exists:"+rel)
					}
				}
			}
		}

		// rule_bloat_prune claims the local body gets smaller. pruneMissing checks
		// the shape of each op; this checks the result, because a delete_block plus a
		// longer append passes the shape check and still grows the skill.
		if len(reasons) == 0 && candidate.CollisionType == "rule_bloat_prune" {
			before, after := runeLen(entry.Target()), runeLen(result.Content)
			if after >= before {
				reasons = append(reasons, fmt.Sprintf("bloat_without_net_reduction:%d->%d", before, after))
			}
		}

		// Destructive ops carry the strictest evidence requirements, borrowed from
		// backpass's observer floor: one session is an anecdote, and causal
		// attribution by the model is exactly where confabulation hurts. Two
		// distinct threads must stand behind a removal, unless the removed text is
		// itself a ledgered long-unobserved rule — several independent audits are
		// already the multi-sample observation the floor exists to demand. Evidence
		// that the skill was never loaded still cannot prove harm.
		if len(reasons) == 0 && destructivePatch(candidate.PatchOps) {
			if threads := corroborationThreads(clusters, candidate); len(threads) < 2 && !unobservedHit {
				reasons = append(reasons, fmt.Sprintf("destructive_without_corroboration:%d_distinct_thread(s)", len(threads)))
			}
			// Dead weight does not claim harm: absence is precisely the evidence. The
			// exemption is narrow, though — the prune must actually remove a ledgered
			// unobserved rule, or never-loaded evidence remains unable to justify
			// deletion.
			if reason := removalWithoutHarmEvidence(clusters, candidate); reason != "" && !unobservedHit {
				reasons = append(reasons, reason)
			}
		}

		var ruleResult resolvedRuleTarget
		var rulePatched string
		if isNewRule && len(reasons) == 0 {
			ruleResult, rulePatched, reasons = g.verifyNewRuleTarget(clusters, candidate, reasons, seenNewRules)
		}

		// The budget is zero-sum once it is spent: a skill already over its token
		// budget may shrink or stay, but a patch that grows it further is feeding
		// the bloat rule_bloat_prune exists to reverse. Under budget the overflow
		// stays a warning — the reviewer sees it and decides.
		if !isNewRule && len(reasons) == 0 && g.MaxSkillTokens > 0 && result.Content != "" {
			before := runeLen(entry.Target())/3 + 1
			after := runeLen(result.Content)/3 + 1
			if before > g.MaxSkillTokens && after > before {
				reasons = append(reasons, fmt.Sprintf("over_budget_growth:%d->%d(budget %d)", before, after, g.MaxSkillTokens))
			}
		}

		if len(reasons) > 0 {
			entry := Rejected{
				SkillName:     candidate.SkillName,
				CollisionType: candidate.CollisionType,
				Confidence:    candidate.Confidence,
				Reasons:       reasons,
			}
			if candidate.NewRule != nil {
				entry.Rule = candidate.NewRule.Rule
			}
			entry.Rationale = truncateRunes(candidate.Rationale, 400)
			rejected = append(rejected, entry)
			continue
		}

		if len(accepted) >= g.MaxSuggestions {
			suppressed++
			continue
		}
		if !isNewRule {
			seen[candidate.SkillName] = true
		}

		warnings := append([]string{}, result.Warnings...)
		tokensAfter := len([]rune(result.Content))/3 + 1
		if !isNewRule && g.MaxSkillTokens > 0 && tokensAfter > g.MaxSkillTokens {
			warnings = append(warnings, fmt.Sprintf("skill_budget_exceeded:%d>%d", tokensAfter, g.MaxSkillTokens))
		}
		severity, project, upstreamHash, category := g.factsFrom(clusters, candidate)
		item := Accepted{
			Severity:         severity,
			Project:          project,
			UpstreamHash:     upstreamHash,
			FrictionCategory: category,
			TargetScope:      targetScopeOf(entry, candidate.TargetScope),
			Candidate:        candidate,
			Upstream:         entry.Upstream,
			Path:             targetPath(entry),
			BaseHash:         result.BaseHash,
			Patched:          result.Content,
			Files:            result.Files,
			Diff:             result.Diff,
			TokensAfter:      tokensAfter,
			Warnings:         warnings,
		}
		if isNewRule {
			// A rules-file proposal has no upstream owner and no skill scope. Its
			// Path is the local rules file, and Patched is the exact post-append
			// content whenever the target was resolved; an unresolved target keeps
			// only the bullet so apply knows it must ask the reviewer for a path.
			item.Upstream = ""
			item.UpstreamHash = ""
			item.TargetScope = ruleResult.Scope
			item.Path = ruleResult.Path
			item.RuleTarget = ruleResult.State
			item.RuleTargetExists = ruleResult.Exists
			item.Patched = rulePatched
			item.Files = nil
			item.TokensAfter = 0
			if ruleResult.Exists {
				item.BaseHash = hashString(ruleResult.Content)
			} else {
				item.BaseHash = ""
			}
			name := "rules-file"
			if ruleResult.Path != "" {
				name = "rules:" + filepath.Base(ruleResult.Path)
			}
			item.Diff = patch.UnifiedDiff(name, ruleResult.Content, rulePatched)
			if ruleResult.State == RuleTargetUnresolved {
				item.Warnings = append(item.Warnings, "rule_target_unresolved: choose the rules file at apply time")
			}
			if ruleResult.State == RuleTargetGlobal {
				// 设计规格 §11 反滥用: a promotion is the reviewer's highest-stakes
				// decision in the pile, so it carries its warning in the item itself —
				// every surface that renders warnings (review screen, markdown report)
				// then shows it without each surface having to know about scopes.
				item.Warnings = append(item.Warnings, "⚠ 此规则将影响所有项目 (scope=global)")
			}
		}
		accepted = append(accepted, item)
	}
	sort.SliceStable(accepted, func(i, j int) bool { return accepted[i].Confidence > accepted[j].Confidence })
	for index := range accepted {
		accepted[index].ID = fmt.Sprintf("col_%03d", index+1)
	}
	return accepted, rejected, suppressed
}

// evidenceProblems is the citation gate shared by patches and new_rule
// proposals. It returns every reason rather than stopping at the first only at
// candidate granularity; within the refs themselves one bad citation is enough,
// because the remaining refs cannot make a fabricated one true.
func (g *Gatekeeper) evidenceProblems(corpus []string, refs []EvidenceRef, clusters *clusterIndex) []string {
	for _, ref := range refs {
		quote := ref.VerbatimQuote
		if citationWeight(quote) < minCitationRunes {
			return []string{"citation_too_short:" + quote}
		}
		// A nil index means the caller did not wire thread ids (unit tests); an
		// index that exists must contain the thread the model cites.
		if ref.ThreadID != "" && g.ThreadIDs != nil && !g.ThreadIDs[ref.ThreadID] {
			return []string{"unknown_thread:" + ref.ThreadID}
		}
		if !cites(corpus, quote) {
			return []string{"unverified_citation:" + shorten(quote, 60)}
		}
		// Being in the cluster corpus is still not attribution: the corpus is
		// model prose plus every cluster's quotes, so a candidate could quote
		// cluster A's text while naming thread B. The thread it names must
		// actually contain the words, or the reviewer cannot follow the citation.
		if ref.ThreadID != "" && g.ThreadMessages != nil && !auditVerifiedCitation(clusters, ref) {
			if !quoteInThread(g.ThreadMessages[ref.ThreadID], quote) {
				return []string{"citation_not_in_thread:" + ref.ThreadID}
			}
		}
	}
	return nil
}

// auditVerifiedCitation reports whether this citation is grounded in an
// audit-feedback evidence row. Audit quotes were already verified against the
// redacted thread when the violation was judged; requiring the collision run to
// re-read that thread would make the feedback loop depend on watermark luck.
// The quote still has to match the cluster corpus above — this exemption only
// answers provenance, never textual existence.
func auditVerifiedCitation(index *clusterIndex, ref EvidenceRef) bool {
	if index == nil || ref.ThreadID == "" {
		return false
	}
	cluster, ok := clusterLookup(index, ref)
	if !ok {
		return false
	}
	for _, evidence := range cluster.Evidences {
		if evidence.ThreadID == ref.ThreadID && evidence.SourceAdapter == "audit" && Contains(evidence.VerbatimQuote, ref.VerbatimQuote) {
			return true
		}
	}
	return false
}

// newRuleProblems validates everything that can be checked before touching the
// filesystem: the proposal must be shaped like a rule, must not smuggle patch
// ops into the skill path, and must carry evidence. Verbatim evidence itself has
// already been checked by evidenceProblems.
func (g *Gatekeeper) newRuleProblems(candidate Candidate) []string {
	var reasons []string
	if candidate.SkillName != ProjectRulesSkillName {
		reasons = append(reasons, "new_rule_skill_name:"+candidate.SkillName)
	}
	if candidate.NewRule == nil {
		return []string{"missing_new_rule"}
	}
	if len(candidate.PatchOps) > 0 {
		reasons = append(reasons, "new_rule_with_patch_ops")
	}
	if candidate.MemActions.SkillID != "" || candidate.MemActions.ProposeImprovement != "" || candidate.MemActions.SuggestCheck != nil {
		reasons = append(reasons, "new_rule_with_mem_actions")
	}
	if problem := ValidateRuleText(candidate.NewRule.Rule); problem != "" {
		reasons = append(reasons, "invalid_rule:"+problem)
	}
	// Scope is a closed vocabulary: anything else is a typo the report would
	// silently treat as a project rule, and a mistyped "global" is precisely the
	// promotion that must not slip through unexamined.
	switch scope := strings.TrimSpace(candidate.NewRule.Scope); scope {
	case "", RuleScopeProject:
	case RuleScopeGlobal:
		if strings.TrimSpace(g.GlobalRulesPath) == "" {
			reasons = append(reasons, "global_scope_without_global_rules_file")
		}
		if problem := GlobalPurityProblem(candidate.NewRule.Rule, g.ProjectRoots); problem != "" {
			reasons = append(reasons, problem)
		}
	default:
		reasons = append(reasons, "invalid_rule_scope:"+scope)
	}
	if supersedes := strings.TrimSpace(candidate.NewRule.Supersedes); supersedes != "" {
		if strings.Contains(supersedes, "\n") || strings.Contains(supersedes, "\r") {
			reasons = append(reasons, "invalid_supersedes:not_a_single_line_prefix")
		} else if runeLen(supersedes) > maxNewRuleRunes {
			reasons = append(reasons, "invalid_supersedes:too_long_for_a_prefix")
		}
	}
	if ruling, hit := newRuleRulingConflict(candidate.NewRule.Rule, g.Constraints); hit {
		reasons = append(reasons, "human_ruling_conflict:"+constraintLabel(ruling))
	}
	// A new rule is an addition, so the destructive corroboration floor does not
	// apply. It still may not be a duplicate of what the destination already says;
	// that check needs the target and happens in verifyNewRuleTarget.
	return reasons
}

// verifyNewRuleTarget resolves the local rules file, refuses unreadable or
// duplicate destinations, and renders the exact post-append bytes. The write is
// still only staged later by `collider apply`; verification is where the reviewer is
// shown what those bytes would be.
func (g *Gatekeeper) verifyNewRuleTarget(index *clusterIndex, candidate Candidate, reasons []string, seenRules map[string]bool) (resolvedRuleTarget, string, []string) {
	// A global promotion resolves against the user-level file, never the project
	// the friction happened in: the whole point of the scope is that the lesson
	// leaves the project layer. The visible excerpt is the global one the model
	// was shown, which is what a global supersede claim is verified against.
	if strings.TrimSpace(candidate.NewRule.Scope) == RuleScopeGlobal {
		return g.verifyGlobalRuleTarget(candidate, reasons, seenRules)
	}
	projectHint := ""
	visibleExcerpt := ""
	haveExactExcerpt := false
	for _, ref := range candidate.EvidenceRefs {
		if cluster, ok := clusterLookup(index, ref); ok && strings.TrimSpace(trustedProjectHint(cluster)) != "" {
			projectHint = trustedProjectHint(cluster)
			if g.RulesExcerpts != nil {
				visibleExcerpt = g.RulesExcerpts[cluster.ClusterID]
				haveExactExcerpt = true
			}
			break
		}
	}
	target := resolveRuleTarget(projectHint, g.ProjectRoots)
	if target.Err != nil {
		return target, "", append(reasons, "rules_target_unreadable:"+target.Err.Error())
	}
	// The target file cannot catch a duplicate emitted twice in this same reply:
	// neither proposal is on disk yet. Keying by target keeps the same wording
	// legal in two different projects while preventing a double append in one.
	keyTarget := target.Path
	if keyTarget == "" {
		keyTarget = target.State + ":" + projectHint
	}
	key := keyTarget + "\x00" + ruleBody(candidate.NewRule.Rule)
	if seenRules[key] {
		return target, "", append(reasons, "duplicate_rule_in_batch")
	}
	seenRules[key] = true
	if target.State == RuleTargetUnresolved {
		// Unresolved is not a rejection for a fresh addition: the design intentionally
		// leaves the final file choice to the reviewer. A supersede is different —
		// there was no excerpt for the model to quote, so the claimed lineage cannot
		// be verified and must not reach apply as a trusted replacement.
		if strings.TrimSpace(candidate.NewRule.Supersedes) != "" {
			return target, "", append(reasons, "supersedes_without_visible_excerpt: an unresolved target has no existing rules the model could quote")
		}
		return target, strings.TrimSpace(candidate.NewRule.Rule) + "\n", reasons
	}
	if target.Exists && DuplicateRule(target.Content, candidate.NewRule.Rule) {
		return target, "", append(reasons, "duplicate_rule_in_target: pure repeats are refused; supersedes is only for a stronger replacement")
	}
	if supersedes := strings.TrimSpace(candidate.NewRule.Supersedes); supersedes != "" {
		if !target.Exists {
			return target, "", append(reasons, "supersedes_without_existing_rules_file: replacement needs an existing marker-block rule")
		}
		excerpt := rulesFilePromptExcerpt(target.Content, rulesContextPromptRunes)
		if haveExactExcerpt {
			excerpt = visibleExcerpt
		}
		line, count := supersededRuleInExcerpt(excerpt, supersedes)
		switch {
		case count == 0:
			return target, "", append(reasons, "superseded_rule_not_in_excerpt: quoted prefix does not match a real marker-block rule")
		case count > 1:
			return target, "", append(reasons, "superseded_rule_ambiguous: quoted prefix matches more than one marker-block rule")
		}
		replaceKey := keyTarget + "\x00supersedes\x00" + line
		if seenRules[replaceKey] {
			return target, "", append(reasons, "duplicate_supersede_in_batch")
		}
		seenRules[replaceKey] = true
		patched, ok := ReplaceRule(target.Content, supersedes, candidate.NewRule.Rule)
		if !ok {
			return target, "", append(reasons, "superseded_rule_not_in_target: excerpt match did not resolve to exactly one local marker-block rule")
		}
		return target, patched, reasons
	}
	patched := AppendRule(target.Content, candidate.NewRule.Rule)
	return target, patched, reasons
}

// verifyGlobalRuleTarget is verifyNewRuleTarget's global half (设计规格 §11).
// The verification discipline is identical — batch dedupe, no pure repeats, a
// supersede must quote a rule the model could actually see — but everything is
// answered against the user-level file, because that is where the proposal
// lands. The purity of the rule text itself is checked earlier, in
// newRuleProblems, so this function only deals with the destination.
func (g *Gatekeeper) verifyGlobalRuleTarget(candidate Candidate, reasons []string, seenRules map[string]bool) (resolvedRuleTarget, string, []string) {
	target := globalRuleTarget(g.GlobalRulesPath)
	if target.Err != nil {
		return target, "", append(reasons, "rules_target_unreadable:"+target.Err.Error())
	}
	key := target.Path + "\x00" + ruleBody(candidate.NewRule.Rule)
	if seenRules[key] {
		return target, "", append(reasons, "duplicate_rule_in_batch")
	}
	seenRules[key] = true
	if target.Exists && DuplicateRule(target.Content, candidate.NewRule.Rule) {
		return target, "", append(reasons, "duplicate_rule_in_target: the global file already covers this lesson; pure repeats are refused, supersedes is only for a stronger replacement")
	}
	if supersedes := strings.TrimSpace(candidate.NewRule.Supersedes); supersedes != "" {
		if !target.Exists {
			return target, "", append(reasons, "supersedes_without_existing_rules_file: replacement needs an existing marker-block rule")
		}
		// The model can only quote what it was shown. When the exact excerpt is
		// wired it is the verification surface; otherwise the same truncation of
		// the local marker block is the fallback, as with project targets.
		excerpt := truncateRunes(MarkerBlockExcerpt(target.Content), rulesContextPromptRunes)
		if g.GlobalRulesExcerpt != "" {
			excerpt = g.GlobalRulesExcerpt
		}
		line, count := supersededRuleInExcerpt(excerpt, supersedes)
		switch {
		case count == 0:
			return target, "", append(reasons, "superseded_rule_not_in_excerpt: quoted prefix does not match a real marker-block rule in the global file")
		case count > 1:
			return target, "", append(reasons, "superseded_rule_ambiguous: quoted prefix matches more than one marker-block rule in the global file")
		}
		replaceKey := target.Path + "\x00supersedes\x00" + line
		if seenRules[replaceKey] {
			return target, "", append(reasons, "duplicate_supersede_in_batch")
		}
		seenRules[replaceKey] = true
		patched, ok := ReplaceRule(target.Content, supersedes, candidate.NewRule.Rule)
		if !ok {
			return target, "", append(reasons, "superseded_rule_not_in_target: excerpt match did not resolve to exactly one local marker-block rule")
		}
		return target, patched, reasons
	}
	patched := AppendRule(target.Content, candidate.NewRule.Rule)
	return target, patched, reasons
}

// hashString is the gatekeeper-local form of the report hash. cli has its own
// hashText because the two packages must not depend on each other.
func hashString(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// sortedKeys lists a companion map's paths in a stable order, so a rejection
// reads the same on every run.
func sortedKeys(files map[string]string) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// scopeProblem refuses a target_scope the skill may not move into. A scope equal
// to the skill's own is always fine; nothing else is, because promoting a
// project-only lesson into the global layer is the one move 设计规格 forbids
// without an explicit human confirmation.
func (g *Gatekeeper) scopeProblem(entry skill.Skill, targetScope string) string {
	// An absent claim is not a claim: older reports and prompts that never mention
	// target_scope must keep landing in the skill's own scope instead of reading as
	// an attempt to promote it to global.
	if strings.TrimSpace(targetScope) == "" {
		return ""
	}
	scope := config.NormalizeScope(targetScope)
	if scope == config.NormalizeScope(entry.Scope) {
		return ""
	}
	if _, isProject := config.ProjectID(scope); isProject && g.Projects != nil && !g.Projects[scope] {
		return "unknown_target_scope:" + scope
	}
	return "target_scope_not_covered:" + scope + " (skill scope " + config.NormalizeScope(entry.Scope) + ")"
}

// targetScopeOf is the scope a verified patch lands in: the model's hint when it
// passed, otherwise the skill's own scope.
func targetScopeOf(entry skill.Skill, targetScope string) string {
	scope := config.NormalizeScope(targetScope)
	if scope == config.NormalizeScope(entry.Scope) {
		return scope
	}
	return config.NormalizeScope(entry.Scope)
}

// minCitationRunes keeps a citation meaningful: a two-rune fragment appears in
// almost any transcript and verifies nothing.
const minCitationRunes = 8

// targetPath is where `collider apply` will write: the canonical file, created when the
// skill has no local copy yet.
func targetPath(entry skill.Skill) string {
	if entry.LocalPath != "" {
		return entry.LocalPath
	}
	return entry.BasePath
}

// corpus is every quotable string from the clusters, whitespace-normalised, so a
// citation passes only if the model reproduced text it was actually given.
func (g *Gatekeeper) corpus() []string {
	var corpus []string
	add := func(text string) {
		if trimmed := normalize(text); trimmed != "" {
			corpus = append(corpus, trimmed)
		}
	}
	for _, cluster := range g.Clusters {
		add(cluster.Summary)
		for _, evidence := range cluster.Evidences {
			add(evidence.VerbatimQuote)
		}
	}
	return corpus
}

// cites accepts a partial quote: models trim whitespace and trailing punctuation,
// and demanding byte equality rejects honest citations.
func cites(corpus []string, ref string) bool {
	needle := normalize(ref)
	for _, haystack := range corpus {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

func runeLen(text string) int { return len([]rune(text)) }

// citationWeight counts a CJK rune as two: 先看日志再动手 is seven runes but as
// specific as a fifteen-character English phrase, and a flat rune count was
// rejecting honest evidence from Chinese transcripts.
func citationWeight(text string) int {
	weight := 0
	for _, r := range text {
		if r >= 0x4e00 && r <= 0x9fff {
			weight += 2
			continue
		}
		weight++
	}
	return weight
}

func normalize(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// quoteInThread asks whether the thread ever said the quote, folding both sides
// the way a reader does: NFKC turns full-width punctuation and letters into their
// ASCII forms, and whitespace runs collapse. Byte equality would reject honest
// citations that only differ in a full-width comma.
func quoteInThread(messages []string, quote string) bool {
	needle := foldForCitation(quote)
	if needle == "" {
		return false
	}
	for _, message := range messages {
		if strings.Contains(foldForCitation(message), needle) {
			return true
		}
	}
	return false
}

func foldForCitation(text string) string {
	return strings.Join(strings.Fields(norm.NFKC.String(text)), " ")
}

// frontmatterProblem checks what a merge left behind. A body without frontmatter is
// not judged: older skills and fixtures have none, and the gate cannot invent an
// identity for them. Once frontmatter exists, a patch may not blank the name,
// rename the skill away from its catalog entry, or drop the description — all
// three produce a file whose owner cannot be routed or listed.
func frontmatterProblem(candidateSkill, content string) string {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, "---") {
		return ""
	}
	meta, _, err := skill.Parse(trimmed)
	if err != nil {
		return err.Error()
	}
	name := strings.TrimSpace(meta.Name)
	switch {
	case name == "":
		return "name is empty"
	case name != candidateSkill:
		return fmt.Sprintf("name %q is not the candidate %q", name, candidateSkill)
	case strings.TrimSpace(meta.Description) == "":
		return "description is empty"
	}
	return ""
}

// Contains reports whether needle appears inside haystack after normalisation.
// Partial quotes are allowed: models trim whitespace and surrounding punctuation.
func Contains(haystack, needle string) bool {
	normalizedNeedle := normalize(needle)
	if normalizedNeedle == "" {
		return false
	}
	return strings.Contains(normalize(haystack), normalizedNeedle)
}

func shorten(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return text[:max] + "…"
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// WriteReport stores the JSON report and its Markdown sibling, and returns the
// JSON path. 设计规格:239 promises both: the JSON is the machine contract that
// `collider apply`/`collider patrol` load, and the `.md` is what a human opens. Deriving the
// Markdown from the same bytes that were written means the two cannot disagree.
//
// A failure to write the sibling is not fatal: the JSON is the contract, and a
// read-only or full disk must not turn a finished collision run into an error.
// It is reported in the returned path list instead, so the caller can say so.
func WriteReport(home, name string, report Report) (string, error) {
	path, _, err := WriteReportWithMarkdown(home, name, report)
	return path, err
}

// WriteReportWithMarkdown is WriteReport plus the Markdown path. `collider collide`
// prints both so a reviewer knows what to open.
func WriteReportWithMarkdown(home, name string, report Report) (path, markdownPath string, err error) {
	dir := filepath.Join(home, "reports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	if name == "" {
		name = "collide-" + time.Now().UTC().Format("20060102T150405Z") + ".json"
	}
	path = filepath.Join(dir, name)
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", "", err
	}
	raw = append(raw, '\n')
	if err := paths.WriteFile(path, raw, 0o600); err != nil {
		return "", "", err
	}
	markdownPath = strings.TrimSuffix(path, ".json") + ".md"
	if err := paths.WriteFile(markdownPath, []byte(report.Markdown()), 0o600); err != nil {
		return path, "", nil
	}
	return path, markdownPath, nil
}

// LoadReport reads a report written by WriteReport. `collider patrol` reads the newest
// one to decide whether a run is worth a notification, and a reviewer reads it
// again after the fact, so the loader must accept exactly what the writer emits.
func LoadReport(path string) (Report, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	var report Report
	if err := json.Unmarshal(raw, &report); err != nil {
		return Report{}, fmt.Errorf("%s: %w", path, err)
	}
	return report, nil
}

// HighValue is the notification rule: a verified collision, or a guardrail whose
// friction came back. Everything else (an empty run, a rejected candidate, a
// collision the reviewer already ignored) is not worth interrupting a human.
func (r Report) HighValue() bool {
	return len(r.Accepted) > 0 || len(r.Recurrences) > 0
}

// Summary is the one line a notification body carries.
func (r Report) Summary() string {
	if len(r.Accepted) == 0 && len(r.Recurrences) == 0 {
		return "no verified collision"
	}
	parts := make([]string, 0, len(r.Accepted)+len(r.Recurrences))
	for _, item := range r.Accepted {
		if item.CollisionType == "new_rule" {
			label := item.Project
			if label == "" {
				label = item.Path
			}
			parts = append(parts, "new-rule:"+label)
			continue
		}
		parts = append(parts, item.SkillName+"/"+item.CollisionType)
	}
	for _, rec := range r.Recurrences {
		parts = append(parts, "recurrence:"+rec.Skill)
	}
	return strings.Join(parts, ", ")
}
