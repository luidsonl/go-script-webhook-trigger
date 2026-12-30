package store_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hookd/internal/model"
	"hookd/internal/store"
)

func openTestStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

func TestOpenMigrateAndReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	s, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// DB file should exist after migrate.
	dbPath := filepath.Join(dir, "hookd.db")
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected db file at %s: %v", dbPath, err)
	}

	// Create a hook, close, reopen, ensure data persisted.
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := model.Hook{
		Name:       "my-hook",
		Token:      "tok-1",
		ScriptPath: filepath.Join(dir, "hooks", "my-hook", "run.sh"),
		Timeout:    30 * time.Second,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.CreateHook(ctx, h); err != nil {
		t.Fatalf("CreateHook: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2, err := store.Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()

	got, err := s2.GetHook(ctx, "my-hook")
	if err != nil {
		t.Fatalf("GetHook after reopen: %v", err)
	}
	if got.Name != h.Name || got.Token != h.Token || got.ScriptPath != h.ScriptPath {
		t.Fatalf("persisted hook mismatch: %+v", got)
	}
	if got.Timeout != 30*time.Second || got.TimeoutSeconds != 30 {
		t.Fatalf("timeout not persisted: timeout=%v seconds=%d", got.Timeout, got.TimeoutSeconds)
	}
	if !got.CreatedAt.Equal(now) || !got.UpdatedAt.Equal(now) {
		t.Fatalf("timestamps not preserved: created=%v updated=%v", got.CreatedAt, got.UpdatedAt)
	}
}

func TestHookCRUD(t *testing.T) {
	ctx := context.Background()
	s, dir := openTestStore(t)
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	h1 := model.Hook{Name: "alpha", Token: "token-a", ScriptPath: filepath.Join(dir, "hooks", "alpha", "run.sh"), Timeout: 0, CreatedAt: now, UpdatedAt: now}
	h2 := model.Hook{Name: "beta", Token: "token-b", ScriptPath: filepath.Join(dir, "hooks", "beta", "run.sh"), Timeout: 5 * time.Second, CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(time.Minute)}

	if err := s.CreateHook(ctx, h1); err != nil {
		t.Fatalf("CreateHook h1: %v", err)
	}
	if err := s.CreateHook(ctx, h2); err != nil {
		t.Fatalf("CreateHook h2: %v", err)
	}

	// Duplicate
	if err := s.CreateHook(ctx, h1); err == nil {
		t.Fatalf("expected duplicate CreateHook error")
	}

	// Get
	got, err := s.GetHook(ctx, "alpha")
	if err != nil {
		t.Fatalf("GetHook: %v", err)
	}
	if got.Token != "token-a" || got.ScriptPath != h1.ScriptPath {
		t.Fatalf("GetHook mismatch: %+v", got)
	}

	// List (ordered by name ASC)
	list, err := s.ListHooks(ctx)
	if err != nil {
		t.Fatalf("ListHooks: %v", err)
	}
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "beta" {
		names := []string{}
		for _, h := range list {
			names = append(names, h.Name)
		}
		t.Fatalf("ListHooks order/content: %v", names)
	}

	// Update token
	newTime := now.Add(2 * time.Hour)
	if err := s.UpdateHookToken(ctx, "alpha", "token-a-rotated", newTime); err != nil {
		t.Fatalf("UpdateHookToken: %v", err)
	}
	got, err = s.GetHook(ctx, "alpha")
	if err != nil {
		t.Fatalf("GetHook after rotate: %v", err)
	}
	if got.Token != "token-a-rotated" {
		t.Fatalf("token not updated: %q", got.Token)
	}
	if !got.UpdatedAt.Equal(newTime) {
		t.Fatalf("updated_at not updated: %v", got.UpdatedAt)
	}

	// Delete
	if err := s.DeleteHook(ctx, "alpha"); err != nil {
		t.Fatalf("DeleteHook: %v", err)
	}
	list, err = s.ListHooks(ctx)
	if err != nil {
		t.Fatalf("ListHooks after delete: %v", err)
	}
	if len(list) != 1 || list[0].Name != "beta" {
		t.Fatalf("expected only beta after delete, got %+v", list)
	}
}

func TestHookNotFoundErrors(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	if _, err := s.GetHook(ctx, "missing"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("GetHook missing: expected not found error, got %v", err)
	}
	if err := s.DeleteHook(ctx, "missing"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("DeleteHook missing: expected not found error, got %v", err)
	}
	if err := s.UpdateHookToken(ctx, "missing", "tok", time.Now()); err == nil || !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("UpdateHookToken missing: expected not found error, got %v", err)
	}
}

func TestJobCRUDAndStatusUpdate(t *testing.T) {
	ctx := context.Background()
	s, dir := openTestStore(t)
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

	j := model.Job{
		ID:         "job-1",
		HookName:   "deploy",
		Status:     model.JobStatusQueued,
		LogPath:    filepath.Join(dir, "logs", "jobs", "job-1.log"),
		CreatedAt:  now,
		RemoteAddr: "127.0.0.1:1234",
		ArgsJSON:   `["prod","v1"]`,
	}
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	got, err := s.GetJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if got.ID != j.ID || got.HookName != j.HookName || got.Status != model.JobStatusQueued {
		t.Fatalf("GetJob mismatch: %+v", got)
	}
	if got.LogPath != j.LogPath || got.RemoteAddr != j.RemoteAddr || got.ArgsJSON != j.ArgsJSON {
		t.Fatalf("GetJob fields mismatch: %+v", got)
	}
	if got.ExitCode != nil || got.StartedAt != nil || got.FinishedAt != nil || got.DurationMS != nil {
		t.Fatalf("expected nil optional fields: %+v", got)
	}
	if !got.CreatedAt.Equal(now) {
		t.Fatalf("created_at mismatch: %v", got.CreatedAt)
	}

	// Update to running
	started := now.Add(1 * time.Second)
	if err := s.UpdateJobStatus(ctx, "job-1", model.JobStatusRunning, nil, "", &started, nil, nil); err != nil {
		t.Fatalf("UpdateJobStatus running: %v", err)
	}
	got, err = s.GetJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("GetJob after running: %v", err)
	}
	if got.Status != model.JobStatusRunning {
		t.Fatalf("status not updated: %s", got.Status)
	}
	if got.StartedAt == nil || !got.StartedAt.Equal(started) {
		t.Fatalf("started_at not set: %v", got.StartedAt)
	}

	// Update to succeeded
	finished := now.Add(3 * time.Second)
	exit := 0
	dur := int64(2000)
	if err := s.UpdateJobStatus(ctx, "job-1", model.JobStatusSucceeded, &exit, "", nil, &finished, &dur); err != nil {
		t.Fatalf("UpdateJobStatus succeeded: %v", err)
	}
	got, err = s.GetJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("GetJob after succeeded: %v", err)
	}
	if got.Status != model.JobStatusSucceeded {
		t.Fatalf("status not succeeded: %s", got.Status)
	}
	if got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("exit code mismatch: %v", got.ExitCode)
	}
	if got.FinishedAt == nil || !got.FinishedAt.Equal(finished) {
		t.Fatalf("finished_at mismatch: %v", got.FinishedAt)
	}
	if got.DurationMS == nil || *got.DurationMS != 2000 {
		t.Fatalf("duration mismatch: %v", got.DurationMS)
	}
	// started_at should be preserved (COALESCE)
	if got.StartedAt == nil || !got.StartedAt.Equal(started) {
		t.Fatalf("started_at lost after update: %v", got.StartedAt)
	}
}

func TestJobNotFoundErrors(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	if _, err := s.GetJob(ctx, "nope"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("GetJob missing: expected not found error, got %v", err)
	}
	if err := s.UpdateJobStatus(ctx, "nope", model.JobStatusFailed, nil, "boom", nil, nil, nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("UpdateJobStatus missing: expected not found error, got %v", err)
	}
}

func TestListJobsFilterOrderLimitAndReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	base := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	mk := func(id, hook string, offset time.Duration) model.Job {
		return model.Job{
			ID:        id,
			HookName:  hook,
			Status:    model.JobStatusQueued,
			LogPath:   filepath.Join(dir, "logs", "jobs", id+".log"),
			CreatedAt: base.Add(offset),
		}
	}

	jobs := []model.Job{
		mk("j1", "a", 1*time.Minute),
		mk("j2", "b", 2*time.Minute),
		mk("j3", "a", 3*time.Minute),
		mk("j4", "a", 4*time.Minute),
	}
	for _, j := range jobs {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob %s: %v", j.ID, err)
		}
	}

	// List all (default limit) - newest first
	all, err := s.ListJobs(ctx, "", 0)
	if err != nil {
		t.Fatalf("ListJobs all: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("expected 4 jobs, got %d", len(all))
	}
	if all[0].ID != "j4" || all[1].ID != "j3" || all[2].ID != "j2" || all[3].ID != "j1" {
		t.Fatalf("unexpected order: %v %v %v %v", all[0].ID, all[1].ID, all[2].ID, all[3].ID)
	}

	// Filter by hook
	onlyA, err := s.ListJobs(ctx, "a", 10)
	if err != nil {
		t.Fatalf("ListJobs hook a: %v", err)
	}
	if len(onlyA) != 3 || onlyA[0].ID != "j4" || onlyA[1].ID != "j3" || onlyA[2].ID != "j1" {
		ids := make([]string, 0, len(onlyA))
		for _, j := range onlyA {
			ids = append(ids, j.ID)
		}
		t.Fatalf("unexpected hook filter result: len=%d ids=%v", len(onlyA), ids)
	}

	// Limit
	limited, err := s.ListJobs(ctx, "", 2)
	if err != nil {
		t.Fatalf("ListJobs limit: %v", err)
	}
	if len(limited) != 2 || limited[0].ID != "j4" || limited[1].ID != "j3" {
		t.Fatalf("unexpected limited result: %+v", limited)
	}

	// Persistence across reopen
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	s2, err := store.Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()

	got, err := s2.GetJob(ctx, "j2")
	if err != nil {
		t.Fatalf("GetJob after reopen: %v", err)
	}
	if got.HookName != "b" || got.Status != model.JobStatusQueued {
		t.Fatalf("job not persisted correctly: %+v", got)
	}
	all2, err := s2.ListJobs(ctx, "", 10)
	if err != nil {
		t.Fatalf("ListJobs after reopen: %v", err)
	}
	if len(all2) != 4 {
		t.Fatalf("expected 4 jobs after reopen, got %d", len(all2))
	}
}

func TestDecodeArgs(t *testing.T) {
	if got := store.DecodeArgs(""); got != nil {
		t.Fatalf("expected nil for empty, got %v", got)
	}
	if got := store.DecodeArgs("   "); got != nil {
		t.Fatalf("expected nil for whitespace, got %v", got)
	}
	got := store.DecodeArgs(`["a","b","c"]`)
	if len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("unexpected decode: %v", got)
	}
	// invalid JSON returns nil (function swallows error)
	if got := store.DecodeArgs("not-json"); got != nil {
		t.Fatalf("expected nil for invalid json, got %v", got)
	}
}
