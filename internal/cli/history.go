package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/rulever"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

type appliedEntry struct {
	At            string  `json:"at"`
	Skill         string  `json:"skill"`
	CollisionType string  `json:"collision_type"`
	Confidence    float64 `json:"confidence"`
	Path          string  `json:"path"`
	PreviousHash  string  `json:"previous_hash"`
	NewHash       string  `json:"new_hash"`
}

type decisionEntry struct {
	At       string   `json:"at"`
	Model    string   `json:"model"`
	Accepted []string `json:"accepted"`
	Rejected int      `json:"rejected"`
	Screened int      `json:"screened"`
	Selected int      `json:"selected"`
}

func newHistoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "history [skill]",
		Short: "Show every applied change and collision run from the append-only ledgers",
		RunE:  runHistory,
	}
	cmd.Flags().Int("limit", 20, "max rows")
	cmd.Flags().Bool("json", false, "emit JSON")
	return cmd
}

func runHistory(cmd *cobra.Command, args []string) error {
	_, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	flags := cmd.Flags()
	limit, _ := flags.GetInt("limit")
	asJSON, _ := flags.GetBool("json")
	filter := ""
	if len(args) > 0 {
		filter = args[0]
	}

	applied := readJSONL[appliedEntry](filepath.Join(home, "state", "applied.jsonl"))
	decisions := readJSONL[decisionEntry](filepath.Join(home, "state", "decisions.jsonl"))
	if filter != "" {
		var kept []appliedEntry
		for _, entry := range applied {
			if entry.Skill == filter {
				kept = append(kept, entry)
			}
		}
		applied = kept
	}

	if asJSON {
		return writeJSON(cmd.OutOrStdout(), map[string]any{
			"applied": jsonRows(applied), "runs": jsonRows(decisions),
		})
	}

	out := cmd.OutOrStdout()
	if len(applied) == 0 {
		fmt.Fprintln(out, "no applied changes recorded yet")
	} else {
		fmt.Fprintf(out, "Applied changes (%d):\n", len(applied))
		for _, entry := range lastN(applied, limit) {
			fmt.Fprintf(out, "  %s  %-28s %-19s %.2f  %s\n",
				entry.At, entry.Skill, entry.CollisionType, entry.Confidence, filepath.Base(filepath.Dir(entry.Path)))
		}
	}
	if len(decisions) > 0 {
		fmt.Fprintf(out, "\nCollision runs (%d):\n", len(decisions))
		for _, entry := range lastN(decisions, limit) {
			fmt.Fprintf(out, "  %s  screened %d -> selected %d, accepted %d, rejected %d (%s)\n",
				entry.At, entry.Screened, entry.Selected, len(entry.Accepted), entry.Rejected, entry.Model)
		}
	}
	backups := listBackupStamps(home)
	if len(backups) > 0 {
		fmt.Fprintf(out, "\nRollback points: %s\n", strings.Join(lastN(backups, 5), ", "))
	}
	return nil
}

func newRollbackCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rollback <skill|stamp>",
		Short: "Undo a compiled apply: restore every file a history stamp touched",
		Long: "Given a history stamp, rollback restores every file that stamp's\n" +
			"manifest.json lists — canonical skills and compiled targets alike — and\n" +
			"deletes files the stamp created. Given a skill name, it restores the newest\n" +
			"backup of that skill's canonical file.",
		RunE: runRollback,
	}
	cmd.Flags().String("stamp", "", "restore a specific history stamp instead of the newest")
	cmd.Flags().String("scope", "global", "canonical scope of the skill: global or project:<id>")
	cmd.Flags().Bool("dry-run", false, "show what would be restored")
	return cmd
}

func runRollback(cmd *cobra.Command, args []string) error {
	_, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	flags := cmd.Flags()
	stamp, _ := flags.GetString("stamp")
	scopeFlag, _ := flags.GetString("scope")
	dryRun, _ := flags.GetBool("dry-run")
	target := ""
	if len(args) > 0 {
		target = args[0]
	}
	if stamp == "" && target != "" && isStamp(home, target) {
		stamp, target = target, ""
	}
	// A value shaped like a stamp but with no manifest behind it is a mistyped or
	// expired stamp, not a skill name. Falling through searched the backup list for a
	// skill called "20260101T000000Z" and answered "no backup for skill ...", which
	// points the reader at the wrong half of the command.
	if stamp == "" && target != "" && stampShaped(target) {
		return withCode(2, "no rollback point %q; run `collider history` to list them", target)
	}
	if stamp == "" && target == "" {
		return withCode(2, "rollback needs a skill name or a history stamp")
	}
	release, err := lockRun(home, dryRun)
	if err != nil {
		return withCode(1, "%v", err)
	}
	defer release()

	if stamp != "" {
		return rollbackStamp(cmd.OutOrStdout(), home, stamp, dryRun)
	}

	stamps := listBackupStamps(home)
	// Stamps sort ascending by name, which is chronological, so walk from the
	// end: the command promises the newest backup of the skill.
	for i := len(stamps) - 1; i >= 0; i-- {
		candidate := stamps[i]
		// The manifest is the index of what a run saved. A stamp written by an
		// older binary listed only compiled targets there and kept the canonical
		// copy at history/<stamp>/<skill>/SKILL.md, so that path stays as a
		// fallback: an upgrade must not strand the backups already on disk.
		backup := filepath.Join(home, "history", candidate, target, "SKILL.md")
		if manifest, err := readManifest(home, candidate); err == nil {
			if row, ok := manifest.find(target, "canonical"); ok && row.Backup != "" {
				backup = row.Backup
			}
		}
		raw, err := os.ReadFile(backup)
		if err != nil {
			continue
		}
		dest := filepath.Join(skill.CanonicalDir(home, scopeFlag), slug(target), "SKILL.md")
		if !dryRun {
			if existing, err := os.ReadFile(dest); err == nil {
				saved := filepath.Join(home, "history", nowStamp(), "files", "restore", target+".md")
				if err := paths.WriteFile(saved, existing, 0o600); err != nil {
					return withCode(1, "save current version before rollback: %v", err)
				}
			}
			if err := paths.WriteFile(dest, raw, 0o600); err != nil {
				return withCode(1, "restore %s: %v", dest, err)
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "restored %s from %s -> %s\n", target, candidate, dest)
		return nil
	}
	return withCode(2, "no backup for skill %q in %s", target, strings.Join(stamps, ", "))
}

// rollbackStamp replays a manifest backwards: every file the apply overwrote is
// put back byte for byte, every file it created is removed.
func rollbackStamp(out io.Writer, home, stamp string, dryRun bool) error {
	manifest, err := readManifest(home, stamp)
	if err != nil {
		if os.IsNotExist(err) {
			return withCode(2, "history stamp %q has no manifest.json", stamp)
		}
		return withCode(1, "%v", err)
	}
	if len(manifest.Files) == 0 {
		return withCode(2, "history stamp %q touched no files", stamp)
	}

	written, err := loadWritten(home)
	if err != nil {
		return withCode(1, "read %s: %v", writtenStatePath(home), err)
	}
	restored, removed, skipped := 0, 0, 0
	// Reverse order: the last write to a shared file was planned against the
	// earlier ones, so restoring backwards puts each file back to the bytes the
	// next step up expects to find.
	for index := len(manifest.Files) - 1; index >= 0; index-- {
		file := manifest.Files[index]
		switch file.Action {
		case "create":
			if current, err := os.ReadFile(file.Path); err == nil && hashText(string(current)) != file.HashTo {
				fmt.Fprintf(out, "  skipped  %s (edited after the apply; delete it by hand)\n", file.Path)
				skipped++
				continue
			}
			if dryRun {
				fmt.Fprintf(out, "  would delete %s\n", file.Path)
				continue
			}
			// Count only what was really deleted: rolling the same stamp back twice
			// must not claim a second removal — the count is what the reviewer
			// reads as "what this undo actually undid".
			switch err := os.Remove(file.Path); {
			case err == nil:
				removed++
			case os.IsNotExist(err):
				fmt.Fprintf(out, "  already absent %s (nothing left to delete)\n", file.Path)
			default:
				return withCode(1, "delete %s: %v", file.Path, err)
			}
			pruneEmptyDir(filepath.Dir(file.Path), home)
			delete(written.Files, file.Path)
		case "update":
			if file.Backup == "" {
				continue
			}
			previous, err := os.ReadFile(file.Backup)
			if err != nil {
				return withCode(1, "backup %s: %v", file.Backup, err)
			}
			if current, err := os.ReadFile(file.Path); err == nil && hashText(string(current)) != file.HashTo {
				fmt.Fprintf(out, "  skipped  %s (changed since the apply; merge by hand)\n", file.Path)
				skipped++
				continue
			}
			if dryRun {
				fmt.Fprintf(out, "  would restore %s\n", file.Path)
				continue
			}
			mode := os.FileMode(file.Mode).Perm()
			if mode == 0 {
				mode = 0o600
			}
			_ = rulever.Capture(home, file.Path)
			if err := paths.WriteFile(file.Path, previous, mode); err != nil {
				return withCode(1, "restore %s: %v", file.Path, err)
			}
			if verr := rulever.Record(home, file.Path, "restore", ""); verr != nil {
				fmt.Fprintf(out, "  warn: rulever: %v\n", verr)
			}
			// The record must follow the restore, or the next apply would see its
			// own rollback as an outside hand edit and refuse the file forever.
			written.Files[file.Path] = hashText(string(previous))
			restored++
		}
	}
	if dryRun {
		fmt.Fprintf(out, "dry run: %s not rolled back\n", stamp)
		return nil
	}
	if err := written.save(home); err != nil {
		return withCode(1, "record the rollback: %v", err)
	}
	fmt.Fprintf(out, "rolled back %s: %d restored, %d removed\n", stamp, restored, removed)
	if skipped > 0 {
		// A partial rollback that exits 0 is the same lie the apply path already
		// refuses: a script reads the code, not the sentence above it, and "some of
		// the stamp is still on disk" is exactly what it must not mistake for done.
		// The skipped files are preserved on purpose — they hold hand edits — so the
		// answer is a non-zero code and a pointer at them, not a silent success.
		return withCode(2, "%d file(s) not rolled back; they were edited after the apply, so their content was preserved — see the skipped lines above", skipped)
	}
	return nil
}

// pruneEmptyDir removes a directory this apply created, but never climbs out of
// the filesystem on its own: it stops at the home dir or when anything is left.
func pruneEmptyDir(dir, home string) {
	clean := filepath.Clean(dir)
	for clean != filepath.Clean(home) && strings.HasPrefix(clean, filepath.Clean(home)+string(filepath.Separator)) {
		if err := os.Remove(clean); err != nil {
			return
		}
		clean = filepath.Dir(clean)
	}
}

// stampShaped reports whether a value looks like a history stamp (20261206T090000Z).
// A stamp that does not exist is a different mistake from a skill that has no backup,
// and the two deserve different sentences.
func stampShaped(name string) bool {
	if len(name) != 16 || name[8] != 'T' || name[15] != 'Z' {
		return false
	}
	for i, r := range name {
		if i == 8 || i == 15 {
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isStamp(home, name string) bool {
	if _, err := os.Stat(filepath.Join(home, "history", name, "manifest.json")); err == nil {
		return true
	}
	return false
}

func readJSONL[T any](path string) []T {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	var entries []T
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry T
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

func lastN[T any](items []T, n int) []T {
	if n <= 0 || len(items) <= n {
		return items
	}
	return items[len(items)-n:]
}

func listBackupStamps(home string) []string {
	entries, err := os.ReadDir(filepath.Join(home, "history"))
	if err != nil {
		return nil
	}
	var stamps []string
	for _, entry := range entries {
		if entry.IsDir() {
			stamps = append(stamps, entry.Name())
		}
	}
	sort.Strings(stamps)
	return stamps
}
