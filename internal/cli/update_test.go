package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"hookd/internal/version"
)

func TestVersionCommand(t *testing.T) {
	old := version.Version
	version.Version = "v1.2.3"
	defer func() { version.Version = old }()

	var out bytes.Buffer
	if err := Run([]string{"version"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "hookd v1.2.3" {
		t.Fatalf("unexpected output: %q", out.String())
	}
}

func TestUpdateAlreadyUpToDate(t *testing.T) {
	oldV := version.Version
	oldAPI := releaseAPIURL
	oldDL := downloadURL
	oldGOOS := currentGOOS
	oldGOARCH := currentGOARCH
	defer func() {
		version.Version = oldV
		releaseAPIURL = oldAPI
		downloadURL = oldDL
		currentGOOS = oldGOOS
		currentGOARCH = oldGOARCH
	}()

	version.Version = "v1.0.1"
	currentGOOS = "linux"
	currentGOARCH = "amd64"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.0.1"}`))
	}))
	defer srv.Close()
	releaseAPIURL = func() string { return srv.URL + "/releases/latest" }
	downloadURL = func(asset string) string { return srv.URL + "/download/" + asset }

	var out bytes.Buffer
	if err := Run([]string{"update"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "already up to date") {
		t.Fatalf("expected up to date, got: %s", got)
	}
}

func TestUpdateDownloadsAndReplacesBinary(t *testing.T) {
	oldV := version.Version
	oldAPI := releaseAPIURL
	oldDL := downloadURL
	oldGOOS := currentGOOS
	oldGOARCH := currentGOARCH
	oldExe := executablePath
	defer func() {
		version.Version = oldV
		releaseAPIURL = oldAPI
		downloadURL = oldDL
		currentGOOS = oldGOOS
		currentGOARCH = oldGOARCH
		executablePath = oldExe
	}()

	version.Version = "v1.0.0"
	currentGOOS = "linux"
	currentGOARCH = "amd64"

	dir := t.TempDir()
	target := filepath.Join(dir, "hookd")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	executablePath = func() (string, error) { return target, nil }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tag_name":"v1.0.1"}`))
		case "/download/hookd_linux_amd64":
			_, _ = w.Write([]byte("new-binary"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	releaseAPIURL = func() string { return srv.URL + "/releases/latest" }
	downloadURL = func(asset string) string { return srv.URL + "/download/" + asset }

	var out bytes.Buffer
	if err := Run([]string{"update"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "updated to v1.0.1") {
		t.Fatalf("expected updated message, got: %s", got)
	}
	b, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "new-binary" {
		t.Fatalf("binary not replaced: %q", string(b))
	}
	st, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o111 == 0 {
		t.Fatalf("binary not executable: %v", st.Mode())
	}
}

func TestUpdateUnsupportedWindows(t *testing.T) {
	oldGOOS := currentGOOS
	defer func() { currentGOOS = oldGOOS }()
	currentGOOS = "windows"
	var out bytes.Buffer
	err := Run([]string{"update"}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "not supported on windows") {
		t.Fatalf("expected windows error, got %v", err)
	}
	_ = runtime.GOOS
}
