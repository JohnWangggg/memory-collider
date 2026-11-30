package cli

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// projectFilter narrows a collide run to one project's threads.
//
// The match has to be a path prefix, not a substring: a thread's ProjectHint is
// the working directory the session ran in, or empty when the source only knows a
// prose title, so matching "crawler" against a title would silently pull in
// unrelated conversations. A hint that is not a path cannot be attributed to a
// project, and is therefore excluded — with a count, so the operator can see that
// the filter did something instead of assuming there was no friction.
type projectFilter struct {
	root string
	// scope is the configured project scope this path belongs to, when one
	// exists. A path outside every configured project is still a legitimate
	// filter target (the user may be checking a repo before adding it), it just
	// cannot narrow compile destinations.
	scope string
	// spaces are the Nowledge Mem spaces the project scope declares. A project
	// whose threads live in `work` must not pull `personal` into its collision
	// run: the declaration exists so a reviewer can verify the promise by reading
	// their own config, and `--project` is where it has to take effect.
	spaces []string
}

// newProjectFilter validates --project and maps it onto a configured scope.
func newProjectFilter(cfg *config.Config, raw string) (projectFilter, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return projectFilter{}, nil
	}
	root := config.ExpandPath(raw)
	absolute, err := filepath.Abs(root)
	if err == nil {
		root = absolute
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	filter := projectFilter{root: filepath.Clean(root)}
	for _, project := range cfg.Scopes.Projects {
		candidate := filepath.Clean(config.ExpandPath(project.Root))
		if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
			candidate = resolved
		}
		if candidate == filter.root {
			filter.scope = config.ScopeForProject(project.ID)
			filter.spaces = project.Spaces
			break
		}
	}
	return filter, nil
}

// active reports whether the filter narrows anything.
func (f projectFilter) active() bool { return f.root != "" }

// describe names the filter for progress output, including the scope it maps to
// so an operator can tell a configured project from a bare path.
func (f projectFilter) describe() string {
	if !f.active() {
		return ""
	}
	if f.scope == "" {
		return f.root + " (not a configured project)"
	}
	if len(f.spaces) > 0 {
		return f.root + " (" + f.scope + ", Mem space(s) " + strings.Join(f.spaces, ", ") + ")"
	}
	return f.root + " (" + f.scope + ")"
}

// keeps reports whether a thread belongs to this project. A thread with no hint
// is dropped: it cannot be attributed, and guessing would defeat the filter.
func (f projectFilter) keeps(thread trace.Thread) bool {
	if !f.active() {
		return true
	}
	hint := normalizeHint(thread.ProjectHint)
	if hint == "" || !filepath.IsAbs(hint) {
		return false
	}
	return hint == f.root || strings.HasPrefix(hint, f.root+string(filepath.Separator))
}

// normalizeHint turns a ProjectHint into an absolute, symlink-free path when it
// is one. A cwd recorded as "~/code/x" or a relative "./x" is still a path; a
// title is not and comes back empty.
func normalizeHint(hint string) string {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return ""
	}
	if strings.HasPrefix(hint, "~") {
		hint = config.ExpandPath(hint)
	}
	if !filepath.IsAbs(hint) {
		return ""
	}
	clean := filepath.Clean(hint)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

// applyProjectFilter drops threads outside the project and reports how many it
// dropped for each reason, so "0 threads matched" is never ambiguous.
func applyProjectFilter(threads []trace.Thread, filter projectFilter) ([]trace.Thread, error) {
	if !filter.active() {
		return threads, nil
	}
	kept := make([]trace.Thread, 0, len(threads))
	outside := 0
	untitled := 0
	for _, thread := range threads {
		if filter.keeps(thread) {
			kept = append(kept, thread)
			continue
		}
		if normalizeHint(thread.ProjectHint) == "" {
			untitled++
		} else {
			outside++
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("no thread belongs to %s: %d outside it, %d with no project path", filter.describe(), outside, untitled)
	}
	return kept, nil
}
