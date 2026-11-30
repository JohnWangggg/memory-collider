// Package upstream fetches subscribed skill sources and snapshots their Base state
// (设计规格 FR-1, D9).
package upstream

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Skill is one skill directory found in an upstream source.
type Skill struct {
	Name  string            `json:"name"`
	Path  string            `json:"path"`
	Files map[string]string `json:"files"` // repo-relative path -> sha256
	// Content carries a snapshot that is not a one-to-one copy of a directory:
	// an OKF knowledge pack holds one markdown note per skill, and a note's
	// one-hop references live elsewhere in the pack. When Content is set the
	// snapshot is written from these bytes instead of copied from disk, with
	// keys relative to the skill's base directory.
	Content map[string]string `json:"-"`
}

// Hashes returns the snapshot hashes recorded in the lockfile. A Content-based
// skill hashes its in-memory bytes; a disk-backed one already holds hashes.
func (s Skill) Hashes() map[string]string {
	if len(s.Content) == 0 {
		return s.Files
	}
	hashes := make(map[string]string, len(s.Content))
	for rel, body := range s.Content {
		hashes[rel] = hashBytes([]byte(body))
	}
	return hashes
}

// Fetched is the result of materializing one upstream.
type Fetched struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Commit      string   `json:"commit,omitempty"`
	Root        string   `json:"root"`
	Skills      []Skill  `json:"skills"`
	Ignored     []string `json:"ignored,omitempty"`
	ETag        string   `json:"etag,omitempty"`
	NotModified bool     `json:"not_modified,omitempty"`
}

// SkillFileName is the entry file every skill directory must carry.
const SkillFileName = "SKILL.md"

// maxRawBytes caps raw_url bodies (设计规格 FR-1: 1 MB).
const maxRawBytes = 1 << 20

// ignoredDirs are never traversed inside a local_dir upstream.
var ignoredDirs = map[string]bool{".git": true, ".obsidian": true, ".trash": true}

// scanDir walks root and records every regular file's sha256, skipping ignored
// directories and symlinks (a symlink can point outside the subscription).
func hashBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func scanDir(root string) (map[string]string, []string, error) {
	files := make(map[string]string)
	var ignored []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != root && ignoredDirs[entry.Name()] {
				ignored = append(ignored, path)
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			ignored = append(ignored, path)
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sum, err := hashFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = sum
		return nil
	})
	sort.Strings(ignored)
	return files, ignored, err
}

func hashFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// collectSkills turns a fetched tree into skills: either the given paths are skill
// directories themselves, or they are containers holding skill subdirectories.
func collectSkills(root string, paths []string) ([]Skill, error) {
	var skills []Skill
	seen := make(map[string]bool)
	add := func(dir string) error {
		abs := filepath.Join(root, filepath.FromSlash(dir))
		if _, err := os.Stat(filepath.Join(abs, SkillFileName)); err != nil {
			return nil
		}
		name := filepath.Base(abs)
		if seen[name] {
			return fmt.Errorf("duplicate skill name %q under %s", name, dir)
		}
		seen[name] = true
		files, _, err := scanDir(abs)
		if err != nil {
			return err
		}
		skills = append(skills, Skill{Name: name, Path: filepath.ToSlash(dir), Files: files})
		return nil
	}

	for _, rel := range paths {
		rel = strings.TrimSuffix(filepath.ToSlash(rel), "/")
		abs := filepath.Join(root, filepath.FromSlash(rel))
		entries, err := os.ReadDir(abs)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", rel, err)
		}
		if _, statErr := os.Stat(filepath.Join(abs, SkillFileName)); statErr == nil {
			if err := add(rel); err != nil {
				return nil, err
			}
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || ignoredDirs[entry.Name()] {
				continue
			}
			if err := add(filepath.ToSlash(filepath.Join(rel, entry.Name()))); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return skills, nil
}
