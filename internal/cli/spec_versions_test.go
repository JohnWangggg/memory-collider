package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// specRecord is docs/spec-versions.json: the external specifications this tool speaks
// and when they were last read. Two failures matter and they are the same failure —
// a record that disagrees with the code, and a record nobody has refreshed. The first
// says the code drifted from the document; the second says the document may have
// drifted from the world, which the build cannot see and a date can.
type specRecord struct {
	WindowDays int `json:"window_days"`
	MCP        struct {
		Current              string `json:"current"`
		LegacyNewestReviewed string `json:"legacy_newest_reviewed"`
		VerifiedAt           string `json:"verified_at"`
		Source               string `json:"source"`
	} `json:"mcp"`
	AgentSkills struct {
		VerifiedAt string `json:"verified_at"`
		Source     string `json:"source"`
	} `json:"agent_skills"`
}

func loadSpecRecord(t *testing.T) specRecord {
	t.Helper()
	var record specRecord
	if err := json.Unmarshal([]byte(readRepoFile(t, "docs/spec-versions.json")), &record); err != nil {
		t.Fatalf("docs/spec-versions.json: %v", err)
	}
	return record
}

func TestSpecVersionsMatchTheCode(t *testing.T) {
	record := loadSpecRecord(t)
	if record.MCP.Current != mcpModernVersions[0] {
		t.Fatalf("the record says MCP's current revision is %q, the code speaks %q", record.MCP.Current, mcpModernVersions[0])
	}
	if record.MCP.LegacyNewestReviewed != mcpProtocolVersions[0] {
		t.Fatalf("the record says the newest reviewed legacy revision is %q, the code answers %q", record.MCP.LegacyNewestReviewed, mcpProtocolVersions[0])
	}
	if !mcpSupportsVersion(record.MCP.Current) {
		t.Fatalf("the record names %q as current but this server refuses it", record.MCP.Current)
	}
	if !strings.Contains(record.MCP.Source, "modelcontextprotocol.io") {
		t.Fatalf("the record must cite where it was read: %q", record.MCP.Source)
	}
	if !strings.Contains(record.AgentSkills.Source, "agentskills.io") {
		t.Fatalf("the record must cite where it was read: %q", record.AgentSkills.Source)
	}
}

// The failure this catches is not "the code is wrong" — it is "nobody has looked since
// the last release". A specification revision can land any day, and the only honest
// mechanical answer is an expiry: read the source again, then move the date.
func TestSpecVersionsAreFresh(t *testing.T) {
	record := loadSpecRecord(t)
	if record.WindowDays <= 0 {
		t.Fatalf("window_days must be positive, got %d", record.WindowDays)
	}
	now := time.Now()
	for label, verified := range map[string]string{
		"mcp":          record.MCP.VerifiedAt,
		"agent_skills": record.AgentSkills.VerifiedAt,
	} {
		stamp, err := time.Parse("2006-01-02", verified)
		if err != nil {
			t.Fatalf("%s verified_at = %q, want YYYY-MM-DD", label, verified)
		}
		age := now.Sub(stamp)
		if age > time.Duration(record.WindowDays)*24*time.Hour {
			t.Fatalf("%s was last verified %d days ago (window %d): re-read %s, update the record, then bump verified_at",
				label, int(age.Hours()/24), record.WindowDays, sourceFor(label, record))
		}
		if age < -24*time.Hour {
			t.Fatalf("%s verified_at is in the future (%q): a date nobody can have read from", label, verified)
		}
	}
}

func sourceFor(label string, record specRecord) string {
	if label == "mcp" {
		return record.MCP.Source
	}
	return record.AgentSkills.Source
}
