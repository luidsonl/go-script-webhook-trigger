package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"hookd/internal/config"
	"hookd/internal/logging"
	"hookd/internal/model"
	"hookd/internal/queue"
	"hookd/internal/server"
	"hookd/internal/store"
)

type Runner struct {
	out io.Writer
	err io.Writer
}

func Run(args []string, out, errOut io.Writer) error {
	r := &Runner{out: out, err: errOut}
	if len(args) == 0 {
		r.printUsage()
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		r.printUsage()
		return nil
	case "serve":
		return r.cmdServe(args[1:])
	case "stop":
		return r.cmdStop(args[1:])
	case "status":
		return r.cmdStatus(args[1:])
	case "restart":
		return r.cmdRestart(args[1:])
	case "version":
		return r.cmdVersion(args[1:])
	case "update":
		return r.cmdUpdate(args[1:])
	case "hook":
		return r.cmdHook(args[1:])
	case "job":
		return r.cmdJob(args[1:])
	case "logs":
		return r.cmdLogs(args[1:])
	case "config":
		return r.cmdConfig(args[1:])
	case "service":
		return r.cmdService(args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func (r *Runner) printUsage() {
	fmt.Fprintln(r.out, `hookd - webhook script trigger

Usage:
  hookd serve [--listen 0.0.0.0:6767] [--workers 1] [--data-dir <path>] [-d|--detach]
  hookd stop [--data-dir <path>]
  hookd restart [--listen <addr>] [--workers N] [--data-dir <path>]
  hookd status [--data-dir <path>]

  hookd hook create <name> [--token <token>] [--timeout <duration>] [--data-dir <path>]
  hookd hook list [--data-dir <path>]
  hookd hook inspect <name> [--data-dir <path>]
  hookd hook rm <name> [--data-dir <path>]
  hookd hook edit <name> [--data-dir <path>]
  hookd hook rotate-token <name> [--data-dir <path>]
  hookd hook token <name> [--data-dir <path>]

  hookd job list [--hook <name>] [--limit N] [--data-dir <path>]
  hookd job inspect <job-id> [--data-dir <path>]

  hookd logs [<hook-name>] [--job <id>] [-f|--follow] [--tail N] [--data-dir <path>]
  hookd logs clear [--data-dir <path>]

  hookd config show [--data-dir <path>]
  hookd config set <key> <value> [--data-dir <path>]   (keys: listen, port, workers)

  hookd version
  hookd update

  hookd service print [--user <name>] [--data-dir <path>] [--listen <addr>] [--workers N] [--bin <path>]
  hookd service install [--user <name>] [--data-dir <path>] [--listen <addr>] [--workers N] [--bin <path>]   (requires root)
  hookd service uninstall   (requires root)`)
}

func (r *Runner) cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	listen := fs.String("listen", "", "listen address (host:port)")
	workers := fs.Int("workers", 0, "number of workers")
	dataDirFlag := fs.String("data-dir", "", "data directory")
	detach := fs.Bool("d", false, "run detached in background")
	detachLong := fs.Bool("detach", false, "run detached in background")
	if err := fs.Parse(reorderArgs(args, map[string]bool{"d": true, "detach": true})); err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	if err := config.EnsureDataDir(dataDir); err != nil {
		return err
	}
	cfg, err := config.LoadAppConfig(dataDir)
	if err != nil {
		return err
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	if *workers > 0 {
		cfg.Workers = *workers
	}
	if err := config.ValidateAppConfig(cfg); err != nil {
		return err
	}

	if (*detach || *detachLong) && os.Getenv("HOOKD_DETACHED") != "1" {
		return r.detachServe(dataDir, cfg)
	}

	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	var logStdout io.Writer = os.Stdout
	if os.Getenv("HOOKD_DETACHED") == "1" {
		logStdout = nil // stdout already redirected to daemon log file
	}
	logger, err := logging.NewDaemonLogger(dataDir, logStdout)
	if err != nil {
		return err
	}
	defer logger.Close()

	if os.Getenv("HOOKD_DETACHED") != "1" {
		if err := writePIDFile(config.PIDPath(dataDir)); err != nil {
			return err
		}
	}
	defer removePIDFile(config.PIDPath(dataDir))

	q := queue.New(cfg.Workers, 100)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q.Start(ctx)

	srv := server.New(st, q, logger, dataDir)
	httpSrv := &http.Server{Addr: cfg.Listen, Handler: srv.Handler()}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	errCh := make(chan error, 1)
	go func() {
		logger.Info("hookd serving listen=%s workers=%d data_dir=%s", cfg.Listen, cfg.Workers, dataDir)
		fmt.Fprintf(r.out, "%s serving on http://%s (workers=%d, data=%s)\n", green("hookd"), cfg.Listen, cfg.Workers, dataDir)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case sig := <-sigCh:
		logger.Info("shutdown signal received: %s", sig)
		fmt.Fprintln(r.out, yellow("shutting down..."))
	case err := <-errCh:
		if err != nil {
			return err
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http shutdown error: %v", err)
	}
	q.Stop()
	logger.Info("shutdown complete")
	fmt.Fprintln(r.out, green("stopped"))
	return nil
}

func (r *Runner) detachServe(dataDir string, cfg config.AppConfig) error {
	if err := checkPIDFile(config.PIDPath(dataDir)); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	logFile, err := os.OpenFile(config.DaemonLogPath(dataDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open daemon log: %w", err)
	}
	defer logFile.Close()

	cmd := exec.Command(exe, "serve", "--listen", cfg.Listen, "--workers", fmt.Sprintf("%d", cfg.Workers), "--data-dir", dataDir)
	cmd.Env = append(os.Environ(), "HOOKD_DETACHED=1")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start detached serve: %w", err)
	}
	if err := os.WriteFile(config.PIDPath(dataDir), []byte(fmt.Sprintf("%d\n", cmd.Process.Pid)), 0o600); err != nil {
		_ = cmd.Process.Kill()
		return fmt.Errorf("write pid file: %w", err)
	}
	fmt.Fprintf(r.out, "%s hookd started in background (pid=%d, listen=%s, data=%s)\n", green("ok"), cmd.Process.Pid, cfg.Listen, dataDir)
	fmt.Fprintf(r.out, "logs: %s\n", config.DaemonLogPath(dataDir))
	fmt.Fprintf(r.out, "stop: hookd stop --data-dir %s\n", dataDir)
	return nil
}

func checkPIDFile(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	pidStr := strings.TrimSpace(string(b))
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return nil
	}
	if err := proc.Signal(syscall.Signal(0)); err == nil {
		return fmt.Errorf("hookd already running (pid %d). stop it first or use a different --data-dir", pid)
	}
	return nil
}

func writePIDFile(path string) error {
	if err := checkPIDFile(path); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600)
}

func removePIDFile(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	pidStr := strings.TrimSpace(string(b))
	if pid, err := strconv.Atoi(pidStr); err == nil && pid == os.Getpid() {
		_ = os.Remove(path)
	}
}

func (r *Runner) cmdHook(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: hookd hook <create|list|inspect|rm|edit|rotate-token>")
	}
	switch args[0] {
	case "create":
		return r.cmdHookCreate(args[1:])
	case "list", "ls":
		return r.cmdHookList(args[1:])
	case "inspect", "show":
		return r.cmdHookInspect(args[1:])
	case "rm", "remove", "delete":
		return r.cmdHookRemove(args[1:])
	case "edit":
		return r.cmdHookEdit(args[1:])
	case "rotate-token":
		return r.cmdHookRotateToken(args[1:])
	case "token":
		return r.cmdHookToken(args[1:])
	default:
		return fmt.Errorf("unknown hook command %q", args[0])
	}
}

func (r *Runner) cmdHookCreate(args []string) error {
	fs := flag.NewFlagSet("hook create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	token := fs.String("token", "", "token (optional, generated if empty)")
	timeoutStr := fs.String("timeout", "", "script timeout (e.g. 30s, 5m)")
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hookd hook create <name> [--token <token>] [--timeout <duration>] [--data-dir <path>]")
	}
	name := fs.Arg(0)
	if err := config.ValidateHookName(name); err != nil {
		return err
	}
	timeout, err := config.ParseTimeout(*timeoutStr)
	if err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	if err := config.EnsureDataDir(dataDir); err != nil {
		return err
	}
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()

	scriptPath := config.HookScriptPath(dataDir, name)
	if err := os.MkdirAll(filepath.Dir(scriptPath), 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(scriptPath); errors.Is(err, os.ErrNotExist) {
		template := "#!/bin/sh\n# hook: " + name + "\n# Args are passed as positional parameters: $1 $2 ...\n# Request payload is available on stdin.\n\nset -eu\n\necho \"hook=" + name + "\"\necho \"args=$@\"\nif [ ! -t 0 ]; then\n  echo \"stdin:\"\n  cat\nfi\n"
		if err := os.WriteFile(scriptPath, []byte(template), 0o700); err != nil {
			return fmt.Errorf("write script: %w", err)
		}
	}
	tok := strings.TrimSpace(*token)
	if tok == "" {
		tok, err = generateToken()
		if err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	h := model.Hook{Name: name, Token: tok, ScriptPath: scriptPath, Timeout: timeout, TimeoutSeconds: int(timeout / time.Second), CreatedAt: now, UpdatedAt: now}
	if err := st.CreateHook(context.Background(), h); err != nil {
		return err
	}
	fmt.Fprintf(r.out, "%s hook %s\n", green("created"), bold(name))
	fmt.Fprintf(r.out, "endpoint: POST /hooks/%s\n", name)
	fmt.Fprintf(r.out, "script:   %s\n", scriptPath)
	fmt.Fprintf(r.out, "timeout:  %s\n", formatTimeout(timeout))
	fmt.Fprintf(r.out, "token:    %s\n", tok)
	fmt.Fprintln(r.out, yellow("save this token now; it is stored locally but not shown again by default commands"))
	return nil
}

func (r *Runner) cmdHookList(args []string) error {
	fs := flag.NewFlagSet("hook list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	hooks, err := st.ListHooks(context.Background())
	if err != nil {
		return err
	}
	if len(hooks) == 0 {
		fmt.Fprintln(r.out, "No hooks found.")
		return nil
	}
	tw := tabwriter.NewWriter(r.out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tENDPOINT\tTIMEOUT\tSCRIPT\tCREATED")
	for _, h := range hooks {
		fmt.Fprintf(tw, "%s\t/hooks/%s\t%s\t%s\t%s\n", h.Name, h.Name, formatTimeout(h.Timeout), h.ScriptPath, h.CreatedAt.Local().Format("2006-01-02 15:04:05"))
	}
	return tw.Flush()
}

func (r *Runner) cmdHookInspect(args []string) error {
	fs := flag.NewFlagSet("hook inspect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hookd hook inspect <name>")
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	h, err := st.GetHook(context.Background(), fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Fprintf(r.out, "Name:      %s\n", h.Name)
	fmt.Fprintf(r.out, "Endpoint:  POST /hooks/%s\n", h.Name)
	fmt.Fprintf(r.out, "Script:    %s\n", h.ScriptPath)
	fmt.Fprintf(r.out, "Timeout:   %s\n", formatTimeout(h.Timeout))
	fmt.Fprintf(r.out, "Created:   %s\n", h.CreatedAt.Local().Format(time.RFC3339))
	fmt.Fprintf(r.out, "Updated:   %s\n", h.UpdatedAt.Local().Format(time.RFC3339))
	fmt.Fprintf(r.out, "Token:     %s\n", maskToken(h.Token))
	return nil
}

func (r *Runner) cmdHookRemove(args []string) error {
	fs := flag.NewFlagSet("hook rm", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hookd hook rm <name>")
	}
	name := fs.Arg(0)
	dataDir := config.ResolveDataDir(*dataDirFlag)
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	h, err := st.GetHook(context.Background(), name)
	if err != nil {
		return err
	}
	if err := st.DeleteHook(context.Background(), name); err != nil {
		return err
	}
	// remove script dir but keep job logs/history
	_ = os.Remove(h.ScriptPath)
	_ = os.Remove(filepath.Dir(h.ScriptPath))
	fmt.Fprintf(r.out, "%s hook %s\n", green("removed"), name)
	return nil
}

func (r *Runner) cmdHookEdit(args []string) error {
	fs := flag.NewFlagSet("hook edit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hookd hook edit <name>")
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	h, err := st.GetHook(context.Background(), fs.Arg(0))
	if err != nil {
		return err
	}
	editor := os.Getenv("EDITOR")
	if strings.TrimSpace(editor) == "" {
		editor = "nano"
	}
	cmd := exec.Command(editor, h.ScriptPath)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (r *Runner) cmdHookRotateToken(args []string) error {
	fs := flag.NewFlagSet("hook rotate-token", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hookd hook rotate-token <name>")
	}
	name := fs.Arg(0)
	dataDir := config.ResolveDataDir(*dataDirFlag)
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	tok, err := generateToken()
	if err != nil {
		return err
	}
	if err := st.UpdateHookToken(context.Background(), name, tok, time.Now().UTC()); err != nil {
		return err
	}
	fmt.Fprintf(r.out, "%s token for %s\n", green("rotated"), name)
	fmt.Fprintf(r.out, "token: %s\n", tok)
	return nil
}

func (r *Runner) cmdHookToken(args []string) error {
	fs := flag.NewFlagSet("hook token", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hookd hook token <name>")
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	h, err := st.GetHook(context.Background(), fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Fprintln(r.out, h.Token)
	return nil
}

func (r *Runner) cmdJob(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: hookd job <list|inspect>")
	}
	switch args[0] {
	case "list", "ls":
		return r.cmdJobList(args[1:])
	case "inspect", "show":
		return r.cmdJobInspect(args[1:])
	default:
		return fmt.Errorf("unknown job command %q", args[0])
	}
}

func (r *Runner) cmdJobList(args []string) error {
	fs := flag.NewFlagSet("job list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	hook := fs.String("hook", "", "filter by hook name")
	limit := fs.Int("limit", 20, "max jobs")
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	jobs, err := st.ListJobs(context.Background(), *hook, *limit)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		fmt.Fprintln(r.out, "No jobs found.")
		return nil
	}
	tw := tabwriter.NewWriter(r.out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tHOOK\tSTATUS\tEXIT\tDURATION\tCREATED")
	for _, j := range jobs {
		exit := "-"
		if j.ExitCode != nil {
			exit = fmt.Sprintf("%d", *j.ExitCode)
		}
		dur := "-"
		if j.DurationMS != nil {
			dur = fmt.Sprintf("%dms", *j.DurationMS)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", j.ID, j.HookName, colorStatus(string(j.Status)), exit, dur, j.CreatedAt.Local().Format("2006-01-02 15:04:05"))
	}
	return tw.Flush()
}

func (r *Runner) cmdJobInspect(args []string) error {
	fs := flag.NewFlagSet("job inspect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDirFlag := fs.String("data-dir", "", "data directory")
	if err := fs.Parse(reorderArgs(args, nil)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hookd job inspect <job-id>")
	}
	dataDir := config.ResolveDataDir(*dataDirFlag)
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	j, err := st.GetJob(context.Background(), fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Fprintf(r.out, "ID:         %s\n", j.ID)
	fmt.Fprintf(r.out, "Hook:       %s\n", j.HookName)
	fmt.Fprintf(r.out, "Status:     %s\n", colorStatus(string(j.Status)))
	if j.ExitCode != nil {
		fmt.Fprintf(r.out, "ExitCode:   %d\n", *j.ExitCode)
	} else {
		fmt.Fprintf(r.out, "ExitCode:   -\n")
	}
	fmt.Fprintf(r.out, "Created:    %s\n", j.CreatedAt.Local().Format(time.RFC3339))
	if j.StartedAt != nil {
		fmt.Fprintf(r.out, "Started:    %s\n", j.StartedAt.Local().Format(time.RFC3339))
	}
	if j.FinishedAt != nil {
		fmt.Fprintf(r.out, "Finished:   %s\n", j.FinishedAt.Local().Format(time.RFC3339))
	}
	if j.DurationMS != nil {
		fmt.Fprintf(r.out, "Duration:   %dms\n", *j.DurationMS)
	}
	fmt.Fprintf(r.out, "LogPath:    %s\n", j.LogPath)
	if j.RemoteAddr != "" {
		fmt.Fprintf(r.out, "Remote:     %s\n", j.RemoteAddr)
	}
	if j.ArgsJSON != "" {
		fmt.Fprintf(r.out, "Args:       %s\n", j.ArgsJSON)
	}
	if j.Error != "" {
		fmt.Fprintf(r.out, "Error:      %s\n", j.Error)
	}
	return nil
}
