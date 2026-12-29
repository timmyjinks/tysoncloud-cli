package cmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/update"
)

type updateHarness struct {
	t       *testing.T
	path    string // the installed binary
	updater update.Updater
	files   map[string]string // what the release holds
}

// newUpdateHarness installs a fake binary of the given version and serves v0.9.0
// as the latest release, the way GitHub does.
func newUpdateHarness(t *testing.T, version string) *updateHarness {
	old := config.Version
	config.Version = version
	t.Cleanup(func() { config.Version = old })

	h := &updateHarness{t: t, path: filepath.Join(t.TempDir(), "tysoncloud")}
	if err := os.WriteFile(h.path, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.files = map[string]string{
		"tysoncloud-linux-amd64": "new",
		"checksums.txt":          fmt.Sprintf("%x  tysoncloud-linux-amd64\n", sha256.Sum256([]byte("new"))),
	}
	mux := http.NewServeMux()
	mux.Handle("/releases/latest", http.RedirectHandler("/releases/tag/v0.9.0", http.StatusFound))
	mux.HandleFunc("/releases/download/v0.9.0/{file}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/storage/"+r.PathValue("file"), http.StatusFound)
	})
	mux.HandleFunc("/storage/{file}", func(w http.ResponseWriter, r *http.Request) {
		content, ok := h.files[r.PathValue("file")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, content)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	h.updater = update.Updater{
		URL: s.URL + "/releases", OS: "linux", Arch: "amd64",
		Executable: func() (string, error) { return h.path, nil },
	}
	return h
}

func (h *updateHarness) run(ctx context.Context, args ...string) (stdout, stderr string, code int) {
	h.t.Helper()
	var out, errOut bytes.Buffer
	a := &app{in: strings.NewReader(""), out: &out, err: &errOut, updater: h.updater}
	code = a.run(ctx, append([]string{"update"}, args...))
	return out.String(), errOut.String(), code
}

// installed checks the binary's content and that no temporary file is left.
func (h *updateHarness) installed(want string) {
	h.t.Helper()
	got, err := os.ReadFile(h.path)
	if err != nil || string(got) != want {
		h.t.Errorf("installed binary = %q, %v; want %q", got, err, want)
	}
	files, err := os.ReadDir(filepath.Dir(h.path))
	if err != nil || len(files) != 1 {
		h.t.Errorf("files next to the binary: %v, %v", files, err)
	}
}

func TestUpdate(t *testing.T) {
	tests := map[string]struct {
		version string
		args    []string
		code    int
		stderr  string
		binary  string
	}{
		"older":         {"v0.8.0", nil, 0, "from v0.8.0 to v0.9.0", "new"},
		"same":          {"v0.9.0", nil, 0, "Already up to date (v0.9.0)", "old"},
		"newer":         {"v0.10.0", nil, 0, "Already up to date (v0.10.0)", "old"},
		"same, forced":  {"v0.9.0", []string{"--force"}, 0, "from v0.9.0 to v0.9.0", "new"},
		"dev":           {"dev", nil, 1, "pass --force", "old"},
		"dev, forced":   {"dev", []string{"--force"}, 0, "from dev to v0.9.0", "new"},
		"after release": {"v0.8.0-1-gabc", nil, 1, "pass --force", "old"},
		"check":         {"v0.8.0", []string{"--check"}, 0, "", "old"},
		"both flags":    {"v0.8.0", []string{"--check", "--force"}, 1, "none of the others can be", "old"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := newUpdateHarness(t, tt.version)
			_, stderr, code := h.run(context.Background(), tt.args...)
			if code != tt.code || !strings.Contains(stderr, tt.stderr) {
				t.Errorf("code %d, stderr %q; want %d and %q", code, stderr, tt.code, tt.stderr)
			}
			h.installed(tt.binary)
		})
	}
}

func TestUpdateCheck(t *testing.T) {
	for version, want := range map[string]struct {
		text  string
		newer bool
	}{
		"v0.8.0": {"v0.9.0 is available; you have v0.8.0", true},
		"v0.9.0": {"Already up to date", false},
		"dev":    {"isn't a release. The latest release is v0.9.0", false},
	} {
		h := newUpdateHarness(t, version)
		if stdout, stderr, code := h.run(context.Background(), "--check"); code != 0 || !strings.Contains(stdout, want.text) {
			t.Errorf("%s: code %d, stdout %q, stderr %q", version, code, stdout, stderr)
		}
		stdout, _, _ := h.run(context.Background(), "--check", "--json")
		var got map[string]any
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatal(err)
		}
		if got["current"] != version || got["latest"] != "v0.9.0" || got["update_available"] != want.newer {
			t.Errorf("%s: %v", version, got)
		}
	}
}

func TestUpdateFailuresKeepTheOldBinary(t *testing.T) {
	tests := map[string]struct {
		breakIt func(*updateHarness)
		want    string
	}{
		"corrupt download": {func(h *updateHarness) { h.files["tysoncloud-linux-amd64"] = "ne" }, "doesn't match its checksum"},
		"missing binary":   {func(h *updateHarness) { delete(h.files, "tysoncloud-linux-amd64") }, "404"},
		"no checksums":     {func(h *updateHarness) { delete(h.files, "checksums.txt") }, "download the checksums"},
		"other platform":   {func(h *updateHarness) { h.updater.OS = "freebsd" }, "no build for freebsd/amd64"},
		"no releases":      {func(h *updateHarness) { h.updater.URL += "/nothing" }, "look up the latest release"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := newUpdateHarness(t, "v0.8.0")
			tt.breakIt(h)
			if _, stderr, code := h.run(context.Background()); code != 1 || !strings.Contains(stderr, tt.want) {
				t.Errorf("code %d, stderr %q; want %q", code, stderr, tt.want)
			}
			h.installed("old")
		})
	}
}

func TestUpdateInterrupted(t *testing.T) {
	h := newUpdateHarness(t, "v0.8.0")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, stderr, code := h.run(ctx); code != 130 {
		t.Errorf("code %d, stderr %q; want 130", code, stderr)
	}
	h.installed("old")
}

func TestUpdateFollowsALink(t *testing.T) {
	h := newUpdateHarness(t, "v0.8.0")
	link := filepath.Join(t.TempDir(), "tysoncloud")
	if err := os.Symlink(h.path, link); err != nil {
		t.Skip(err)
	}
	h.updater.Executable = func() (string, error) { return link, nil }
	if _, stderr, code := h.run(context.Background()); code != 0 {
		t.Fatal(stderr)
	}
	h.installed("new")
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v, %v", info, err)
	}
}

func TestUpdateWithoutPermission(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	h := newUpdateHarness(t, "dev")
	dir := filepath.Dir(h.path)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	_, stderr, code := h.run(context.Background(), "--force")
	if want := "update --force`"; code != 1 || !strings.Contains(stderr, "run `sudo "+dir) || !strings.Contains(stderr, want) {
		t.Errorf("code %d, stderr %q", code, stderr)
	}
	h.installed("old")
}
