package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestJobStatusConstants(t *testing.T) {
	tests := []struct {
		name string
		got  JobStatus
		want string
	}{
		{name: "queued", got: JobStatusQueued, want: "queued"},
		{name: "running", got: JobStatusRunning, want: "running"},
		{name: "succeeded", got: JobStatusSucceeded, want: "succeeded"},
		{name: "failed", got: JobStatusFailed, want: "failed"},
		{name: "timeout", got: JobStatusTimeout, want: "timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if string(tt.got) != tt.want {
				t.Fatalf("status %s = %q; want %q", tt.name, tt.got, tt.want)
			}
		})
	}
}

func TestHookJSONTags(t *testing.T) {
	h := Hook{
		Name:           "deploy",
		Token:          "tok",
		ScriptPath:     "/tmp/run.sh",
		Timeout:        30 * time.Second,
		TimeoutSeconds: 30,
		CreatedAt:      time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		UpdatedAt:      time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	}
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"name", "token", "script_path", "timeout", "timeout_seconds", "created_at", "updated_at"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("missing json key %q in %s", key, string(b))
		}
	}
}

func TestJobJSONTagsAndOmitempty(t *testing.T) {
	j := Job{
		ID:        "j1",
		HookName:  "deploy",
		Status:    JobStatusQueued,
		LogPath:   "/tmp/j1.log",
		CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	b, err := json.Marshal(j)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"id", "hook_name", "status", "log_path", "created_at"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("missing json key %q in %s", key, string(b))
		}
	}
	for _, key := range []string{"exit_code", "error", "started_at", "finished_at", "duration_ms", "remote_addr", "args_json"} {
		if _, ok := m[key]; ok {
			t.Fatalf("expected omitempty key %q to be absent in %s", key, string(b))
		}
	}
}

func TestTriggerRequestHasArgsIgnoredByJSON(t *testing.T) {
	tr := TriggerRequest{HasArgs: true, Args: []string{"a"}}
	b, err := json.Marshal(tr)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := m["HasArgs"]; ok {
		t.Fatalf("HasArgs should not be marshaled: %s", string(b))
	}
	if _, ok := m["has_args"]; ok {
		t.Fatalf("has_args should not be marshaled: %s", string(b))
	}
	// args should be present (nil/empty behavior is fine as long as field exists when set)
	if _, ok := m["args"]; !ok {
		t.Fatalf("missing args key: %s", string(b))
	}
}
