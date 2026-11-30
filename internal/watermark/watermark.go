// Package watermark records how far each thread has already been consumed, so a
// weekly run does not re-extract the same old conversations (需求 §4.4 增量水位线).
package watermark

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"time"

	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// Version is the on-disk schema version.
const Version = "1"

// Entry is one thread's consumed progress.
type Entry struct {
	Adapter       string `json:"adapter"`
	SpaceID       string `json:"space_id"`
	ThreadID      string `json:"thread_id"`
	LastIndex     int    `json:"last_message_index"`
	LastSource    string `json:"source,omitempty"`
	LastSeenAt    string `json:"last_seen_at,omitempty"`
	LastCollision string `json:"last_collision_report,omitempty"`
}

// File is the whole state/watermarks.json document.
type File struct {
	Version string  `json:"version"`
	Entries []Entry `json:"entries"`
}

// Store is a loaded watermark file. A nil *Store is valid and skips nothing, so a
// caller that could not read the file still runs instead of failing closed on state.
type Store struct {
	path    string
	entries map[string]Entry
	dirty   bool
}

// FilePath is the state file location.
func FilePath(home string) string { return filepath.Join(home, "state", "watermarks.json") }

// Load reads the store. A missing file is an empty store, not an error: the first run
// has no watermarks and must still work.
func Load(home string) (*Store, error) {
	store := &Store{path: FilePath(home), entries: map[string]Entry{}}
	data, err := os.ReadFile(store.path)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return nil, fmt.Errorf("read watermarks: %w", err)
	}
	var file File
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", store.path, err)
	}
	for _, entry := range file.Entries {
		store.entries[keyOf(entry.Adapter, entry.SpaceID, entry.ThreadID)] = entry
	}
	return store, nil
}

// keyOf is the identity of a consumed thread. The space is part of it because the same
// thread id can exist in two spaces with different content.
func keyOf(adapter, spaceID, threadID string) string {
	return adapter + "\x00" + spaceID + "\x00" + threadID
}

// Consumed reports the highest message index already sent for this thread, and whether
// there is anything new. A thread whose latest message is not past the watermark has
// nothing to add: sending it again buys the same clusters a second time.
func (s *Store) Consumed(thread trace.Thread) (int, bool) {
	if s == nil {
		return 0, true
	}
	entry, ok := s.entries[keyOf(thread.Source, thread.SpaceID, thread.ID)]
	if !ok {
		return 0, true
	}
	return entry.LastIndex, lastIndex(thread) > entry.LastIndex
}

// lastIndex is the highest message index in the thread, not the length: replay windows
// keep original indices, and a thread resumed mid-conversation starts above zero.
func lastIndex(thread trace.Thread) int {
	last := -1
	for _, msg := range thread.Messages {
		if msg.Index > last {
			last = msg.Index
		}
	}
	return last
}

// Record marks a thread consumed up to its latest message.
func (s *Store) Record(thread trace.Thread, report string) {
	if s == nil {
		return
	}
	index := lastIndex(thread)
	if index < 0 {
		return
	}
	// A watermark marks what has already been sent, so a lower reading is never
	// newer information. Without this guard a caller that hands over a
	// ReplayWindow-trimmed thread rewinds the mark and the next run re-sends
	// messages the user has already seen.
	key := keyOf(thread.Source, thread.SpaceID, thread.ID)
	if previous, ok := s.entries[key]; ok && previous.LastIndex > index {
		index = previous.LastIndex
	}
	s.entries[key] = Entry{
		Adapter:       thread.Source,
		SpaceID:       thread.SpaceID,
		ThreadID:      thread.ID,
		LastIndex:     index,
		LastSource:    thread.Source,
		LastSeenAt:    time.Now().UTC().Format(time.RFC3339),
		LastCollision: report,
	}
	s.dirty = true
}

// Forget drops a thread's progress so the next run reads it again.
func (s *Store) Forget(adapter, spaceID, threadID string) {
	if s == nil {
		return
	}
	if _, ok := s.entries[keyOf(adapter, spaceID, threadID)]; !ok {
		return
	}
	delete(s.entries, keyOf(adapter, spaceID, threadID))
	s.dirty = true
}

// Save writes the store 0600. Unchanged content is skipped so a run that consumed
// nothing does not touch the mtime a user may be watching.
func (s *Store) Save() error {
	if s == nil || !s.dirty {
		return nil
	}
	file := File{Version: Version}
	for _, entry := range s.entries {
		file.Entries = append(file.Entries, entry)
	}
	sort.Slice(file.Entries, func(i, j int) bool {
		return keyOf(file.Entries[i].Adapter, file.Entries[i].SpaceID, file.Entries[i].ThreadID) <
			keyOf(file.Entries[j].Adapter, file.Entries[j].SpaceID, file.Entries[j].ThreadID)
	})
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	if err := paths.WriteSecretFile(s.path, append(data, '\n')); err != nil {
		return err
	}
	s.dirty = false
	return nil
}

// Len is the number of tracked threads, for `collider status`.
func (s *Store) Len() int {
	if s == nil {
		return 0
	}
	return len(s.entries)
}
