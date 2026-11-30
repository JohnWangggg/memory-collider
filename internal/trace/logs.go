package trace

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// ClaudeCodeSession is one session file found on disk.
//
// Agent is set for a subagent transcript (设计规格 FR-2: 「<session-id>/subagents/
// agent-*.jsonl」). Those files live one level deeper than a session, so the
// project they belong to is the grandparent directory — reading Base(Dir) there
// would file every subagent under a project literally named "subagents".
type ClaudeCodeSession struct {
	Path     string
	Project  string
	Session  string
	Agent    string
	Modified time.Time
}

// FindClaudeCodeSessions lists recent Claude Code session logs under logsDir.
//
// Claude Code stores one file per session at
// <logs_dir>/<encoded-project-path>/<session-id>.jsonl, so the project name is the
// directory and the session id is the file stem. Returning newest-first lets the
// caller cap by count and still see the freshest work.
func FindClaudeCodeSessions(logsDir string, since time.Time) ([]ClaudeCodeSession, error) {
	dir := config.ExpandPath(logsDir)
	if dir == "" {
		return nil, nil
	}
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			// A machine without Claude Code is not an error: the adapter is simply idle.
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}

	var found []ClaudeCodeSession
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			// One unreadable directory must not hide the sessions next to it.
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		info, statErr := entry.Info()
		if statErr != nil {
			return nil
		}
		if info.ModTime().Before(since) {
			return nil
		}
		found = append(found, describeSession(path, info.ModTime()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", dir, err)
	}
	sort.Slice(found, func(i, j int) bool {
		if !found[i].Modified.Equal(found[j].Modified) {
			return found[i].Modified.After(found[j].Modified)
		}
		return found[i].Path < found[j].Path
	})
	return found, nil
}

// describeSession derives the project a log belongs to.
//
// A session log sits at <project>/<session>.jsonl; a subagent log sits at
// <project>/<session>/subagents/agent-<id>.jsonl. Both must report the same
// project, because the project is what a collision is about.
func describeSession(path string, modified time.Time) ClaudeCodeSession {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	dir := filepath.Dir(path)
	session := ClaudeCodeSession{Path: path, Modified: modified, Session: stem}
	if filepath.Base(dir) != "subagents" {
		session.Project = filepath.Base(dir)
		return session
	}
	// <project>/<session>/subagents/agent-<id>.jsonl: the session UUID is a level
	// below the project, so the project is two directories up from the log.
	sessionDir := filepath.Dir(dir)
	session.Project = filepath.Base(filepath.Dir(sessionDir))
	session.Session = filepath.Base(sessionDir)
	session.Agent = stem
	return session
}

// LoadClaudeCodeSessions reads up to limit sessions within the last days. Unparseable
// files are skipped and named, because a half-written session is normal while an agent
// is running and must not abort a weekly patrol.
//
// days <= 0 means no window at all: `--days 0` is how a reviewer asks for the whole
// history, and silently substituting a 7-day default answered a different question.
func LoadClaudeCodeSessions(logsDir string, days, limit int) ([]Thread, []string, error) {
	var since time.Time
	if days > 0 {
		since = time.Now().AddDate(0, 0, -days)
	}
	sessions, err := FindClaudeCodeSessions(logsDir, since)
	if err != nil {
		return nil, nil, err
	}
	threads := make([]Thread, 0, len(sessions))
	var skipped []string
	for _, session := range sessions {
		if limit > 0 && len(threads) >= limit {
			break
		}
		thread, loadErr := LoadClaudeCodeJSONL(session.Path)
		if loadErr != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", filepath.Base(session.Path), loadErr))
			continue
		}
		if len(thread.Messages) == 0 {
			continue
		}
		applySessionIdentity(&thread, session)
		threads = append(threads, thread)
	}
	return threads, skipped, nil
}

// LoadClaudeCodeThread reads the one session a thread id names. Parsing every
// session on disk to return one conversation is what `--thread` must not do: the
// flag is the narrowest query the tool has.
//
// The id is `claude-code-<session>` or, for a subagent transcript,
// `claude-code-<session>/<agent>`. A name that matches no file is not an error: it
// returns no threads and the caller decides what that means.
func LoadClaudeCodeThread(logsDir, threadID string) ([]Thread, []string, error) {
	reference, ok := strings.CutPrefix(threadID, "claude-code-")
	if !ok || reference == "" {
		return nil, nil, nil
	}
	sessionID, agentID := reference, ""
	if before, after, isSubagent := strings.Cut(reference, "/"); isSubagent {
		sessionID, agentID = before, after
	}
	sessions, err := FindClaudeCodeSessions(logsDir, time.Time{})
	if err != nil {
		return nil, nil, err
	}
	for _, session := range sessions {
		if session.Session != sessionID || session.Agent != agentID {
			continue
		}
		thread, loadErr := LoadClaudeCodeJSONL(session.Path)
		if loadErr != nil {
			return nil, []string{fmt.Sprintf("%s: %v", filepath.Base(session.Path), loadErr)}, nil
		}
		if len(thread.Messages) == 0 {
			return nil, nil, nil
		}
		applySessionIdentity(&thread, session)
		return []Thread{thread}, nil, nil
	}
	return nil, nil, nil
}

// applySessionIdentity stamps what only the file's location knows: the project a
// subagent belongs to and the id that names a subagent transcript. A subagent is
// its own thread but must not be attributed to a project called "subagents", and
// the log's own cwd is an absolute path, so the encoded directory only fills a gap.
func applySessionIdentity(thread *Thread, session ClaudeCodeSession) {
	if thread.ProjectHint == "" && session.Project != "" {
		thread.ProjectHint = session.Project
	}
	if session.Agent != "" {
		thread.ID = "claude-code-" + session.Session + "/" + session.Agent
	}
}
