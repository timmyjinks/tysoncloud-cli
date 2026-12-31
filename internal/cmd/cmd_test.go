package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
	"github.com/timmyjinks/tysoncloud-cli/internal/clerktest"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

func TestMain(m *testing.M) {
	keyring.MockInit() // never touch the real keychain
	os.Exit(m.Run())
}

type harness struct {
	t       *testing.T
	api     *apitest.Server
	project string
	stdin   string // non-empty means there is a terminal
	open    func(string) error
}

// newHarness starts a fake API with project "demo" selected, logged in through
// TYSONCLOUD_TOKEN, with its own config directory.
func newHarness(t *testing.T) *harness {
	keyring.MockInit()
	s := apitest.New(t)
	h := &harness{t: t, api: s, project: s.Add("projects", apitest.Object{"name": "demo"})}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.EnvAPIURL, s.URL)
	t.Setenv(config.EnvToken, "good")
	t.Setenv(config.EnvProject, "demo")
	t.Setenv(config.EnvEnvironment, "")
	t.Setenv(config.EnvClerkClientID, "")
	t.Setenv(config.EnvClerkURL, "")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	return h
}

func (h *harness) run(args ...string) (stdout, stderr string, code int) {
	h.t.Helper()
	var out, errOut bytes.Buffer
	a := &app{in: strings.NewReader(h.stdin), out: &out, err: &errOut, interactive: h.stdin != "", openBrowser: h.open}
	code = a.run(context.Background(), args)
	return out.String(), errOut.String(), code
}

func (h *harness) ok(args ...string) (stdout, stderr string) {
	h.t.Helper()
	stdout, stderr, code := h.run(args...)
	if code != 0 {
		h.t.Fatalf("%v failed: %s", args, stderr)
	}
	return stdout, stderr
}

func (h *harness) fails(want string, args ...string) {
	h.t.Helper()
	if _, stderr, code := h.run(args...); code == 0 || !strings.Contains(stderr, want) {
		h.t.Errorf("%v: code %d, stderr %q; want an error with %q", args, code, stderr, want)
	}
}

func (h *harness) add(kind string, o apitest.Object) string {
	o["project_id"] = h.project
	return h.api.Add(kind, o)
}

func (h *harness) web(extra apitest.Object) string {
	o := apitest.Object{"name": "web", "image": "app:1", "port": 3000, "status": "running"}
	for k, v := range extra {
		o[k] = v
	}
	return h.add("services", o)
}

func (h *harness) lastWrite() apitest.Request {
	h.t.Helper()
	w := h.api.Writes()
	if len(w) == 0 {
		h.t.Fatal("no write was sent")
	}
	return w[len(w)-1]
}

func TestServiceEditKeepsEverythingElse(t *testing.T) {
	h := newHarness(t)
	env := map[string]string{"A": "1=2", "B": " x, y", "EMPTY": ""}
	id := h.web(apitest.Object{"env": env, "public_domain": "tc-shop.tysonjenkins.dev"})
	h.ok("edit", "service", "web", "--image", "app:2")

	got := h.api.Get("services", id)
	if got["image"] != "app:2" || got["name"] != "web" || got["port"] != 3000.0 || got["public_domain"] != "tc-shop.tysonjenkins.dev" || !reflect.DeepEqual(got["env"], env) {
		t.Errorf("after edit: %v", got)
	}
	if d := h.lastWrite().Body["domain"]; d != "shop" {
		t.Errorf("sent domain %v, want just the label", d)
	}
}

func TestServiceEditDomain(t *testing.T) {
	h := newHarness(t)
	id := h.web(nil)
	generated := "tc-" + id + ".tysonjenkins.dev"

	h.ok("edit", "service", "web", "--port", "80")
	if d, sent := h.lastWrite().Body["domain"]; d != nil || !sent {
		t.Errorf("generated domain was sent as %v (present: %v), want null", d, sent)
	}
	for _, step := range []struct {
		args []string
		want string
	}{
		{[]string{"--domain", "tc-Shop.example.com"}, "tc-shop.tysonjenkins.dev"},
		{[]string{"--domain", "tc-tc-odd"}, "tc-tc-odd.tysonjenkins.dev"},
		{[]string{"--port", "81"}, "tc-tc-odd.tysonjenkins.dev"},
		{[]string{"--no-domain"}, generated},
	} {
		h.ok(append([]string{"edit", "service", "web"}, step.args...)...)
		if got := h.api.Get("services", id)["public_domain"]; got != step.want {
			t.Errorf("%v: domain = %v, want %s", step.args, got, step.want)
		}
	}
	h.fails("--domain must be", "edit", "service", "web", "--domain", "")
	h.fails("--domain must be", "edit", "service", "web", "--domain", "-bad-")
}

func TestServiceEditEnv(t *testing.T) {
	h := newHarness(t)
	file := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(file, []byte("# comment\r\n\r\nexport Q=\"a b\"\r\nWIN=file\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := h.web(apitest.Object{"env": map[string]string{"KEEP": "1", "DROP": "2", "TRAIL": "v\n"}})
	h.ok("edit", "service", "web", "--env-file", file, "--env", "WIN=a,b=c", "--unset-env", "DROP")
	want := map[string]string{"KEEP": "1", "TRAIL": "v", "Q": "a b", "WIN": "a,b=c"}
	if got := h.api.Get("services", id)["env"]; !reflect.DeepEqual(got, want) {
		t.Errorf("env = %v, want %v", got, want)
	}
	h.fails("isn't set", "edit", "service", "web", "--unset-env", "NOPE")
	h.fails("both set and unset", "edit", "service", "web", "--unset-env", "KEEP", "--env", "KEEP=2")

	if _, stderr, code := h.run("edit", "service", "web", "--env", "hunter2"); code == 0 || strings.Contains(stderr, "hunter2") {
		t.Errorf("bad --env: code %d, stderr %q", code, stderr)
	}
}

func TestServiceEditRefusesMultilineEnv(t *testing.T) {
	h := newHarness(t)
	id := h.web(apitest.Object{"env": map[string]string{"KEY": "one\ntwo", "B": "2"}})
	h.fails("KEY has a value with a line break", "edit", "service", "web", "--image", "app:2")
	if w := h.api.Writes(); len(w) != 0 {
		t.Fatalf("sent %v", w)
	}
	h.ok("edit", "service", "web", "--unset-env", "KEY")
	if got := h.api.Get("services", id)["env"]; !reflect.DeepEqual(got, map[string]string{"B": "2"}) {
		t.Errorf("env = %v", got)
	}
}

func TestServiceLifecycle(t *testing.T) {
	h := newHarness(t)
	out, stderr := h.ok("create", "service", "web", "--image", "nginx", "--port", "80", "--env", "TOKEN=s3cret")
	id := strings.TrimSpace(out)
	if h.api.Get("services", id) == nil || !strings.Contains(stderr, "Created") {
		t.Fatalf("stdout %q, stderr %q", out, stderr)
	}
	for _, args := range [][]string{{"get", "service", "web"}, {"get", "service", id, "--json"}} {
		if out, _ := h.ok(args...); strings.Contains(out, "s3cret") || !strings.Contains(out, "TOKEN") || !strings.Contains(out, hidden) {
			t.Errorf("%v printed %s", args, out)
		}
		if out, _ := h.ok(append(args, "--show-secrets")...); !strings.Contains(out, "s3cret") {
			t.Errorf("%v --show-secrets printed %s", args, out)
		}
	}
	if out, stderr := h.ok("logs", "service", "web"); out != "starting\nready\n" || !strings.Contains(stderr, "ended") {
		t.Errorf("logs: %q, %q", out, stderr)
	}
	if out, _ := h.ok("logs", "service", "web", "--json"); !strings.HasPrefix(out, `{"message":"starting"}`+"\n") {
		t.Errorf("logs --json: %q", out)
	}
	if out, stderr := h.ok("logs", "service", "web", "--previous"); out != "panic: boom\n" || strings.Contains(stderr, "ended") {
		t.Errorf("logs --previous: %q, %q", out, stderr)
	}
	h.api.NoPreviousLogs = true
	h.fails("can't show previous logs", "logs", "service", "web", "--previous")
	h.api.NoPreviousLogs = false
	h.fails("build registry", "create", "service", "x", "--image", "registry.internal/x", "--port", "80")

	h.fails("--yes", "delete", "service", "web")
	h.stdin = "n\n"
	h.fails("cancelled", "delete", "service", "web")
	if h.api.Get("services", id) == nil {
		t.Fatal("deleted without a yes")
	}
	h.stdin = "y\n"
	h.ok("delete", "service", "web")
	if h.api.Get("services", id) != nil {
		t.Error("not deleted")
	}
	if out, _ := h.ok("get", "services", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("empty list = %q", out)
	}
}

func TestAmbiguousName(t *testing.T) {
	h := newHarness(t)
	a, b := h.web(nil), h.web(nil)
	h.fails(a+", "+b, "get", "service", "web")
	h.ok("get", "service", b)
	h.fails("no service named", "get", "service", "nope")
}

func TestProjects(t *testing.T) {
	h := newHarness(t)
	t.Setenv(config.EnvProject, "")
	h.fails("no project selected", "get", "services")
	out, _ := h.ok("create", "project", "second")
	id := strings.TrimSpace(out)
	h.web(nil)
	h.api.Add("services", apitest.Object{"name": "api", "project_id": id})
	h.ok("use", "project", "second")
	if out, _ := h.ok("get", "services", "--json"); !strings.Contains(out, id) {
		t.Errorf("default project = %s", out)
	}

	// --project beats the environment, which beats the default.
	t.Setenv(config.EnvProject, "demo")
	if out, _ := h.ok("get", "services"); !strings.Contains(out, "web") {
		t.Errorf("environment ignored: %s", out)
	}
	if out, _ := h.ok("get", "services", "--json", "--project", "second"); !strings.Contains(out, id) {
		t.Errorf("--project ignored: %s", out)
	}

	t.Setenv(config.EnvProject, "")
	h.ok("edit", "project", "second", "--name", "renamed")
	h.ok("delete", "project", "renamed", "--yes")
	h.fails("no project selected", "get", "services")
}

func TestDatabases(t *testing.T) {
	h := newHarness(t)
	out, _ := h.ok("create", "database", "main", "--storage", "10")
	id := strings.TrimSpace(out)
	if out, _ := h.ok("get", "database", "main", "--json"); strings.Contains(out, "db-secret") {
		t.Errorf("credentials shown: %s", out)
	}
	h.ok("edit", "database", "main", "--name", "primary")
	want := apitest.Object{"name": "primary", "engine": "postgres", "storage_gb": 10.0}
	if got := h.lastWrite().Body; !reflect.DeepEqual(got, want) {
		t.Errorf("edit sent %v, want %v", got, want)
	}
	h.fails("can't shrink", "edit", "database", "primary", "--storage", "5")
	h.ok("delete", "database", id, "--yes")
}

func TestDatabaseStatusAndLogs(t *testing.T) {
	h := newHarness(t)
	id := strings.TrimSpace(first(h.ok("create", "database", "main", "--storage", "10")))

	// An older API sends no status.
	db := h.api.Get("databases", id)
	delete(db, "status")
	if out, _ := h.ok("get", "database", "main"); strings.Contains(out, "Status") {
		t.Errorf("get invented a status: %s", out)
	}
	if out, _ := h.ok("get", "database", "main", "--json"); strings.Contains(out, "status") {
		t.Errorf("get --json invented a status: %s", out)
	}

	db["status"], db["status_reason"] = "pending", "Setting up primary"
	if out, _ := h.ok("get", "databases"); !strings.Contains(out, "STATUS") || !strings.Contains(out, "pending") {
		t.Errorf("list: %s", out)
	}
	if out, _ := h.ok("get", "database", "main"); !strings.Contains(out, "pending") || !strings.Contains(out, "Setting up primary") {
		t.Errorf("get: %s", out)
	}
	if out, _ := h.ok("get", "database", "main", "--json"); !strings.Contains(out, `"status": "pending"`) || !strings.Contains(out, `"status_reason": "Setting up primary"`) {
		t.Errorf("get --json: %s", out)
	}

	if out, stderr := h.ok("logs", "database", "main"); out != "starting\nready\n" || !strings.Contains(stderr, "ended") {
		t.Errorf("logs: %q, %q", out, stderr)
	}
}

func first(stdout, _ string) string { return stdout }

func TestDatabaseUsage(t *testing.T) {
	h := newHarness(t)
	id, _ := h.ok("create", "database", "main", "--storage", "10")
	id = strings.TrimSpace(id)

	// An API without the endpoint still shows the database.
	out, _ := h.ok("get", "database", "main")
	if !regexp.MustCompile(`Data size:\s+unavailable`).MatchString(out) || !strings.Contains(out, "10 GB") {
		t.Errorf("no usage endpoint:\n%s", out)
	}
	if out, _ := h.ok("get", "database", "main", "--json"); !strings.Contains(out, `"available": false`) {
		t.Errorf("no usage endpoint, json:\n%s", out)
	}

	h.api.Usage[id] = apitest.Object{"available": true, "data_bytes": 40_000_000, "wal_bytes": 512}
	out, _ = h.ok("get", "database", "main")
	for _, want := range []string{`Data size:\s+38\.1 MB`, `WAL size:\s+512 B`} {
		if !regexp.MustCompile(want).MatchString(out) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "%") {
		t.Errorf("sizes must not be shown as a share of the storage:\n%s", out)
	}
	if out, _ := h.ok("get", "database", "main", "--json"); !strings.Contains(out, `"data_bytes": 40000000`) {
		t.Errorf("json:\n%s", out)
	}
	if out, _ := h.ok("get", "databases", "--json"); strings.Contains(out, "usage") {
		t.Errorf("list must not fetch usage:\n%s", out)
	}
}

func TestVolumes(t *testing.T) {
	h := newHarness(t)
	h.web(nil)
	h.fails("doesn't have a volume", "get", "volume", "web")
	h.ok("attach", "volume", "web", "--mount-path", "/data", "--storage", "3")
	h.fails("already has a volume", "attach", "volume", "web", "--mount-path", "/data", "--storage", "3")
	if out, _ := h.ok("get", "volume", "web", "--json"); !strings.Contains(out, `"/data"`) {
		t.Errorf("get = %s", out)
	}
	h.fails("--yes", "detach", "volume", "web")
	h.ok("detach", "volume", "web", "--yes")
}

func TestGithubServices(t *testing.T) {
	h := newHarness(t)
	out, stderr := h.ok("create", "github", "service", "site", "--repo", "Me/Site", "--port", "3000", "--env", "A=1")
	id := strings.TrimSpace(out)
	if !strings.Contains(stderr, "logs github service "+id) {
		t.Errorf("no logs hint: %s", stderr)
	}
	if b := h.lastWrite().Body; b["repo"] != "me/site" || b["repo_id"] != 7.0 || b["branch"] != "trunk" {
		t.Errorf("create sent %v", b)
	}
	h.fails("--repo-id", "create", "github", "service", "x", "--repo", "me/other", "--port", "1")

	h.fails("still pending", "edit", "github", "service", "site", "--port", "80")
	h.api.Get("github_services", id)["status"] = "running"

	h.ok("edit", "github", "service", "site", "--port", "80", "--branch", "trunk")
	b := h.lastWrite().Body
	if _, sent := b["branch"]; sent || b["env"] != "A=1" {
		t.Errorf("edit sent %v; want env kept and no unchanged branch", b)
	}
	_, stderr = h.ok("edit", "github", "service", "site", "--branch", "dev", "--domain", "blog")
	if b := h.lastWrite().Body; b["branch"] != "dev" || !strings.Contains(stderr, "logs") {
		t.Errorf("branch edit sent %v, said %s", b, stderr)
	}
	h.ok("edit", "github", "service", "site", "--port", "81")
	if d := h.api.Get("github_services", id)["public_domain"]; d != "tc-blog.tysonjenkins.dev" {
		t.Errorf("domain lost: %v", d)
	}
	h.ok("edit", "github", "service", "site", "--no-domain")
	if d := h.api.Get("github_services", id)["public_domain"]; d != "tc-"+id+".tysonjenkins.dev" {
		t.Errorf("domain not reset: %v", d)
	}
	h.fails("two separate edits", "edit", "github", "service", "site", "--branch", "x", "--unset-env", "A")

	h.ok("redeploy", "github", "service", "site")
	h.ok("logs", "github", "service", "site")
	h.ok("delete", "github", "service", "site", "--yes")

	if out, stderr := h.ok("get", "github", "repos"); !strings.Contains(out, "me/site") || !strings.Contains(stderr, "30 more") {
		t.Errorf("repos: %s %s", out, stderr)
	}
	h.api.Github = false
	if out, _ := h.ok("get", "github", "status"); !strings.Contains(out, "not connected") || !strings.Contains(out, "installations/new") {
		t.Errorf("status: %s", out)
	}
	h.fails("isn't connected", "get", "github", "repos")
}

func TestRejectedEnvToken(t *testing.T) {
	h := newHarness(t)
	t.Setenv(config.EnvToken, "expired-secret")
	if _, stderr, code := h.run("get", "projects"); code == 0 || !strings.Contains(stderr, config.EnvToken) || strings.Contains(stderr, "expired-secret") {
		t.Errorf("code %d, stderr %q", code, stderr)
	}
}

func TestLoginNeedsSettings(t *testing.T) {
	h := newHarness(t)
	defaultID := config.DefaultClerkClientID
	config.DefaultClerkClientID = ""
	t.Cleanup(func() { config.DefaultClerkClientID = defaultID })
	h.fails("login isn't available in this build", "auth", "login")
	t.Setenv(config.EnvToken, "")
	h.fails("tysoncloud auth login", "auth", "whoami")
	h.fails("must use https", "get", "projects", "--api-url", "http://example.com")
}

func TestUnknownCommand(t *testing.T) {
	h := newHarness(t)
	h.fails("unknown command", "projects", "lst")
	h.fails("unknown command", "bogus")
	h.ok("completion", "zsh")
}

func (h *harness) withClerk() *clerktest.Server {
	clerk := clerktest.New(h.t)
	h.t.Setenv(config.EnvToken, "")
	h.t.Setenv(config.EnvClerkClientID, clerktest.ClientID)
	h.t.Setenv(config.EnvClerkURL, clerk.URL)
	h.api.Accept(func(token string) bool { return strings.Count(token, ".") == 2 })
	h.open = func(u string) error {
		go func() {
			if res, err := http.Get(u); err == nil {
				res.Body.Close()
			}
		}()
		return nil
	}
	return clerk
}

func TestLoginLogout(t *testing.T) {
	for name, keychainErr := range map[string]error{"keychain": nil, "file": errors.New("no keychain")} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if keychainErr != nil {
				keyring.MockInitWithError(keychainErr)
			}
			clerk := h.withClerk()
			var all strings.Builder
			step := func(args ...string) string {
				out, stderr := h.ok(args...)
				all.WriteString(out + stderr)
				return out + stderr
			}

			if s := step("auth", "login"); !strings.Contains(s, "Logged in as a@example.com") {
				t.Errorf("login said %s", s)
			}
			var id identity
			out, _ := h.ok("auth", "whoami", "--json")
			if json.Unmarshal([]byte(out), &id) != nil || id.UserID != "user_1" || id.Name != "Ada" {
				t.Errorf("whoami = %s", out)
			}

			// The API turns down the first token; the CLI refreshes once and carries on.
			first := clerktest.JWT("access-1")
			h.api.Accept(func(token string) bool { return token != first && token != "" })
			step("get", "projects")
			step("get", "projects")
			if n := clerk.Refreshes(); n != 1 {
				t.Errorf("refreshes = %d, want 1", n)
			}
			h.api.Accept(func(string) bool { return false })
			h.fails("run `tysoncloud auth login`", "get", "projects")

			clerk.FailRevoke = true
			if s := step("auth", "logout"); !strings.Contains(s, "couldn't be revoked") {
				t.Errorf("logout said %s", s)
			}
			if r := clerk.Revoked(); len(r) != 1 || r[0].Get("token") != "refresh-secret-3" {
				t.Errorf("revoked %v", r)
			}
			h.fails("not logged in", "get", "projects")
			if s := all.String(); strings.Contains(s, "refresh-secret") || strings.Contains(s, first) || strings.Contains(s, clerktest.JWT("access-2")) {
				t.Errorf("tokens in output:\n%s", s)
			}
		})
	}
}

func TestWhoamiProfile(t *testing.T) {
	h := newHarness(t)
	clerk := h.withClerk()
	const again = "run `tysoncloud auth login` again"
	for name, tc := range map[string]struct {
		status      int
		scope       string
		profile     map[string]string
		email, says string
	}{
		"complete":     {scope: "openid profile email offline_access", email: "a@example.com"},
		"unlisted":     {email: "a@example.com"},
		"no scopes":    {status: 403, says: again},
		"some scopes":  {scope: "openid offline_access", profile: map[string]string{"sub": "user_1"}, says: again},
		"login ended":  {status: 401, says: again},
		"clerk broken": {status: 500, says: "HTTP 500"},
		"no email":     {scope: "openid profile email", profile: map[string]string{"sub": "user_1"}},
	} {
		t.Run(name, func(t *testing.T) {
			clerk.UserinfoStatus, clerk.Scope, clerk.Profile = 0, tc.scope, nil
			if _, stderr := h.ok("auth", "login"); !strings.Contains(stderr, "Logged in as a@example.com.") {
				t.Errorf("login said %s", stderr)
			}
			clerk.UserinfoStatus, clerk.Profile = tc.status, tc.profile
			stdout, stderr := h.ok("auth", "whoami", "--json")
			var id identity
			if err := json.Unmarshal([]byte(stdout), &id); err != nil || id.UserID != "user_1" || id.Email != tc.email {
				t.Errorf("whoami = %s (%v)", stdout, err)
			}
			if tc.says == "" && stderr != "" || !strings.Contains(strings.ToLower(stderr), strings.ToLower(tc.says)) {
				t.Errorf("whoami said %q, want %q", stderr, tc.says)
			}
			if tc.status == 500 && strings.Contains(stderr, "tysoncloud auth login") {
				t.Errorf("a Clerk outage must not ask for a new login: %q", stderr)
			}
		})
	}
}

func TestLoginTokenNotAccepted(t *testing.T) {
	h := newHarness(t)
	h.withClerk()
	h.api.Accept(func(string) bool { return false })
	h.fails("Logging in again won't help", "auth", "login")
}

func TestLoginOverSSH(t *testing.T) {
	h := newHarness(t)
	clerk := h.withClerk()
	clerk.DeviceInterval = 1
	t.Setenv("SSH_CONNECTION", "192.0.2.1 50000 192.0.2.2 22")
	browser, opened := h.open, false
	h.open = func(u string) error { opened = true; return browser(u) }

	if _, s := h.ok("auth", "login"); opened || !strings.Contains(s, "ABCD-EFGH") || !strings.Contains(s, "Logged in as") {
		t.Errorf("opened a browser: %v; login said %s", opened, s)
	}

	clerk.NoDevice = true
	if _, s := h.ok("auth", "login"); !opened || !strings.Contains(s, "needs a browser on this machine") {
		t.Errorf("opened a browser: %v; fallback said %s", opened, s)
	}
}

func TestDeviceLoginNotEnabled(t *testing.T) {
	h := newHarness(t)
	h.withClerk().NoDevice = true
	h.fails("use plain `tysoncloud auth login`", "auth", "login", "--device")
}
