package synthesize

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/mem"
)

// GateOptions controls the deterministic Portability & Scope Separation Gate.
type GateOptions struct {
	// MinProjects is the minimum number of distinct projects or communities
	// required before a candidate may enter global canonical skills. Values
	// below 2 are raised to 2: a single-project rule is never global.
	MinProjects int
	// KnownProjects lists project names/identifiers that must not leak into
	// global cross-project skills.
	KnownProjects []string
}

var (
	reAbsUserPath   = regexp.MustCompile(`(?i)(?:/Users/[^\s` + "`" + `"'()]+|/home/[^\s` + "`" + `"'()]+|~/[^\s` + "`" + `"'()]+|[A-Z]:\\[^\s` + "`" + `"'()]+)`)
	reRepoLocalPath = regexp.MustCompile(`\b(?:src|internal|packages|apps|cmd|services)/[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+\b`)
	reBundleID      = regexp.MustCompile(`\b(?:com|org|io|net|app|dev|ai)\.[a-z][a-z0-9-]*\.[a-z][a-z0-9.-]*\b`)
	reColorHex      = regexp.MustCompile(`(?:^|[\s:(\["'])#(?:[0-9a-fA-F]{6}|[0-9a-fA-F]{8}|[0-9a-fA-F]{3})\b`)
	reProductAPI    = regexp.MustCompile(`(?:\bhttps?://[A-Za-z0-9.-]+/[A-Za-z0-9._/?=&%-]+|/api/v[0-9]+/[A-Za-z0-9._/-]+)`)
	reSlugNonAlnum  = regexp.MustCompile(`[^a-z0-9]+`)
)

// DetectProjectLeaks scans text for project-private details that must not enter
// a global cross-project skill: repo-local/user paths, app/bundle IDs, color
// hex codes, product-specific API paths/URLs, and known project names.
func DetectProjectLeaks(text string, knownProjects []string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	seen := map[string]bool{}
	var leaks []string
	add := func(kind, match string) {
		token := kind + ":" + strings.TrimSpace(match)
		if !seen[token] {
			seen[token] = true
			leaks = append(leaks, token)
		}
	}

	for _, m := range reAbsUserPath.FindAllString(text, -1) {
		add("path", m)
	}
	for _, m := range reRepoLocalPath.FindAllString(text, -1) {
		add("repo_path", m)
	}
	for _, m := range reBundleID.FindAllString(text, -1) {
		add("bundle_id", m)
	}
	for _, m := range reColorHex.FindAllString(text, -1) {
		idx := strings.IndexByte(m, '#')
		if idx >= 0 {
			add("color_hex", m[idx:])
		}
	}
	for _, m := range reProductAPI.FindAllString(text, -1) {
		add("api", m)
	}
	for _, proj := range knownProjects {
		p := strings.TrimSpace(proj)
		if len(p) < 3 {
			continue
		}
		pat := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(p) + `\b`)
		if m := pat.FindString(text); m != "" {
			add("project", m)
		}
	}
	sort.Strings(leaks)
	return leaks
}

// ApplyGate enforces the hard Portability & Scope Separation Gate over raw
// synthesis candidates against the source GraphSnapshot.
//
// Invariants:
//   - Global candidates MUST have >= max(2, opts.MinProjects) distinct valid
//     project/community provenance citations.
//   - Global candidates MUST contain zero project-private leaks (paths, bundle
//     IDs, color hexes, product APIs, or known project names).
//   - Single-project rules with valid methodology are routed to ProjectCandidates
//     (and recorded in Rejected with Reason "single_project_scope") instead of
//     polluting global canonical skills.
func ApplyGate(candidates []Candidate, snap mem.GraphSnapshot, opts GateOptions) (global []Candidate, project []Candidate, rejected []Rejection) {
	minProjects := opts.MinProjects
	if minProjects < 2 {
		minProjects = 2
	}

	idx := newSnapshotIndex(snap)
	seenGlobalSlugs := map[string]bool{}
	seenProjectSlugs := map[string]bool{}

	for _, raw := range candidates {
		cand := normalizeCandidate(raw)

		if cand.Slug == "" || cand.Title == "" {
			rejected = append(rejected, Rejection{
				Slug:       cand.Slug,
				Title:      cand.Title,
				Reason:     "empty_identity",
				Detail:     "candidate is missing a valid slug or title",
				Provenance: cand.Provenance,
			})
			continue
		}
		if !hasConcreteMethodology(cand) {
			rejected = append(rejected, Rejection{
				Slug:       cand.Slug,
				Title:      cand.Title,
				Reason:     "empty_methodology",
				Detail:     "candidate lacks concrete triggers, hard checks, failure modes, or actionable body",
				Provenance: cand.Provenance,
			})
			continue
		}

		validProv, invalidRefs := validateProvenance(cand.Provenance, idx)
		if len(invalidRefs) > 0 && len(validProv) == 0 {
			rejected = append(rejected, Rejection{
				Slug:       cand.Slug,
				Title:      cand.Title,
				Reason:     "invalid_provenance",
				Detail:     fmt.Sprintf("provenance IDs not found in graph snapshot: %s", strings.Join(invalidRefs, ", ")),
				Provenance: cand.Provenance,
			})
			continue
		}
		cand.Provenance = validProv

		units := distinctProvenanceUnits(validProv)
		isExplicitProject := strings.HasPrefix(strings.ToLower(strings.TrimSpace(cand.Scope)), "project:")

		// Single-project or explicitly project-scoped rules are routed to project scope.
		if isExplicitProject || len(units) < minProjects {
			if len(units) == 1 {
				projScope := projectScopeFor(cand.Scope, units[0])
				routed := cand
				routed.Scope = projScope
				if !seenProjectSlugs[projScope+"/"+routed.Slug] {
					seenProjectSlugs[projScope+"/"+routed.Slug] = true
					project = append(project, routed)
				}
				rejected = append(rejected, Rejection{
					Slug:        cand.Slug,
					Title:       cand.Title,
					Reason:      "single_project_scope",
					Detail:      fmt.Sprintf("only 1 distinct project/community (%s); routed to %s instead of global", units[0], projScope),
					RoutedScope: projScope,
					Provenance:  validProv,
				})
				continue
			}
			if isExplicitProject && len(units) > 1 {
				projScope := normalizeProjectScope(cand.Scope)
				routed := cand
				routed.Scope = projScope
				if !seenProjectSlugs[projScope+"/"+routed.Slug] {
					seenProjectSlugs[projScope+"/"+routed.Slug] = true
					project = append(project, routed)
				}
				rejected = append(rejected, Rejection{
					Slug:        cand.Slug,
					Title:       cand.Title,
					Reason:      "single_project_scope",
					Detail:      fmt.Sprintf("explicitly scoped to %s; excluded from global synthesis", projScope),
					RoutedScope: projScope,
					Provenance:  validProv,
				})
				continue
			}
			rejected = append(rejected, Rejection{
				Slug:       cand.Slug,
				Title:      cand.Title,
				Reason:     "insufficient_provenance",
				Detail:     fmt.Sprintf("found %d distinct project/community citations, need at least %d", len(units), minProjects),
				Provenance: validProv,
			})
			continue
		}

		// Hard Portability Gate: zero project-private leaks may enter global skills.
		leaks := detectCandidateLeaks(cand, opts.KnownProjects)
		if len(leaks) > 0 {
			routedScope := ""
			if inferred := inferSingleLeakedProject(leaks, opts.KnownProjects); inferred != "" {
				routedScope = "project:" + slugify(inferred)
			}
			rejected = append(rejected, Rejection{
				Slug:         cand.Slug,
				Title:        cand.Title,
				Reason:       "project_private_leak",
				Detail:       fmt.Sprintf("global candidate leaked project-private details (%s)", strings.Join(leaks, ", ")),
				RoutedScope:  routedScope,
				LeakedTokens: leaks,
				Provenance:   validProv,
			})
			continue
		}

		if seenGlobalSlugs[cand.Slug] {
			rejected = append(rejected, Rejection{
				Slug:       cand.Slug,
				Title:      cand.Title,
				Reason:     "duplicate_slug",
				Detail:     fmt.Sprintf("duplicate global candidate slug %q", cand.Slug),
				Provenance: validProv,
			})
			continue
		}
		seenGlobalSlugs[cand.Slug] = true
		cand.Scope = "global"
		global = append(global, cand)
	}

	return global, project, rejected
}

type snapshotIndex struct {
	hasGraph    bool
	communities map[string]bool
	crystals    map[string]bool
	memories    map[string]bool
}

func newSnapshotIndex(snap mem.GraphSnapshot) snapshotIndex {
	idx := snapshotIndex{
		communities: make(map[string]bool, len(snap.Communities)),
		crystals:    make(map[string]bool, len(snap.Crystals)),
		memories:    make(map[string]bool, len(snap.Bridges)+len(snap.LabeledNodes)),
	}
	for _, c := range snap.Communities {
		if id := strings.TrimSpace(c.ID); id != "" {
			idx.communities[id] = true
			idx.hasGraph = true
		}
	}
	for _, c := range snap.Crystals {
		if id := strings.TrimSpace(c.ID); id != "" {
			idx.crystals[id] = true
			idx.hasGraph = true
		}
		for _, s := range c.Sources {
			if id := strings.TrimSpace(s.ID); id != "" {
				idx.memories[id] = true
			}
		}
	}
	for _, b := range snap.Bridges {
		if id := strings.TrimSpace(b.ID); id != "" {
			idx.memories[id] = true
			idx.hasGraph = true
		}
	}
	for _, n := range snap.LabeledNodes {
		if id := strings.TrimSpace(n.ID); id != "" {
			idx.memories[id] = true
			idx.hasGraph = true
		}
	}
	return idx
}

func validateProvenance(items []Provenance, idx snapshotIndex) (valid []Provenance, invalidRefs []string) {
	for _, p := range items {
		p.Project = strings.TrimSpace(p.Project)
		p.CommunityID = strings.TrimSpace(p.CommunityID)
		p.CrystalID = strings.TrimSpace(p.CrystalID)
		p.MemoryID = strings.TrimSpace(p.MemoryID)
		p.Evidence = strings.TrimSpace(p.Evidence)

		if p.Project == "" && p.CommunityID == "" && p.CrystalID == "" && p.MemoryID == "" {
			continue
		}
		if idx.hasGraph {
			if p.CommunityID != "" && !idx.communities[p.CommunityID] {
				invalidRefs = append(invalidRefs, "community:"+p.CommunityID)
				continue
			}
			if p.CrystalID != "" && !idx.crystals[p.CrystalID] {
				invalidRefs = append(invalidRefs, "crystal:"+p.CrystalID)
				continue
			}
			if p.MemoryID != "" && !idx.memories[p.MemoryID] && !idx.crystals[p.MemoryID] {
				invalidRefs = append(invalidRefs, "memory:"+p.MemoryID)
				continue
			}
			// Require at least one grounded graph reference when graph data exists.
			if p.CommunityID == "" && p.CrystalID == "" && p.MemoryID == "" {
				invalidRefs = append(invalidRefs, "ungrounded:"+p.Project)
				continue
			}
		}
		valid = append(valid, p)
	}
	return valid, invalidRefs
}

func distinctProvenanceUnits(items []Provenance) []string {
	seen := map[string]bool{}
	var units []string
	for _, p := range items {
		key := ""
		switch {
		case p.Project != "":
			key = strings.ToLower(strings.TrimSpace(p.Project))
		case p.CommunityID != "":
			key = "community:" + strings.ToLower(strings.TrimSpace(p.CommunityID))
		case p.CrystalID != "":
			key = "crystal:" + strings.ToLower(strings.TrimSpace(p.CrystalID))
		}
		if key != "" && !seen[key] {
			seen[key] = true
			units = append(units, key)
		}
	}
	sort.Strings(units)
	return units
}

func detectCandidateLeaks(c Candidate, knownProjects []string) []string {
	var buf strings.Builder
	buf.WriteString(c.Title)
	buf.WriteByte('\n')
	buf.WriteString(c.Description)
	buf.WriteByte('\n')
	for _, t := range c.Triggers {
		buf.WriteString(t)
		buf.WriteByte('\n')
	}
	for _, h := range c.HardChecks {
		buf.WriteString(h)
		buf.WriteByte('\n')
	}
	for _, f := range c.FailureModes {
		buf.WriteString(f)
		buf.WriteByte('\n')
	}
	buf.WriteString(c.Body)
	return DetectProjectLeaks(buf.String(), knownProjects)
}

func inferSingleLeakedProject(leaks, knownProjects []string) string {
	matched := map[string]bool{}
	for _, l := range leaks {
		if strings.HasPrefix(l, "project:") {
			matched[strings.ToLower(strings.TrimPrefix(l, "project:"))] = true
		}
	}
	if len(matched) == 1 {
		for k := range matched {
			return k
		}
	}
	return ""
}

func hasConcreteMethodology(c Candidate) bool {
	if len(c.Triggers) > 0 || len(c.HardChecks) > 0 || len(c.FailureModes) > 0 {
		return true
	}
	return len(strings.Fields(c.Body)) >= 12
}

func normalizeCandidate(c Candidate) Candidate {
	c.Title = strings.TrimSpace(c.Title)
	c.Description = strings.TrimSpace(c.Description)
	c.Body = strings.TrimSpace(c.Body)
	c.Scope = strings.TrimSpace(c.Scope)
	if c.Slug == "" {
		c.Slug = slugify(c.Title)
	} else {
		c.Slug = slugify(c.Slug)
	}
	if c.Description == "" && c.Title != "" {
		c.Description = c.Title
	}
	c.Triggers = trimSlice(c.Triggers)
	c.HardChecks = trimSlice(c.HardChecks)
	c.FailureModes = trimSlice(c.FailureModes)
	c.Tags = trimSlice(c.Tags)
	return c
}

func projectScopeFor(rawScope, unit string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawScope)), "project:") {
		return normalizeProjectScope(rawScope)
	}
	name := strings.TrimPrefix(unit, "community:")
	name = strings.TrimPrefix(name, "crystal:")
	return "project:" + slugify(name)
}

func normalizeProjectScope(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > len("project:") && strings.EqualFold(trimmed[:len("project:")], "project:") {
		rest := slugify(trimmed[len("project:"):])
		if rest != "" {
			return "project:" + rest
		}
	}
	return "project:unnamed"
}

func slugify(s string) string {
	lower := strings.ToLower(strings.TrimSpace(s))
	replaced := reSlugNonAlnum.ReplaceAllString(lower, "-")
	replaced = strings.Trim(replaced, "-")
	if len(replaced) > 64 {
		replaced = strings.TrimRight(replaced[:64], "-")
	}
	return replaced
}

func trimSlice(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if t := strings.TrimSpace(item); t != "" {
			out = append(out, t)
		}
	}
	return out
}
