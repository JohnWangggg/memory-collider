package upstream

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/skill"
)

// OKF knowledge packs (需求 6.1 item 4) are directories of markdown notes with
// frontmatter that declares what each note *is*. Only procedural notes become
// skills: a pack also holds prose notes, and compiling those into a guardrail
// would put commentary in front of the agent as if it were a rule.
var (
	okfProceduralTypes = map[string]bool{
		"procedure": true,
		"playbook":  true,
		"guardrail": true,
		"rule":      true,
	}
	okfSkippedStatuses = map[string]bool{
		"deprecated": true,
		"draft":      true,
	}
	okfLinkPattern = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)\)`)
	okfEntryNames  = []string{"index.md", "okf.yaml", "okf.yml"}
)

// okfNote is the frontmatter subset OKF defines that changes the decision.
type okfNote struct {
	Name        string   `yaml:"name"`
	Title       string   `yaml:"title"`
	Type        string   `yaml:"type"`
	Status      string   `yaml:"status"`
	Description string   `yaml:"description"`
	Tags        []string `yaml:"tags"`
	Provenance  string   `yaml:"provenance"`
	Trust       string   `yaml:"trust"`
}

// LoadOKF reads an Open Knowledge Format pack.
func LoadOKF(root string, paths []string) ([]Skill, []string, error) {
	if info, err := os.Stat(root); err != nil {
		return nil, nil, err
	} else if !info.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a directory", root)
	}
	if !isOKFPack(root) {
		return nil, nil, fmt.Errorf("%s is not an OKF pack: no %s at its root", root, strings.Join(okfEntryNames, " / "))
	}
	// An empty `paths` means the whole pack. normalizePaths drops "." on purpose
	// (sparse-checkout reads it as nothing), so the root walk is expressed as the
	// pack root itself rather than a relative dot.
	dirs := normalizePaths(paths)
	if len(paths) == 0 || (len(dirs) == 0 && len(paths) > 0) {
		dirs = []string{""}
	}
	var (
		skills []Skill
		notes  []string
		taken  = map[string]bool{}
	)
	for _, dir := range dirs {
		base := filepath.Join(root, filepath.FromSlash(dir))
		err := filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				if ignoredDirs[entry.Name()] {
					return filepath.SkipDir
				}
				// Skip generated multi-harness adapter directories at the root of an
				// exported OKF bundle unless the caller explicitly named "adapters"
				// in paths: compiled outputs in adapters/ must not shadow canonical
				// OKF sources in procedures/ and skills/.
				if dir == "" && entry.Name() == "adapters" && filepath.Dir(path) == root {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.EqualFold(filepath.Ext(path), ".md") || entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			parsed, err := loadOKFNote(root, path)
			if err != nil {
				notes = append(notes, fmt.Sprintf("%s: %v", relPath(root, path), err))
				return nil
			}
			if parsed == nil {
				return nil
			}
			if taken[parsed.Name] {
				notes = append(notes, fmt.Sprintf("%s: duplicate skill name %q skipped", relPath(root, path), parsed.Name))
				return nil
			}
			taken[parsed.Name] = true
			skills = append(skills, *parsed)
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}
	sort.SliceStable(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	sort.Strings(notes)
	return skills, notes, nil
}

// loadOKFNote returns nil when the note is not a procedure the pipeline should
// own: a non-procedural type, a draft, or a deprecated note is simply not a
// skill. Returning an error would let one poetic note fail a whole pack.
func loadOKFNote(root, path string) (*Skill, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var note okfNote
	if err := decodeFrontmatter(string(raw), &note); err != nil {
		return nil, err
	}
	kind := strings.ToLower(strings.TrimSpace(note.Type))
	if !okfProceduralTypes[kind] {
		return nil, nil
	}
	if okfSkippedStatuses[strings.ToLower(strings.TrimSpace(note.Status))] {
		return nil, nil
	}
	_, body, err := skill.Parse(string(raw))
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(note.Name)
	if name == "" {
		name = okfSkillName(root, path)
	}
	description := strings.TrimSpace(note.Description)
	if description == "" {
		description = strings.TrimSpace(note.Title)
	}
	if description == "" {
		description = fmt.Sprintf("%s from %s", kind, filepath.Base(path))
	}
	assets, err := okfSubgraph(root, path, body)
	if err != nil {
		return nil, err
	}
	// The snapshot always speaks SKILL.md, because every compiler target and
	// `collider apply` read that name; the note keeps its own filename in the pack.
	// An attachment may not take that name: it would replace the rendered note
	// with whatever file the link pointed at, so drop it before rendering the
	// asset markers too — a marker for a file that was not attached is a
	// dangling reference of the kind this step exists to prevent.
	for rel := range assets {
		if strings.EqualFold(rel, SkillFileName) {
			delete(assets, rel)
		}
	}
	markdown, err := okfSkillMarkdown(name, description, note.Tags, body, assets)
	if err != nil {
		return nil, err
	}
	content := map[string]string{SkillFileName: markdown}
	for rel, key := range assets {
		content[rel] = key
	}
	return &Skill{
		Name:    name,
		Path:    relPath(root, path),
		Content: content,
	}, nil
}

// okfSkillMarkdown renders the note into the shape every downstream reader
// expects: frontmatter a harness will honour, the procedure body, and the
// one-hop references attached as assets. The frontmatter goes through the YAML
// encoder because a hand-built line (`name: ` + name) breaks on a name or tag
// that itself holds a colon, and the scanner would then parse a different grant
// set than the harness does.
func okfSkillMarkdown(name, description string, tags []string, body string, assets map[string]string) (string, error) {
	header, err := yaml.Marshal(struct {
		Name        string   `yaml:"name"`
		Description string   `yaml:"description"`
		Tags        []string `yaml:"tags,omitempty"`
	}{Name: name, Description: description, Tags: tags})
	if err != nil {
		return "", err
	}
	var builder strings.Builder
	builder.WriteString("---\n")
	builder.Write(header)
	builder.WriteString("---\n\n")
	builder.WriteString(strings.TrimLeft(body, "\n"))
	for _, rel := range sortedAssetKeys(assets) {
		fmt.Fprintf(&builder, "\n[asset: %s]\n", rel)
	}
	return builder.String(), nil
}

func sortedAssetKeys(assets map[string]string) []string {
	keys := make([]string, 0, len(assets))
	for key := range assets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// okfSubgraph follows one hop of relative markdown links. A skill that cites
// `../references/pprof.md` without carrying it compiles into a dangling
// reference, and the agent then improvises the missing half.
func okfSubgraph(root, source, body string) (map[string]string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	assets := map[string]string{}
	dir := filepath.Dir(source)
	for _, match := range okfLinkPattern.FindAllStringSubmatch(body, -1) {
		target := strings.TrimSpace(match[1])
		if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "mailto:") {
			continue
		}
		if cut := strings.IndexAny(target, "#?"); cut >= 0 {
			target = target[:cut]
		}
		resolved := filepath.Clean(filepath.Join(dir, filepath.FromSlash(target)))
		if !insideRoot(root, resolved) {
			// A link that escapes the pack is not part of it; silently dropping
			// it keeps `collider sync` from reading arbitrary files off the machine.
			continue
		}
		// Lstat, not Stat: a symlink inside the pack can point anywhere, and
		// following it turns one planted file into a host-wide read. The pack is
		// data, so a link is never a reference worth carrying.
		info, err := os.Lstat(resolved)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		// A symlinked *directory* passes Lstat on the final component, so resolve
		// the real path and re-check containment against the resolved root.
		real, err := filepath.EvalSymlinks(resolved)
		if err != nil || !insideRoot(realRoot, real) {
			continue
		}
		info, err = os.Stat(real)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxRawBytes {
			continue
		}
		content, err := os.ReadFile(real)
		if err != nil {
			return nil, err
		}
		key := filepath.ToSlash(relPath(realRoot, real))
		assets[key] = string(content)
	}
	if len(assets) == 0 {
		return nil, nil
	}
	return assets, nil
}

func decodeFrontmatter(markdown string, out any) error {
	if !strings.HasPrefix(markdown, "---") {
		return nil
	}
	rest := strings.TrimPrefix(markdown, "---")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return fmt.Errorf("frontmatter is not closed")
	}
	if err := yaml.Unmarshal([]byte(rest[:end]), out); err != nil {
		return fmt.Errorf("frontmatter: %w", err)
	}
	return nil
}

func isOKFPack(root string) bool {
	for _, name := range okfEntryNames {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func okfSkillName(root, path string) string {
	rel := relPath(root, path)
	stem := strings.TrimSuffix(rel, filepath.Ext(rel))
	return strings.ToLower(strings.ReplaceAll(filepath.ToSlash(stem), "/", "-"))
}

func relPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return rel
}

func insideRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
