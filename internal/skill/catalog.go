// Package skill loads the skill catalog: upstream Base snapshots, local canonical
// skills and their frontmatter.
package skill

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// Skill is one candidate for collision: the upstream Base it was synced from plus
// the Local canonical file a patch lands on (empty when nothing local exists yet,
// which is what `adopt_upstream` creates).
//
// Base and UpstreamBody are two different snapshots of the same upstream skill. Base
// is the baseline recorded when the skill entered the catalog; UpstreamBody is the
// bytes the last `collider sync` fetched. They are equal until upstream publishes again,
// and the gap between them is the only evidence that can separate `upstream_upgrade`
// from `missing_guardrail`.
type Skill struct {
	Name         string   `json:"skill_name"`
	Scope        string   `json:"scope"` // global | project[:id]
	Upstream     string   `json:"upstream,omitempty"`
	BasePath     string   `json:"base_path,omitempty"`
	UpstreamPath string   `json:"upstream_path,omitempty"`
	LocalPath    string   `json:"local_path,omitempty"`
	Description  string   `json:"description,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	// Compatibility and Metadata mirror the specification's optional frontmatter so
	// the compiler can enforce their bounds. They are read only: compilation copies
	// the source bytes verbatim.
	Compatibility          string            `json:"compatibility,omitempty"`
	Metadata               map[string]string `json:"metadata,omitempty"`
	DisableModelInvocation bool              `json:"disable_model_invocation,omitempty"`
	Base                   string            `json:"-"`
	UpstreamBody           string            `json:"-"`
	Local                  string            `json:"-"`
	Body                   string            `json:"-"` // markdown without frontmatter, used by the compiler
	// Assets are the skill's companion files (references/, scripts/, …) keyed by
	// their slash path relative to SKILL.md. A skill that cites
	// references/checklist.md is broken if only SKILL.md reaches the target.
	Assets AssetSet `json:"assets,omitempty"`
	// AllowScripts is the upstream's explicit approval to ship executable
	// companion files. It travels on the skill because the compiler is where the
	// executable bit finally lands, and a warning printed during `collider sync` is
	// long gone by then.
	AllowScripts bool `json:"allow_scripts,omitempty"`
	Tokens       int  `json:"tokens"`
	HasLocal     bool `json:"has_local"`
}

// Target is the full markdown a patch lands on (frontmatter included, so
// update_frontmatter can rewrite it): the local canonical skill when one exists,
// otherwise the upstream Base (a new local skill is then created from it).
func (s Skill) Target() string {
	if s.Local != "" {
		return s.Local
	}
	return s.Base
}

// Frontmatter is the subset Memory Collider reads and writes.
type Frontmatter struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Tags        []string `yaml:"tags,omitempty"`
	// WhenToUse is not in the Claude Code spec, but harnesses surface it next to
	// the description when it is present, so it counts against the same shared
	// activation budget. Parsed (and preserved on rewrite) for that reason.
	WhenToUse string `yaml:"when_to_use,omitempty"`
	// Compatibility and Metadata are the Agent Skills specification's optional
	// fields, read here only so their bounds can be enforced before a skill is
	// compiled into someone else's tree. Compilation copies the file verbatim, so
	// parsing them never changes what lands on disk.
	Compatibility          string            `yaml:"compatibility,omitempty"`
	Metadata               map[string]string `yaml:"metadata,omitempty"`
	DisableModelInvocation bool              `yaml:"disable-model-invocation,omitempty"`
}

// WithFrontmatter copies the optional specification fields a compiler validates onto
// a hand-built Skill. Three call sites construct a Skill from parsed frontmatter
// (adopt, apply's rule target, the review screen) besides the two catalog loaders;
// a new specification field has to reach every one of them or its bound silently
// stops applying. The first attempt at this shipped the field on Skill and forgot
// the three hand-built sites, so `adopt` compiled a 501-character compatibility
// note the loader would have refused.
func (s Skill) WithFrontmatter(meta Frontmatter) Skill {
	s.Compatibility = meta.Compatibility
	s.Metadata = meta.Metadata
	s.DisableModelInvocation = meta.DisableModelInvocation
	return s
}

// Parse splits a SKILL.md into frontmatter and body.
func Parse(markdown string) (Frontmatter, string, error) {
	var meta Frontmatter
	if !strings.HasPrefix(markdown, "---") {
		return meta, markdown, nil
	}
	rest := strings.TrimPrefix(markdown, "---")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return meta, markdown, fmt.Errorf("frontmatter is not closed")
	}
	header := rest[:end]
	body := strings.TrimPrefix(rest[end+4:], "\n")
	if err := yaml.Unmarshal([]byte(header), &meta); err != nil {
		return meta, markdown, fmt.Errorf("frontmatter: %w", err)
	}
	// The specification types metadata as "a map from string keys to string
	// values". Decoding it a second time into map[string]any is what lets the
	// refusal name the offending key: yaml's own message says "cannot unmarshal
	// !!int into string" without ever naming the field, which tells an author
	// nothing they can act on.
	var raw struct {
		Metadata map[string]any `yaml:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(header), &raw); err != nil {
		return meta, markdown, fmt.Errorf("frontmatter: %w", err)
	}
	for key, value := range raw.Metadata {
		text, ok := value.(string)
		if !ok {
			return meta, markdown, fmt.Errorf("frontmatter metadata.%s must be a string (the specification types metadata as a map of string to string)", key)
		}
		if meta.Metadata == nil {
			meta.Metadata = map[string]string{}
		}
		meta.Metadata[key] = text
	}
	return meta, body, nil
}

// ParseExternal splits a third-party read-only upstream SKILL.md into
// frontmatter and body. Unlike Parse (which enforces strict Agent Skills spec
// string-only metadata for canonical skills we compile), ParseExternal
// tolerates benign nested YAML maps/lists inside optional metadata (such as
// openclaw or credits blocks used by real community skill packs) so benchmark
// triage does not silently drop valid upstream skills.
func ParseExternal(markdown string) (Frontmatter, string, error) {
	var meta Frontmatter
	if !strings.HasPrefix(markdown, "---") {
		return meta, markdown, nil
	}
	rest := strings.TrimPrefix(markdown, "---")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return meta, markdown, fmt.Errorf("frontmatter is not closed")
	}
	header := rest[:end]
	body := strings.TrimPrefix(rest[end+4:], "\n")
	var raw struct {
		Name                   string         `yaml:"name"`
		Description            string         `yaml:"description"`
		Tags                   []string       `yaml:"tags,omitempty"`
		WhenToUse              string         `yaml:"when_to_use,omitempty"`
		Compatibility          string         `yaml:"compatibility,omitempty"`
		Metadata               map[string]any `yaml:"metadata,omitempty"`
		DisableModelInvocation bool           `yaml:"disable-model-invocation,omitempty"`
	}
	if err := yaml.Unmarshal([]byte(header), &raw); err != nil {
		return meta, markdown, fmt.Errorf("frontmatter: %w", err)
	}
	meta.Name = raw.Name
	meta.Description = raw.Description
	meta.Tags = raw.Tags
	meta.WhenToUse = raw.WhenToUse
	meta.Compatibility = raw.Compatibility
	meta.DisableModelInvocation = raw.DisableModelInvocation
	for key, value := range raw.Metadata {
		if text, ok := value.(string); ok {
			if meta.Metadata == nil {
				meta.Metadata = map[string]string{}
			}
			meta.Metadata[key] = text
		}
	}
	return meta, body, nil
}

// NormalizeMetadataForCanonical flattens nested/non-string YAML values inside a
// third-party SKILL.md's optional `metadata` mapping into sorted Agent Skills
// spec-compliant string-to-string entries (dotted keys), leaving every other
// frontmatter key and the entire markdown body untouched. Already spec-compliant
// inputs are returned byte-for-byte with changed=false.
func NormalizeMetadataForCanonical(markdown string) (string, bool, error) {
	if _, _, err := Parse(markdown); err == nil {
		return markdown, false, nil
	} else if !strings.HasPrefix(markdown, "---") {
		return markdown, false, err
	} else if _, _, extErr := ParseExternal(markdown); extErr != nil {
		return markdown, false, err
	}

	rest := strings.TrimPrefix(markdown, "---")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return markdown, false, fmt.Errorf("frontmatter is not closed")
	}
	header := rest[:end]
	tail := rest[end:]

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(header), &doc); err != nil {
		return markdown, false, fmt.Errorf("frontmatter: %w", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		_, _, err := Parse(markdown)
		return markdown, false, err
	}
	root := doc.Content[0]
	metaIdx := -1
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "metadata" {
			metaIdx = i + 1
			break
		}
	}
	if metaIdx < 0 || root.Content[metaIdx].Kind != yaml.MappingNode {
		_, _, err := Parse(markdown)
		return markdown, false, err
	}

	var rawMeta map[string]any
	if err := root.Content[metaIdx].Decode(&rawMeta); err != nil {
		return markdown, false, fmt.Errorf("frontmatter metadata: %w", err)
	}
	flat := map[string]string{}
	flattenMetadataMap("", rawMeta, flat)

	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	newMetaNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, k := range keys {
		newMetaNode.Content = append(newMetaNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: flat[k]},
		)
	}
	root.Content[metaIdx] = newMetaNode

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return markdown, false, fmt.Errorf("encode normalized frontmatter: %w", err)
	}
	_ = enc.Close()

	normalized := "---\n" + strings.TrimRight(buf.String(), "\n") + tail
	if _, _, err := Parse(normalized); err != nil {
		return markdown, false, err
	}
	return normalized, true, nil
}

func flattenMetadataMap(prefix string, m map[string]any, out map[string]string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		flattenMetadataValue(fullKey, m[k], out)
	}
}

func flattenMetadataValue(key string, v any, out map[string]string) {
	switch val := v.(type) {
	case nil:
		return
	case string:
		out[key] = val
	case bool, int, int64, uint64, float64:
		out[key] = fmt.Sprint(val)
	case map[string]any:
		flattenMetadataMap(key, val, out)
	case []any:
		if len(val) == 0 {
			return
		}
		allScalar := true
		parts := make([]string, 0, len(val))
		for _, elem := range val {
			switch e := elem.(type) {
			case string:
				parts = append(parts, e)
			case bool, int, int64, uint64, float64:
				parts = append(parts, fmt.Sprint(e))
			default:
				allScalar = false
			}
		}
		if allScalar {
			out[key] = strings.Join(parts, ", ")
			return
		}
		for i, elem := range val {
			flattenMetadataValue(key+"."+strconv.Itoa(i), elem, out)
		}
	default:
		out[key] = fmt.Sprint(val)
	}
}

// LoadBases reads every Base snapshot written by `collider sync`.
func LoadBases(home string) ([]Skill, error) {
	root := filepath.Join(home, "cache", "bases")
	upstreams, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var skills []Skill
	for _, upstream := range upstreams {
		if !upstream.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, upstream.Name()))
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(root, upstream.Name(), entry.Name(), "SKILL.md")
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			meta, body, err := ParseExternal(string(raw))
			if err != nil {
				continue
			}
			name := meta.Name
			if name == "" {
				name = entry.Name()
			}
			item := Skill{
				Name:        name,
				Scope:       "global",
				Upstream:    upstream.Name(),
				BasePath:    path,
				Description: meta.Description,
				Tags:        meta.Tags,
				Base:        string(raw),
				Body:        body,
				Assets:      LoadAssetSet(filepath.Dir(path)),
				Tokens:      estimate(body),
			}.WithFrontmatter(meta)
			// The Upstream snapshot is optional: an install that predates it, or a
			// cache seeded by hand, still collides — against Base alone, which is
			// exactly what it did before the split.
			fetchedPath := filepath.Join(home, "cache", "fetched", upstream.Name(), entry.Name(), "SKILL.md")
			if fetched, err := os.ReadFile(fetchedPath); err == nil {
				item.UpstreamPath = fetchedPath
				item.UpstreamBody = string(fetched)
			}
			skills = append(skills, item)
		}
	}
	sort.Slice(skills, func(i, j int) bool {
		if skills[i].Name != skills[j].Name {
			return skills[i].Name < skills[j].Name
		}
		return skills[i].Upstream < skills[j].Upstream
	})
	return skills, nil
}

// CanonicalDir is where a scope's hand-maintained skills live. The scope string
// is not a path: "project:go-crawler" means canonical/projects/go-crawler, which
// is why this mapping lives in one function instead of at every call site.
func CanonicalDir(home, scope string) string {
	if id, ok := config.ProjectID(config.NormalizeScope(scope)); ok {
		return filepath.Join(home, "canonical", "projects", id)
	}
	return filepath.Join(home, "canonical", "global")
}

// CanonicalScopes lists every scope that holds a canonical skill directory on
// disk, global first, projects sorted. AttachLocal uses it so a project skill is
// in the catalog even when no upstream base ever mentioned that project.
func CanonicalScopes(home string) []string {
	scopes := []string{"global"}
	entries, err := os.ReadDir(filepath.Join(home, "canonical", "projects"))
	if err != nil {
		return scopes
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() {
			ids = append(ids, entry.Name())
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		scopes = append(scopes, config.ScopeForProject(id))
	}
	return scopes
}

// LoadCanonical reads hand-maintained skills from canonical/<scope>.
func LoadCanonical(home, scope string) ([]Skill, error) {
	root := CanonicalDir(home, scope)
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var skills []Skill
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(root, entry.Name(), "SKILL.md")
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		meta, body, err := Parse(string(raw))
		if err != nil {
			continue
		}
		name := meta.Name
		if name == "" {
			name = entry.Name()
		}
		skills = append(skills, Skill{
			Name:        name,
			Scope:       scope,
			LocalPath:   path,
			Description: meta.Description,
			Tags:        meta.Tags,
			Local:       string(raw),
			Body:        body,
			Tokens:      estimate(body),
			HasLocal:    true,
			Assets:      LoadAssetSet(filepath.Dir(path)),
		}.WithFrontmatter(meta))
	}
	return skills, nil
}

// AttachLocal folds canonical skills into their upstream-Base twin, so one entry
// carries both sides of the diff. A canonical skill with no upstream stays as is.
func AttachLocal(home string, catalog []Skill) ([]Skill, error) {
	localByScope := map[string][]Skill{}
	known := map[string]bool{}
	for _, scope := range CanonicalScopes(home) {
		known[scope] = true
	}
	for _, entry := range catalog {
		known[config.NormalizeScope(entry.Scope)] = true
	}
	var scopes []string
	for scope := range known {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	for _, scope := range scopes {
		loaded, err := LoadCanonical(home, scope)
		if err != nil {
			return nil, err
		}
		localByScope[scope] = loaded
	}

	merged := make([]Skill, 0, len(catalog))
	claimed := map[string]bool{}
	for _, base := range catalog {
		scope := config.NormalizeScope(base.Scope)
		key := scope + "\x00" + base.Name
		for _, local := range localByScope[scope] {
			if local.Name != base.Name {
				continue
			}
			claimed[key] = true
			base.Scope = scope
			base.Local = local.Local
			base.LocalPath = local.LocalPath
			base.Body = local.Body
			base.HasLocal = true
			base.Tokens = estimate(local.Local)
			// Local assets win: a hand-maintained references/ file is the one the
			// reviewer edited, and overwriting it with the upstream copy would
			// silently undo their work on the next sync.
			base.Assets = base.Assets.Merge(LoadAssetSet(filepath.Dir(local.LocalPath)))
			break
		}
		merged = append(merged, base)
	}
	for scope, locals := range localByScope {
		for _, local := range locals {
			if claimed[scope+"\x00"+local.Name] {
				continue
			}
			merged = append(merged, local)
		}
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Name < merged[j].Name })
	return merged, nil
}

// Recall ranks candidates for one friction cluster by lexical overlap plus tag
// hits. It is deliberately cheap: Stage 2 decides, recall only narrows.
func Recall(text string, tags []string, catalog []Skill, topK int) []Skill {
	if topK <= 0 {
		topK = 3
	}
	query := strings.ToLower(text + " " + strings.Join(tags, " "))
	type scored struct {
		skill Skill
		score float64
	}
	var ranked []scored
	for _, candidate := range catalog {
		haystack := strings.ToLower(candidate.Name + " " + candidate.Description + " " + strings.Join(candidate.Tags, " ") + " " + candidate.Target())
		score := 0.0
		for _, word := range keywords(query) {
			if strings.Contains(haystack, word) {
				score += 1
			}
		}
		for _, tag := range tags {
			for _, candidateTag := range candidate.Tags {
				if strings.EqualFold(tag, candidateTag) {
					score += 2
				}
			}
		}
		if score > 0 {
			ranked = append(ranked, scored{candidate, score})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].skill.Name < ranked[j].skill.Name
	})
	out := make([]Skill, 0, topK)
	for i := 0; i < len(ranked) && i < topK; i++ {
		out = append(out, ranked[i].skill)
	}
	return out
}

// keywords keeps CJK bigrams and latin words longer than two runes.
func keywords(text string) []string {
	var words []string
	var runes []rune
	flush := func() {
		if len(runes) < 2 {
			runes = nil
			return
		}
		token := string(runes)
		words = append(words, token)
		// `verification_skipped` and `systematic-debugging` are identifiers, not words:
		// without their parts a friction category can never match the `verification`
		// tag it names. phase0's tokenize_bilingual splits the same way.
		for _, part := range strings.FieldsFunc(token, func(r rune) bool { return r == '-' || r == '_' }) {
			if len(part) >= 2 && part != token {
				words = append(words, part)
			}
		}
		runes = nil
	}
	var cjk []rune
	flushCJK := func() {
		for i := 0; i+1 < len(cjk); i++ {
			words = append(words, string(cjk[i:i+2]))
		}
		cjk = nil
	}
	for _, r := range text {
		switch {
		case r >= 0x4e00 && r <= 0x9fff:
			flush()
			cjk = append(cjk, r)
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '+' || r == '#':
			flushCJK()
			runes = append(runes, r)
		default:
			flush()
			flushCJK()
		}
	}
	flush()
	flushCJK()
	return words
}

func estimate(body string) int {
	return len([]rune(body))/3 + 1
}

// Fingerprint is the identity of an upstream body: the same text hashes the same
// everywhere, so a decision recorded during `collider collide` can be compared against a
// later `collider sync` without storing the body itself. Hex, not base64, because it is
// written into a JSONL ledger a human reads.
func Fingerprint(base string) string {
	sum := sha256.Sum256([]byte(base))
	return hex.EncodeToString(sum[:])
}
