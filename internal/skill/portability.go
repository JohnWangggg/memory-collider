package skill

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Skill portability classifications.
const (
	KindStandaloneLeaf = "standalone_leaf"
	KindCompositeHub   = "composite_hub"
)

// Dependency is one intra-pack reference extracted statically from a skill body.
type Dependency struct {
	Kind   string `json:"kind"`   // "sibling_skill" | "companion_dir" | "named_skill"
	Target string `json:"target"` // normalized skill name or relative companion path
	RawRef string `json:"raw_ref"`
}

// CouplingMarker flags a hardcoded single-harness path, target rule file, or
// host-only plugin reference that may break when compiled to another harness.
type CouplingMarker struct {
	Harness string `json:"harness"` // "cursor" | "claude_code" | "codex" | "opencode" | "omp" | "plugin"
	Kind    string `json:"kind"`    // "harness_path" | "host_plugin" | "target_rule_file"
	Match   string `json:"match"`
}

// PortabilityReport summarizes a single skill's dependency footprint and
// cross-harness portability findings.
type PortabilityReport struct {
	Skill               string           `json:"skill"`
	Classification      string           `json:"classification"` // standalone_leaf | composite_hub
	Dependencies        []Dependency     `json:"dependencies,omitempty"`
	MissingDependencies []string         `json:"missing_dependencies,omitempty"`
	CouplingMarkers     []CouplingMarker `json:"coupling_markers,omitempty"`
	Warnings            []string         `json:"warnings,omitempty"`
}

// PackGraph is the static dependency and portability graph for an entire pack.
type PackGraph struct {
	Nodes         map[string]PortabilityReport `json:"nodes"`
	Hubs          []string                     `json:"hubs"`
	Leaves        []string                     `json:"leaves"`
	CoupledSkills []string                     `json:"coupled_skills"`
	Edges         map[string][]string          `json:"edges,omitempty"`
}

var (
	reSiblingSkillPath = regexp.MustCompile(`\.\./([a-z0-9][a-z0-9_-]*)/SKILL\.md`)
	reSiblingDirPath   = regexp.MustCompile(`(?:\.\./)?((?:agents|playbooks|references|scripts)/[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*)`)
)

type couplingPattern struct {
	harness string
	kind    string
	re      *regexp.Regexp
}

var couplingPatterns = []couplingPattern{
	{harness: "cursor", kind: "harness_path", re: regexp.MustCompile(`\.cursor/(?:skills|rules)/[A-Za-z0-9_./-]*`)},
	{harness: "cursor", kind: "target_rule_file", re: regexp.MustCompile(`\B\.cursorrules\b`)},
	{harness: "claude_code", kind: "harness_path", re: regexp.MustCompile(`\.claude/(?:skills|agents|commands)/[A-Za-z0-9_./-]*`)},
	{harness: "claude_code", kind: "target_rule_file", re: regexp.MustCompile(`\bCLAUDE\.md\b`)},
	{harness: "codex", kind: "harness_path", re: regexp.MustCompile(`\.codex/[A-Za-z0-9_./-]*`)},
	{harness: "opencode", kind: "harness_path", re: regexp.MustCompile(`\.opencode/[A-Za-z0-9_./-]*`)},
	{harness: "omp", kind: "harness_path", re: regexp.MustCompile(`\.omp/[A-Za-z0-9_./-]*`)},
	{harness: "plugin", kind: "host_plugin", re: regexp.MustCompile(`\b(?:plugin:[a-z0-9._-]+|mcp__[a-z0-9_-]+(?:__[a-z0-9_-]+)?|claude-plugin|cursor-plugin)\b`)},
}

// AnalyzeSkillPortability statically extracts intra-pack dependencies and
// harness/plugin coupling markers from a skill's markdown text.
func AnalyzeSkillPortability(name, markdown string, knownPackSkills []string) PortabilityReport {
	report := PortabilityReport{
		Skill:          name,
		Classification: KindStandaloneLeaf,
	}

	seenDep := map[string]bool{}
	addDep := func(kind, target, raw string) {
		key := kind + ":" + strings.ToLower(target)
		if target == "" || strings.EqualFold(target, name) || seenDep[key] {
			return
		}
		seenDep[key] = true
		report.Dependencies = append(report.Dependencies, Dependency{
			Kind:   kind,
			Target: target,
			RawRef: raw,
		})
	}

	// 1. Relative sibling skill links: ../<skill>/SKILL.md
	for _, m := range reSiblingSkillPath.FindAllStringSubmatch(markdown, -1) {
		if len(m) >= 2 {
			addDep("sibling_skill", m[1], m[0])
		}
	}

	// 2. Sibling / companion directories: agents/, playbooks/, references/, scripts/
	for _, m := range reSiblingDirPath.FindAllStringSubmatch(markdown, -1) {
		if len(m) >= 2 {
			addDep("companion_dir", m[1], m[0])
		}
	}

	// 3. Named bundled sibling skills when analyzing inside a known pack.
	for _, sibling := range knownPackSkills {
		sib := strings.TrimSpace(sibling)
		if sib == "" || strings.EqualFold(sib, name) {
			continue
		}
		// Match explicit backticked or slash-command references (`<sib>` or /<sib>).
		pat := regexp.MustCompile("(?i)(?:`" + regexp.QuoteMeta(sib) + "`|(?:^|[\\s(])/" + regexp.QuoteMeta(sib) + "\\b)")
		if loc := pat.FindString(markdown); loc != "" {
			addDep("named_skill", sib, strings.TrimSpace(loc))
		}
	}

	// 4. Harness and host-only plugin coupling markers.
	seenCoupling := map[string]bool{}
	for _, cp := range couplingPatterns {
		for _, m := range cp.re.FindAllString(markdown, -1) {
			match := strings.TrimSpace(m)
			key := cp.harness + ":" + cp.kind + ":" + match
			if match == "" || seenCoupling[key] {
				continue
			}
			seenCoupling[key] = true
			report.CouplingMarkers = append(report.CouplingMarkers, CouplingMarker{
				Harness: cp.harness,
				Kind:    cp.kind,
				Match:   match,
			})
		}
	}

	if len(report.Dependencies) > 0 {
		report.Classification = KindCompositeHub
	}
	sort.Slice(report.Dependencies, func(i, j int) bool {
		if report.Dependencies[i].Kind != report.Dependencies[j].Kind {
			return report.Dependencies[i].Kind < report.Dependencies[j].Kind
		}
		return report.Dependencies[i].Target < report.Dependencies[j].Target
	})
	sort.Slice(report.CouplingMarkers, func(i, j int) bool {
		if report.CouplingMarkers[i].Harness != report.CouplingMarkers[j].Harness {
			return report.CouplingMarkers[i].Harness < report.CouplingMarkers[j].Harness
		}
		return report.CouplingMarkers[i].Match < report.CouplingMarkers[j].Match
	})
	return report
}

// CheckAdoptionDependencies checks a skill's PortabilityReport against already
// adopted canonical skills and bundled companion assets, returning a copy
// enriched with MissingDependencies and actionable Warnings.
func CheckAdoptionDependencies(report PortabilityReport, installedCanonical map[string]bool, assets AssetSet) PortabilityReport {
	out := report
	out.MissingDependencies = nil
	out.Warnings = nil

	for _, dep := range report.Dependencies {
		switch dep.Kind {
		case "sibling_skill", "named_skill":
			if !installedCanonical[strings.ToLower(dep.Target)] {
				out.MissingDependencies = append(out.MissingDependencies, dep.Target)
				out.Warnings = append(out.Warnings, fmt.Sprintf(
					"composite hub %q references sibling skill %q (%s) which is not in canonical/; adopt %q too to avoid broken links",
					report.Skill, dep.Target, dep.RawRef, dep.Target,
				))
			}
		case "companion_dir":
			if _, ok := assets[dep.Target]; !ok {
				out.MissingDependencies = append(out.MissingDependencies, dep.Target)
				out.Warnings = append(out.Warnings, fmt.Sprintf(
					"skill %q references companion asset %q which was not bundled beside SKILL.md",
					report.Skill, dep.Target,
				))
			}
		}
	}

	if len(report.CouplingMarkers) > 0 {
		var markers []string
		for _, cm := range report.CouplingMarkers {
			markers = append(markers, fmt.Sprintf("%s(%s)", cm.Match, cm.Harness))
		}
		out.Warnings = append(out.Warnings, fmt.Sprintf(
			"harness coupling detected in %q: %s — wrap local portability overrides in <!-- memory-collider:preserve:begin --> so they survive upstream three-way merges",
			report.Skill, strings.Join(markers, ", "),
		))
	}
	return out
}

// AnalyzePack builds the static dependency graph and portability classification
// across all skills in a pack.
func AnalyzePack(skills []Skill) PackGraph {
	names := make([]string, 0, len(skills))
	for _, sk := range skills {
		if sk.Name != "" {
			names = append(names, sk.Name)
		}
	}

	graph := PackGraph{
		Nodes:         make(map[string]PortabilityReport, len(skills)),
		Hubs:          []string{},
		Leaves:        []string{},
		CoupledSkills: []string{},
		Edges:         map[string][]string{},
	}

	for _, sk := range skills {
		text := sk.Target()
		if text == "" {
			text = sk.Body
		}
		rep := AnalyzeSkillPortability(sk.Name, text, names)
		graph.Nodes[sk.Name] = rep
		if rep.Classification == KindCompositeHub {
			graph.Hubs = append(graph.Hubs, sk.Name)
		} else {
			graph.Leaves = append(graph.Leaves, sk.Name)
		}
		if len(rep.CouplingMarkers) > 0 {
			graph.CoupledSkills = append(graph.CoupledSkills, sk.Name)
		}
		var targets []string
		seen := map[string]bool{}
		for _, dep := range rep.Dependencies {
			if (dep.Kind == "sibling_skill" || dep.Kind == "named_skill") && !seen[dep.Target] {
				seen[dep.Target] = true
				targets = append(targets, dep.Target)
			}
		}
		if len(targets) > 0 {
			sort.Strings(targets)
			graph.Edges[sk.Name] = targets
		}
	}

	sort.Strings(graph.Hubs)
	sort.Strings(graph.Leaves)
	sort.Strings(graph.CoupledSkills)
	return graph
}
