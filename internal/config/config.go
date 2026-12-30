package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultListen  = "127.0.0.1:6767"
	DefaultWorkers = 1
	MaxBodyBytes   = int64(10 * 1024 * 1024)
)

var hookNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func DefaultDataDir() string {
	if v := os.Getenv("HOOKD_DATA_DIR"); strings.TrimSpace(v) != "" {
		return expandHome(v)
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); strings.TrimSpace(xdg) != "" {
		return filepath.Join(xdg, "hookd")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".hookd-data"
	}
	return filepath.Join(home, ".local", "share", "hookd")
}

func expandHome(p string) string {
	if p == "~" {
		home, _ := os.UserHomeDir()
		return home
	}
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func ResolveDataDir(flagValue string) string {
	if strings.TrimSpace(flagValue) != "" {
		return expandHome(flagValue)
	}
	return DefaultDataDir()
}

func EnsureDataDir(dataDir string) error {
	if strings.TrimSpace(dataDir) == "" {
		return errors.New("data dir is empty")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "logs", "jobs"), 0o700); err != nil {
		return fmt.Errorf("create logs dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "hooks"), 0o700); err != nil {
		return fmt.Errorf("create hooks dir: %w", err)
	}
	return nil
}

func HooksDir(dataDir string) string    { return filepath.Join(dataDir, "hooks") }
func HookDir(dataDir, name string) string { return filepath.Join(HooksDir(dataDir), name) }
func HookScriptPath(dataDir, name string) string {
	return filepath.Join(HookDir(dataDir, name), "run.sh")
}
func DaemonLogPath(dataDir string) string { return filepath.Join(dataDir, "logs", "daemon.log") }
func JobLogPath(dataDir, jobID string) string {
	return filepath.Join(dataDir, "logs", "jobs", jobID+".log")
}
func DBPath(dataDir string) string { return filepath.Join(dataDir, "hookd.db") }
func PIDPath(dataDir string) string { return filepath.Join(dataDir, "hookd.pid") }

func ValidateHookName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("hook name is required")
	}
	if !hookNameRe.MatchString(name) {
		return fmt.Errorf("invalid hook name %q: use letters, numbers, dot, underscore, dash (must start with letter/number)", name)
	}
	return nil
}

func ParseTimeout(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		// allow plain seconds like "30"
		if n, err2 := strconv.Atoi(s); err2 == nil && n >= 0 {
			return time.Duration(n) * time.Second, nil
		}
		return 0, fmt.Errorf("invalid timeout %q: %w", s, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("timeout must not be negative: %s", s)
	}
	return d, nil
}

func ValidateWorkers(n int) error {
	if n < 1 {
		return fmt.Errorf("workers must be >= 1 (got %d)", n)
	}
	return nil
}
