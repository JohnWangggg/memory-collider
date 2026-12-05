package appui

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// uiPreferences is the one file the window owns. The evidence ledgers stay
// read-only to the GUI; this is the window's own appearance setting, beside
// them only because every Memory Collider state file lives in state/.
type uiPreferences struct {
	Skin string `json:"skin"`
}

const (
	skinObsidianName    = "obsidian"
	skinPaperBlueName   = "paper-blue"
	skinPaperOrangeName = "paper-orange"
)

var skinOrder = []string{skinObsidianName, skinPaperBlueName, skinPaperOrangeName}

func uiPrefsPath(home string) string {
	dir := stateDir(home)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "ui_prefs.json")
}

func loadUIPrefs(home string) uiPreferences {
	prefs := uiPreferences{Skin: skinObsidianName}
	path := uiPrefsPath(home)
	if path == "" {
		return prefs
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return prefs
	}
	_ = json.Unmarshal(data, &prefs)
	if skinIndexFor(prefs.Skin) < 0 {
		prefs.Skin = skinObsidianName
	}
	return prefs
}

func saveUIPrefs(home string, prefs uiPreferences) error {
	path := uiPrefsPath(home)
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return paths.WriteSecretFile(path, append(data, '\n'))
}

func skinIndexFor(name string) int {
	for i, candidate := range skinOrder {
		if candidate == name {
			return i
		}
	}
	return -1
}
