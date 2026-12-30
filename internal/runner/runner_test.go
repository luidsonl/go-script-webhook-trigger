package runner_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hookd/internal/model"
	"hookd/internal/runner"
)

func writeScript(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return path
}

func TestRunSuccessArgsStdinEnv(t *testing.T) {
	dir := t.TempDir()
	script := writeScript(t, dir, "run.sh", `#!/bin/sh
printf 'ARG1=%s\n' "$1"
printf 'ARG2=%s\n' "$2"
printf 'HOOK_NAME=%s\n' "$HOOK_NAME"
printf 'JOB_ID=%s\n' "$JOB_ID"
printf 'HOOK_METHOD=%s\n' "$HOOK_METHOD"
printf 'HOOK_REMOTE_ADDR=%s\n' "$HOOK_REMOTE_ADDR"
printf 'HOOK_QUERY=%s\n' "$HOOK_QUERY"
printf 'HOOK_CONTENT_TYPE=%s\n' "$HOOK_CONTENT_TYPE"
printf 'HOOKD_DATA_DIR=%s\n' "$HOOKD_DATA_DIR"
printf 'STDIN='
cat
`)

	var out bytes.Buffer
	res := runner.Run(context.Background(), runner.RunRequest{
		Hook: model.Hook{
			Name:       "deploy",
			ScriptPath: script,
		},
		JobID:       "job-123",
		Args:        []string{"prod", "v1"},
		Stdin:       []byte(`{"ok":true}`),
		Method:      "POST",
		RemoteAddr:  "127.0.0.1:9999",
		Query:       "a=1&b=2",
		ContentType: "application/json",
		DataDir:     "/tmp/hookd-data",
		Output:      &out,
	})

	if res.Status != model.JobStatusSucceeded {
		t.Fatalf("status = %s, want %s (err=%q)", res.Status, model.JobStatusSucceeded, res.Error)
	}
	if res.Error != "" {
		t.Fatalf("expected empty error, got %q", res.Error)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("exit code = %v, want 0", res.ExitCode)
	}
	if res.FinishedAt.Before(res.StartedAt) {
		t.Fatalf("finished before started: start=%v finish=%v", res.StartedAt, res.FinishedAt)
	}
	if res.Duration < 0 {
		t.Fatalf("negative duration: %v", res.Duration)
	}

	got := out.String()
	for _, want := range []string{
		"ARG1=prod\n",
		"ARG2=v1\n",
		"HOOK_NAME=deploy\n",
		"JOB_ID=job-123\n",
		"HOOK_METHOD=POST\n",
		"HOOK_REMOTE_ADDR=127.0.0.1:9999\n",
		"HOOK_QUERY=a=1&b=2\n",
		"HOOK_CONTENT_TYPE=application/json\n",
		"HOOKD_DATA_DIR=/tmp/hookd-data\n",
		"STDIN={\"ok\":true}",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q\nfull output:\n%s", want, got)
		}
	}
}

func TestRunNonZeroExit(t *testing.T) {
	dir := t.TempDir()
	script := writeScript(t, dir, "fail.sh", `#!/bin/sh
echo "boom" >&2
exit 7
`)

	var out bytes.Buffer
	res := runner.Run(context.Background(), runner.RunRequest{
		Hook:  model.Hook{Name: "fail-hook", ScriptPath: script},
		JobID: "job-fail",
		Output: &out,
	})

	if res.Status != model.JobStatusFailed {
		t.Fatalf("status = %s, want %s", res.Status, model.JobStatusFailed)
	}
	if res.ExitCode == nil || *res.ExitCode != 7 {
		t.Fatalf("exit code = %v, want 7", res.ExitCode)
	}
	if !strings.Contains(res.Error, "exit code 7") {
		t.Fatalf("error = %q, want to contain %q", res.Error, "exit code 7")
	}
	if !strings.Contains(out.String(), "boom") {
		t.Fatalf("expected stderr output captured, got: %q", out.String())
	}
}

func TestRunTimeoutKillsProcess(t *testing.T) {
	dir := t.TempDir()
	script := writeScript(t, dir, "slow.sh", `#!/bin/sh
sleep 2
echo done
`)

	var out bytes.Buffer
	start := time.Now()
	res := runner.Run(context.Background(), runner.RunRequest{
		Hook: model.Hook{
			Name:       "slow-hook",
			ScriptPath: script,
			Timeout:    100 * time.Millisecond,
		},
		JobID:  "job-timeout",
		Output: &out,
	})
	elapsed := time.Since(start)

	if res.Status != model.JobStatusTimeout {
		t.Fatalf("status = %s, want %s (err=%q)", res.Status, model.JobStatusTimeout, res.Error)
	}
	if !strings.Contains(res.Error, "timeout after") {
		t.Fatalf("error = %q, want to contain %q", res.Error, "timeout after")
	}
	if !strings.Contains(res.Error, "100ms") {
		t.Fatalf("error = %q, want to mention timeout duration", res.Error)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("timeout took too long: %v (process may not have been killed)", elapsed)
	}
	if strings.Contains(out.String(), "done") {
		t.Fatalf("script should have been killed before printing done, output: %q", out.String())
	}
}

func TestRunMissingScript(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope.sh")

	res := runner.Run(context.Background(), runner.RunRequest{
		Hook:  model.Hook{Name: "missing-hook", ScriptPath: missing},
		JobID: "job-missing",
	})

	if res.Status != model.JobStatusFailed {
		t.Fatalf("status = %s, want %s", res.Status, model.JobStatusFailed)
	}
	if res.ExitCode != nil {
		t.Fatalf("exit code = %v, want nil for missing script", *res.ExitCode)
	}
	if !strings.Contains(res.Error, "script not found") {
		t.Fatalf("error = %q, want to contain %q", res.Error, "script not found")
	}
}

func TestRunEmptyScriptPath(t *testing.T) {
	res := runner.Run(context.Background(), runner.RunRequest{
		Hook:  model.Hook{Name: "empty-hook", ScriptPath: "   "},
		JobID: "job-empty",
	})
	if res.Status != model.JobStatusFailed {
		t.Fatalf("status = %s, want %s", res.Status, model.JobStatusFailed)
	}
	if !strings.Contains(res.Error, "script path is empty") {
		t.Fatalf("error = %q, want to contain %q", res.Error, "script path is empty")
	}
}
