package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/binding"
	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// installedFile is one destination row for printing. It mirrors the manifest's
// txnFile so a report line and a rollback row always say the same thing.
type installedFile struct {
	Target   string `json:"target"`
	Scope    string `json:"scope,omitempty"`
	Path     string `json:"path"`
	Action   string `json:"action"`
	Backup   string `json:"backup,omitempty"`
	HashFrom string `json:"hash_from,omitempty"`
	HashTo   string `json:"hash_to,omitempty"`
}

// installSkills plans every target file for the given skills and stages the writes
// into the run's transaction. Refusals never abort the run: one unusable target
// must not hide the others.
//
// Planning reads through the transaction, so a skill set that compiles into one
// shared AGENTS.md composes into a single file instead of the last skill's block
// replacing everything the earlier ones wrote.
// approvedUpstreams is the set of upstream names whose scripts were approved.
func approvedUpstreams(cfg *config.Config) map[string]bool {
	if cfg == nil {
		return nil
	}
	allowed := make(map[string]bool, len(cfg.Upstreams))
	for _, up := range cfg.Upstreams {
		if up.Security.AllowScripts {
			allowed[strings.ToLower(up.Name)] = true
		}
	}
	return allowed
}

func installSkills(cfg *config.Config, skills []skill.Skill, tx *transaction) ([]installedFile, error) {
	targets := activeTargets(cfg)
	if len(targets) == 0 {
		return nil, nil
	}
	allowed := approvedUpstreams(cfg)
	var rows []installedFile
	for _, sk := range skills {
		// Benchmark-only and ignored upstreams are read-only reference pools for
		// `collider retro` / triage; they must never be bulk-compiled to targets.
		if sk.Upstream != "" && !sk.HasLocal && cfg.IsBenchmarkUpstream(sk.Upstream) {
			rows = append(rows, installedFile{
				Target: sk.Upstream,
				Scope:  sk.Scope,
				Path:   sk.Name,
				Action: compile.ActionSkip,
				Backup: "benchmark-only upstream; not compiled to targets",
			})
			continue
		}
		// A skill with no upstream is the user's own (adopted or hand-written);
		// only a fetched upstream has to say allow_scripts before its executable
		// companions reach a target.
		sk.AllowScripts = sk.Upstream == "" || allowed[strings.ToLower(sk.Upstream)]
		for _, target := range targets {
			// A global skill never writes into a repository, and a project skill
			// never escapes its own: compile is per (skill, scope) pair, not a
			// cross product that happens to be built from every configured target.
			if !config.Covers(target.Scope, sk.Scope) {
				continue
			}
			plans, err := compile.PlanWithin(sk, target, tx.read)
			if err != nil {
				rows = append(rows, installedFile{Target: target.Type, Scope: target.Scope, Action: compile.ActionRefuse, Backup: err.Error()})
				continue
			}
			for _, plan := range plans {
				row := installedFile{Target: plan.Target, Scope: plan.Scope, Path: plan.Path, Action: plan.Action}
				if plan.Action == compile.ActionSkip || plan.Action == compile.ActionRefuse {
					rows = append(rows, row)
					continue
				}
				staged, stageErr := tx.stage(txnFile{
					Skill:  sk.Name,
					Target: plan.Target,
					Scope:  plan.Scope,
					Path:   plan.Path,
					Mode:   uint32(plan.Mode.Perm()),
					// The bytes the planner saw, so staging can notice a target
					// edited between the plan and the write.
					expectHash: hashText(string(plan.Previous)),
					detachPath: plan.DetachPath,
					// A fenced block merges into its host file and leaves every line
					// outside the fence alone, so it is not an overwrite: only the
					// whole-file targets are held to the ownership check.
					owned: plan.Target != "agents_md",
				}, plan.Content)
				if stageErr != nil {
					var changed errTargetChanged
					var edited errHandEdited
					if errors.As(stageErr, &changed) || errors.As(stageErr, &edited) {
						// One target that moved is a refusal, not the end of the
						// run: the other skills still have somewhere to land.
						rows = append(rows, installedFile{
							Target: staged.Target, Scope: staged.Scope, Path: staged.Path,
							Action: "refuse", Backup: stageErr.Error(),
						})
						continue
					}
					return rows, stageErr
				}
				rows = append(rows, installedFile{
					Target: staged.Target, Scope: staged.Scope, Path: staged.Path,
					Action: staged.Action, Backup: staged.Backup,
					HashFrom: staged.HashFrom, HashTo: staged.HashTo,
				})
			}
		}
	}
	return rows, nil
}

// printInstalled reports one line per destination file.
func printInstalled(out io.Writer, rows []installedFile) {
	if len(rows) == 0 {
		return
	}
	fmt.Fprintf(out, "targets:\n")
	for _, row := range rows {
		path := row.Path
		if path == "" {
			path = row.Backup
		}
		if row.Action == "refuse" {
			// The reason lives in Backup for a refused row; a bare path would
			// leave the reader guessing why the file was not written.
			fmt.Fprintf(out, "  %-7s %-18s %s\n          %s\n", row.Action, row.Target, path, row.Backup)
			continue
		}
		fmt.Fprintf(out, "  %-7s %-18s %s\n", row.Action, row.Target, path)
	}
}

// activeTargets is every write destination, each resolved against the scope it
// belongs to: a project target path like "./AGENTS.md" means that project's
// repository, never the directory collider happened to be started from.
func activeTargets(cfg *config.Config) []config.ResolvedTarget {
	targets := cfg.ResolvedTargets()
	var kept []config.ResolvedTarget
	for _, target := range targets {
		if target.Mode == "disabled" || target.Type == "nowledge_mem_mcp" {
			continue
		}
		kept = append(kept, target)
	}
	return kept
}

// scopeTargets narrows the resolved target list to the scopes one skill may
// write into, so a preview shows the same destinations the install would touch.
func scopeTargets(cfg *config.Config, skillScope string) []config.ResolvedTarget {
	var kept []config.ResolvedTarget
	for _, target := range activeTargets(cfg) {
		if config.Covers(target.Scope, skillScope) {
			kept = append(kept, target)
		}
	}
	return kept
}

func manifestStamp(home string) string {
	base := nowStamp()
	stamp := base
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(home, "history", stamp)); os.IsNotExist(err) {
			return stamp
		}
		stamp = fmt.Sprintf("%s_%d", base, i)
	}
}

func nowStamp() string {
	return time.Now().UTC().Format("20060102T150405Z")
}

// bindingPath is where the provenance table lives.
// bindingPath is paths.BindingsFile, kept as a name because adopt reads better with
// it. Two spellings of one path is how a file ends up written in two places.
func bindingPath(home string) string { return paths.BindingsFile(home) }

func bindingTable(home string) (*binding.Table, error) {
	return binding.Load(bindingPath(home))
}

func bindingRow(skillName, scope, memID, source string) binding.Binding {
	return binding.Binding{
		Skill: skillName, Scope: scope, MemID: memID,
		Sources: []string{source}, Adopted: nowStamp(),
	}
}

func newAdoptCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "adopt <path|upstream/skill|skill>",
		Short: "Take a hand-edited, symlinked, or cached upstream skill into canonical/ and record its binding",
		Long: "Adopt reads a SKILL.md (from a file, directory, or cached upstream shorthand such as\n" +
			"<upstream>/<skill> or a unique cached <skill>), validates its frontmatter, copies it\n" +
			"into canonical/<scope>/, registers the source path in bindings.yaml, and compiles it\n" +
			"to the targets of that scope only.",
		RunE: runAdopt,
	}
	cmd.Flags().String("name", "", "canonical skill name (default: frontmatter name)")
	cmd.Flags().String("scope", "global", "canonical scope: global or project:<id>")
	cmd.Flags().String("mem-skill-id", "", "bind an existing Nowledge Mem skill id")
	cmd.Flags().Bool("normalize-metadata", false, "flatten non-string YAML metadata in the adopted canonical copy for Agent Skills spec compliance")
	cmd.Flags().Bool("force", false, "overwrite an existing canonical copy")
	cmd.Flags().Bool("dry-run", false, "validate and report without writing")
	cmd.Flags().Bool("json", false, "emit a JSON summary")
	return cmd
}

func runAdopt(cmd *cobra.Command, args []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return withCode(2, "adopt needs exactly one path")
	}
	flags := cmd.Flags()
	name, _ := flags.GetString("name")
	rawScope, _ := flags.GetString("scope")
	// Normalize once, here: canonical/, bindings.yaml and the compile filter must
	// agree on the scope string, or an adopt writes a directory nothing reads.
	scope := config.NormalizeScope(rawScope)
	memID, _ := flags.GetString("mem-skill-id")
	normalizeMeta, _ := flags.GetBool("normalize-metadata")
	force, _ := flags.GetBool("force")
	dryRun, _ := flags.GetBool("dry-run")
	asJSON, _ := flags.GetBool("json")

	source, err := resolveSkillFile(home, args[0])
	if err != nil {
		return withCode(2, "%v", err)
	}
	raw, err := os.ReadFile(source)
	if err != nil {
		return withCode(2, "read %s: %v", source, err)
	}
	metadataNormalized := false
	if normalizeMeta {
		normalized, changed, normErr := skill.NormalizeMetadataForCanonical(string(raw))
		if normErr != nil {
			return withCode(2, "%s: %v", source, normErr)
		}
		if changed {
			raw = []byte(normalized)
			metadataNormalized = true
		}
	}
	meta, body, err := skill.Parse(string(raw))
	if err != nil {
		if !normalizeMeta {
			if _, _, extErr := skill.ParseExternal(string(raw)); extErr == nil {
				return withCode(2, "%s: %v (hint: re-run with --normalize-metadata to flatten non-string metadata into Agent Skills spec string values)", source, err)
			}
		}
		return withCode(2, "%s: %v", source, err)
	}
	// Companion files travel with the skill: an OKF note or a snapshot that
	// cites `references/pprof.md` becomes a dangling reference the moment only
	// SKILL.md is copied, and the agent then improvises the missing half.
	assets := skill.LoadAssetSet(filepath.Dir(source))
	entry := skill.Skill{
		Name:        meta.Name,
		Scope:       scope,
		Description: meta.Description,
		Tags:        meta.Tags,
		LocalPath:   source,
		Local:       string(raw),
		Body:        body,
		Assets:      assets,
		HasLocal:    true,
	}.WithFrontmatter(meta)
	if name != "" {
		entry.Name = name
	}
	if entry.Name == "" {
		entry.Name = filepath.Base(filepath.Dir(source))
	}
	if err := compile.ValidateFrontmatter(entry); err != nil {
		return withCode(2, "%s: %v", source, err)
	}

	installedCanonical := map[string]bool{}
	if existingSkills, loadErr := skill.LoadCanonical(home, scope); loadErr == nil {
		for _, s := range existingSkills {
			installedCanonical[strings.ToLower(s.Name)] = true
		}
	}
	portability := skill.CheckAdoptionDependencies(
		skill.AnalyzeSkillPortability(entry.Name, entry.Local, nil),
		installedCanonical,
		assets,
	)

	dest := filepath.Join(skill.CanonicalDir(home, scope), slug(entry.Name), "SKILL.md")
	if existing, err := os.ReadFile(dest); err == nil && string(existing) != string(raw) && !force {
		return withCode(2, "%s already holds a different copy; merge by hand or pass --force", dest)
	}

	table, err := bindingTable(home)
	if err != nil {
		return withCode(1, "%v", err)
	}

	// The canonical copy goes through the same transaction as the targets: it is
	// the file `--force` overwrites and the one rollback has to put back, so it
	// needs the backup and the manifest row that everything else gets.
	release, err := lockRun(home, dryRun)
	if err != nil {
		return withCode(1, "%v", err)
	}
	defer release()

	tx := newTransaction(home, dryRun)
	if _, err := tx.stage(txnFile{Skill: entry.Name, Target: "canonical", Scope: scope, Path: dest, Mode: 0o600}, raw); err != nil {
		return withCode(2, "%v", err)
	}
	for _, rel := range sortedAssetNames(assets) {
		companionPath := filepath.Join(filepath.Dir(dest), filepath.FromSlash(rel))
		// The mode travels with the file: an adopted scripts/check.sh must stay
		// executable in canonical/ or every compile from here on ships a skill
		// that cannot run its own tool.
		mode := uint32(assetMode(assets[rel], rel).Perm())
		if _, err := tx.stage(txnFile{Skill: entry.Name, Target: "canonical", Scope: scope, Path: companionPath, Mode: mode}, []byte(assets[rel].Body)); err != nil {
			return withCode(2, "%v", err)
		}
	}
	if !dryRun {
		table.Upsert(bindingRow(entry.Name, scope, memID, source))
		if err := table.Save(bindingPath(home)); err != nil {
			return withCode(1, "bindings: %v", err)
		}
	}

	installed, err := installSkills(cfg, []skill.Skill{entry}, tx)
	if err != nil {
		return withCode(1, "%v", err)
	}
	if err := tx.commit(); err != nil {
		return withCode(1, "record the run: %v", err)
	}

	blocked := countRefusedTargets(installed)
	if asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		doc := map[string]any{
			"skill": entry.Name, "scope": scope, "source": source, "canonical": dest,
			"bindings": bindingPath(home), "dry_run": dryRun, "targets": installed,
			"portability": portability,
		}
		if metadataNormalized {
			doc["metadata_normalized"] = true
		}
		if err := enc.Encode(doc); err != nil {
			return err
		}
		if blocked > 0 {
			return withCode(2, "%d target(s) refused; those targets were left exactly as they were", blocked)
		}
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "adopted %s (%s)\n  from      %s\n  canonical %s\n", entry.Name, portability.Classification, source, dest)
	if metadataNormalized {
		fmt.Fprintln(cmd.ErrOrStderr(), "  note: flattened non-string metadata in the canonical copy for Agent Skills spec compliance (upstream cache unchanged)")
	}
	for _, w := range portability.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: %s\n", w)
	}
	if dryRun {
		fmt.Fprintln(cmd.OutOrStdout(), "  dry run: nothing written")
	}
	printInstalled(cmd.OutOrStdout(), installed)
	if blocked > 0 {
		return withCode(2, "%d target(s) refused; those targets were left exactly as they were", blocked)
	}
	return nil
}

// assetMode is the permission a companion file is written with: whatever the
// canonical copy declares, else what its extension implies.
func assetMode(asset skill.Asset, rel string) os.FileMode {
	if asset.Mode != 0 {
		return asset.Mode
	}
	return skill.DefaultAssetMode(rel)
}

// sortedAssetNames orders companion files so a write loop is deterministic.
func sortedAssetNames(assets skill.AssetSet) []string {
	names := make([]string, 0, len(assets))
	for rel := range assets {
		names = append(names, rel)
	}
	sort.Strings(names)
	return names
}

// resolveSkillFile accepts a skill directory, a SKILL.md path, or a cached
// upstream shorthand (<upstream>/<skill> or a unique cached <skill> name under
// <home>/cache/bases/).
func resolveSkillFile(home, path string) (string, error) {
	expanded := config.ExpandPath(path)
	info, err := os.Stat(expanded)
	if err != nil {
		if os.IsNotExist(err) && home != "" {
			if cached, ok, cacheErr := resolveCachedUpstreamSkill(home, path); cacheErr != nil {
				return "", cacheErr
			} else if ok {
				return cached, nil
			}
		}
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if info.IsDir() {
		file := filepath.Join(expanded, "SKILL.md")
		if _, err := os.Stat(file); err != nil {
			return "", fmt.Errorf("%s holds no SKILL.md", path)
		}
		return file, nil
	}
	if strings.ToLower(filepath.Base(expanded)) != "skill.md" {
		return "", fmt.Errorf("%s is not a SKILL.md", path)
	}
	return expanded, nil
}

func resolveCachedUpstreamSkill(home, ref string) (string, bool, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "~") || strings.HasPrefix(trimmed, ".") {
		return "", false, nil
	}
	clean := filepath.ToSlash(filepath.Clean(trimmed))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return "", false, nil
	}
	basesRoot := filepath.Join(home, "cache", "bases")
	parts := strings.Split(clean, "/")
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		candidate := filepath.Join(basesRoot, parts[0], parts[1], "SKILL.md")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true, nil
		}
		return "", false, nil
	}
	if len(parts) == 1 && parts[0] != "" {
		upstreams, err := os.ReadDir(basesRoot)
		if err != nil {
			return "", false, nil
		}
		var matches []struct {
			upstream string
			path     string
		}
		for _, up := range upstreams {
			if !up.IsDir() {
				continue
			}
			candidate := filepath.Join(basesRoot, up.Name(), parts[0], "SKILL.md")
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				matches = append(matches, struct {
					upstream string
					path     string
				}{upstream: up.Name(), path: candidate})
			}
		}
		if len(matches) == 1 {
			return matches[0].path, true, nil
		}
		if len(matches) > 1 {
			names := make([]string, 0, len(matches))
			for _, m := range matches {
				names = append(names, m.upstream+"/"+parts[0])
			}
			sort.Strings(names)
			return "", false, fmt.Errorf("ambiguous cached skill %q matches multiple upstreams (%s); specify <upstream>/<skill>", parts[0], strings.Join(names, ", "))
		}
	}
	return "", false, nil
}

// installedTargets names the targets a compile actually touched, so an outcome
// record can say where the guardrail went.
func installedTargets(installed []installedFile) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(installed))
	for _, file := range installed {
		if file.Target == "" || seen[file.Target] {
			continue
		}
		seen[file.Target] = true
		out = append(out, file.Target)
	}
	return out
}
