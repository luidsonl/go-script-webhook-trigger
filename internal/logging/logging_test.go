package logging_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hookd/internal/logging"
)

func TestNewDaemonLoggerWritesToFileAndStdout(t *testing.T) {
	dir := t.TempDir()
	var stdout bytes.Buffer

	l, err := logging.NewDaemonLogger(dir, &stdout)
	if err != nil {
		t.Fatalf("NewDaemonLogger: %v", err)
	}

	l.Info("server started on %s", "127.0.0.1:6767")
	l.Error("something failed: %s", "boom")

	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	logPath := filepath.Join(dir, "logs", "daemon.log")
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile daemon.log: %v", err)
	}
	content := string(data)

	for _, want := range []string{"INFO  server started on 127.0.0.1:6767", "ERROR something failed: boom"} {
		if !strings.Contains(content, want) {
			t.Fatalf("daemon.log missing %q\ncontent:\n%s", want, content)
		}
	}
	// Basic timestamp shape (RFC3339 starts with year)
	if !strings.Contains(content, "20") || !strings.Contains(content, "T") {
		t.Fatalf("daemon.log missing timestamp: %s", content)
	}

	// stdout should receive the same messages
	out := stdout.String()
	for _, want := range []string{"INFO  server started on 127.0.0.1:6767", "ERROR something failed: boom"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout missing %q\nstdout:\n%s", want, out)
		}
	}
}

func TestNewDaemonLoggerFileOnly(t *testing.T) {
	dir := t.TempDir()
	l, err := logging.NewDaemonLogger(dir, nil)
	if err != nil {
		t.Fatalf("NewDaemonLogger: %v", err)
	}
	l.Printf("plain message")
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "logs", "daemon.log"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), "plain message") {
		t.Fatalf("expected message in log, got: %s", string(data))
	}
}

func TestOpenJobLogCreatesFile(t *testing.T) {
	dir := t.TempDir()
	jobID := "job-123"

	f, path, err := logging.OpenJobLog(dir, jobID)
	if err != nil {
		t.Fatalf("OpenJobLog: %v", err)
	}
	defer f.Close()

	wantPath := filepath.Join(dir, "logs", "jobs", jobID+".log")
	if path != wantPath {
		t.Fatalf("path = %q, want %q", path, wantPath)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("expected job log file to exist: %v", err)
	}

	// File should be writable (returned open file)
	if _, err := f.WriteString("hello\n"); err != nil {
		t.Fatalf("write to job log: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != "hello\n" {
		t.Fatalf("unexpected content: %q", string(data))
	}

	// JobLogPath helper matches
	if got := logging.JobLogPath(dir, jobID); got != wantPath {
		t.Fatalf("JobLogPath = %q, want %q", got, wantPath)
	}
}

func TestWriteJobHeaderAndFooter(t *testing.T) {
	var buf bytes.Buffer
	started := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	ended := started.Add(1500 * time.Millisecond)

	logging.WriteJobHeader(&buf, "job-abc", "deploy", []string{"prod", "v1"}, "/tmp/hooks/deploy", started)

	out := buf.String()
	checks := []string{
		"=== JOB job-abc ===",
		"hook: deploy",
		"started_at: 2026-05-01T10:00:00Z",
		"workdir: /tmp/hooks/deploy",
		"args: prod v1",
		"--- output ---",
	}
	for _, want := range checks {
		if !strings.Contains(out, want) {
			t.Fatalf("header missing %q\noutput:\n%s", want, out)
		}
	}

	exit := 0
	logging.WriteJobFooter(&buf, "succeeded", &exit, 1500*time.Millisecond, ended, "")

	out = buf.String()
	footerChecks := []string{
		"--- end output ---",
		"status: succeeded",
		"exit_code: 0",
		"duration_ms: 1500",
		"ended_at: 2026-05-01T10:00:01Z",
	}
	for _, want := range footerChecks {
		if !strings.Contains(out, want) {
			t.Fatalf("footer missing %q\noutput:\n%s", want, out)
		}
	}
	// No error line when errMsg empty
	if strings.Contains(out, "error:") {
		t.Fatalf("unexpected error line in output:\n%s", out)
	}
}

func TestWriteJobFooterNilExitCodeAndError(t *testing.T) {
	var buf bytes.Buffer
	ended := time.Date(2026, 6, 1, 0, 0, 5, 0, time.UTC)
	logging.WriteJobFooter(&buf, "failed", nil, 2*time.Second, ended, "exit status 1")

	out := buf.String()
	for _, want := range []string{
		"status: failed",
		"exit_code: -",
		"duration_ms: 2000",
		"error: exit status 1",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("footer missing %q\noutput:\n%s", want, out)
		}
	}
}
