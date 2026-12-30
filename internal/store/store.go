package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hookd/internal/config"
	"hookd/internal/model"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

func Open(dataDir string) (*Store, error) {
	if err := config.EnsureDataDir(dataDir); err != nil {
		return nil, err
	}
	dbPath := config.DBPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	stmts := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA busy_timeout=5000;`,
		`CREATE TABLE IF NOT EXISTS hooks (
			name TEXT PRIMARY KEY,
			token TEXT NOT NULL,
			script_path TEXT NOT NULL,
			timeout_seconds INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS jobs (
			id TEXT PRIMARY KEY,
			hook_name TEXT NOT NULL,
			status TEXT NOT NULL,
			exit_code INTEGER,
			error TEXT,
			log_path TEXT NOT NULL,
			created_at TEXT NOT NULL,
			started_at TEXT,
			finished_at TEXT,
			duration_ms INTEGER,
			remote_addr TEXT,
			args_json TEXT
		);`,
		`CREATE INDEX IF NOT EXISTS idx_jobs_hook_created ON jobs(hook_name, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_jobs_created ON jobs(created_at DESC);`,
	}
	for _, st := range stmts {
		if _, err := s.db.ExecContext(ctx, st); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}

func (s *Store) CreateHook(ctx context.Context, h model.Hook) error {
	if err := config.ValidateHookName(h.Name); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO hooks(name, token, script_path, timeout_seconds, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
		h.Name, h.Token, h.ScriptPath, int(h.Timeout/time.Second), h.CreatedAt.UTC().Format(time.RFC3339Nano), h.UpdatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return fmt.Errorf("hook %q already exists", h.Name)
		}
		return fmt.Errorf("insert hook: %w", err)
	}
	return nil
}

func (s *Store) GetHook(ctx context.Context, name string) (model.Hook, error) {
	row := s.db.QueryRowContext(ctx, `SELECT name, token, script_path, timeout_seconds, created_at, updated_at FROM hooks WHERE name=?`, name)
	return scanHook(row)
}

func (s *Store) ListHooks(ctx context.Context) ([]model.Hook, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, token, script_path, timeout_seconds, created_at, updated_at FROM hooks ORDER BY name ASC`)
	if err != nil {
		return nil, fmt.Errorf("list hooks: %w", err)
	}
	defer rows.Close()
	var out []model.Hook
	for rows.Next() {
		h, err := scanHook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) DeleteHook(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM hooks WHERE name=?`, name)
	if err != nil {
		return fmt.Errorf("delete hook: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("hook %q not found", name)
	}
	return nil
}

func (s *Store) UpdateHookToken(ctx context.Context, name, token string, updatedAt time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE hooks SET token=?, updated_at=? WHERE name=?`, token, updatedAt.UTC().Format(time.RFC3339Nano), name)
	if err != nil {
		return fmt.Errorf("update token: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("hook %q not found", name)
	}
	return nil
}

func (s *Store) UpdateHookTimeout(ctx context.Context, name string, timeout time.Duration, updatedAt time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE hooks SET timeout_seconds=?, updated_at=? WHERE name=?`, int(timeout/time.Second), updatedAt.UTC().Format(time.RFC3339Nano), name)
	if err != nil {
		return fmt.Errorf("update timeout: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("hook %q not found", name)
	}
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scanHook(sc scanner) (model.Hook, error) {
	var h model.Hook
	var timeoutSec int
	var createdAt, updatedAt string
	if err := sc.Scan(&h.Name, &h.Token, &h.ScriptPath, &timeoutSec, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.Hook{}, fmt.Errorf("hook not found")
		}
		return model.Hook{}, fmt.Errorf("scan hook: %w", err)
	}
	h.TimeoutSeconds = timeoutSec
	h.Timeout = time.Duration(timeoutSec) * time.Second
	var err error
	h.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		h.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
	}
	h.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		h.UpdatedAt, _ = time.Parse(time.RFC3339, updatedAt)
	}
	return h, nil
}

func (s *Store) CreateJob(ctx context.Context, j model.Job) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO jobs(id, hook_name, status, exit_code, error, log_path, created_at, started_at, finished_at, duration_ms, remote_addr, args_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		j.ID, j.HookName, string(j.Status), j.ExitCode, nullString(j.Error), j.LogPath, fmtTime(j.CreatedAt), fmtTimePtr(j.StartedAt), fmtTimePtr(j.FinishedAt), j.DurationMS, nullString(j.RemoteAddr), nullString(j.ArgsJSON))
	if err != nil {
		return fmt.Errorf("insert job: %w", err)
	}
	return nil
}

func (s *Store) UpdateJobStatus(ctx context.Context, id string, status model.JobStatus, exitCode *int, jobErr string, startedAt, finishedAt *time.Time, durationMS *int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?, exit_code=?, error=?, started_at=COALESCE(?, started_at), finished_at=?, duration_ms=? WHERE id=?`,
		string(status), exitCode, nullString(jobErr), fmtTimePtr(startedAt), fmtTimePtr(finishedAt), durationMS, id)
	if err != nil {
		return fmt.Errorf("update job: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("job %q not found", id)
	}
	return nil
}

func (s *Store) GetJob(ctx context.Context, id string) (model.Job, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, hook_name, status, exit_code, error, log_path, created_at, started_at, finished_at, duration_ms, remote_addr, args_json FROM jobs WHERE id=?`, id)
	return scanJob(row)
}

func (s *Store) ListJobs(ctx context.Context, hookName string, limit int) ([]model.Job, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(hookName) != "" {
		rows, err = s.db.QueryContext(ctx, `SELECT id, hook_name, status, exit_code, error, log_path, created_at, started_at, finished_at, duration_ms, remote_addr, args_json FROM jobs WHERE hook_name=? ORDER BY created_at DESC LIMIT ?`, hookName, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT id, hook_name, status, exit_code, error, log_path, created_at, started_at, finished_at, duration_ms, remote_addr, args_json FROM jobs ORDER BY created_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()
	var out []model.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func scanJob(sc scanner) (model.Job, error) {
	var j model.Job
	var status string
	var exitCode sql.NullInt64
	var errStr sql.NullString
	var createdAt string
	var startedAt, finishedAt sql.NullString
	var durationMS sql.NullInt64
	var remoteAddr, argsJSON sql.NullString
	if err := sc.Scan(&j.ID, &j.HookName, &status, &exitCode, &errStr, &j.LogPath, &createdAt, &startedAt, &finishedAt, &durationMS, &remoteAddr, &argsJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.Job{}, fmt.Errorf("job not found")
		}
		return model.Job{}, fmt.Errorf("scan job: %w", err)
	}
	j.Status = model.JobStatus(status)
	if exitCode.Valid {
		v := int(exitCode.Int64)
		j.ExitCode = &v
	}
	j.Error = errStr.String
	j.RemoteAddr = remoteAddr.String
	j.ArgsJSON = argsJSON.String
	var err error
	j.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		j.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
	}
	if startedAt.Valid {
		t, e := time.Parse(time.RFC3339Nano, startedAt.String)
		if e != nil {
			t, _ = time.Parse(time.RFC3339, startedAt.String)
		}
		j.StartedAt = &t
	}
	if finishedAt.Valid {
		t, e := time.Parse(time.RFC3339Nano, finishedAt.String)
		if e != nil {
			t, _ = time.Parse(time.RFC3339, finishedAt.String)
		}
		j.FinishedAt = &t
	}
	if durationMS.Valid {
		v := durationMS.Int64
		j.DurationMS = &v
	}
	return j, nil
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return time.Now().UTC().Format(time.RFC3339Nano)
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func fmtTimePtr(t *time.Time) interface{} {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func nullString(s string) interface{} {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

// Helper for decoding args stored as JSON.
func DecodeArgs(argsJSON string) []string {
	if strings.TrimSpace(argsJSON) == "" {
		return nil
	}
	var args []string
	_ = json.Unmarshal([]byte(argsJSON), &args)
	return args
}
