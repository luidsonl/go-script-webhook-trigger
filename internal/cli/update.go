package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"hookd/internal/version"
)

func (r *Runner) cmdVersion(args []string) error {
	fmt.Fprintf(r.out, "hookd %s\n", version.Version)
	return nil
}

type ghRelease struct {
	TagName string `json:"tag_name"`
}

var (
	releaseAPIURL = func() string { return fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", version.Repo) }
	downloadURL   = func(asset string) string { return fmt.Sprintf("https://github.com/%s/releases/latest/download/%s", version.Repo, asset) }
	httpClient    = &http.Client{Timeout: 30 * time.Second}
	currentGOOS   = runtime.GOOS
	currentGOARCH = runtime.GOARCH
	executablePath = os.Executable
)

func (r *Runner) cmdUpdate(args []string) error {
	if currentGOOS == "windows" {
		return errors.New("auto-update is not supported on windows; download the binary manually")
	}
	current := strings.TrimSpace(version.Version)
	fmt.Fprintf(r.out, "current version: %s\n", current)

	latest, err := fetchLatestVersion()
	if err != nil {
		return err
	}
	fmt.Fprintf(r.out, "latest version:  %s\n", latest)

	if current != "" && current != "dev" && current == latest {
		fmt.Fprintln(r.out, green("already up to date"))
		return nil
	}

	asset := fmt.Sprintf("hookd_%s_%s", currentGOOS, currentGOARCH)
	url := downloadURL(asset)
	fmt.Fprintf(r.out, "downloading: %s\n", url)

	tmp, err := downloadToTemp(url)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)

	if err := os.Chmod(tmp, 0o755); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}

	exe, err := executablePath()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		// if symlink resolve fails (e.g. not exists in weird case), use original
		exe2, _ := executablePath()
		if exe2 == "" {
			return fmt.Errorf("resolve executable symlink: %w", err)
		}
		exe = exe2
	}

	if err := replaceFile(tmp, exe); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("permission denied replacing %s (try: sudo hookd update)", exe)
		}
		return err
	}

	fmt.Fprintf(r.out, "%s updated to %s (%s)\n", green("ok"), latest, exe)
	return nil
}

func fetchLatestVersion() (string, error) {
	req, err := http.NewRequest(http.MethodGet, releaseAPIURL(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "hookd-updater")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("check latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("check latest release: %s (%s)", resp.Status, strings.TrimSpace(string(b)))
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", fmt.Errorf("parse release response: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return "", errors.New("latest release has no tag name")
	}
	return rel.TagName, nil
}

func downloadToTemp(url string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "hookd-updater")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("download: %s (%s)", resp.Status, strings.TrimSpace(string(b)))
	}
	f, err := os.CreateTemp("", "hookd-update-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("download: %w", copyErr)
	}
	if closeErr != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("download: %w", closeErr)
	}
	return tmp, nil
}

func replaceFile(src, dst string) error {
	// Try rename first (same filesystem). If it fails, fallback to copy.
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".hookd-update-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, copyErr := io.Copy(tmp, in)
	chmodErr := tmp.Chmod(0o755)
	closeErr := tmp.Close()
	if copyErr != nil {
		os.Remove(tmpName)
		return copyErr
	}
	if chmodErr != nil {
		os.Remove(tmpName)
		return chmodErr
	}
	if closeErr != nil {
		os.Remove(tmpName)
		return closeErr
	}
	if err := os.Rename(tmpName, dst); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
