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
	"github.com/johnwangggg/memory-collider/internal/redact"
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
	var dryRun bool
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
				target := filepath.Join(root, "AGENTS.md")
				if dryRun {
					adopted[target]++
					continue
				}
				data, err := os.ReadFile(target)
				if err != nil && !os.IsNotExist(err) {
					failed = append(failed, fmt.Sprintf("%s: %v", hash, err))
					continue
				}
				body, err := trial.AddToRulesBlock(string(data), ruleText, collide.RulesSectionStart, collide.RulesSectionEnd)
				if err != nil {
					if strings.Contains(err.Error(), "already present") {
						ledgerRows = append(ledgerRows, trial.Row{Action: trial.Added, RuleText: ruleText, Skill: target, Note: "already present in target"})
						continue
					}
					failed = append(failed, fmt.Sprintf("%s: %v", hash, err))
					continue
				}
				if err := os.WriteFile(target, []byte(body), 0o644); err != nil {
					failed = append(failed, fmt.Sprintf("%s: %v", hash, err))
					continue
				}
				ledgerRows = append(ledgerRows, trial.Row{Action: trial.Added, RuleText: ruleText, Skill: target, Risk: trial.RiskAdditive})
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
	return cmd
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
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var c cand
		if err := json.Unmarshal([]byte(line), &c); err == nil {
			norm := strings.Join(strings.Fields(c.Text), " ")
			memPath[norm] = c.Source
		}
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
		source, ok := memPath[norm]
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
