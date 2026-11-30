// Package binding maintains bindings.yaml: which target-end skill maps to which
// canonical skill and which Nowledge Mem skill id. It is the one place that knows
// a skill's provenance across the four write destinations.
package binding

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"
)

// Version is the bindings.yaml schema version.
const Version = "1"

// Binding is one row of the table.
type Binding struct {
	Skill    string   `yaml:"skill"`              // canonical skill name
	Scope    string   `yaml:"scope,omitempty"`    // global | project:<id>
	Upstream string   `yaml:"upstream,omitempty"` // upstream subscription it came from
	MemID    string   `yaml:"mem_skill_id,omitempty"`
	Sources  []string `yaml:"sources,omitempty"` // adopted target paths
	Adopted  string   `yaml:"adopted_at,omitempty"`
}

// Table is the file.
type Table struct {
	Version  string    `yaml:"version"`
	Bindings []Binding `yaml:"bindings"`
}

// Load reads the table, returning an empty one when the file is absent.
func Load(path string) (*Table, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Table{Version: Version}, nil
		}
		return nil, err
	}
	var table Table
	if err := yaml.Unmarshal(raw, &table); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if table.Version == "" {
		table.Version = Version
	}
	return &table, nil
}

// Save writes the table atomically with 0600.
func (t *Table) Save(path string) error {
	if t.Version == "" {
		t.Version = Version
	}
	sort.SliceStable(t.Bindings, func(i, j int) bool {
		if t.Bindings[i].Scope != t.Bindings[j].Scope {
			return t.Bindings[i].Scope < t.Bindings[j].Scope
		}
		return t.Bindings[i].Skill < t.Bindings[j].Skill
	})
	raw, err := yaml.Marshal(t)
	if err != nil {
		return err
	}
	header := "# Upstream skill <-> canonical skill <-> Nowledge Mem skill binding table.\n" +
		"# `collider sync` fills base/lock entries; `collider adopt` registers hand-edited skills.\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".bindings-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write([]byte(header + string(raw))); err != nil {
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
	return os.Rename(name, path)
}

// Find returns the row for a canonical skill, or nil.
func (t *Table) Find(skill, scope string) *Binding {
	for i := range t.Bindings {
		if t.Bindings[i].Skill == skill && t.Bindings[i].Scope == scope {
			return &t.Bindings[i]
		}
	}
	return nil
}

// Upsert records a binding, merging duplicate sources instead of duplicating a row.
func (t *Table) Upsert(row Binding) *Binding {
	if row.Scope == "" {
		row.Scope = "global"
	}
	existing := t.Find(row.Skill, row.Scope)
	if existing == nil {
		t.Bindings = append(t.Bindings, row)
		return &t.Bindings[len(t.Bindings)-1]
	}
	for _, source := range row.Sources {
		if !contains(existing.Sources, source) {
			existing.Sources = append(existing.Sources, source)
		}
	}
	if row.MemID != "" {
		existing.MemID = row.MemID
	}
	if row.Upstream != "" {
		existing.Upstream = row.Upstream
	}
	if row.Adopted != "" {
		existing.Adopted = row.Adopted
	}
	return existing
}

// Remove drops a row and reports whether it existed.
func (t *Table) Remove(skill, scope string) bool {
	for i := range t.Bindings {
		if t.Bindings[i].Skill == skill && t.Bindings[i].Scope == scope {
			t.Bindings = append(t.Bindings[:i], t.Bindings[i+1:]...)
			return true
		}
	}
	return false
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
