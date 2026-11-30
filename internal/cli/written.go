package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// writtenState remembers, per path, the hash of the bytes collider itself last wrote
// there. It is the other half of the optimistic lock: the plan's hash catches an
// edit made while the run is in flight, and this catches an edit made since the
// previous run.
//
// Without it a compile happily overwrote a target someone had hand-edited
// because the file looked like "a target we own" and nothing compared the bytes.
// Fenced-block writes do not consult it: injecting a block preserves every line
// outside the fence, so an outside edit survives and a refusal would only get in
// the way.
type writtenState struct {
	// Version lets a later binary recognise a file it must not guess about.
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

const writtenStateVersion = 1

// writtenStatePath is state/written.json under the Memory Collider home.
func writtenStatePath(home string) string {
	return filepath.Join(home, "state", "written.json")
}

// loadWritten reads the record. A missing file is an empty record (first run, or
// an install from before the record existed) and a corrupt one is an error: a
// silently emptied record would turn every later stale-write check into a pass.
func loadWritten(home string) (*writtenState, error) {
	state := &writtenState{Version: writtenStateVersion, Files: map[string]string{}}
	raw, err := os.ReadFile(writtenStatePath(home))
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, state); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", writtenStatePath(home), err)
	}
	if state.Files == nil {
		state.Files = map[string]string{}
	}
	return state, nil
}

// save writes the record atomically, creating state/ when a fresh home has none.
func (w *writtenState) save(home string) error {
	w.Version = writtenStateVersion
	raw, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return paths.WriteSecretFile(writtenStatePath(home), append(raw, '\n'))
}

// record stamps every row this run actually wrote. Rows that were skipped or
// refused say nothing about the disk, so they leave the record alone.
func (w *writtenState) record(rows []txnFile) {
	if w.Files == nil {
		w.Files = map[string]string{}
	}
	for _, row := range rows {
		if row.Action != "create" && row.Action != "update" {
			continue
		}
		w.Files[row.Path] = row.HashTo
	}
}
