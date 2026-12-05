package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/rulever"
	"github.com/johnwangggg/memory-collider/internal/trial"
)

// resolveTrialRule performs one lifecycle transition end to end: excise the
// bullet from the skill's trial section, re-add it as a permanent bullet when
// promoting, and append the lifecycle row. Shared by the manual resolve
// command and the patrol's automatic pass.
func resolveTrialRule(home string, row trial.Row, action string) error {
	data, err := os.ReadFile(row.Skill)
	if err != nil {
		return fmt.Errorf("read skill: %w", err)
	}
	_ = rulever.Capture(home, row.Skill)
	body, err := trial.RemoveFromBody(string(data), row.RuleText)
	if err != nil {
		return err
	}
	if action == trial.Promoted {
		bullet := "- " + strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(row.RuleText), "- "))
		// Graduation must keep the rule inside the rules block: audit extraction
		// reads that span, and the violated-verdict feedback loop keeps measuring
		// permanent rules. Appending at the end of the file would graduate the
		// rule out of measurement entirely.
		if idx := strings.Index(body, collide.RulesSectionEnd); idx >= 0 {
			body = body[:idx] + bullet + "\n" + body[idx:]
		} else {
			body = strings.TrimRight(body, "\n") + "\n\n" + bullet + "\n"
		}
	}
	if err := paths.WriteFile(row.Skill, []byte(body), 0o644); err != nil {
		return err
	}
	return rulever.Record(home, row.Skill, action, row.RuleText)
}

// autoResolveTrials is the patrol's evidence pass over probation rules. It
// reads the audit verdict ledger, applies the asymmetric thresholds, and
// performs whatever transitions the evidence earned. The returned lines are
// the digest a notification can carry: humans audit outcomes, they do not
// predict rules.
func autoResolveTrials(home string, errOut io.Writer) []string {
	rows, err := trial.ReadLedger(home)
	if err != nil {
		fmt.Fprintf(errOut, "  warn: trial ledger: %v\n", err)
		return nil
	}
	state := trial.State(rows)
	obs, err := verdictObservations(home)
	if err != nil {
		fmt.Fprintf(errOut, "  warn: audit ledger: %v\n", err)
		return nil
	}
	// Deterministic order keeps the digest stable across runs.
	hashes := make([]string, 0, len(state))
	for hash, row := range state {
		if row.Action == trial.Added {
			hashes = append(hashes, hash)
		}
	}
	sort.Strings(hashes)
	var digest []string
	now := time.Now()
	for _, hash := range hashes {
		row := state[hash]
		decision, reason := trial.Decide(treatmentOnly(obs[hash], row), now)
		if decision == trial.Hold {
			continue
		}
		// Rollback is destructive and behavior inside one thread spans the
		// adoption boundary, so no evidence — however clean — convicts within
		// the first days of probation. Promotion needs no floor: its own
		// week-span threshold is stricter already.
		if decision == trial.Rollback {
			if adopted, err := time.Parse(time.RFC3339, row.TS); err == nil && now.Before(adopted.Add(72*time.Hour)) {
				continue
			}
		}
		action := trial.Promoted
		if decision == trial.Rollback {
			action = trial.RolledBack
		}
		if err := resolveTrialRule(home, row, action); err != nil {
			fmt.Fprintf(errOut, "  warn: auto-%s %s: %v\n", action, hash, err)
			continue
		}
		if err := trial.Append(home, trial.Row{
			Action: action, RuleText: row.RuleText, Skill: row.Skill, Note: "auto: " + reason,
		}); err != nil {
			fmt.Fprintf(errOut, "  warn: trial ledger append: %v\n", err)
		}
		line := fmt.Sprintf("%s %s — %s", action, truncate(row.RuleText, 60), reason)
		digest = append(digest, line)
		fmt.Fprintf(errOut, "patrol: trial %s\n", line)
	}
	return digest
}

// treatmentOnly drops verdicts whose underlying behavior predates the rule's
// adoption. Behavior from before the rule existed is the baseline — valuable
// for measuring the treatment effect, fabricated evidence when counted as a
// violation of a rule the agent had never seen. Rows recorded before the
// ledger carried thread times are kept as-is: their audit already ran after
// adoption in the common case, and discarding real evidence is the worse
// error. The adoption timestamp is the Added row's own, which is when the
// rule started governing.
func treatmentOnly(obs []trial.VerdictObs, row trial.Row) []trial.VerdictObs {
	adopted, err := time.Parse(time.RFC3339, row.TS)
	if err != nil {
		return obs
	}
	out := make([]trial.VerdictObs, 0, len(obs))
	for _, o := range obs {
		if o.Verdict == "violated" {
			// Conviction needs the violating behavior's own time, and unknown
			// is inadmissible: a violation without a timestamp cannot be told
			// apart from pre-adoption baseline behavior, and rollback is
			// destructive.
			when := o.ViolatedEnd
			if when.IsZero() {
				when = o.ThreadEnd
			}
			if when.IsZero() || when.Before(adopted) {
				continue
			}
		} else if !o.ThreadEnd.IsZero() && o.ThreadEnd.Before(adopted) {
			continue
		}
		out = append(out, o)
	}
	return out
}

// verdictObservations scans the audit ledger into per-hash observation lists.
func verdictObservations(home string) (map[string][]trial.VerdictObs, error) {
	out := map[string][]trial.VerdictObs{}
	data, err := os.ReadFile(audit.LedgerPath(home))
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row audit.LedgerRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("audit ledger: %w", err)
		}
		ts, err := time.Parse(time.RFC3339, row.TS)
		if err != nil {
			continue
		}
		obs := trial.VerdictObs{Run: row.Run, TS: ts, Verdict: row.Verdict}
		if row.ThreadEnd != "" {
			for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
				if parsed, err := time.Parse(layout, row.ThreadEnd); err == nil {
					obs.ThreadEnd = parsed
					break
				}
			}
		}
		if row.ViolatedEnd != "" {
			for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
				if parsed, err := time.Parse(layout, row.ViolatedEnd); err == nil {
					obs.ViolatedEnd = parsed
					break
				}
			}
		}
		out[row.RuleHash] = append(out[row.RuleHash], obs)
	}
	return out, nil
}
