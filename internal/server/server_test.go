package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hookd/internal/logging"
	"hookd/internal/model"
	"hookd/internal/queue"
	"hookd/internal/store"
)

func newTestEnv(t *testing.T) (*Server, *store.Store, *queue.Queue, string) {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logger, err := logging.NewDaemonLogger(dataDir, io.Discard)
	if err != nil {
		t.Fatalf("new logger: %v", err)
	}
	t.Cleanup(func() { _ = logger.Close() })

	q := queue.New(1, 10)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	t.Cleanup(func() {
		cancel()
		q.Stop()
	})

	srv := New(st, q, logger, dataDir)
	return srv, st, q, dataDir
}

func createTestHook(t *testing.T, st *store.Store, dataDir, name, token, script string) model.Hook {
	t.Helper()
	hookDir := filepath.Join(dataDir, "hooks", name)
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatalf("mkdir hook dir: %v", err)
	}
	scriptPath := filepath.Join(hookDir, "run.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatalf("write script: %v", err)
	}
	now := time.Now().UTC()
	h := model.Hook{
		Name:       name,
		Token:      token,
		ScriptPath: scriptPath,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := st.CreateHook(context.Background(), h); err != nil {
		t.Fatalf("create hook: %v", err)
	}
	return h
}

func doRequest(t *testing.T, h http.Handler, method, path, token string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func decodeJSON(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode json: %v body=%s", err, rr.Body.String())
	}
	return m
}

func waitForJobTerminal(t *testing.T, st *store.Store, jobID string) model.Job {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		job, err := st.GetJob(context.Background(), jobID)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		switch job.Status {
		case model.JobStatusSucceeded, model.JobStatusFailed, model.JobStatusTimeout:
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	job, err := st.GetJob(context.Background(), jobID)
	if err != nil {
		t.Fatalf("get job after timeout: %v", err)
	}
	t.Fatalf("job %s did not reach terminal state, status=%s", jobID, job.Status)
	return job
}

func TestHandleHook_ValidPost_EnvelopeArgsAndPayload(t *testing.T) {
	srv, st, _, dataDir := newTestEnv(t)

	script := `#!/bin/sh
printf '%s\n' "$@" > "$HOOKD_DATA_DIR/args.txt"
cat > "$HOOKD_DATA_DIR/stdin.txt"
printf '%s' "$HOOK_NAME" > "$HOOKD_DATA_DIR/env_name.txt"
`
	createTestHook(t, st, dataDir, "deploy", "secret-token", script)

	body := []byte(`{"args":["prod","v1"],"payload":{"action":"push"}}`)
	rr := doRequest(t, srv.Handler(), http.MethodPost, "/hooks/deploy", "secret-token", body)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("status=%d want %d body=%s", rr.Code, http.StatusAccepted, rr.Body.String())
	}
	resp := decodeJSON(t, rr)
	if resp["status"] != "queued" {
		t.Fatalf("status=%v want queued", resp["status"])
	}
	if resp["hook"] != "deploy" {
		t.Fatalf("hook=%v want deploy", resp["hook"])
	}
	jobID, _ := resp["job_id"].(string)
	if jobID == "" {
		t.Fatalf("missing job_id: %v", resp)
	}

	job := waitForJobTerminal(t, st, jobID)
	if job.Status != model.JobStatusSucceeded {
		t.Fatalf("job status=%s err=%s", job.Status, job.Error)
	}
	if job.ExitCode == nil || *job.ExitCode != 0 {
		t.Fatalf("exit_code=%v want 0", job.ExitCode)
	}

	argsGot, err := os.ReadFile(filepath.Join(dataDir, "args.txt"))
	if err != nil {
		t.Fatalf("read args.txt: %v", err)
	}
	if string(argsGot) != "prod\nv1\n" {
		t.Fatalf("args=%q want %q", string(argsGot), "prod\nv1\n")
	}

	stdinGot, err := os.ReadFile(filepath.Join(dataDir, "stdin.txt"))
	if err != nil {
		t.Fatalf("read stdin.txt: %v", err)
	}
	if string(stdinGot) != `{"action":"push"}` {
		t.Fatalf("stdin=%q want %q", string(stdinGot), `{"action":"push"}`)
	}

	envName, err := os.ReadFile(filepath.Join(dataDir, "env_name.txt"))
	if err != nil {
		t.Fatalf("read env_name.txt: %v", err)
	}
	if string(envName) != "deploy" {
		t.Fatalf("HOOK_NAME=%q want deploy", string(envName))
	}
}

func TestHandleHook_ValidPost_PlainJSONPayloadPassthrough(t *testing.T) {
	srv, st, _, dataDir := newTestEnv(t)

	script := `#!/bin/sh
printf '%s\n' "$@" > "$HOOKD_DATA_DIR/args.txt"
cat > "$HOOKD_DATA_DIR/stdin.txt"
`
	createTestHook(t, st, dataDir, "plain", "tok", script)

	body := []byte(`{"action":"push","repo":"demo"}`)
	rr := doRequest(t, srv.Handler(), http.MethodPost, "/hooks/plain", "tok", body)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("status=%d want %d body=%s", rr.Code, http.StatusAccepted, rr.Body.String())
	}
	resp := decodeJSON(t, rr)
	jobID, _ := resp["job_id"].(string)
	if jobID == "" {
		t.Fatalf("missing job_id: %v", resp)
	}
	if resp["status"] != "queued" {
		t.Fatalf("status=%v want queued", resp["status"])
	}

	job := waitForJobTerminal(t, st, jobID)
	if job.Status != model.JobStatusSucceeded {
		t.Fatalf("job status=%s err=%s", job.Status, job.Error)
	}

	argsGot, err := os.ReadFile(filepath.Join(dataDir, "args.txt"))
	if err != nil {
		t.Fatalf("read args.txt: %v", err)
	}
	// No args: printf '%s\n' "$@" with no args prints just a newline.
	if string(argsGot) != "\n" {
		t.Fatalf("args=%q want %q", string(argsGot), "\n")
	}

	stdinGot, err := os.ReadFile(filepath.Join(dataDir, "stdin.txt"))
	if err != nil {
		t.Fatalf("read stdin.txt: %v", err)
	}
	if string(stdinGot) != string(body) {
		t.Fatalf("stdin=%q want %q", string(stdinGot), string(body))
	}
}

func TestHandleHook_InvalidToken(t *testing.T) {
	srv, st, _, dataDir := newTestEnv(t)

	script := `#!/bin/sh
echo ran > "$HOOKD_DATA_DIR/ran.txt"
`
	createTestHook(t, st, dataDir, "secure", "real-token", script)

	body := []byte(`{"hello":"world"}`)
	rr := doRequest(t, srv.Handler(), http.MethodPost, "/hooks/secure", "wrong-token", body)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d want %d body=%s", rr.Code, http.StatusUnauthorized, rr.Body.String())
	}
	resp := decodeJSON(t, rr)
	if resp["error"] != "unauthorized" {
		t.Fatalf("error=%v want unauthorized", resp["error"])
	}

	// No job should be created.
	jobs, err := st.ListJobs(context.Background(), "secure", 10)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("expected no jobs, got %d", len(jobs))
	}

	// Script should not have executed.
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dataDir, "ran.txt")); err == nil {
		t.Fatalf("script executed despite invalid token")
	}
}

func TestHandleHook_UnknownHook(t *testing.T) {
	srv, st, _, _ := newTestEnv(t)

	rr := doRequest(t, srv.Handler(), http.MethodPost, "/hooks/nope", "any", []byte(`{}`))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status=%d want %d body=%s", rr.Code, http.StatusNotFound, rr.Body.String())
	}
	resp := decodeJSON(t, rr)
	if resp["error"] != "hook not found" {
		t.Fatalf("error=%v want hook not found", resp["error"])
	}

	jobs, err := st.ListJobs(context.Background(), "", 10)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("expected no jobs, got %d", len(jobs))
	}
}

func TestHandleHook_MethodNotAllowed(t *testing.T) {
	srv, st, _, dataDir := newTestEnv(t)

	script := `#!/bin/sh
echo ran > "$HOOKD_DATA_DIR/ran.txt"
`
	createTestHook(t, st, dataDir, "hook1", "tok", script)

	rr := doRequest(t, srv.Handler(), http.MethodGet, "/hooks/hook1", "tok", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status=%d want %d body=%s", rr.Code, http.StatusMethodNotAllowed, rr.Body.String())
	}
	resp := decodeJSON(t, rr)
	if resp["error"] != "method not allowed" {
		t.Fatalf("error=%v want method not allowed", resp["error"])
	}

	jobs, err := st.ListJobs(context.Background(), "hook1", 10)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("expected no jobs, got %d", len(jobs))
	}

	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dataDir, "ran.txt")); err == nil {
		t.Fatalf("script executed despite method not allowed")
	}
}
