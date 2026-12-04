// Package projects keeps the registry of project directories whose privacy level a
// human has confirmed.
//
// 设计规格 FR-3 L3 requires that a project directory seen for the first time is not
// sent to a remote gateway until someone says what it is: local-locked, or allowed to
// leave after masking. The registry is that answer, kept on disk so the question is
// asked once per project rather than once per patrol.
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// Privacy is the level a project was confirmed at.
type Privacy string

const (
	// Local keeps every request for this project on a local gateway.
	Local Privacy = "local"
	// Remote allows this project's masked payloads to reach a remote gateway.
	Remote Privacy = "remote"
)

// Entry is one confirmed project.
type Entry struct {
	Project     string  `json:"project"`
	Privacy     Privacy `json:"privacy"`
	ConfirmedAt string  `json:"confirmed_at"`
	Source      string  `json:"source,omitempty"`
	Note        string  `json:"note,omitempty"`
}

// Verdict is what the registry says about one directory. Withheld marks a
// confirmed-local project inside a run that can reach a remote gateway: its
// threads never leave the machine, so the run must drop them — loudly — rather
// than refuse to answer for every other project at once.
type Verdict struct {
	Project   string
	Known     bool
	Privacy   Privacy
	Confirmed string
	Withheld  bool
}

// Registry is the on-disk set of confirmed projects.
type Registry struct {
	path    string
	entries map[string]Entry
	dirty   bool
}

// FilePath is where the registry lives, under the layout 设计规格:231 documents.
func FilePath(home string) string {
	return filepath.Join(home, "state", "known_projects.json")
}

// Load reads the registry. A missing file is an empty registry, not an error: the
// first run on a new machine has confirmed nothing and must still start.
//
// A corrupt file is an error. Silently forgetting every confirmation would re-send a
// local-locked project the moment a write was interrupted, which is the one failure
// this file exists to prevent.
func Load(home string) (*Registry, error) {
	reg := &Registry{path: FilePath(home), entries: map[string]Entry{}}
	raw, err := os.ReadFile(reg.path)
	if errors.Is(err, os.ErrNotExist) {
		return reg, nil
	}
	if err != nil {
		return reg, fmt.Errorf("read %s: %w", reg.path, err)
	}
	var file struct {
		Version  string  `json:"version"`
		Projects []Entry `json:"projects"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return reg, fmt.Errorf("%s: %w", reg.path, err)
	}
	for _, entry := range file.Projects {
		key := Key(entry.Project)
		if key == "" {
			continue
		}
		if entry.Privacy != Local && entry.Privacy != Remote {
			return reg, fmt.Errorf("%s: %s has privacy %q; expected local or remote", reg.path, entry.Project, entry.Privacy)
		}
		reg.entries[key] = entry
	}
	return reg, nil
}

// Key normalizes a project directory for comparison. The same project reaches the
// registry as a path from Claude Code, a title from Nowledge Mem and a directory from
// opencode, so trailing separators and redundant components have to go — but a
// case-insensitive filesystem is not assumed, because most are not.
func Key(project string) string {
	trimmed := strings.TrimSpace(project)
	if trimmed == "" {
		return ""
	}
	if trimmed == Unattributed {
		return trimmed
	}
	trimmed = paths.Clean(trimmed)
	if trimmed == "." || trimmed == "/" || trimmed == string(filepath.Separator) {
		return ""
	}
	return trimmed
}

// Unattributed is the sentinel project key for threads whose source records no
// working directory (cursor's composer store is the known case). Their content
// still leaves the machine on a remote run, so they must pass the same first-seen
// gate as a named project — confirming the sentinel means "unattributed sessions
// may go remote, masked", not that any particular project was vouched for.
const Unattributed = "(unattributed threads)"

// Decide answers whether this project may be sent, and records nothing.
func (r *Registry) Decide(project string) Verdict {
	key := Key(project)
	verdict := Verdict{Project: project}
	if key == "" {
		// A thread with no project hint is not a new project, it is a thread that did
		// not say where it came from; the caller decides what that means.
		return verdict
	}
	entry, known := r.entries[key]
	verdict.Known = known
	if known {
		verdict.Privacy = entry.Privacy
		verdict.Confirmed = entry.ConfirmedAt
	}
	return verdict
}

// Confirm records a privacy level, replacing an earlier answer.
func (r *Registry) Confirm(project string, level Privacy, source, note string) error {
	key := Key(project)
	if key == "" {
		return fmt.Errorf("a project needs a directory; %q is empty", project)
	}
	if level != Local && level != Remote {
		return fmt.Errorf("privacy must be %q or %q, got %q", Local, Remote, level)
	}
	r.entries[key] = Entry{
		Project:     key,
		Privacy:     level,
		ConfirmedAt: time.Now().UTC().Format(time.RFC3339),
		Source:      source,
		Note:        note,
	}
	r.dirty = true
	return nil
}

// Forget drops a confirmation, so the project is asked about again.
func (r *Registry) Forget(project string) bool {
	key := Key(project)
	if _, ok := r.entries[key]; !ok {
		return false
	}
	delete(r.entries, key)
	r.dirty = true
	return true
}

// Entries lists the confirmations, sorted by project.
func (r *Registry) Entries() []Entry {
	out := make([]Entry, 0, len(r.entries))
	for _, entry := range r.entries {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out
}

// Len counts the confirmations.
func (r *Registry) Len() int { return len(r.entries) }

// Save writes the registry. It is skipped when nothing changed so a patrol that read
// only does not touch the file.
func (r *Registry) Save() error {
	if !r.dirty {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(r.path), err)
	}
	file := struct {
		Version  string  `json:"version"`
		Projects []Entry `json:"projects"`
	}{Version: "1", Projects: r.Entries()}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	temp, err := os.CreateTemp(filepath.Dir(r.path), ".known_projects-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, r.path)
}

// Settle is the whole first-seen policy in one call: it decides each project, refuses
// the ones that would leave the machine unconfirmed, and records the ones that stay
// local.
//
// The asymmetry is deliberate. A local-only run cannot leak, so an unconfirmed project
// is recorded as local and the run continues — blocking it would make the first run on
// a new machine impossible for no benefit. An unconfirmed project in a run that will
// reach a remote gateway is exactly the case the requirement names, so it stops and
// names the command that answers the question. A confirmed-local project in the same
// run is quieter: the lock is already settled, so the verdict only marks it Withheld
// and the caller drops those threads with loud disclosure.
func Settle(registry *Registry, projects []string, remote bool) (Verdicts []Verdict, err error) {
	seen := map[string]bool{}
	for _, project := range projects {
		key := Key(project)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		verdict := registry.Decide(project)
		switch {
		case verdict.Known && verdict.Privacy == Local && remote:
			// A confirmed-local project in a remote run is not an error: the lock
			// means its threads never leave the machine, and withholding them is
			// exactly how the run honors it. Refusing the whole run instead would
			// make one locked project silence every other project's patrol —
			// a privacy promise is no reason to stop learning from the work that
			// is allowed to leave.
			verdict.Withheld = true
		case verdict.Known && verdict.Privacy == Remote && !remote:
			// Allowed but unnecessary: the run is local, so nothing leaves. Not an
			// error, and not silently rewritten either.
		case !verdict.Known && remote:
			err = errors.Join(err, fmt.Errorf("%s has not been seen before; confirm it with `collider projects confirm %s --privacy local` (keep it home) or `--privacy remote` (masked egress)", key, key))
		case !verdict.Known && !remote:
			if confirmErr := registry.Confirm(key, Local, "auto", "first seen on a local-only run"); confirmErr != nil {
				err = errors.Join(err, confirmErr)
			}
			verdict.Known, verdict.Privacy = true, Local
		}
		Verdicts = append(Verdicts, verdict)
	}
	return Verdicts, err
}
