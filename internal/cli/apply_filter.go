package cli

import (
	"fmt"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

// severityRank orders Stage 1 severities so `--min-severity` can compare them.
// An unknown severity ranks below `low` and is never selected by a threshold:
// inventing a position for a value the prompt does not define would let a typo
// silently widen the filter.
var severityRank = map[string]int{"low": 1, "medium": 2, "high": 3}

// applyFilter is the parsed form of `--filter` and `--min-severity`. Every field
// is optional; a zero value matches everything, so the empty filter is the
// no-filter case rather than a special branch in the caller.
type applyFilter struct {
	severities map[string]bool
	types      map[string]bool
	skills     map[string]bool
	projects   map[string]bool
	minRank    int
	minLabel   string
}

// filterKeys is the closed set of `--filter` keys. A silent typo (`serveity=high`)
// would otherwise match everything and write collisions the script meant to skip.
var filterKeys = map[string]bool{
	"severity": true,
	"type":     true,
	"skill":    true,
	"project":  true,
}

// parseApplyFilters reads the flags. `--min-severity` composes with `--filter
// severity=…` by intersection, because a command that names both is asking for
// both constraints.
func parseApplyFilters(flags interface {
	GetStringSlice(string) ([]string, error)
	GetString(string) (string, error)
}) (applyFilter, error) {
	filter := applyFilter{}
	raw, err := flags.GetStringSlice("filter")
	if err != nil {
		return filter, fmt.Errorf("--filter: %w", err)
	}
	for _, pair := range raw {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			return filter, fmt.Errorf("--filter wants key=value, got %q (keys: severity, type, skill, project)", pair)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if !filterKeys[key] {
			return filter, fmt.Errorf("unknown --filter key %q (keys: severity, type, skill, project)", key)
		}
		if value == "" {
			return filter, fmt.Errorf("--filter %s= has no value", key)
		}
		switch key {
		case "severity":
			if _, ok := severityRank[value]; !ok {
				return filter, fmt.Errorf("unknown severity %q (want low, medium or high)", value)
			}
			if filter.severities == nil {
				filter.severities = map[string]bool{}
			}
			filter.severities[value] = true
		case "type":
			if !collide.ValidProposalTypes[value] {
				return filter, fmt.Errorf("unknown collision type %q; valid: %s", value, collisionTypeList())
			}
			if filter.types == nil {
				filter.types = map[string]bool{}
			}
			filter.types[value] = true
		case "skill":
			if filter.skills == nil {
				filter.skills = map[string]bool{}
			}
			filter.skills[value] = true
		case "project":
			if filter.projects == nil {
				filter.projects = map[string]bool{}
			}
			filter.projects[value] = true
		}
	}
	minSeverity, err := flags.GetString("min-severity")
	if err != nil {
		return filter, fmt.Errorf("--min-severity: %w", err)
	}
	if minSeverity != "" {
		rank, ok := severityRank[minSeverity]
		if !ok {
			return filter, fmt.Errorf("unknown --min-severity %q (want low, medium or high)", minSeverity)
		}
		filter.minRank = rank
		filter.minLabel = minSeverity
	}
	return filter, nil
}

// active reports whether the filter constrains anything.
func (f applyFilter) active() bool {
	return len(f.severities) > 0 || len(f.types) > 0 || len(f.skills) > 0 || len(f.projects) > 0 || f.minRank > 0
}

// matches applies every constraint. Unknown severities and empty fields fail a
// constraint rather than passing it: a filter exists to narrow, so a value it
// cannot evaluate is a miss.
func (f applyFilter) matches(item collide.Accepted) bool {
	if f.minRank > 0 {
		if severityRank[item.Severity] < f.minRank {
			return false
		}
	}
	if len(f.severities) > 0 && !f.severities[item.Severity] {
		return false
	}
	if len(f.types) > 0 && !f.types[item.CollisionType] {
		return false
	}
	if len(f.skills) > 0 && !f.skills[item.SkillName] {
		return false
	}
	if len(f.projects) > 0 && !f.projects[item.Project] {
		return false
	}
	return true
}

// describe is the filter as the user wrote it, for the "nothing matched" error.
func (f applyFilter) describe() string {
	var parts []string
	for _, name := range []string{"high", "medium", "low"} {
		if f.severities[name] {
			parts = append(parts, "severity="+name)
		}
	}
	for _, name := range sortedKeys(f.types) {
		parts = append(parts, "type="+name)
	}
	for _, name := range sortedKeys(f.skills) {
		parts = append(parts, "skill="+name)
	}
	for _, name := range sortedKeys(f.projects) {
		parts = append(parts, "project="+name)
	}
	if f.minRank > 0 {
		parts = append(parts, "min-severity="+f.minLabel)
	}
	if len(parts) == 0 {
		return "no filter"
	}
	return strings.Join(parts, ",")
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	// Small sets only, so the insertion sort is cheaper than importing sort here
	// and pulling the import into a file that otherwise has none.
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

func collisionTypeList() string {
	names := make([]string, 0, len(collide.ValidProposalTypes))
	for name := range collide.ValidProposalTypes {
		names = append(names, name)
	}
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && names[j] < names[j-1]; j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
	return strings.Join(names, ", ")
}
