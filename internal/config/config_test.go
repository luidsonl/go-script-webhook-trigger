package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestValidateHookName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{name: "simple", input: "deploy", wantErr: false},
		{name: "alnum mixed", input: "Deploy123", wantErr: false},
		{name: "with dash dot underscore", input: "a-b_c.d9", wantErr: false},
		{name: "single char", input: "a", wantErr: false},
		{name: "starts with number", input: "1deploy", wantErr: false},
		{name: "empty", input: "", wantErr: true},
		{name: "spaces only", input: "   ", wantErr: true},
		{name: "leading dash", input: "-deploy", wantErr: true},
		{name: "leading dot", input: ".deploy", wantErr: true},
		{name: "leading underscore", input: "_deploy", wantErr: true},
		{name: "space inside", input: "de ploy", wantErr: true},
		{name: "slash", input: "de/ploy", wantErr: true},
		{name: "backslash", input: "de\\ploy", wantErr: true},
		{name: "newline", input: "de\nploy", wantErr: true},
		{name: "unicode", input: "dép", wantErr: true},
		{name: "colon", input: "de:ploy", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateHookName(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateHookName(%q) err=%v wantErr=%v", tt.input, err, tt.wantErr)
			}
		})
	}
}

func TestParseTimeout(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    time.Duration
		wantErr bool
	}{
		{name: "empty", input: "", want: 0, wantErr: false},
		{name: "spaces only", input: "   ", want: 0, wantErr: false},
		{name: "zero", input: "0", want: 0, wantErr: false},
		{name: "plain seconds", input: "30", want: 30 * time.Second, wantErr: false},
		{name: "plain seconds with spaces", input: "  30  ", want: 30 * time.Second, wantErr: false},
		{name: "duration seconds", input: "30s", want: 30 * time.Second, wantErr: false},
		{name: "duration minutes", input: "5m", want: 5 * time.Minute, wantErr: false},
		{name: "duration millis", input: "500ms", want: 500 * time.Millisecond, wantErr: false},
		{name: "duration mixed", input: "1m30s", want: 90 * time.Second, wantErr: false},
		{name: "fractional seconds", input: "1.5s", want: 1500 * time.Millisecond, wantErr: false},
		{name: "invalid", input: "abc", wantErr: true},
		{name: "negative duration", input: "-1s", wantErr: true},
		{name: "negative plain seconds", input: "-5", wantErr: true},
		{name: "garbage number unit", input: "10xs", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseTimeout(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseTimeout(%q) = %v, nil; want error", tt.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseTimeout(%q) unexpected error: %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("ParseTimeout(%q) = %v; want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestValidateWorkers(t *testing.T) {
	tests := []struct {
		name    string
		n       int
		wantErr bool
	}{
		{name: "one", n: 1, wantErr: false},
		{name: "many", n: 8, wantErr: false},
		{name: "zero", n: 0, wantErr: true},
		{name: "negative", n: -1, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateWorkers(tt.n)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateWorkers(%d) err=%v wantErr=%v", tt.n, err, tt.wantErr)
			}
		})
	}
}

func TestConstants(t *testing.T) {
	if DefaultListen != "127.0.0.1:6767" {
		t.Fatalf("DefaultListen = %q", DefaultListen)
	}
	if DefaultWorkers != 1 {
		t.Fatalf("DefaultWorkers = %d", DefaultWorkers)
	}
	const wantMax = int64(10 * 1024 * 1024)
	if MaxBodyBytes != wantMax {
		t.Fatalf("MaxBodyBytes = %d; want %d", MaxBodyBytes, wantMax)
	}
}

func TestDefaultDataDir_EnvPrecedence(t *testing.T) {
	// HOOKD_DATA_DIR takes precedence.
	t.Setenv("HOOKD_DATA_DIR", "/tmp/custom-hookd")
	t.Setenv("XDG_DATA_HOME", "/tmp/xdg")
	got := DefaultDataDir()
	if got != "/tmp/custom-hookd" {
		t.Fatalf("DefaultDataDir() = %q; want /tmp/custom-hookd", got)
	}
}

func TestDefaultDataDir_EnvPrecedenceExpandsTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HOOKD_DATA_DIR", "~/my-hookd")
	t.Setenv("XDG_DATA_HOME", "/tmp/xdg")
	got := DefaultDataDir()
	want := filepath.Join(home, "my-hookd")
	if got != want {
		t.Fatalf("DefaultDataDir() = %q; want %q", got, want)
	}
}

func TestDefaultDataDir_XDGFallback(t *testing.T) {
	t.Setenv("HOOKD_DATA_DIR", "")
	t.Setenv("XDG_DATA_HOME", "/tmp/xdg-home")
	got := DefaultDataDir()
	want := filepath.Join("/tmp/xdg-home", "hookd")
	if got != want {
		t.Fatalf("DefaultDataDir() = %q; want %q", got, want)
	}
}

func TestDefaultDataDir_HomeFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOOKD_DATA_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", home)
	got := DefaultDataDir()
	want := filepath.Join(home, ".local", "share", "hookd")
	if got != want {
		t.Fatalf("DefaultDataDir() = %q; want %q", got, want)
	}
}

func TestResolveDataDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HOOKD_DATA_DIR", "/env/hookd")
	t.Setenv("XDG_DATA_HOME", "")

	t.Run("flag value wins", func(t *testing.T) {
		got := ResolveDataDir("/explicit/path")
		if got != "/explicit/path" {
			t.Fatalf("ResolveDataDir(flag) = %q; want /explicit/path", got)
		}
	})

	t.Run("flag value expands tilde", func(t *testing.T) {
		got := ResolveDataDir("~/custom")
		want := filepath.Join(home, "custom")
		if got != want {
			t.Fatalf("ResolveDataDir(~) = %q; want %q", got, want)
		}
	})

	t.Run("empty flag uses default", func(t *testing.T) {
		got := ResolveDataDir("")
		if got != "/env/hookd" {
			t.Fatalf("ResolveDataDir(empty) = %q; want /env/hookd", got)
		}
	})

	t.Run("whitespace flag uses default", func(t *testing.T) {
		got := ResolveDataDir("   ")
		if got != "/env/hookd" {
			t.Fatalf("ResolveDataDir(ws) = %q; want /env/hookd", got)
		}
	})
}

func TestEnsureDataDir(t *testing.T) {
	t.Run("creates structure", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "hookd-data")
		if err := EnsureDataDir(dataDir); err != nil {
			t.Fatalf("EnsureDataDir() error: %v", err)
		}
		for _, p := range []string{
			dataDir,
			filepath.Join(dataDir, "hooks"),
			filepath.Join(dataDir, "logs", "jobs"),
		} {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatalf("expected dir %s to exist: %v", p, err)
			}
			if !info.IsDir() {
				t.Fatalf("expected %s to be a dir", p)
			}
		}
	})

	t.Run("empty data dir", func(t *testing.T) {
		if err := EnsureDataDir(""); err == nil {
			t.Fatal("expected error for empty data dir")
		}
	})

	t.Run("idempotent", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "hookd-data")
		if err := EnsureDataDir(dataDir); err != nil {
			t.Fatalf("first EnsureDataDir() error: %v", err)
		}
		if err := EnsureDataDir(dataDir); err != nil {
			t.Fatalf("second EnsureDataDir() error: %v", err)
		}
	})
}

func TestPathHelpers(t *testing.T) {
	dataDir := "/var/lib/hookd"
	hook := "deploy"
	jobID := "job-123"

	if got := HooksDir(dataDir); got != filepath.Join(dataDir, "hooks") {
		t.Fatalf("HooksDir() = %q", got)
	}
	if got := HookDir(dataDir, hook); got != filepath.Join(dataDir, "hooks", "deploy") {
		t.Fatalf("HookDir() = %q", got)
	}
	if got := HookScriptPath(dataDir, hook); got != filepath.Join(dataDir, "hooks", "deploy", "run.sh") {
		t.Fatalf("HookScriptPath() = %q", got)
	}
	if got := DaemonLogPath(dataDir); got != filepath.Join(dataDir, "logs", "daemon.log") {
		t.Fatalf("DaemonLogPath() = %q", got)
	}
	if got := JobLogPath(dataDir, jobID); got != filepath.Join(dataDir, "logs", "jobs", "job-123.log") {
		t.Fatalf("JobLogPath() = %q", got)
	}
	if got := DBPath(dataDir); got != filepath.Join(dataDir, "hookd.db") {
		t.Fatalf("DBPath() = %q", got)
	}
}
