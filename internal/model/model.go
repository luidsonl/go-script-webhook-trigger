package model

import "time"

type JobStatus string

const (
	JobStatusQueued    JobStatus = "queued"
	JobStatusRunning   JobStatus = "running"
	JobStatusSucceeded JobStatus = "succeeded"
	JobStatusFailed    JobStatus = "failed"
	JobStatusTimeout   JobStatus = "timeout"
)

type Hook struct {
	Name           string        `json:"name"`
	Token          string        `json:"token"`
	ScriptPath     string        `json:"script_path"`
	Timeout        time.Duration `json:"timeout"`
	TimeoutSeconds int           `json:"timeout_seconds"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

type Job struct {
	ID         string     `json:"id"`
	HookName   string     `json:"hook_name"`
	Status     JobStatus  `json:"status"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	Error      string     `json:"error,omitempty"`
	LogPath    string     `json:"log_path"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	DurationMS *int64     `json:"duration_ms,omitempty"`
	RemoteAddr string     `json:"remote_addr,omitempty"`
	ArgsJSON   string     `json:"args_json,omitempty"`
}

type TriggerRequest struct {
	Args    []string    `json:"args"`
	Payload interface{} `json:"payload"`
	HasArgs bool        `json:"-"`
}
