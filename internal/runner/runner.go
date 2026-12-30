package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"hookd/internal/model"
)

type RunRequest struct {
	Hook       model.Hook
	JobID      string
	Args       []string
	Stdin      []byte
	Method     string
	RemoteAddr string
	Query      string
	ContentType string
	DataDir    string
	Output     io.Writer // where stdout/stderr go (job log)
}

type RunResult struct {
	ExitCode   *int
	Status     model.JobStatus
	StartedAt  time.Time
	FinishedAt time.Time
	Duration   time.Duration
	Error      string
}

func Run(ctx context.Context, req RunRequest) RunResult {
	start := time.Now().UTC()
	res := RunResult{StartedAt: start, Status: model.JobStatusFailed}

	script := req.Hook.ScriptPath
	if strings.TrimSpace(script) == "" {
		res.Error = "hook script path is empty"
		res.FinishedAt = time.Now().UTC()
		res.Duration = res.FinishedAt.Sub(start)
		return res
	}
	if _, err := os.Stat(script); err != nil {
		res.Error = fmt.Sprintf("script not found: %v", err)
		res.FinishedAt = time.Now().UTC()
		res.Duration = res.FinishedAt.Sub(start)
		return res
	}

	// Build command: sh <script> [args...]
	cmdArgs := append([]string{script}, req.Args...)
	timeout := req.Hook.Timeout
	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, "sh", cmdArgs...)
	cmd.Dir = filepath.Dir(script)
	cmd.Env = buildEnv(req)
	cmd.Stdin = bytes.NewReader(req.Stdin)
	out := req.Output
	if out == nil {
		out = io.Discard
	}
	cmd.Stdout = out
	cmd.Stderr = out
	// Run in its own process group so timeout can kill children.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	err := cmd.Start()
	if err != nil {
		res.Error = fmt.Sprintf("start script: %v", err)
		res.FinishedAt = time.Now().UTC()
		res.Duration = res.FinishedAt.Sub(start)
		return res
	}

	// Ensure process group is killed on timeout/cancel.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-done:
		// finished normally
	case <-runCtx.Done():
		// timeout or cancel; kill process group
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		waitErr = <-done
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			res.Status = model.JobStatusTimeout
			res.Error = fmt.Sprintf("timeout after %s", timeout)
		} else {
			res.Status = model.JobStatusFailed
			res.Error = fmt.Sprintf("canceled: %v", runCtx.Err())
		}
	}

	end := time.Now().UTC()
	res.FinishedAt = end
	res.Duration = end.Sub(start)

	if waitErr == nil {
		code := 0
		res.ExitCode = &code
		res.Status = model.JobStatusSucceeded
		res.Error = ""
		return res
	}

	// If we already set timeout/canceled status, keep it but capture exit code if any.
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code := exitErr.ExitCode()
		res.ExitCode = &code
		if res.Status != model.JobStatusTimeout {
			res.Status = model.JobStatusFailed
			res.Error = fmt.Sprintf("exit code %d", code)
		}
		return res
	}

	if res.Status == model.JobStatusTimeout {
		return res
	}
	res.Status = model.JobStatusFailed
	if res.Error == "" {
		res.Error = waitErr.Error()
	}
	return res
}

func buildEnv(req RunRequest) []string {
	env := os.Environ()
	add := func(k, v string) { env = append(env, k+"="+v) }
	add("HOOK_NAME", req.Hook.Name)
	add("JOB_ID", req.JobID)
	add("HOOK_METHOD", req.Method)
	add("HOOK_REMOTE_ADDR", req.RemoteAddr)
	add("HOOK_QUERY", req.Query)
	add("HOOK_CONTENT_TYPE", req.ContentType)
	add("HOOKD_DATA_DIR", req.DataDir)
	return env
}
