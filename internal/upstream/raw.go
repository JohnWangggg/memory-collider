package upstream

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
)

// userAgent identifies Memory Collider to raw_url hosts.
const userAgent = "memory-collider-cli"

// syncRawURL downloads one SKILL.md, honouring If-None-Match so an unchanged
// upstream costs a 304 instead of a body (设计规格 FR-1).
func syncRawURL(up config.Upstream, cacheRoot, ifNoneMatch string) (Fetched, error) {
	dir := filepath.Join(cacheRoot, up.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Fetched{}, err
	}
	req, err := http.NewRequest(http.MethodGet, up.URL, nil)
	if err != nil {
		return Fetched{}, err
	}
	req.Header.Set("User-Agent", userAgent)
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Fetched{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		skills, skillsErr := collectSkills(dir, []string{"."})
		if skillsErr != nil {
			return Fetched{}, skillsErr
		}
		return Fetched{Name: up.Name, Type: up.Type, Root: dir, Skills: skills, ETag: ifNoneMatch, NotModified: true}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Fetched{}, fmt.Errorf("GET %s: %s", up.URL, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRawBytes+1))
	if err != nil {
		return Fetched{}, err
	}
	if len(body) > maxRawBytes {
		return Fetched{}, fmt.Errorf("%s exceeds the 1 MB raw_url cap", up.URL)
	}

	name := skillNameFromURL(up.URL)
	target := filepath.Join(dir, name)
	if err := os.MkdirAll(target, 0o700); err != nil {
		return Fetched{}, err
	}
	entry := filepath.Join(target, SkillFileName)
	if err := paths.WriteSecretFile(entry, body); err != nil {
		return Fetched{}, err
	}
	sha, err := hashFile(entry)
	if err != nil {
		return Fetched{}, err
	}
	return Fetched{
		Name:   up.Name,
		Type:   up.Type,
		Root:   dir,
		ETag:   resp.Header.Get("ETag"),
		Skills: []Skill{{Name: name, Path: name, Files: map[string]string{SkillFileName: sha}}},
	}, nil
}

// skillNameFromURL takes the directory holding SKILL.md:
// .../skills/go-concurrency/SKILL.md -> go-concurrency, and falls back to
// "skill" when the URL gives no directory (a bare host is not a skill name).
func skillNameFromURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	path := rawURL
	if err == nil {
		path = parsed.Path
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 {
		return "skill"
	}
	name := parts[len(parts)-2]
	if name == "" || strings.EqualFold(name, SkillFileName) || strings.Contains(name, ":") {
		return "skill"
	}
	return name
}
