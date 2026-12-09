// Package subgraph implements Subgraph OKF export, multi-harness adapter
// packaging, and peer OKF vs local community diffing.
package subgraph

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// ErrHygieneViolation is returned fail-closed when unredacted secrets or
// private local paths remain after scrubbing.
var ErrHygieneViolation = errors.New("public-hygiene check failed: private path or secret token detected")

// ExportOptions controls how a GraphSnapshot slice is exported into an OKF bundle.
type ExportOptions struct {
	SpaceID         string
	Community       string
	Label           string
	Entity          string
	OutDir          string
	Adapters        bool
	RedactionEngine *redact.Engine
	KnownProjects   []string
	CanonicalSkills []skill.Skill
}

// ExportResult summarizes one Subgraph OKF export run.
type ExportResult struct {
	OutDir       string       `json:"out_dir"`
	SpaceID      string       `json:"space_id"`
	Communities  int          `json:"communities"`
	Crystals     int          `json:"crystals"`
	Procedures   int          `json:"procedures"`
	Skills       int          `json:"skills"`
	AdapterFiles []string     `json:"adapter_files,omitempty"`
	FilesWritten []string     `json:"files_written"`
	Redaction    redact.Stats `json:"redaction"`
}

var (
	rePrivateUserPath = regexp.MustCompile(`(?i)(?:/Users/[A-Za-z0-9._-]+/[^\s` + "`" + `"'()]*|/home/[A-Za-z0-9._-]+/[^\s` + "`" + `"'()]*|[A-Z]:\\Users\\[^\s` + "`" + `"'()]*)`)
	reResidualSecret  = regexp.MustCompile(`(?:sk-[A-Za-z0-9_-]{20,}|ghp_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16}|-----BEGIN [A-Z ]+ PRIVATE KEY-----)`)
	reSlugClean       = regexp.MustCompile(`[^a-z0-9]+`)
)

// CheckPublicHygiene fails closed if any unredacted secret or private home path
// remains in text destined for an exported OKF bundle.
func CheckPublicHygiene(text string) []string {
	var hits []string
	if m := reResidualSecret.FindString(text); m != "" {
		hits = append(hits, "secret_token")
	}
	if m := rePrivateUserPath.FindString(text); m != "" {
		hits = append(hits, "private_path:"+m)
	}
	return hits
}

// Export slices a GraphSnapshot, runs mandatory L1/L2 redaction and private-path
// scrubbing, verifies fail-closed public hygiene, writes a self-contained OKF
// bundle to opts.OutDir, and optionally compiles multi-harness adapters.
func Export(snap mem.GraphSnapshot, opts ExportOptions) (ExportResult, error) {
	if strings.TrimSpace(opts.OutDir) == "" {
		return ExportResult{}, errors.New("subgraph export: OutDir is required")
	}

	sliced := sliceSnapshot(snap, opts.Community, opts.Label, opts.Entity)

	engine := opts.RedactionEngine
	if engine == nil {
		var err error
		engine, err = redact.New(redact.Options{})
		if err != nil {
			return ExportResult{}, fmt.Errorf("init redaction engine: %w", err)
		}
	}

	var stats redact.Stats
	redacted := mem.RedactGraphSnapshot(engine, sliced, &stats)
	redacted = scrubSnapshotPaths(redacted, opts.KnownProjects)

	// Build all bundle files in memory first so fail-closed hygiene checks
	// guarantee zero bytes hit disk if any violation remains.
	files := map[string][]byte{}
	var compiledSkills []skill.Skill
	procCount := 0
	crysCount := 0
	skillCount := 0

	// 1. Export crystals: procedural crystals go to procedures/ (ingested as skills
	//    by upstream.LoadOKF), conceptual/fact crystals go to crystals/.
	for i, c := range redacted.Crystals {
		slug := makeSlug(c.Title, fmt.Sprintf("crystal-%d", i+1))
		unitType := strings.ToLower(strings.TrimSpace(c.UnitType))
		isProc := unitType == "procedure" || unitType == "playbook" || unitType == "guardrail" || unitType == "rule" || unitType == ""
		okfType := "crystal"
		relPath := filepath.Join("crystals", slug+".md")
		if isProc {
			okfType = "procedure"
			relPath = filepath.Join("procedures", slug+".md")
			procCount++
		} else {
			crysCount++
		}
		prov := fmt.Sprintf("crystal:%s", c.ID)
		if c.SpaceID != "" {
			prov = fmt.Sprintf("space:%s/crystal:%s", c.SpaceID, c.ID)
		}
		trust := "curated"
		if c.Importance >= 0.8 {
			trust = "high"
		}
		md := renderOKFNote(slug, c.Title, okfType, firstSentence(c.Body, c.Title), prov, trust, c.Body)
		if hits := CheckPublicHygiene(md); len(hits) > 0 {
			return ExportResult{}, fmt.Errorf("%w (%s): %s", ErrHygieneViolation, relPath, strings.Join(hits, ", "))
		}
		files[relPath] = []byte(md)
		if isProc {
			meta, body, err := skill.Parse(md)
			if err == nil {
				compiledSkills = append(compiledSkills, skill.Skill{
					Name:        slug,
					Scope:       "global",
					Description: meta.Description,
					Local:       md,
					Body:        body,
					HasLocal:    true,
				}.WithFrontmatter(meta))
			}
		}
	}

	// 2. Export optional matching canonical skills under skills/<slug>/SKILL.md.
	for _, sk := range opts.CanonicalSkills {
		raw := sk.Target()
		if strings.TrimSpace(raw) == "" {
			continue
		}
		masked, st := engine.Redact(raw)
		stats.Add(st)
		masked = scrubPrivateText(masked, opts.KnownProjects)
		if hits := CheckPublicHygiene(masked); len(hits) > 0 {
			return ExportResult{}, fmt.Errorf("%w (skill %s): %s", ErrHygieneViolation, sk.Name, strings.Join(hits, ", "))
		}
		slug := makeSlug(sk.Name, "skill")
		relPath := filepath.Join("skills", slug, "SKILL.md")
		// Ensure OKF procedural frontmatter so LoadOKF picks it up cleanly.
		okfMD := ensureOKFSkillFrontmatter(slug, sk.Description, masked)
		files[relPath] = []byte(okfMD)
		skillCount++
		if meta, body, err := skill.Parse(okfMD); err == nil {
			compiledSkills = append(compiledSkills, skill.Skill{
				Name:        slug,
				Scope:       "global",
				Description: meta.Description,
				Local:       okfMD,
				Body:        body,
				HasLocal:    true,
			}.WithFrontmatter(meta))
		}
	}

	// 3. Render root index.md manifest.
	indexMD := renderOKFIndex(redacted, files)
	if hits := CheckPublicHygiene(indexMD); len(hits) > 0 {
		return ExportResult{}, fmt.Errorf("%w (index.md): %s", ErrHygieneViolation, strings.Join(hits, ", "))
	}
	files["index.md"] = []byte(indexMD)

	// 4. Write bundle files atomically.
	if err := os.MkdirAll(opts.OutDir, 0o700); err != nil {
		return ExportResult{}, err
	}
	var written []string
	for _, rel := range sortedMapKeys(files) {
		dest := filepath.Join(opts.OutDir, rel)
		if err := paths.WriteFile(dest, files[rel], 0o600); err != nil {
			return ExportResult{}, err
		}
		written = append(written, rel)
	}

	// 5. Optional multi-harness adapter compilation (.claude/skills, .cursor/rules, AGENTS.md).
	var adapterFiles []string
	if opts.Adapters && len(compiledSkills) > 0 {
		adaptersRoot := filepath.Join(opts.OutDir, "adapters")
		targets := []config.ResolvedTarget{
			{Target: config.Target{Type: "claude_code", Path: filepath.Join(adaptersRoot, ".claude", "skills")}, Scope: "global"},
			{Target: config.Target{Type: "cursor", Path: filepath.Join(adaptersRoot, ".cursor", "rules")}, Scope: "global"},
			{Target: config.Target{Type: "agents_md", Path: filepath.Join(adaptersRoot, "AGENTS.md")}, Scope: "global"},
		}
		pending := map[string][]byte{}
		readPending := func(path string) ([]byte, error) {
			if data, ok := pending[path]; ok {
				return data, nil
			}
			return os.ReadFile(path)
		}
		seenAdapters := map[string]bool{}
		for _, sk := range compiledSkills {
			for _, target := range targets {
				plans, err := compile.PlanWithin(sk, target, readPending)
				if err != nil {
					continue
				}
				for _, plan := range plans {
					if plan.Action == compile.ActionRefuse || plan.Action == compile.ActionSkip {
						continue
					}
					if err := paths.WriteFile(plan.Path, plan.Content, 0o600); err != nil {
						return ExportResult{}, err
					}
					pending[plan.Path] = plan.Content
					if rel, err := filepath.Rel(opts.OutDir, plan.Path); err == nil {
						slashRel := filepath.ToSlash(rel)
						if !seenAdapters[slashRel] {
							seenAdapters[slashRel] = true
							adapterFiles = append(adapterFiles, slashRel)
						}
					}
				}
			}
		}
		sort.Strings(adapterFiles)
	}

	return ExportResult{
		OutDir:       opts.OutDir,
		SpaceID:      redacted.SpaceID,
		Communities:  len(redacted.Communities),
		Crystals:     crysCount,
		Procedures:   procCount,
		Skills:       skillCount,
		AdapterFiles: adapterFiles,
		FilesWritten: written,
		Redaction:    stats,
	}, nil
}

func sliceSnapshot(snap mem.GraphSnapshot, community, label, entity string) mem.GraphSnapshot {
	commFilter := strings.ToLower(strings.TrimSpace(community))
	labelFilter := strings.ToLower(strings.TrimSpace(label))
	entityFilter := strings.ToLower(strings.TrimSpace(entity))
	if commFilter == "" && labelFilter == "" && entityFilter == "" {
		return snap
	}

	out := mem.GraphSnapshot{
		SpaceID:          snap.SpaceID,
		Degraded:         snap.Degraded,
		UnsupportedTools: snap.UnsupportedTools,
		Warnings:         snap.Warnings,
	}

	matchedCommIDs := map[string]bool{}
	matchedTerms := map[string]bool{}
	for _, c := range snap.Communities {
		hit := false
		if commFilter != "" && (strings.EqualFold(c.ID, commFilter) || strings.Contains(strings.ToLower(c.Name), commFilter)) {
			hit = true
		}
		if entityFilter != "" && (strings.Contains(strings.ToLower(c.Summary), entityFilter) || containsFold(c.KeyMembers, entityFilter)) {
			hit = true
		}
		if labelFilter != "" && (strings.Contains(strings.ToLower(c.Name), labelFilter) || strings.Contains(strings.ToLower(c.Summary), labelFilter)) {
			hit = true
		}
		if hit {
			out.Communities = append(out.Communities, c)
			matchedCommIDs[strings.ToLower(c.ID)] = true
			addMatchedWords(matchedTerms, c.Name)
			addMatchedWords(matchedTerms, c.Summary)
			for _, km := range c.KeyMembers {
				addMatchedWords(matchedTerms, km)
			}
		}
	}

	for _, b := range snap.Bridges {
		if (commFilter != "" && matchedCommIDs[strings.ToLower(b.CommunityID)]) ||
			(entityFilter != "" && strings.Contains(strings.ToLower(b.Name), entityFilter)) ||
			(labelFilter != "" && strings.Contains(strings.ToLower(b.Name), labelFilter)) {
			out.Bridges = append(out.Bridges, b)
			addMatchedWords(matchedTerms, b.Name)
		}
	}

	if len(out.Communities) == len(snap.Communities) && len(out.Communities) > 0 && labelFilter == "" && entityFilter == "" {
		out.Crystals = append(out.Crystals, snap.Crystals...)
		return out
	}

	for _, c := range snap.Crystals {
		text := strings.ToLower(c.Title + " " + c.Body)
		hit := false
		if commFilter != "" && strings.Contains(text, commFilter) {
			hit = true
		}
		if labelFilter != "" && strings.Contains(text, labelFilter) {
			hit = true
		}
		if entityFilter != "" && strings.Contains(text, entityFilter) {
			hit = true
		}
		for term := range matchedTerms {
			if len(term) >= 4 && strings.Contains(text, term) {
				hit = true
				break
			}
		}
		if hit {
			out.Crystals = append(out.Crystals, c)
		}
	}

	return out
}

func addMatchedWords(dst map[string]bool, s string) {
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		if len(w) >= 4 {
			dst[w] = true
		}
	}
}

func scrubSnapshotPaths(snap mem.GraphSnapshot, knownProjects []string) mem.GraphSnapshot {
	out := snap
	out.Communities = make([]mem.Community, len(snap.Communities))
	for i, c := range snap.Communities {
		c.Summary = scrubPrivateText(c.Summary, knownProjects)
		out.Communities[i] = c
	}
	out.Crystals = make([]mem.Crystal, len(snap.Crystals))
	for i, c := range snap.Crystals {
		c.Title = scrubPrivateText(c.Title, knownProjects)
		c.Body = scrubPrivateText(c.Body, knownProjects)
		out.Crystals[i] = c
	}
	return out
}

func scrubPrivateText(text string, knownProjects []string) string {
	cleaned := rePrivateUserPath.ReplaceAllString(text, "<REDACTED_PATH>")
	for _, proj := range knownProjects {
		p := strings.TrimSpace(proj)
		if len(p) < 3 {
			continue
		}
		pat := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(p) + `\b`)
		cleaned = pat.ReplaceAllString(cleaned, "<PROJECT>")
	}
	return cleaned
}

func renderOKFNote(slug, title, okfType, description, provenance, trust, body string) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", yamlStr(slug))
	fmt.Fprintf(&b, "title: %s\n", yamlStr(title))
	fmt.Fprintf(&b, "type: %s\n", okfType)
	b.WriteString("status: active\n")
	fmt.Fprintf(&b, "description: %s\n", yamlStr(description))
	if provenance != "" {
		fmt.Fprintf(&b, "provenance: %s\n", yamlStr(provenance))
	}
	if trust != "" {
		fmt.Fprintf(&b, "trust: %s\n", yamlStr(trust))
	}
	b.WriteString("---\n\n")
	fmt.Fprintf(&b, "# %s\n\n%s\n", title, strings.TrimSpace(body))
	return b.String()
}

func ensureOKFSkillFrontmatter(slug, desc, raw string) string {
	meta, body, err := skill.Parse(raw)
	if err != nil {
		return renderOKFNote(slug, slug, "guardrail", desc, "canonical:"+slug, "curated", raw)
	}
	if meta.Name == "" {
		meta.Name = slug
	}
	if meta.Description == "" {
		meta.Description = desc
	}
	return renderOKFNote(meta.Name, meta.Name, "guardrail", meta.Description, "canonical:"+meta.Name, "curated", body)
}

func renderOKFIndex(snap mem.GraphSnapshot, files map[string][]byte) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", yamlStr("subgraph-"+makeSlug(snap.SpaceID, "default")))
	b.WriteString("type: index\n")
	b.WriteString("status: active\n")
	fmt.Fprintf(&b, "space_id: %s\n", yamlStr(snap.SpaceID))
	fmt.Fprintf(&b, "exported_at: %s\n", yamlStr(time.Now().UTC().Format(time.RFC3339)))
	b.WriteString("---\n\n")
	fmt.Fprintf(&b, "# Subgraph OKF Bundle (`%s`)\n\n", snap.SpaceID)
	if len(snap.Communities) > 0 {
		b.WriteString("## Communities\n\n")
		for _, c := range snap.Communities {
			fmt.Fprintf(&b, "- **%s** (`%s`): %s\n", c.Name, c.ID, c.Summary)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Notes\n\n")
	for _, rel := range sortedMapKeys(files) {
		fmt.Fprintf(&b, "- [%s](%s)\n", rel, filepath.ToSlash(rel))
	}
	return b.String()
}

func makeSlug(s, fallback string) string {
	cleaned := strings.Trim(reSlugClean.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-"), "-")
	if cleaned == "" {
		return fallback
	}
	if len(cleaned) > 64 {
		cleaned = strings.TrimRight(cleaned[:64], "-")
	}
	return cleaned
}

func firstSentence(body, fallback string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(body)), " ")
	if clean == "" {
		return fallback
	}
	if idx := strings.IndexAny(clean, ".。!?"); idx > 10 && idx < 180 {
		return clean[:idx+1]
	}
	runes := []rune(clean)
	if len(runes) > 160 {
		return string(runes[:160]) + "..."
	}
	return clean
}

func containsFold(items []string, needle string) bool {
	for _, it := range items {
		if strings.Contains(strings.ToLower(it), needle) {
			return true
		}
	}
	return false
}

func sortedMapKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func yamlStr(s string) string {
	esc := strings.ReplaceAll(s, `\`, `\\`)
	esc = strings.ReplaceAll(esc, `"`, `\"`)
	esc = strings.ReplaceAll(esc, "\n", " ")
	return `"` + esc + `"`
}
