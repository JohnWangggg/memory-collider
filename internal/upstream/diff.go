package upstream

import (
	"fmt"
	"sort"
)

// FileChange is one path that differs between two snapshots of a skill.
type FileChange struct {
	Path   string `json:"path"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// SkillDiff is the change in one skill directory.
type SkillDiff struct {
	Upstream string       `json:"upstream"`
	Skill    string       `json:"skill"`
	Status   string       `json:"status"` // added | changed | removed
	Changed  []FileChange `json:"changed,omitempty"`
}

// UpstreamDiff is every skill that moved in one upstream.
type UpstreamDiff struct {
	Name   string      `json:"name"`
	Commit string      `json:"commit,omitempty"`
	Skills []SkillDiff `json:"skills,omitempty"`
}

// Empty reports whether the upstream produced no skill-level change at all.
func (d UpstreamDiff) Empty() bool { return len(d.Skills) == 0 }

// Diff compares a fresh fetch against the hashes the lockfile pinned last time, so
// `collider sync --diff` prints only real movement (设计规格:445 "纯上游变更摘要"). The
// comparison is against the lockfile rather than the cache directory because the
// lockfile is the record the user reviewed, and reading it cannot drift from a
// half-finished snapshot.
func Diff(lock *Lockfile, fetched Fetched) UpstreamDiff {
	out := UpstreamDiff{Name: fetched.Name, Commit: fetched.Commit}
	before := map[string]LockSkill{}
	if lock != nil {
		if entry, ok := lock.Upstreams[fetched.Name]; ok {
			before = entry.Skills
		}
	}

	seen := map[string]bool{}
	for _, sk := range fetched.Skills {
		seen[sk.Name] = true
		prior, existed := before[sk.Name]
		// Hashes, not Files: an OKF note has no directory of its own and carries
		// its rendered bytes in Content, so comparing Files alone reports every
		// file of the note as deleted on every sync.
		after := sk.Hashes()
		if !existed {
			out.Skills = append(out.Skills, SkillDiff{Upstream: fetched.Name, Skill: sk.Name, Status: "added", Changed: changedPaths(map[string]string{}, after)})
			continue
		}
		changed := changedPaths(prior.Hash, after)
		if len(changed) > 0 {
			out.Skills = append(out.Skills, SkillDiff{Upstream: fetched.Name, Skill: sk.Name, Status: "changed", Changed: changed})
		}
	}
	for name, prior := range before {
		if seen[name] {
			continue
		}
		out.Skills = append(out.Skills, SkillDiff{Upstream: fetched.Name, Skill: name, Status: "removed", Changed: changedPaths(prior.Hash, map[string]string{})})
	}
	sort.Slice(out.Skills, func(i, j int) bool { return out.Skills[i].Skill < out.Skills[j].Skill })
	return out
}

// changedPaths lists the files whose content hash moved, plus additions and removals.
func changedPaths(before, after map[string]string) []FileChange {
	seen := map[string]bool{}
	var out []FileChange
	for path, hash := range before {
		seen[path] = true
		if next, ok := after[path]; !ok {
			out = append(out, FileChange{Path: path, Before: hash})
		} else if next != hash {
			out = append(out, FileChange{Path: path, Before: hash, After: next})
		}
	}
	for path, hash := range after {
		if seen[path] {
			continue
		}
		out = append(out, FileChange{Path: path, After: hash})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Summarize renders a diff the way `collider sync --diff` prints it: one line per skill,
// then one line per changed file. Empty when the upstream did not move.
func Summarize(d UpstreamDiff) string {
	if d.Empty() {
		return ""
	}
	head := d.Name
	if d.Commit != "" {
		head += " @ " + shortCommit(d.Commit)
	}
	out := head + "\n"
	for _, sk := range d.Skills {
		out += fmt.Sprintf("  %-8s %s\n", sk.Status, sk.Skill)
		for _, file := range sk.Changed {
			out += "           " + describeChange(file) + "\n"
		}
	}
	return out
}

func describeChange(file FileChange) string {
	switch {
	case file.Before == "":
		return "+ " + file.Path
	case file.After == "":
		return "- " + file.Path
	default:
		return "~ " + file.Path
	}
}

func shortCommit(commit string) string {
	if len(commit) > 8 {
		return commit[:8]
	}
	return commit
}
