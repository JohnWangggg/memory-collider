package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/rulever"
	"github.com/johnwangggg/memory-collider/internal/trial"
)

// absPathRe finds explicit project paths in candidate text. CJK project names
// are common in this user's corpus, so the pattern accepts any non-separator
// runes up to whitespace or punctuation.
var absPathRe = regexp.MustCompile(`/(?:Users|home)/[^\s，。：:；;"'` + "`" + `]+`)

// projectRegistry maps project directory basenames to their absolute roots.
// Sources: known_projects.json plus one level of ~/project. Longest basename
// wins when several match, because a long distinctive name must beat a shorter accidental
// substring.
func projectRegistry(home string) map[string]string {
	out := map[string]string{}
	type kp struct {
		Projects []struct {
			Project string `json:"project"`
		} `json:"projects"`
	}
	if data, err := os.ReadFile(filepath.Join(home, "state", "known_projects.json")); err == nil {
		var k kp
		if err := json.Unmarshal(data, &k); err == nil {
			for _, p := range k.Projects {
				if strings.HasPrefix(p.Project, "/") {
					out[filepath.Base(p.Project)] = p.Project
				}
			}
		}
	}
	if homeDir, err := os.UserHomeDir(); err == nil {
		for _, parent := range []string{filepath.Join(homeDir, "project"), filepath.Join(homeDir, "研究")} {
			entries, err := os.ReadDir(parent)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
					out[e.Name()] = filepath.Join(parent, e.Name())
				}
			}
		}
	}
	return out
}

// scratchDirs never receive rules, even when they are registered projects for
// privacy purposes: scratch space is where agents work, never where rules
// belong. The evidence was a fingerprint-packaging rule whose mention of a
// ".json.tmp" file nearly adopted it into ~/tmp.
var scratchDirs = map[string]bool{
	"tmp": true, "temp": true, "scratch": true,
	"Downloads": true, "Desktop": true, ".Trash": true,
}

func scratch(root string) bool {
	return scratchDirs[filepath.Base(root)]
}

// inferProject resolves a candidate text to a project root: an explicit
// absolute path first (longest existing prefix), then the longest registry
// basename mentioned in the text. Empty means the rule claims no project.
func inferProject(text string, registry map[string]string) string {
	if match := absPathRe.FindString(text); match != "" {
		// A path mention is only attribution when it lands inside a registered
		// project. Scratch space (~/tmp, /tmp) is where agents work, never where
		// rules belong — the dry-run evidence: one rule tried to adopt into ~/tmp.
		candidate := strings.TrimRight(match, "/")
		for candidate != "/" && candidate != "." {
			for _, root := range registry {
				if candidate == root || strings.HasPrefix(candidate, root+string(filepath.Separator)) {
					if scratch(root) {
						return ""
					}
					return root
				}
			}
			candidate = filepath.Dir(candidate)
		}
	}
	best, bestLen := "", 0
	for base, root := range registry {
		if len([]rune(base)) < 3 {
			continue
		}
		if strings.Contains(text, base) && len([]rune(base)) > bestLen && !scratch(root) {
			best, bestLen = root, len([]rune(base))
		}
	}
	return best
}

func newTrialAdoptCmd() *cobra.Command {
	var dryRun, globalAdopt bool
	cmd := &cobra.Command{
		Use:   "adopt",
		Short: "Adopt additive proposals into their inferred project's rules block",
		Long: "For every proposed additive rule not yet adopted, infers the owning project " +
			"(explicit path in the text, or the longest matching project directory name) and writes " +
			"the rule into the trial section nested in that project's AGENTS.md memory-collider-rules block — " +
			"the exact span the project audit reads, so probation measurement needs nothing new. " +
			"Rules with no project attribution are listed, not guessed.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, home, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			rows, err := trial.ReadLedger(home)
			if err != nil {
				return err
			}
			state := trial.State(rows)
			// Stable order keeps the run reviewable.
			hashes := make([]string, 0, len(state))
			for hash, row := range state {
				if row.Action == trial.Proposed && row.Risk == trial.RiskAdditive {
					hashes = append(hashes, hash)
				}
			}
			sort.Strings(hashes)
			if len(hashes) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no additive proposals awaiting adoption")
				return nil
			}
			registry := projectRegistry(home)
			adopted := map[string]int{}
			var unmatched, failed []string
			var ledgerRows []trial.Row
			// Attribution first, then one batched distill pass over everything
			// attributable: raw memory text is verbose multi-line prose, but audit
			// extraction reads single-line bullets — a rule written undistilled
			// would measure as a truncated fragment whose hash never joins the
			// trial ledger. Distillation is what makes probation measurable.
			var batch []adoptable
			for _, hash := range hashes {
				row := state[hash]
				root := inferProject(row.RuleText, registry)
				if root == "" {
					unmatched = append(unmatched, row.RuleText)
					continue
				}
				batch = append(batch, adoptable{hash: hash, row: row, root: root})
			}
			// Text inference failed for these — but the memory knows which thread
			// it was distilled from, and the session stores know where that thread
			// ran. The chain memory→thread→project is slower (one cached MCP call
			// per thread) so it only runs for the residue text inference cannot
			// place.
			if len(unmatched) > 0 {
				unmatched = resolveUnmatchedViaThreads(cmd, cfg, home, state, hashes, unmatched, registry, &batch)
			}
			// Whatever neither inference pass can place is almost never project
			// rules — the residue is cross-project user preference. With --global
			// those land in the canonical global user-preferences skill's trial
			// section, which rotation audits like any other skill, so evidence —
			// not a guess — still decides their fate.
			if len(unmatched) > 0 && globalAdopt {
				target := globalUserPreferencesSkill(home)
				var residue []string
				for _, text := range unmatched {
					placed := false
					for hash, r := range state {
						if r.RuleText == text {
							batch = append(batch, adoptable{hash: hash, row: r, target: target})
							placed = true
							break
						}
					}
					if !placed {
						residue = append(residue, text)
					}
				}
				unmatched = residue
			}
			// Reconcile before distilling: proposals adopted by an earlier run
			// already live in their target file in distilled form. Re-distilling
			// is non-deterministic, so without this check a re-run writes a
			// near-duplicate bullet beside the original. A distilled bullet is
			// a compression of its verbose source — when most of a file bullet's
			// character 4-grams appear in the verbose proposal, that proposal is
			// already adopted: close it as distilled and touch nothing.
			var fresh []adoptable
			for _, b := range batch {
				target := b.target
				if target == "" {
					target = filepath.Join(b.root, "AGENTS.md")
				}
				data, err := os.ReadFile(target)
				if err == nil && alreadyAdopted(string(data), b.row.RuleText) {
					// Only the proposal closes here: the distilled Added row
					// already exists from the original adoption, and a second
					// Added keyed by the verbose hash would measure nothing —
					// no file bullet carries that hash — and eventually earn a
					// fabricated rollback.
					ledgerRows = append(ledgerRows,
						trial.Row{Action: trial.Distilled, RuleText: b.row.RuleText, Skill: target, Note: "closed by reconcile: already adopted in distilled form"})
					continue
				}
				fresh = append(fresh, b)
			}
			batch = fresh
			distilled := map[string]string{}
			if len(batch) > 0 && !dryRun {
				// Chunk the distillation: one prompt carrying dozens of verbose
				// memories degrades the small model's per-item attention, and a
				// malformed reply then fails the whole batch.
				const chunk = 30
				for start := 0; start < len(batch); start += chunk {
					end := start + chunk
					if end > len(batch) {
						end = len(batch)
					}
					texts := make([]string, end-start)
					for i, b := range batch[start:end] {
						texts[i] = b.row.RuleText
					}
					rules, err := distillBatch(cmd, cfg, texts)
					if err != nil {
						return err
					}
					for i, b := range batch[start:end] {
						if i < len(rules) {
							distilled[b.hash] = rules[i]
						}
					}
				}
			}
			for _, b := range batch {
				hash, row, root := b.hash, b.row, b.root
				ruleText := row.RuleText
				if !dryRun {
					ruleText = distilled[hash]
					if ruleText == "" {
						failed = append(failed, fmt.Sprintf("%s: distillation says not an executable rule", hash))
						continue
					}
				}
				target := b.target
				if target == "" {
					target = filepath.Join(root, "AGENTS.md")
				}
				if dryRun {
					adopted[target]++
					continue
				}
				data, err := os.ReadFile(target)
				if err != nil {
					if !os.IsNotExist(err) {
						failed = append(failed, fmt.Sprintf("%s: %v", hash, err))
						continue
					}
					if b.target != "" {
						seed, serr := seedUserPreferencesSkill(target)
						if serr != nil {
							failed = append(failed, fmt.Sprintf("%s: %v", hash, serr))
							continue
						}
						data = []byte(seed)
					}
				}
				body, err := trial.AddToRulesBlock(string(data), ruleText, collide.RulesSectionStart, collide.RulesSectionEnd)
				if err != nil {
					if strings.Contains(err.Error(), "already present") {
						ledgerRows = append(ledgerRows,
							trial.Row{Action: trial.Added, RuleText: ruleText, Skill: target, Note: "already present in target"},
							trial.Row{Action: trial.Distilled, RuleText: row.RuleText, Skill: target, Note: "adopted in distilled form"})
						continue
					}
					failed = append(failed, fmt.Sprintf("%s: %v", hash, err))
					continue
				}
				_ = rulever.Capture(home, target)
				if err := paths.WriteFile(target, []byte(body), 0o644); err != nil {
					failed = append(failed, fmt.Sprintf("%s: %v", hash, err))
					continue
				}
				if verr := rulever.Record(home, target, "adopt", ruleText); verr != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "  warn: rulever: %v\n", verr)
				}
				ledgerRows = append(ledgerRows,
					trial.Row{Action: trial.Added, RuleText: ruleText, Skill: target, Risk: trial.RiskAdditive},
					trial.Row{Action: trial.Distilled, RuleText: row.RuleText, Skill: target, Note: "adopted in distilled form"})
				adopted[target]++
			}
			if err := trial.Append(home, ledgerRows...); err != nil {
				return err
			}
			verb := "adopted"
			if dryRun {
				verb = "would adopt"
			}
			total := 0
			for target, n := range adopted {
				total += n
				fmt.Fprintf(cmd.OutOrStdout(), "%s %d rule(s) → %s\n", verb, n, target)
			}
			if len(unmatched) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "\n%d proposal(s) claim no project — not guessed:\n", len(unmatched))
				for _, text := range unmatched {
					fmt.Fprintf(cmd.OutOrStdout(), "  - %s\n", truncate(text, 90))
				}
			}
			if len(failed) > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "%d failure(s):\n", len(failed))
				for _, f := range failed {
					fmt.Fprintf(cmd.ErrOrStderr(), "  - %s\n", f)
				}
			}
			if total == 0 && len(unmatched) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "nothing to adopt")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would be adopted where, writing nothing")
	cmd.Flags().BoolVar(&globalAdopt, "global", false, "adopt proposals no project claims into the canonical global user-preferences skill instead of dropping them")
	return cmd
}

// alreadyAdopted reports whether some bullet line in the file is a compression
// of the verbose proposal. Distillation preserves key phrases, so most of a
// distilled bullet's character 4-grams recur in its verbose source; matching
// in that direction tolerates the heavy rewriting distillation applies to the
// remainder. The threshold is deliberately liberal: a false positive closes a
// proposal whose twin already governs the file (harmless), while a false
// negative writes a near-duplicate bullet every re-run (corrupting).
func alreadyAdopted(body, verbose string) bool {
	nv := strings.Join(strings.Fields(verbose), " ")
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if len([]rune(trimmed)) < 20 {
			continue
		}
		if gramCoverage(trimmed, nv) >= 0.4 {
			return true
		}
	}
	return false
}

// gramCoverage is the fraction of short's character 4-grams present in long.
func gramCoverage(short, long string) float64 {
	grams := map[string]bool{}
	rs := []rune(short)
	for i := 0; i+4 <= len(rs); i++ {
		grams[string(rs[i:i+4])] = true
	}
	if len(grams) == 0 {
		return 0
	}
	rl := []rune(long)
	have := map[string]bool{}
	for i := 0; i+4 <= len(rl); i++ {
		have[string(rl[i:i+4])] = true
	}
	hit := 0
	for g := range grams {
		if have[g] {
			hit++
		}
	}
	return float64(hit) / float64(len(grams))
}

// globalUserPreferencesSkill is the canonical home of cross-project
// preferences on probation. Rotation audits canonical skills directly, so
// rules here are measured exactly like project trial rules.
func globalUserPreferencesSkill(home string) string {
	return filepath.Join(home, "canonical", "global", "user-preferences", "SKILL.md")
}

// seedUserPreferencesSkill creates the skill file with the frontmatter the
// catalog parser requires. The body stays minimal on purpose: the rules
// themselves arrive through the trial section.
func seedUserPreferencesSkill(path string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	seed := "---\n" +
		"name: user-preferences\n" +
		"description: Cross-project behavioral preferences on probation, distilled from memory evidence. Audit evidence decides promotion or rollback, not prediction.\n" +
		"---\n\n" +
		"# User Preferences\n\n" +
		"Probationary cross-project preferences. Each rule here is on trial: sustained compliance promotes it, a single evidenced violation rolls it back.\n"
	return seed, nil
}

// distillBatch runs one batched distillation pass over candidate texts on the
// extraction-tier gateway, redacting before egress like every other payload.
func distillBatch(cmd *cobra.Command, cfg *config.Config, texts []string) ([]string, error) {
	gw, ok := cfg.Gateways[cfg.Routing.TraceExtractor]
	if !ok {
		return nil, withCode(2, "routing.trace_extractor names unknown gateway %q", cfg.Routing.TraceExtractor)
	}
	spaces, err := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
	if err != nil {
		return nil, withCode(2, "redaction dictionary: %v", err)
	}
	engine := spaces.Global()
	client := llm.New(cfg.Routing.TraceExtractor, gw, cfg.Routing.PrivacySpaces)
	var numbered strings.Builder
	for i, text := range texts {
		masked, _ := engine.Redact(text)
		fmt.Fprintf(&numbered, "\n[%d] %s\n", i+1, masked)
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 4*60*1e9)
	defer cancel()
	reply, err := client.CompleteJSON(ctx, trial.DistillPrompt(), numbered.String(), "default")
	if err != nil {
		return nil, err
	}
	return trial.ParseDistilled(string(reply), len(texts))
}

// adoptable is one attributable proposal in flight.
type adoptable struct {
	hash string
	row  trial.Row
	root string
	// target overrides the AGENTS.md-under-root default — used by the global
	// channel, whose rules live in a canonical skill file instead.
	target string
}

// resolveUnmatchedViaThreads moves proposals from the unmatched list into the
// adoption batch when the memory→thread→project chain attributes them. The
// join back to the memory goes through the harvest candidates file, keyed by
// normalized rule text.
func resolveUnmatchedViaThreads(cmd *cobra.Command, cfg *config.Config, home string, state map[string]trial.Row, hashes []string, unmatched []string, registry map[string]string, batch *[]adoptable) []string {
	candidatesPath := filepath.Join(home, "state", "trial_candidates.jsonl")
	data, err := os.ReadFile(candidatesPath)
	if err != nil {
		return unmatched
	}
	type cand struct {
		Text   string `json:"text"`
		Source string `json:"source"`
	}
	memPath := map[string]string{}
	var memNorms []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var c cand
		if err := json.Unmarshal([]byte(line), &c); err == nil {
			norm := strings.Join(strings.Fields(c.Text), " ")
			memPath[norm] = c.Source
			memNorms = append(memNorms, norm)
		}
	}
	// Ledger rows from the first manual batch carry 300-rune truncations while
	// the harvest file carries 600 — the same memory, different lengths. Exact
	// join misses them all, so fall back to a prefix match when the shorter
	// string is long enough that a coincidence is implausible.
	lookupSource := func(norm string) (string, bool) {
		if src, ok := memPath[norm]; ok {
			return src, true
		}
		if len([]rune(norm)) < 100 {
			return "", false
		}
		for _, candidate := range memNorms {
			shorter, longer := norm, candidate
			if len(longer) < len(shorter) {
				shorter, longer = longer, shorter
			}
			if len([]rune(shorter)) >= 100 && strings.HasPrefix(longer, shorter) {
				return memPath[candidate], true
			}
		}
		return "", false
	}
	src := cfg.LocalSources.NowledgeMem
	if !src.Enabled || src.MCPURL == "" {
		return unmatched
	}
	client := mem.New(src.MCPURL, src.AppName, "default", 20)
	still := []string{}
	resolved := 0
	for _, text := range unmatched {
		norm := strings.Join(strings.Fields(text), " ")
		source, ok := lookupSource(norm)
		if !ok {
			still = append(still, text)
			continue
		}
		// source 格式 mem:<type>:<path>
		parts := strings.SplitN(source, ":", 3)
		if len(parts) < 3 {
			still = append(still, text)
			continue
		}
		raw, err := memFS(cmd.Context(), client, "cat "+parts[2])
		if err != nil {
			still = append(still, text)
			continue
		}
		// The slim cat frontmatter carries only the id; the thread linkage lives
		// in the full memory object's metadata.
		memID := frontmatterField(raw, "id")
		threadID := ""
		if memID != "" {
			threadID = memoryThreadID(cmd, client, memID)
		}
		if threadID == "" {
			still = append(still, text)
			continue
		}
		native := nativeThreadID(cmd.Context(), client, home, threadID)
		if native == "" {
			still = append(still, text)
			continue
		}
		root := resolveNativeThreadProject(native)
		if root == "" || scratch(root) {
			still = append(still, text)
			continue
		}
		// 找到对应的 row 并加入 batch
		found := false
		for _, hash := range hashes {
			row := state[hash]
			if row.RuleText == text {
				*batch = append(*batch, adoptable{hash: hash, row: row, root: root})
				found = true
				resolved++
				break
			}
		}
		if !found {
			still = append(still, text)
		}
	}
	if resolved > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "  thread attribution resolved %d proposal(s) text matching could not place\n", resolved)
	}
	return still
}

// frontmatterField reads one key out of a cat reply's YAML frontmatter.
func frontmatterField(raw, key string) string {
	var outer struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &outer); err != nil {
		return ""
	}
	body := outer.Body
	if !strings.HasPrefix(body, "---") {
		return ""
	}
	end := strings.Index(body[3:], "---")
	if end < 0 {
		return ""
	}
	for _, line := range strings.Split(body[3:3+end], "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, key+":") {
			return strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, key+":")), `"'`)
		}
	}
	// source_thread_id lives in nested metadata in some exports; scan the whole cat for it.
	if key == "source_thread_id" {
		if idx := strings.Index(raw, "source_thread_id"); idx >= 0 {
			rest := raw[idx+len("source_thread_id"):]
			if colon := strings.Index(rest, ":"); colon >= 0 {
				val := strings.TrimSpace(rest[colon+1:])
				end := strings.IndexAny(val, ",}\n")
				if end > 0 {
					return strings.Trim(val[:end], `"' `)
				}
			}
		}
	}
	return ""
}

// memoryThreadID reads metadata.source_thread_id off the full memory object.
func memoryThreadID(cmd *cobra.Command, client *mem.Client, memoryID string) string {
	raw, err := client.CallTool(cmd.Context(), "get_memory_by_id", map[string]any{"memory_id": memoryID})
	if err != nil {
		return ""
	}
	var envelope struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return ""
	}
	for _, c := range envelope.Result.Content {
		var body struct {
			Metadata struct {
				SourceThreadID string `json:"source_thread_id"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal([]byte(c.Text), &body); err == nil && body.Metadata.SourceThreadID != "" {
			return body.Metadata.SourceThreadID
		}
	}
	return ""
}
