// Package patch applies structured patch operations to SKILL.md text.
// Line-number diffs are never accepted: a wrong line range corrupts the file,
// so every change is expressed as an anchored operation (设计规格 FR-D4).
package patch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Preserve markers fence the user's local constraints. A patch that edits inside
// one, or deletes a marker, is rejected.
const (
	PreserveStart = "<!-- memory-collider:preserve:start -->"
	PreserveEnd   = "<!-- memory-collider:preserve:end -->"
)

// OverrideHeading is the second way to declare a read-only zone, and the one a
// human is more likely to type: `## Local Overrides` protects its own body
// without any HTML comment. 需求规格 §5.3 offers both spellings, so
// a user who writes the heading — not the marker — must get the same guarantee.
const OverrideHeading = "Local Overrides"

// CompanionPrefix is the only directory a patch may create files in. A skill is
// one file plus reference docs it links to, so splitting a too-long SKILL.md is
// a real edit; anything else is a patch reaching outside the skill it was asked
// to improve.
const CompanionPrefix = "references/"

// Op is one structured edit.
//
// The field names are the prompt's, not Go's preference: stage2_collider.md is
// the contract a model reads and phase0/collider_proto/patcher.py is the reference
// implementation that already speaks it. Renaming a key here silently turns
// every model reply into an empty op, which the gatekeeper then rejects as
// `patch_apply_failed` — a whole run's patches lost to a spelling.
type Op struct {
	Op             string         `json:"op" yaml:"op"`
	File           string         `json:"file,omitempty" yaml:"file,omitempty"`
	SectionHeading string         `json:"section_heading,omitempty" yaml:"section_heading,omitempty"`
	AfterHeading   string         `json:"after_heading,omitempty" yaml:"after_heading,omitempty"`
	Heading        string         `json:"heading,omitempty" yaml:"heading,omitempty"`
	Content        string         `json:"content,omitempty" yaml:"content,omitempty"`
	Search         string         `json:"search,omitempty" yaml:"search,omitempty"`
	Replace        string         `json:"replace,omitempty" yaml:"replace,omitempty"`
	Updates        map[string]any `json:"updates,omitempty" yaml:"updates,omitempty"`
}

// FileName is the skill body a patch edits when it names no file.
const FileName = "SKILL.md"

// Ops supported in v0.1.
var Ops = map[string]bool{
	"create_file":          true,
	"update_frontmatter":   true,
	"append_to_section":    true,
	"prepend_to_section":   true,
	"insert_section_after": true,
	"replace_block":        true,
	"delete_block":         true,
}

// Result carries the patched text and what the gatekeeper needs to judge it.
//
// Files holds companion files the patch asked to create, keyed by their path
// inside the skill directory (`references/foo.md`). They are separate entries
// rather than one concatenated blob because `collider apply` must write them next to
// the skill, and a reviewer has to see each one as its own file.
type Result struct {
	Content  string
	Files    map[string]string
	Diff     string
	Warnings []string
	BaseHash string
}

// Apply runs every op in order against base, refusing anything that would touch a
// preserve block. applyAll reports failures instead of silently skipping them.
func Apply(base string, ops []Op) (Result, error) {
	result := Result{Content: base, BaseHash: Hash(base)}
	if len(ops) == 0 {
		return result, fmt.Errorf("no patch ops")
	}
	for i, op := range ops {
		if !Ops[op.Op] {
			return result, fmt.Errorf("op[%d]: unsupported op %q", i, op.Op)
		}
		if err := guardFile(op); err != nil {
			return result, fmt.Errorf("op[%d]: %w", i, err)
		}
		if err := guardPreserve(op); err != nil {
			return result, fmt.Errorf("op[%d]: %w", i, err)
		}
		if CompanionFile(op.File) {
			if err := applyCompanion(&result, op); err != nil {
				return result, fmt.Errorf("op[%d] %s: %w", i, op.Op, err)
			}
			continue
		}
		if overlapsPreserve(result.Content, op.Search) {
			return result, fmt.Errorf("op[%d]: search text lies inside a preserve block", i)
		}
		next, err := applyOne(result.Content, op)
		if err != nil {
			return result, fmt.Errorf("op[%d] %s: %w", i, op.Op, err)
		}
		if next == result.Content {
			return result, fmt.Errorf("op[%d] %s: no change (anchor not found or already applied)", i, op.Op)
		}
		result.Content = next
	}
	if err := checkPreserveIntact(base, result.Content); err != nil {
		return result, err
	}
	result.Diff = Diff(base, result.Content)
	for _, rel := range sortedFiles(result.Files) {
		result.Diff += UnifiedDiff(rel, "", result.Files[rel])
	}
	return result, nil
}

// applyCompanion handles the one op that makes sense for a file the skill does
// not have yet. Editing a reference doc that already exists is a different
// feature — `collider apply` would have to read it first and carry a hash for the
// optimistic lock — so it is refused by name rather than half-done.
func applyCompanion(result *Result, op Op) error {
	if op.Op != "create_file" {
		return fmt.Errorf("%s is not supported for %s; companion files are created, not edited", op.Op, op.File)
	}
	content := op.Content
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("create_file needs content")
	}
	if result.Files == nil {
		result.Files = map[string]string{}
	}
	if _, taken := result.Files[op.File]; taken {
		return fmt.Errorf("create_file names %s twice", op.File)
	}
	result.Files[op.File] = content
	return nil
}

func sortedFiles(files map[string]string) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// CompanionFile reports whether a patch is aimed at a reference document rather
// than the skill body. Only `references/<name>.md` qualifies: the path has to
// stay inside the skill directory, and `.md` because these are documents an
// agent reads, not scripts — a patch that could write `scripts/` would be a
// patch that could install code without the approval gate compile enforces.
func CompanionFile(name string) bool {
	if !strings.HasPrefix(name, CompanionPrefix) {
		return false
	}
	rest := strings.TrimPrefix(name, CompanionPrefix)
	if rest == "" || strings.ContainsAny(rest, "/\\") || strings.Contains(rest, "..") {
		return false
	}
	return strings.HasSuffix(rest, ".md")
}

// guardFile keeps a patch honest about which file it edits. A skill is its body
// plus the reference documents it links to; an op naming anything else is a
// misunderstanding worth refusing.
func guardFile(op Op) error {
	if op.File == "" || op.File == FileName || CompanionFile(op.File) {
		return nil
	}
	return fmt.Errorf("unsupported file %q (a skill is %s plus %s<name>.md)", op.File, FileName, CompanionPrefix)
}

func guardPreserve(op Op) error {
	needles := []string{op.Search, op.Content, op.Replace, op.SectionHeading, op.Heading, op.AfterHeading}
	for key, value := range op.Updates {
		needles = append(needles, key, fmt.Sprint(value))
	}
	for _, needle := range needles {
		if strings.Contains(needle, "memory-collider:preserve") {
			return fmt.Errorf("patch touches a preserve block")
		}
	}
	return nil
}

// preserveSpans lists every byte range a patch may not touch: the marker-fenced
// blocks and the body of `## Local Overrides`, merged so a heading inside a
// marker block is not counted twice.
func preserveSpans(content string) []span {
	return mergeSpans(markerSpans(content), overrideSpans(content))
}

// span is one protected byte range, [start, end).
type span [2]int

// markerSpans lists the byte ranges covered by preserve markers, inclusive.
func markerSpans(content string) []span {
	var spans []span
	offset := 0
	for {
		startRel := strings.Index(content[offset:], PreserveStart)
		if startRel < 0 {
			return spans
		}
		start := offset + startRel
		endRel := strings.Index(content[start:], PreserveEnd)
		if endRel < 0 {
			return append(spans, span{start, len(content)})
		}
		end := start + endRel + len(PreserveEnd)
		spans = append(spans, span{start, end})
		offset = end
	}
}

// overrideSpans lists the body of every `## Local Overrides` section, heading
// included, so the heading itself cannot be renamed or deleted by a patch that
// then claims the body is gone with it.
func overrideSpans(content string) []span {
	lines := strings.SplitAfter(content, "\n")
	var spans []span
	var fence fences
	offset, start, depth := 0, -1, 0
	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\n")
		if !fence.feed(trimmed) {
			if level, ok := headingLevel(trimmed); ok {
				if start >= 0 && level <= depth {
					spans = append(spans, span{start, offset})
					start = -1
				}
				if start < 0 && isOverrideHeading(trimmed, level) {
					start, depth = offset, level
				}
			}
		}
		offset += len(line)
	}
	if start >= 0 {
		spans = append(spans, span{start, len(content)})
	}
	return spans
}

// isOverrideHeading matches the heading that declares a protected zone, in
// either language the docs use. Case and trailing punctuation are ignored
// because a user typing `## Local Overrides:` still means the same thing.
func isOverrideHeading(line string, level int) bool {
	title := strings.TrimSpace(strings.TrimLeft(line, "#"))
	title = strings.TrimRight(title, ":：")
	title = strings.ToLower(strings.TrimSpace(title))
	return title == "local overrides" || title == "本地覆盖"
}

// IsOverrideHeading reports whether a markdown heading line declares a
// read-only local override section ("Local Overrides" or "本地覆盖", ignoring
// case and trailing punctuation).
func IsOverrideHeading(line string) bool {
	trimmed := strings.TrimSpace(line)
	level, ok := headingLevel(trimmed)
	if !ok {
		return false
	}
	return isOverrideHeading(trimmed, level)
}

// mergeSpans unions the span lists and folds the overlapping ranges, so the
// callers below see one sorted list of disjoint protected zones.
func mergeSpans(lists ...[]span) []span {
	var all []span
	for _, list := range lists {
		all = append(all, list...)
	}
	if len(all) == 0 {
		return nil
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i][0] != all[j][0] {
			return all[i][0] < all[j][0]
		}
		return all[i][1] < all[j][1]
	})
	merged := []span{all[0]}
	for _, current := range all[1:] {
		last := &merged[len(merged)-1]
		if current[0] <= last[1] {
			if current[1] > last[1] {
				last[1] = current[1]
			}
			continue
		}
		merged = append(merged, current)
	}
	return merged
}

// overlapsPreserve reports whether any occurrence of text lands inside a preserve
// block. This is what makes a verbatim replace_block inside the block impossible.
func overlapsPreserve(content, text string) bool {
	if text == "" {
		return false
	}
	spans := preserveSpans(content)
	if len(spans) == 0 {
		return false
	}
	offset := 0
	for {
		at := strings.Index(content[offset:], text)
		if at < 0 {
			return false
		}
		start := offset + at
		end := start + len(text)
		for _, span := range spans {
			if start < span[1] && span[0] < end {
				return true
			}
		}
		offset = start + 1
	}
}

// withinPreserve reports whether a byte offset falls strictly inside a preserve
// block. An offset level with a marker means the text lands before the opener or
// after the closer, which leaves the block itself untouched.
func withinPreserve(content string, offset int) bool {
	for _, span := range preserveSpans(content) {
		if span[0] < offset && offset < span[1] {
			return true
		}
	}
	return false
}

// checkPreserveIntact requires every preserve block from base to come out of the
// patch byte for byte. Comparing marker counts instead let a sub-heading inside a
// block pose as a section boundary: the insert landed inside the block, no marker
// was touched, and the counts still matched.
func checkPreserveIntact(base, after string) error {
	before := PreservedBlocks(base)
	now := PreservedBlocks(after)
	// Every block the base had must survive byte for byte, in order. A block the
	// patch adds is not a change to a protected zone — it declares a new one — so
	// counting blocks was the wrong test: it fired on a legitimate
	// `insert_section_after` that introduced `## Local Overrides` and stayed silent
	// about a block replaced by an identical-length one.
	at := 0
	for i, block := range before {
		found := false
		for ; at < len(now); at++ {
			if now[at] == block {
				found = true
				at++
				break
			}
		}
		if !found {
			return fmt.Errorf("preserve block %d changed or was removed; local constraints are not patch targets", i+1)
		}
	}
	return nil
}

func applyOne(content string, op Op) (string, error) {
	switch op.Op {
	case "create_file":
		if strings.TrimSpace(op.Content) == "" {
			return "", fmt.Errorf("create_file needs content")
		}
		if strings.TrimSpace(content) != "" {
			return "", fmt.Errorf("create_file only creates a new file; this skill already exists, so edit it with replace_block or insert_section_after")
		}
		return op.Content, nil
	case "update_frontmatter":
		if len(op.Updates) == 0 {
			return "", fmt.Errorf("update_frontmatter needs updates")
		}
		keys := make([]string, 0, len(op.Updates))
		for key := range op.Updates {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := content
		for _, key := range keys {
			next, err := setFrontmatter(out, key, yamlValue(op.Updates[key]))
			if err != nil {
				return "", err
			}
			out = next
		}
		return out, nil
	case "append_to_section":
		return insertIntoSpan(content, op.SectionHeading, op.Content, false)
	case "prepend_to_section":
		return insertIntoSpan(content, op.SectionHeading, op.Content, true)
	case "insert_section_after":
		return insertSectionAfter(content, op.AfterHeading, op.Heading, op.Content)
	case "replace_block", "delete_block":
		if op.Search == "" {
			return "", fmt.Errorf("%s needs search", op.Op)
		}
		count := strings.Count(content, op.Search)
		if count == 0 {
			return "", fmt.Errorf("search text not found verbatim")
		}
		if count > 1 {
			return "", fmt.Errorf("search text matches %d places; include surrounding lines so it matches exactly one", count)
		}
		if op.Op == "delete_block" {
			return collapseBlankRuns(strings.Replace(content, op.Search, "", 1)), nil
		}
		return strings.Replace(content, op.Search, op.Replace, 1), nil
	default:
		return "", fmt.Errorf("unsupported op %q", op.Op)
	}
}

var frontmatterEnd = regexp.MustCompile(`(?m)^---\s*$`)

// setFrontmatter rewrites one key inside the YAML header, or adds it.
//
// The new line is spliced in as literal text. A regexp replacement would expand
// `$0` and `$PATH` in a description, and the old value is removed whole because a
// block scalar (`description: |`) continues on indented lines that would
// otherwise be left behind as orphans.
func setFrontmatter(content, key, value string) (string, error) {
	if !strings.HasPrefix(content, "---") {
		return "", fmt.Errorf("no frontmatter to update")
	}
	rest := content[3:]
	end := frontmatterEnd.FindStringIndex(rest)
	if end == nil {
		return "", fmt.Errorf("frontmatter is not closed")
	}
	header := rest[:end[0]]
	body := rest[end[0]:]

	line := key + ": " + value
	keyPattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:`)
	at := keyPattern.FindStringIndex(header)
	if at == nil {
		return "---" + strings.TrimRight(header, "\n") + "\n" + line + "\n" + body, nil
	}
	stop := len(header)
	if newline := strings.IndexByte(header[at[0]:], '\n'); newline >= 0 {
		stop = at[0] + newline + 1
	}
	for stop < len(header) {
		next := strings.IndexByte(header[stop:], '\n')
		segmentEnd, advance := len(header), len(header)-stop
		if next >= 0 {
			segmentEnd, advance = stop+next, next+1
		}
		segment := header[stop:segmentEnd]
		// An unindented, non-blank line starts the next key; empty and indented
		// lines belong to this key's value.
		if trimmed := strings.TrimSpace(segment); trimmed != "" && trimmed == segment {
			break
		}
		stop += advance
	}
	return "---" + header[:at[0]] + line + "\n" + header[stop:] + body, nil
}

// yamlValue renders one frontmatter value on a single line.
//
// Collections go through JSON, which is a YAML flow subset: the YAML encoder's
// block form (`- '*'`) cannot be appended after `key:` on one line, and hand
// quoting produced `targets: [*]`, which is an alias rather than a string.
// Scalars go through the YAML encoder so a value needing quotes (`a: b`) gets
// them and `true`/`3` stay typed.
func yamlValue(value any) string {
	if value == nil {
		return `""`
	}
	switch value.(type) {
	case []any, []string, map[string]any, map[string]string:
		return flowValue(value)
	}
	rendered, err := yaml.Marshal(value)
	if err == nil {
		single := strings.TrimRight(string(rendered), "\n")
		if !strings.Contains(single, "\n") {
			return single
		}
	}
	return flowValue(value)
}

func flowValue(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return quoteIfNeeded(fmt.Sprint(value))
	}
	return string(raw)
}

// quoteIfNeeded keeps a description with a colon readable as YAML.
func quoteIfNeeded(value string) string {
	if strings.ContainsAny(value, ":#'\"\n") {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return value
}

// sectionSpan finds the byte range of a section, from its heading to the next
// heading of the same or shallower depth.
func sectionSpan(content, section string) (start, end int, err error) {
	if strings.TrimSpace(section) == "" {
		return 0, 0, fmt.Errorf("empty section")
	}
	lines := strings.SplitAfter(content, "\n")
	offset := 0
	start, depth := -1, 0
	var fence fences
	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\n")
		if code := fence.feed(trimmed); !code {
			if level, ok := headingLevel(trimmed); ok {
				if start < 0 && strings.Contains(trimmed, section) {
					start = offset + len(line)
					depth = level
				} else if start >= 0 && level <= depth {
					return start, offset, nil
				}
			}
		}
		offset += len(line)
	}
	if start < 0 {
		return 0, 0, fmt.Errorf("section %q not found", section)
	}
	return start, len(content), nil
}

// fences follows ``` / ~~~ code blocks. A bash sample is full of `# comments`,
// and reading one as a heading truncated the section it appears in.
type fences struct{ open string }

// feed reports whether the line belongs to a fenced block, fence lines included.
func (f *fences) feed(line string) bool {
	trimmed := strings.TrimSpace(line)
	match := fenceLine.FindString(trimmed)
	if f.open == "" {
		if match != "" {
			f.open = match
			return true
		}
		return false
	}
	// A closing fence is nothing but fence characters: a line carrying an info
	// string is still code.
	if match != "" && match == trimmed && match[0] == f.open[0] && len(match) >= len(f.open) {
		f.open = ""
		return true
	}
	return true
}

var fenceLine = regexp.MustCompile("^(`{3,}|~{3,})")

func headingLevel(line string) (int, bool) {
	if !strings.HasPrefix(line, "#") {
		return 0, false
	}
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level > 6 {
		return 0, false
	}
	if level < len(line) && line[level] != ' ' && line[level] != '\t' {
		// `#hashtag` and `#!/bin/bash` are not headings.
		return 0, false
	}
	return level, true
}

func insertIntoSpan(content, section, addition string, atStart bool) (string, error) {
	start, end, err := sectionSpan(content, section)
	if err != nil {
		return "", err
	}
	if strings.Contains(content[start:end], "memory-collider:preserve") {
		return "", fmt.Errorf("section %q holds a preserve block; local constraints are not patch targets", section)
	}
	if alreadyPresent(content, addition) {
		return "", fmt.Errorf("content already present; refusing to duplicate it")
	}
	block := strings.TrimRight(addition, "\n") + "\n"
	if atStart {
		return content[:start] + block + content[start:], nil
	}
	spanned := content[start:end]
	bodyEnd := start + len(strings.TrimRight(spanned, "\n"))
	suffix := content[bodyEnd:end]
	return collapseBlankRuns(content[:bodyEnd] + "\n" + block + suffix + content[end:]), nil
}

// insertSectionAfter places a whole new section after the named one.
func insertSectionAfter(content, afterHeading, heading, addition string) (string, error) {
	if strings.TrimSpace(heading) == "" {
		return "", fmt.Errorf("insert_section_after needs heading")
	}
	_, end, err := sectionSpan(content, afterHeading)
	if err != nil {
		return "", err
	}
	// A heading inside a preserve block is not a section boundary. Its section
	// runs to the next heading, which is often still inside the same block, so
	// the insert point lands in local territory and the block gets rewritten.
	if withinPreserve(content, end) {
		return "", fmt.Errorf("section %q ends inside a preserve block; local constraints are not patch targets", afterHeading)
	}
	if strings.Contains(content, heading) {
		return "", fmt.Errorf("section already present; refusing to duplicate it")
	}
	block := heading + "\n"
	if body := strings.TrimRight(addition, "\n"); body != "" {
		block += body + "\n"
	}
	return collapseBlankRuns(content[:end] + block + "\n" + content[end:]), nil
}

// alreadyPresent keeps repeated runs from stacking the same rule twice: a model
// that re-proposes an existing rule must not grow the skill on every apply.
func alreadyPresent(content, addition string) bool {
	trimmed := strings.TrimSpace(addition)
	return trimmed != "" && strings.Contains(content, trimmed)
}

func collapseBlankRuns(text string) string {
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	return text
}

// Hash is the sha256 of a skill's bytes, recorded so apply can detect drift.
func Hash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// Diff renders the review diff for a patched skill.
//
// It is the unified diff and nothing else: a second renderer that emitted every
// line between a common prefix and suffix as changed marked untouched lines in
// the middle of a multi-op patch as removed and re-added, and `golden` reads the
// added lines to decide whether a merge introduced forbidden text.
func Diff(before, after string) string {
	return UnifiedDiff(FileName, before, after)
}

// PreservedBlocks returns the contents between every preserve marker, so a
// caller can assert that a merge kept what the markers promised. Empty means
// the file does not use markers at all.
func PreservedBlocks(content string) []string {
	spans := preserveSpans(content)
	out := make([]string, 0, len(spans))
	for _, span := range spans {
		out = append(out, strings.TrimSpace(content[span[0]:span[1]]))
	}
	return out
}
