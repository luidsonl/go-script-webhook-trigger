package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"hookd/internal/config"
	"hookd/internal/logging"
	"hookd/internal/model"
	"hookd/internal/queue"
	"hookd/internal/runner"
	"hookd/internal/store"
)

type Server struct {
	store  *store.Store
	queue  *queue.Queue
	logger *logging.DaemonLogger
	dataDir string
	maxBody int64
}

func New(st *store.Store, q *queue.Queue, logger *logging.DaemonLogger, dataDir string) *Server {
	return &Server{store: st, queue: q, logger: logger, dataDir: dataDir, maxBody: config.MaxBodyBytes}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/hooks/", s.handleHook)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	})
	return mux
}

func (s *Server) handleHook(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/hooks/")
	name = strings.Trim(name, "/")
	if name == "" || strings.Contains(name, "/") {
		s.writeJSON(w, http.StatusNotFound, map[string]string{"error": "hook not found"})
		return
	}
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	hook, err := s.store.GetHook(r.Context(), name)
	if err != nil {
		s.writeJSON(w, http.StatusNotFound, map[string]string{"error": "hook not found"})
		return
	}

	if !s.authorize(r, hook.Token) {
		s.logger.Info("auth failed hook=%s remote=%s", hook.Name, r.RemoteAddr)
		s.writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, s.maxBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		// MaxBytesReader returns error; detect too large
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || strings.Contains(strings.ToLower(err.Error()), "request body too large") {
			s.writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "payload too large"})
			return
		}
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	args, stdin, err := parseBody(body)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	jobID := newJobID()
	logPath := config.JobLogPath(s.dataDir, jobID)
	now := time.Now().UTC()
	argsJSON := ""
	if len(args) > 0 {
		b, _ := json.Marshal(args)
		argsJSON = string(b)
	}
	job := model.Job{
		ID:         jobID,
		HookName:   hook.Name,
		Status:     model.JobStatusQueued,
		LogPath:    logPath,
		CreatedAt:  now,
		RemoteAddr: r.RemoteAddr,
		ArgsJSON:   argsJSON,
	}
	if err := s.store.CreateJob(r.Context(), job); err != nil {
		s.logger.Error("create job failed hook=%s err=%v", hook.Name, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create job"})
		return
	}

	runReq := runner.RunRequest{
		Hook:        hook,
		JobID:       jobID,
		Args:        args,
		Stdin:       stdin,
		Method:      r.Method,
		RemoteAddr:  r.RemoteAddr,
		Query:       r.URL.RawQuery,
		ContentType: r.Header.Get("Content-Type"),
		DataDir:     s.dataDir,
	}
	err = s.queue.Enqueue(queue.Job{ID: jobID, HookName: hook.Name, Run: func(ctx context.Context) {
		s.executeJob(ctx, job, runReq)
	}})
	if err != nil {
		msg := "queue not accepting jobs"
		if errors.Is(err, queue.ErrQueueFull) {
			msg = "queue is full"
		}
		_ = s.store.UpdateJobStatus(context.Background(), jobID, model.JobStatusFailed, nil, msg, nil, ptrTime(time.Now().UTC()), nil)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": msg})
		return
	}

	s.logger.Info("job queued id=%s hook=%s remote=%s", jobID, hook.Name, r.RemoteAddr)
	s.writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": jobID,
		"hook":   hook.Name,
		"status": "queued",
	})
}

func (s *Server) executeJob(ctx context.Context, job model.Job, req runner.RunRequest) {
	start := time.Now().UTC()
	_ = s.store.UpdateJobStatus(ctx, job.ID, model.JobStatusRunning, nil, "", &start, nil, nil)
	s.logger.Info("job started id=%s hook=%s", job.ID, job.HookName)

	f, _, err := logging.OpenJobLog(s.dataDir, job.ID)
	if err != nil {
		msg := fmt.Sprintf("open job log: %v", err)
		end := time.Now().UTC()
		_ = s.store.UpdateJobStatus(ctx, job.ID, model.JobStatusFailed, nil, msg, &start, &end, ptrInt64(end.Sub(start).Milliseconds()))
		s.logger.Error("job failed id=%s hook=%s err=%s", job.ID, job.HookName, msg)
		return
	}
	defer f.Close()
	logging.WriteJobHeader(f, job.ID, job.HookName, req.Args, req.Hook.ScriptPath, start)
	req.Output = f

	result := runner.Run(ctx, req)
	logging.WriteJobFooter(f, string(result.Status), result.ExitCode, result.Duration, result.FinishedAt, result.Error)

	durMS := result.Duration.Milliseconds()
	_ = s.store.UpdateJobStatus(ctx, job.ID, result.Status, result.ExitCode, result.Error, &result.StartedAt, &result.FinishedAt, &durMS)
	if result.Status == model.JobStatusSucceeded {
		s.logger.Info("job succeeded id=%s hook=%s exit=0 duration_ms=%d", job.ID, job.HookName, durMS)
	} else {
		s.logger.Error("job finished id=%s hook=%s status=%s err=%s", job.ID, job.HookName, result.Status, result.Error)
	}
}

func (s *Server) authorize(r *http.Request, token string) bool {
	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return false
	}
	provided := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
	if provided == "" || token == "" {
		return false
	}
	if len(provided) != len(token) {
		// constant time compare requires same length; do a dummy compare to keep timing similar-ish
		subtle.ConstantTimeCompare([]byte(token), []byte(token))
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(token)) == 1
}

func parseBody(body []byte) ([]string, []byte, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, nil, nil
	}
	// Envelope detection: JSON object containing "args" as array of strings.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err == nil {
		if argsRaw, ok := raw["args"]; ok {
			var args []string
			if err := json.Unmarshal(argsRaw, &args); err != nil {
				return nil, nil, fmt.Errorf("invalid args: must be an array of strings")
			}
			// validate all strings (json.Unmarshal already ensures strings)
			stdin := []byte{}
			if payloadRaw, ok := raw["payload"]; ok {
				stdin = payloadToStdin(payloadRaw)
			}
			return args, stdin, nil
		}
		// JSON but no args key -> raw passthrough
		return nil, body, nil
	}
	// Not JSON -> raw passthrough
	return nil, body, nil
}

func payloadToStdin(raw json.RawMessage) []byte {
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" {
		return []byte{}
	}
	// if it's a JSON string, use the string value as bytes
	if len(t) > 0 && t[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return []byte(s)
		}
	}
	// objects/arrays/numbers/bools: JSON-serialized bytes
	return []byte(t)
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func newJobID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UTC().UnixNano())
	}
	return hex.EncodeToString(b)
}

func ptrInt64(v int64) *int64 { return &v }
func ptrTime(t time.Time) *time.Time { return &t }
