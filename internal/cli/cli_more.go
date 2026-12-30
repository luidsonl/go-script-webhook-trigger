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
	"strings"
	"time"

	"hookd/internal/config"
	"hookd/internal/store"
)

func (r *Runner) cmdLogs(args []string) error {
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
	return tailFile(path, *tail, *follow || *followLong, r.out)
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
