// Package trigger ships Memory Collider's thin trigger SKILL.md: the only thing a host
// agent is allowed to load. It launches one deterministic collision run and hands
// the review back to the human in the terminal (设计规格 D2 / §Phase 1).
package trigger

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// Name is the skill directory name the harness will see.
const Name = "memory-collider"

//go:embed SKILL.md
var content string

// Content is the trigger skill body, frontmatter included.
func Content() string { return content }

// Path is where the skill lives for one Agent Skills directory.
func Path(skillsDir string) string {
	return filepath.Join(skillsDir, Name, "SKILL.md")
}

// Install writes the trigger skill under skillsDir. An existing external symlink is
// never written through, and any other existing file is only replaced when its
// content actually differs, so `collider init` stays idempotent.
// ErrStale reports a trigger file that exists but is not the embedded copy: either an
// older release wrote it or a human edited it.
var ErrStale = errors.New("a trigger skill already exists and differs from this release")

func Install(skillsDir string, force bool) (string, bool, error) {
	if skillsDir == "" {
		return "", false, fmt.Errorf("no Agent Skills directory configured")
	}
	dest := Path(skillsDir)
	if info, err := os.Lstat(filepath.Dir(dest)); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return dest, false, fmt.Errorf("%s is an external symlink; run `collider adopt %s` first", filepath.Dir(dest), filepath.Dir(dest))
	}
	if existing, err := os.ReadFile(dest); err == nil {
		if string(existing) == content {
			return dest, false, nil
		}
		// `trigger status` tells the reader to reinstall with --force, which implies
		// the plain call does not overwrite. It did: the file was replaced and any
		// hand edit in it disappeared, which is the one thing every other write path
		// in this tool preserves.
		if !force {
			return dest, false, ErrStale
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return dest, false, err
	}
	if err := paths.WriteFile(dest, []byte(content), 0o600); err != nil {
		return dest, false, err
	}
	return dest, true, nil
}

// Installed reports whether the trigger skill is present and current.
func Installed(skillsDir string) (bool, bool) {
	existing, err := os.ReadFile(Path(skillsDir))
	if err != nil {
		return false, false
	}
	return true, string(existing) == content
}

// Verify is a cheap sanity check that the embedded copy is still a valid skill:
// frontmatter present, kebab-case name, a description, and no write verbs that
// would let the agent apply its own proposal.
func Verify() error {
	stripped := strings.TrimSpace(content)
	if !strings.HasPrefix(stripped, "---\n") {
		return fmt.Errorf("trigger SKILL.md has no frontmatter")
	}
	end := strings.Index(stripped[4:], "\n---")
	if end < 0 {
		return fmt.Errorf("trigger SKILL.md frontmatter is unterminated")
	}
	header := stripped[4 : 4+end]
	if !strings.Contains(header, "name: "+Name) {
		return fmt.Errorf("trigger frontmatter does not name %q", Name)
	}
	if !strings.Contains(header, "description: ") {
		return fmt.Errorf("trigger frontmatter has no description")
	}
	body := stripped[4+end:]
	for _, verb := range []string{"collider apply", "collider rollback", "collider adopt"} {
		// Mentioning them is required (the skill must forbid them); running them is not.
		if strings.Contains(body, "Run "+verb) || strings.Contains(body, "run "+verb) {
			return fmt.Errorf("trigger body instructions the agent to %q", verb)
		}
	}
	return nil
}
