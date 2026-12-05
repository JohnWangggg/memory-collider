package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLockedCheckpoint lands a checkpoint the resume path can read: the clusters
// carry the project hints Stage 1 echoed, and nothing else is required.
func writeLockedCheckpoint(t *testing.T, path string, clusters []map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	raw, err := json.Marshal(map[string]any{"clusters": clusters})
	if err != nil {
		t.Fatalf("marshal checkpoint: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write checkpoint: %v", err)
	}
}

func lockedCluster() map[string]any {
	return map[string]any{
		"cluster_id":        "fc_locked",
		"project_hint":      "/Users/dev/client-work",
		"friction_category": "blind_guessing",
		"summary":           "guessed the fix before reading the build error",
		"evidences": []map[string]any{{
			"thread_id":      "omp-1",
			"verbatim_quote": "别猜了，先看日志",
			"message_range":  []int{3, 5},
		}},
	}
}

type resumeReport struct {
	Clusters []struct {
		ClusterID string `json:"cluster_id"`
	} `json:"clusters"`
	Withheld []struct {
		Project  string `json:"project"`
		Clusters int    `json:"clusters"`
	} `json:"withheld_local_projects"`
	Warnings []string `json:"warnings"`
}

// The engine reloads the checkpoint itself, so the privacy decision has to travel
// with the run. It used to be settled and then filtered on the floor — a checkpoint
// cut before the project was locked still reached the remote Stage 2, and the report
// said nothing about it.
func TestResumeKeepsAConfirmedLocalProjectsClustersOffTheWire(t *testing.T) {
	home := setupHome(t)
	remoteConfig(t, home)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "sysdbg")
	if _, errOut, err := runCLI(t, "projects", "confirm", "/Users/dev/client-work", "--privacy", "local"); err != nil {
		t.Fatalf("confirm: %v (%s)", err, errOut)
	}
	checkpoint := filepath.Join(home, "cache", "stage1", "locked.json")
	writeLockedCheckpoint(t, checkpoint, []map[string]any{lockedCluster()})

	out, errOut, err := runCLI(t, "collide", "--from-stage1", checkpoint, "--json")
	if err != nil {
		t.Fatalf("a locked checkpoint must not reach the remote gateway: %v (%s)", err, errOut)
	}
	var report resumeReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("report json: %v\n%s", err, out)
	}
	if len(report.Clusters) != 0 {
		t.Fatalf("a locked project's cluster survived the resume: %+v", report.Clusters)
	}
	if len(report.Withheld) != 1 || report.Withheld[0].Project != "/Users/dev/client-work" || report.Withheld[0].Clusters != 1 {
		t.Fatalf("the lock must be disclosed with its size: %+v", report.Withheld)
	}
	named := false
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "withheld 1 cluster(s)") {
			named = true
		}
	}
	if !named {
		t.Fatalf("a quiet report after withholding reads as a quiet week: %v", report.Warnings)
	}
}

// A cluster whose source recorded no working directory leaves the machine just like
// a named one, so it settles under the unattributed sentinel. Skipping it here left
// the one gap where a cluster reached a remote engine without ever being confirmed.
func TestResumeSettlesAnUnattributedClusterUnderTheSentinel(t *testing.T) {
	home := setupHome(t)
	remoteConfig(t, home)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "sysdbg")
	checkpoint := filepath.Join(home, "cache", "stage1", "unattributed.json")
	hintless := lockedCluster()
	hintless["cluster_id"] = "fc_hintless"
	delete(hintless, "project_hint")
	writeLockedCheckpoint(t, checkpoint, []map[string]any{hintless})

	_, _, err := runCLI(t, "collide", "--from-stage1", checkpoint, "--json")
	if err == nil || !strings.Contains(err.Error(), "has not been seen before") {
		t.Fatalf("an unattributed cluster must pass the same first-seen gate: %v", err)
	}
	if !strings.Contains(err.Error(), "(unattributed threads)") {
		t.Fatalf("the refusal must name the sentinel that answers it: %v", err)
	}
}
