// Package export writes canonical skills out in another tool's source layout so
// a static fan-out tool can take over the long tail of formats Memory Collider
// deliberately does not chase (设计规格:22, 需求规格:41).
package export

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// Targets maps a user-facing name to the layout it produces.
var Targets = map[string]bool{"rulesync": true}

// RulesyncDir is where `rulesync generate` looks for skills: verified against
// rulesync's own `init`, which creates .rulesync/skills/<name>/SKILL.md with
// frontmatter name/description/targets.
const RulesyncDefaultDir = ".rulesync"

// WriteRulesync writes every skill as <dir>/skills/<name>/SKILL.md plus its
// companion files. It returns the paths it wrote.
//
// The frontmatter gains `targets: ["*"]`, which is what rulesync needs to fan
// the skill out to every configured tool; every other key is preserved so the
// exported file still reads as the same skill.
func WriteRulesync(dir string, skills []skill.Skill, dryRun bool) ([]string, error) {
	if len(skills) == 0 {
		return nil, nil
	}
	root, err := filepath.Abs(config.ExpandPath(dir))
	if err != nil {
		return nil, err
	}
	written := make([]string, 0, len(skills))
	for _, entry := range sortedSkills(skills) {
		if err := validate(entry); err != nil {
			return nil, err
		}
		content, err := rulesyncSkill(entry)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name, err)
		}
		skillDir := filepath.Join(root, "skills", entry.Name)
		files := map[string]skill.Asset{"SKILL.md": {Body: content, Mode: 0o644}}
		for rel, asset := range entry.Assets {
			// A companion key comes from a fetched upstream: an absolute path, a
			// `..` segment or the name SKILL.md itself would write outside this
			// skill's directory or replace the file this function just rendered.
			if !safeRel(rel) {
				return nil, fmt.Errorf("%s: companion file %q escapes the skill directory", entry.Name, rel)
			}
			files[filepath.FromSlash(rel)] = asset
		}
		names := make([]string, 0, len(files))
		for name := range files {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			target := filepath.Join(skillDir, name)
			written = append(written, target)
			if dryRun {
				continue
			}
			// Exported sources are project files meant to be read and committed,
			// not secrets: 0644/0755 like any other checked-in config. A shipped
			// script keeps its executable bit, because a checksum-clean export of
			// an unrunnable script is not the same skill.
			mode := files[name].Mode.Perm()
			if mode == 0 {
				mode = skill.DefaultAssetMode(name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return nil, err
			}
			if err := paths.WriteFile(target, []byte(files[name].Body), mode); err != nil {
				return nil, err
			}
		}
	}
	return written, nil
}

// rulesyncSkill applies the one frontmatter key rulesync requires, through the
// same tested patch machinery the compiler uses, so a malformed file fails here
// rather than inside rulesync's parser.
func rulesyncSkill(entry skill.Skill) (string, error) {
	target := entry.Target()
	if hasFrontmatterKey(target, "targets") {
		// The skill already names its targets. Re-applying the same value is not a
		// no-op here: update_frontmatter reports "no change" as an error, so an
		// export of an already-exported skill used to fail outright.
		return target, nil
	}
	result, err := patch.Apply(target, []patch.Op{{
		Op:      "update_frontmatter",
		File:    patch.FileName,
		Updates: map[string]any{"targets": []any{"*"}},
	}})
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

// safeRel reports whether a companion key stays inside the skill directory.
func safeRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return false
	}
	return !strings.EqualFold(clean, "SKILL.md")
}

// hasFrontmatterKey reports whether the block already carries key. It reads only
// the first `---` fenced block and matches a top-level key, so a `targets:` that
// appears inside the body does not count.
func hasFrontmatterKey(content, key string) bool {
	text := strings.TrimPrefix(content, "\ufeff")
	if !strings.HasPrefix(text, "---\n") && !strings.HasPrefix(text, "---\r\n") {
		return false
	}
	rest := text[strings.Index(text, "\n")+1:]
	for _, line := range strings.Split(rest, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		if trimmed == "---" {
			return false
		}
		name, _, found := strings.Cut(trimmed, ":")
		if !found {
			continue
		}
		if strings.TrimSpace(name) == key {
			return true
		}
	}
	return false
}

// validate is the same gate the compiler applies, not a weaker one.
//
// export used to check only that the name was a safe directory name, so a skill with
// a non-conforming name (or an over-long compatibility note) was written out happily
// while `collider status` called it `invalid` and `apply` refused to compile it. The
// exported tree is somebody else's input — rulesync, then whatever harness reads its
// output — so shipping a file the specification rejects hands that reader a broken
// skill and this command a clean exit code.
func validate(entry skill.Skill) error {
	if strings.TrimSpace(entry.Name) == "" {
		return fmt.Errorf("skill with no name cannot be exported")
	}
	if strings.ContainsAny(entry.Name, `/\`) || strings.HasPrefix(entry.Name, ".") {
		return fmt.Errorf("skill name %q is not a safe directory name", entry.Name)
	}
	if err := compile.ValidateFrontmatter(entry); err != nil {
		return fmt.Errorf("%s: %w (run `collider status` to see every invalid skill)", entry.Name, err)
	}
	return nil
}

func sortedSkills(skills []skill.Skill) []skill.Skill {
	out := append([]skill.Skill{}, skills...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
