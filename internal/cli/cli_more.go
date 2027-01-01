package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hookd/internal/config"
	"hookd/internal/store"
)

func (r *Runner) cmdLogs(args []string) error {
	// subcommand: clear
	if len(args) > 0 && args[0] == "clear" {
		return r.cmdLogsClear(args[1:])
	}
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	follow := fs.Bool("f", false, "follow output")
	followLong := fs.Bool("follow", false, "follow output")
	tail := fs.Int("tail", 200, "number of lines from end")
	jobID := fs.String("job", "", "job id")
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, map[string]bool{"f": true, "follow": true})); err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	name := ""
	if fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	var path string
	if strings.TrimSpace(*jobID) != "" {
		path = config.JobLogPath(dataDir, *jobID)
	} else if strings.TrimSpace(name) != "" {
		// show latest job log for hook
		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		jobs, err := st.ListJobs(context.Background(), name, 1)
		st.Close()
		if err != nil {
			return err
		}
		if len(jobs) == 0 {
			return fmt.Errorf("no jobs found for hook %q", name)
		}
		path = jobs[0].LogPath
		fmt.Fprintf(r.out, "%s showing logs for job %s (%s)\n", dim("#"), jobs[0].ID, jobs[0].HookName)
	} else {
		path = config.DaemonLogPath(dataDir)
	}
	if *follow || *followLong {
		return tailFile(path, *tail, true, r.out)
	}
	return openInNanoReadOnly(path)
}

func (r *Runner) cmdLogsClear(args []string) error {
	fs := flag.NewFlagSet("logs clear", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	// clear daemon log
	daemon := config.DaemonLogPath(dataDir)
	_ = os.MkdirAll(filepath.Dir(daemon), 0o700)
	if err := os.WriteFile(daemon, []byte{}, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear daemon log: %w", err)
	}
	// clear job logs
	jobsDir := filepath.Join(dataDir, "logs", "jobs")
	entries, err := os.ReadDir(jobsDir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			_ = os.Remove(filepath.Join(jobsDir, e.Name()))
		}
	}
	fmt.Fprintf(r.out, "%s logs cleared (%s)\n", green("ok"), filepath.Join(dataDir, "logs"))
	return nil
}

func openInNanoReadOnly(path string) error {
	// ensure file exists so nano opens cleanly
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("log file not found: %s", path)
		}
		return err
	}
	editor := "nano"
	cmd := exec.Command(editor, "-v", path)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("open nano: %w", err)
	}
	return nil
}

func (r *Runner) cmdConfig(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: hookd config <show|set>")
	}
	switch args[0] {
	case "show":
		fs := flag.NewFlagSet("config show", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dataDirFlag := fs.String("data-dir", "", "data directory")
		if err := fs.Parse(reorderArgs(args[1:], nil)); err != nil {
			return err
		}
		dataDir := config.ResolveDataDir(*dataDirFlag)
		cfg, err := config.LoadAppConfig(dataDir)
		if err != nil {
			return err
		}
		fmt.Fprintf(r.out, "data_dir: %s\n", dataDir)
		fmt.Fprintf(r.out, "listen:   %s\n", cfg.Listen)
		fmt.Fprintf(r.out, "workers:  %d\n", cfg.Workers)
		fmt.Fprintf(r.out, "config:   %s\n", config.ConfigPath(dataDir))
		return nil
	case "set":
		fs := flag.NewFlagSet("config set", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dataDirFlag := fs.String("data-dir", "", "data directory")
		if err := fs.Parse(reorderArgs(args[1:], nil)); err != nil {
			return err
		}
		rest := fs.Args()
		if len(rest) != 2 {
			return errors.New("usage: hookd config set <listen|port|workers> <value> [--data-dir <path>]")
		}
		dataDir := config.ResolveDataDir(*dataDirFlag)
		cfg, err := config.LoadAppConfig(dataDir)
		if err != nil {
			return err
		}
		cfg, err = config.SetAppConfigValue(cfg, rest[0], rest[1])
		if err != nil {
			return err
		}
		if err := config.SaveAppConfig(dataDir, cfg); err != nil {
			return err
		}
		fmt.Fprintf(r.out, "%s %s = %s\n", green("set"), rest[0], rest[1])
		return nil
	default:
		return fmt.Errorf("unknown config command %q", args[0])
	}
}

func tailFile(path string, n int, follow bool, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer f.Close()
	lines, err := readLastLines(f, n)
	if err != nil {
		return err
	}
	for _, line := range lines {
		fmt.Fprintln(out, line)
	}
	if !follow {
		return nil
	}
	// follow: seek to end and poll
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			fmt.Fprint(out, line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				time.Sleep(300 * time.Millisecond)
				continue
			}
			return err
		}
	}
}

func readLastLines(f *os.File, n int) ([]string, error) {
	if n <= 0 {
		n = 200
	}
	sc := bufio.NewScanner(f)
	// allow long lines
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 1024*1024)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

func generateToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func (r *Runner) cmdStop(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	pidPath := config.PIDPath(dataDir)
	b, err := os.ReadFile(pidPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("hookd is not running (no pid file at %s)", pidPath)
		}
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return fmt.Errorf("invalid pid file: %s", pidPath)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("find process %d: %w", pid, err)
	}
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		_ = os.Remove(pidPath)
		return fmt.Errorf("hookd process %d not running", pid)
	}
	// wait briefly for exit
	for i := 0; i < 50; i++ {
		if err := proc.Signal(syscall.Signal(0)); err != nil {
			_ = os.Remove(pidPath)
			fmt.Fprintf(r.out, "%s hookd stopped (pid=%d)\n", green("ok"), pid)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Fprintf(r.out, "%s stop signal sent to pid %d (still shutting down)\n", yellow("warn"), pid)
	return nil
}

func (r *Runner) cmdRestart(args []string) error {
	fs := flag.NewFlagSet("restart", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	listen := fs.String("listen", "", "listen address (host:port)")
	workers := fs.Int("workers", 0, "number of workers")
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	// stop if running
	_ = r.cmdStop([]string{"--data-dir", dataDir})
	// small wait for port/file cleanup
	time.Sleep(200 * time.Millisecond)
	serveArgs := []string{"-d", "--data-dir", dataDir}
	if strings.TrimSpace(*listen) != "" {
		serveArgs = append(serveArgs, "--listen", *listen)
	}
	if *workers > 0 {
		serveArgs = append(serveArgs, "--workers", fmt.Sprintf("%d", *workers))
	}
	return r.cmdServe(serveArgs)
}

func (r *Runner) cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	cfg, _ := config.LoadAppConfig(dataDir)
	pidPath := config.PIDPath(dataDir)
	b, err := os.ReadFile(pidPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(r.out, "status: %s\n", red("stopped"))
			fmt.Fprintf(r.out, "listen: %s\n", cfg.Listen)
			fmt.Fprintf(r.out, "data:   %s\n", dataDir)
			return nil
		}
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		fmt.Fprintf(r.out, "status: %s (invalid pid file)\n", red("stopped"))
		fmt.Fprintf(r.out, "listen: %s\n", cfg.Listen)
		fmt.Fprintf(r.out, "data:   %s\n", dataDir)
		return nil
	}
	proc, err := os.FindProcess(pid)
	running := false
	if err == nil {
		if err := proc.Signal(syscall.Signal(0)); err == nil {
			running = true
		}
	}
	if running {
		fmt.Fprintf(r.out, "status: %s (pid=%d)\n", green("running"), pid)
	} else {
		fmt.Fprintf(r.out, "status: %s (stale pid file)\n", red("stopped"))
	}
	fmt.Fprintf(r.out, "listen: %s\n", cfg.Listen)
	fmt.Fprintf(r.out, "pid:    %d\n", pid)
	fmt.Fprintf(r.out, "data:   %s\n", dataDir)
	return nil
}

func (r *Runner) cmdService(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: hookd service <print|install|uninstall>")
	}
	switch args[0] {
	case "print":
		return r.cmdServicePrint(args[1:])
	case "install":
		return r.cmdServiceInstall(args[1:])
	case "uninstall":
		return r.cmdServiceUninstall(args[1:])
	default:
		return fmt.Errorf("unknown service command %q", args[0])
	}
}

func (r *Runner) cmdServicePrint(args []string) error {
	unit, _, err := buildServiceUnit(args)
	if err != nil {
		return err
	}
	fmt.Fprint(r.out, unit)
	return nil
}

func (r *Runner) cmdServiceInstall(args []string) error {
	unit, _, err := buildServiceUnit(args)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("service install requires root (use sudo)")
	}
	const path = "/etc/systemd/system/hookd.service"
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("write unit: %w", err)
	}
	if err := runCmd("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := runCmd("systemctl", "enable", "--now", "hookd"); err != nil {
		return err
	}
	fmt.Fprintf(r.out, "%s hookd service installed (%s)\n", green("ok"), path)
	fmt.Fprintln(r.out, "check: systemctl status hookd")
	return nil
}

func (r *Runner) cmdServiceUninstall(args []string) error {
	if os.Geteuid() != 0 {
		return errors.New("service uninstall requires root (use sudo)")
	}
	_ = runCmd("systemctl", "disable", "--now", "hookd")
	if err := os.Remove("/etc/systemd/system/hookd.service"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove unit: %w", err)
	}
	if err := runCmd("systemctl", "daemon-reload"); err != nil {
		return err
	}
	fmt.Fprintln(r.out, green("ok")+" hookd service removed")
	return nil
}

func buildServiceUnit(args []string) (string, string, error) {
	fs := flag.NewFlagSet("service", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	user := fs.String("user", "", "service user (default: current user)")
	dataDirFlag := fs.String("data-dir", "", "data directory")
	listen := fs.String("listen", "", "listen address")
	workers := fs.Int("workers", 0, "workers")
	bin := fs.String("bin", "", "hookd binary path")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return "", "", err
	}
	u := strings.TrimSpace(*user)
	if u == "" {
		u = os.Getenv("SUDO_USER")
	}
	if u == "" {
		u = os.Getenv("USER")
	}
	if u == "" {
		u = "root"
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	cfg, err := config.LoadAppConfig(dataDir)
	if err != nil {
		// fallback to defaults if no config
		cfg = config.DefaultAppConfig()
	}
	if strings.TrimSpace(*listen) != "" {
		cfg.Listen = *listen
	}
	if *workers > 0 {
		cfg.Workers = *workers
	}
	binPath := strings.TrimSpace(*bin)
	if binPath == "" {
		exe, err := os.Executable()
		if err == nil {
			binPath = exe
		} else {
			binPath = "/usr/local/bin/hookd"
		}
	}
	unit := fmt.Sprintf(`[Unit]
Description=hookd webhook runner
After=network.target

[Service]
Type=simple
User=%s
Group=%s
Environment=HOOKD_DATA_DIR=%s
ExecStart=%s serve --listen %s --workers %d --data-dir %s
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
`, u, u, dataDir, binPath, cfg.Listen, cfg.Workers, dataDir)
	return unit, binPath, nil
}

func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func reorderArgs(args []string, boolFlags map[string]bool) []string {
	if len(args) == 0 {
		return args
	}
	var flags []string
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			name := a
			if strings.HasPrefix(name, "--") {
				name = name[2:]
			} else {
				name = name[1:]
			}
			if eq := strings.Index(name, "="); eq >= 0 {
				name = name[:eq]
				flags = append(flags, a)
				continue
			}
			if boolFlags[name] || boolFlags[a] {
				flags = append(flags, a)
				continue
			}
			// non-bool flag: consume next as value if present
			flags = append(flags, a)
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func maskToken(tok string) string {
	if len(tok) <= 8 {
		return "****"
	}
	return tok[:4] + "..." + tok[len(tok)-4:]
}

func formatTimeout(d time.Duration) string {
	if d <= 0 {
		return "none"
	}
	return d.String()
}

func isTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func colorize(w io.Writer, code, s string) string {
	// best-effort: check stdout/stderr; fall back to always color when unknown
	if os.Getenv("NO_COLOR") != "" {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

func green(s string) string  { return colorize(os.Stdout, "32", s) }
func yellow(s string) string { return colorize(os.Stdout, "33", s) }
func red(s string) string    { return colorize(os.Stdout, "31", s) }
func bold(s string) string   { return colorize(os.Stdout, "1", s) }
func dim(s string) string    { return colorize(os.Stdout, "2", s) }

func colorStatus(status string) string {
	switch status {
	case "succeeded":
		return green(status)
	case "failed", "timeout":
		return red(status)
	case "running":
		return yellow(status)
	case "queued":
		return status
	default:
		return status
	}
}
