package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/trial"
)

// memTypes are the memory types that can carry rule candidates. Facts and
// events are observations; decisions are mostly historical. The pilot corpus
// showed even these three types are 70% not_rule — which is what the classifier
// is for.
var memTypes = []string{"preference", "procedure", "learning"}

// newTrialHarvestCmd pulls rule-shaped memories out of a Nowledge Mem MCP
// endpoint into the candidates JSONL `trial classify` consumes. Mem is local,
// so harvesting is not egress; the classifier's payload is redacted separately.
func newTrialHarvestCmd() *cobra.Command {
	var out string
	var limitPerType int
	cmd := &cobra.Command{
		Use:   "harvest",
		Short: "[legacy] Harvest flat rule candidates from Nowledge Mem memories into JSONL (prefer collider synthesize)",
		Long: "Legacy single-memory harvester: pulls preference/procedure/learning memories through the local Mem MCP endpoint, " +
			"skips candidates already in the trial ledger, and writes JSONL for `collider trial classify --input`. " +
			"Note: flat harvesting into a global user-preferences skill is discouraged because it leaks project-specific details; " +
			"prefer `collider synthesize` for graph-first cross-project methodology synthesis.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, home, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			src := cfg.LocalSources.NowledgeMem
			if !src.Enabled || src.MCPURL == "" {
				return withCode(2, "local_sources.nowledge_mem is not enabled or has no mcp_url")
			}
			rows, err := trial.ReadLedger(home)
			if err != nil {
				return err
			}
			seen := map[string]bool{}
			for _, row := range rows {
				seen[row.RuleHash] = true
			}
			client := mem.New(src.MCPURL, src.AppName, "default", 20)
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			var candidates []trial.Candidate
			skippedDup, skippedSeen := 0, 0
			batchSeen := map[string]bool{}
			for _, memType := range memTypes {
				listed, err := memFS(ctx, client, "ls /memories/by-type/"+memType)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "  warn  harvest %s: %v\n", memType, err)
					continue
				}
				var listing struct {
					Entries []struct {
						Path string `json:"path"`
					} `json:"entries"`
				}
				if err := json.Unmarshal([]byte(listed), &listing); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "  warn  harvest %s: listing not understood\n", memType)
					continue
				}
				count := 0
				for _, entry := range listing.Entries {
					if limitPerType > 0 && count >= limitPerType {
						break
					}
					body, err := memFS(ctx, client, "cat "+entry.Path)
					if err != nil {
						continue
					}
					title, text := parseMemoryCat(body)
					if len(text) < 30 {
						continue
					}
					candText := title + ": " + text
					if runes := []rune(candText); len(runes) > 600 {
						candText = string(runes[:600])
					}
					hash := trial.Hash(candText)
					if batchSeen[hash] {
						skippedDup++
						continue
					}
					batchSeen[hash] = true
					if seen[hash] {
						skippedSeen++
						continue
					}
					candidates = append(candidates, trial.Candidate{
						Text:   candText,
						Source: "mem:" + memType + ":" + entry.Path,
					})
					count++
				}
			}
			if len(candidates) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "no new candidates (skipped %d already-in-ledger, %d duplicates)\n", skippedSeen, skippedDup)
				return nil
			}
			var buf strings.Builder
			for _, c := range candidates {
				line, _ := json.Marshal(c)
				buf.Write(line)
				buf.WriteByte('\n')
			}
			if out == "" {
				fmt.Fprint(cmd.OutOrStdout(), buf.String())
			} else {
				if err := paths.WriteSecretFile(out, []byte(buf.String())); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "wrote %d candidates to %s (skipped %d already-in-ledger, %d duplicates)\n", len(candidates), out, skippedSeen, skippedDup)
				fmt.Fprintf(cmd.OutOrStdout(), "next: collider trial classify --input %s\n", out)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&out, "out", "", "output JSONL path (default stdout)")
	cmd.Flags().IntVar(&limitPerType, "limit-per-type", 0, "cap memories read per type (0 = all)")
	return cmd
}

// memFS runs one Nowledge FS command and unwraps the text content of the MCP
// reply envelope.
func memFS(ctx context.Context, client *mem.Client, command string) (string, error) {
	raw, err := client.CallTool(ctx, "mem_fs", map[string]any{"command": command})
	if err != nil {
		return "", err
	}
	var envelope struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "", err
	}
	var text strings.Builder
	for _, c := range envelope.Result.Content {
		text.WriteString(c.Text)
	}
	return text.String(), nil
}

// parseMemoryCat extracts title and body text from a cat reply. The reply is a
// JSON object whose body field is markdown with a YAML frontmatter block.
func parseMemoryCat(raw string) (title, text string) {
	var outer struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &outer); err != nil || outer.Body == "" {
		return "", ""
	}
	body := outer.Body
	if strings.HasPrefix(body, "---") {
		end := strings.Index(body[3:], "---")
		if end >= 0 {
			fm := body[3 : 3+end]
			for _, line := range strings.Split(fm, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "title:") {
					title = strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "title:")), `"'`)
				}
			}
			text = strings.TrimSpace(body[3+end+3:])
		}
	}
	if text == "" {
		text = strings.TrimSpace(body)
	}
	return title, text
}
