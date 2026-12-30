package logging

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hookd/internal/config"
)

type DaemonLogger struct {
	mu   sync.Mutex
	file *os.File
	out  io.Writer
}

func NewDaemonLogger(dataDir string, alsoStdout io.Writer) (*DaemonLogger, error) {
	if err := config.EnsureDataDir(dataDir); err != nil {
		return nil, err
	}
	path := config.DaemonLogPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open daemon log: %w", err)
	}
	var out io.Writer = f
	if alsoStdout != nil {
		out = io.MultiWriter(f, alsoStdout)
	}
	return &DaemonLogger{file: f, out: out}, nil
}

func (l *DaemonLogger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func (l *DaemonLogger) Printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ts := time.Now().UTC().Format(time.RFC3339)
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintf(l.out, "%s %s\n", ts, strings.TrimRight(msg, "\n"))
}

func (l *DaemonLogger) Info(format string, args ...any)  { l.Printf("INFO  "+format, args...) }
func (l *DaemonLogger) Error(format string, args ...any) { l.Printf("ERROR "+format, args...) }

func JobLogPath(dataDir, jobID string) string { return config.JobLogPath(dataDir, jobID) }

func OpenJobLog(dataDir, jobID string) (*os.File, string, error) {
	if err := config.EnsureDataDir(dataDir); err != nil {
		return nil, "", err
	}
	path := config.JobLogPath(dataDir, jobID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, "", fmt.Errorf("create job log dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, "", fmt.Errorf("open job log: %w", err)
	}
	return f, path, nil
}

func WriteJobHeader(w io.Writer, jobID, hookName string, args []string, workDir string, startedAt time.Time) {
	fmt.Fprintf(w, "=== JOB %s ===\n", jobID)
	fmt.Fprintf(w, "hook: %s\n", hookName)
	fmt.Fprintf(w, "started_at: %s\n", startedAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(w, "workdir: %s\n", workDir)
	fmt.Fprintf(w, "args: %s\n", strings.Join(args, " "))
	fmt.Fprintln(w, "--- output ---")
}

func WriteJobFooter(w io.Writer, status string, exitCode *int, duration time.Duration, endedAt time.Time, errMsg string) {
	fmt.Fprintln(w, "--- end output ---")
	fmt.Fprintf(w, "status: %s\n", status)
	if exitCode != nil {
		fmt.Fprintf(w, "exit_code: %d\n", *exitCode)
	} else {
		fmt.Fprintln(w, "exit_code: -")
	}
	fmt.Fprintf(w, "duration_ms: %d\n", duration.Milliseconds())
	fmt.Fprintf(w, "ended_at: %s\n", endedAt.UTC().Format(time.RFC3339))
	if strings.TrimSpace(errMsg) != "" {
		fmt.Fprintf(w, "error: %s\n", errMsg)
	}
}
