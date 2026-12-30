package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

// environments adds staging and the preview pr-12.
func (h *harness) environments() (staging, preview string) {
	return h.add("environments", apitest.Object{"name": "staging"}),
		h.add("environments", apitest.Object{"name": "pr-12", "pr": 12})
}

func TestEnvironmentFlag(t *testing.T) {
	h := newHarness(t)
	staging, preview := h.environments()
	production := h.web(nil)
	copied := h.web(apitest.Object{"environment_id": staging, "image": "app:2"})
	h.web(apitest.Object{"environment_id": preview, "image": "app:3"})

	image := func(args ...string) string {
		t.Helper()
		var s struct{ Image string }
		if err := json.Unmarshal([]byte(first(h.ok(append([]string{"services", "get", "web", "--json"}, args...)...))), &s); err != nil {
			t.Fatal(err)
		}
		return s.Image
	}
	if got := []string{image(), image("--environment", "production"), image("--environment", "staging"), image("--environment", preview)}; !reflect.DeepEqual(got, []string{"app:1", "app:1", "app:2", "app:3"}) {
		t.Errorf("images = %v", got)
	}
	t.Setenv(config.EnvEnvironment, "staging")
	if got := image(); got != "app:2" {
		t.Errorf("%s ignored: %s", config.EnvEnvironment, got)
	}
	if got := image("--environment", "pr-12"); got != "app:3" {
		t.Errorf("the flag doesn't beat %s: %s", config.EnvEnvironment, got)
	}
	t.Setenv(config.EnvEnvironment, "")

	h.ok("services", "edit", "web", "--port", "81", "--environment", "staging")
	if p := h.lastWrite().Path; !strings.HasSuffix(p, copied) {
		t.Errorf("edited %s", p)
	}
	h.stdin = "y\n"
	if _, stderr := h.ok("services", "delete", "web", "--environment", "staging"); !strings.Contains(stderr, `in environment "staging"`) {
		t.Errorf("confirmation doesn't name the environment: %s", stderr)
	}
	if h.api.Get("services", production) == nil || h.api.Get("services", copied) != nil {
		t.Error("deleted from the wrong environment")
	}
	h.fails(`no service named "web" in environment "staging"`, "services", "get", "web", "--environment", "staging")
	h.fails(`no environment named "nope"`, "services", "list", "--environment", "nope")
	h.fails("unknown flag", "projects", "list", "--environment", "staging")
}

func TestCreateInEnvironment(t *testing.T) {
	h := newHarness(t)
	staging, _ := h.environments()
	for kind, args := range map[string][]string{
		"services":        {"services", "create", "web", "--image", "nginx", "--port", "80"},
		"github_services": {"github", "services", "create", "site", "--repo", "me/site", "--port", "80"},
		"databases":       {"databases", "create", "main", "--storage", "5"},
	} {
		out, stderr := h.ok(append(args, "--environment", "staging")...)
		if o := h.api.Get(kind, strings.TrimSpace(out)); o == nil || o["environment_id"] != staging {
			t.Errorf("%s: created %v", kind, o)
		}
		if kind == "github_services" && !strings.Contains(stderr, "--environment "+staging) {
			t.Errorf("the logs hint is for production: %s", stderr)
		}
	}
	h.ok("databases", "create", "main", "--storage", "5")
	if _, sent := h.lastWrite().Body["environment_id"]; sent {
		t.Error("sent an environment without --environment")
	}
}

func TestEnvironmentsNotSupported(t *testing.T) {
	h := newHarness(t)
	h.web(nil)
	h.api.NoEnvironments = true
	h.ok("services", "get", "web")
	// The API would ignore it and answer with production.
	h.fails("doesn't support environments", "services", "list", "--environment", "staging")
	h.fails("doesn't support environments", "environments", "list")
	h.fails("doesn't support environments", "environments", "create", "staging")
}

func TestEnvironments(t *testing.T) {
	h := newHarness(t)
	_, preview := h.environments()
	h.add("github_services", apitest.Object{"name": "site", "environment_id": preview, "status": "running", "public_domain": "tc-preview-1-pr-12.tysonjenkins.dev"})
	site := h.add("github_services", apitest.Object{"name": "site", "status": "running"})

	out, _ := h.ok("environments", "list")
	for _, want := range []string{"production  production", "staging     custom", "pr-12       preview"} {
		if !strings.Contains(out, want) {
			t.Errorf("list is missing %q:\n%s", want, out)
		}
	}
	out, _ = h.ok("environments", "get", "pr-12")
	if !strings.Contains(out, "#12") || !strings.Contains(out, "tc-preview-1-pr-12") || strings.Contains(out, site) {
		t.Errorf("get:\n%s", out)
	}
	if out, _ := h.ok("environments", "get", "pr-12", "--json"); !strings.Contains(out, `"pr": 12`) || !strings.Contains(out, `"databases": []`) {
		t.Errorf("get --json:\n%s", out)
	}

	out, stderr := h.ok("environments", "create", "qa", "--copy-from", "production", "--branch", "site=dev")
	if h.api.Get("environments", strings.TrimSpace(out)) == nil || !strings.Contains(stderr, "2 services and databases") {
		t.Errorf("create: %q, %q", out, stderr)
	}
	if got := h.lastWrite().Body["branches"]; !reflect.DeepEqual(got, map[string]any{site: "dev"}) {
		t.Errorf("sent branches %v", got)
	}
	h.fails("--copy-from", "environments", "create", "x", "--branch", "site=dev")
	h.fails("SERVICE=BRANCH", "environments", "create", "x", "--copy-from", "production", "--branch", "site")
	h.fails(`no GitHub service named "nope"`, "environments", "create", "x", "--copy-from", "production", "--branch", "nope=dev")

	h.ok("environments", "edit", "qa", "--name", "test")
	h.ok("projects", "edit", "demo", "--previews-from", "test")
	if out, _ := h.ok("projects", "get"); !strings.Contains(out, "demo") || !strings.Contains(out, "test") {
		t.Errorf("projects get:\n%s", out)
	}
	h.stdin = "n\n"
	h.fails("will copy production instead", "environments", "delete", "test")
	h.stdin = ""
	h.fails("--yes", "environments", "delete", "test")
	h.fails("together with its project", "environments", "delete", "production", "--yes")
	h.ok("environments", "delete", "test", "--yes")
	h.fails("no environment named", "environments", "get", "test")
}

func TestPromote(t *testing.T) {
	h := newHarness(t)
	h.environments()
	h.api.Promotion = apitest.Object{"environment_id": "e", "fingerprint": "f1", "items": []apitest.Object{
		{"key": "service:web", "type": "service", "name": "web", "action": "update", "missing_env": []string{"API_KEY"},
			"changes": []apitest.Object{{"field": "image", "from": "app:1", "to": "app:2"}}},
		{"key": "service:worker", "type": "service", "name": "worker", "action": "create", "requires": []string{"database:jobs"}},
		{"key": "service:old", "type": "service", "name": "old", "action": "only_in_production"},
		{"key": "github_service:site", "type": "github_service", "name": "site", "action": "blocked", "reason": "Reconnect GitHub."},
		{"key": "database:jobs", "type": "database", "name": "jobs", "action": "create"},
		{"key": "database:web", "type": "database", "name": "web", "action": "unchanged"},
	}}
	promote := func(args ...string) []string { return append([]string{"environments", "promote", "staging"}, args...) }

	_, stderr := h.ok(promote("--dry-run")...)
	for _, want := range []string{"image: app:1 -> app:2", "doesn't have API_KEY", "Reconnect GitHub.", `"old" (only in production)`, "no data is copied", "nothing was changed"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("plan is missing %q:\n%s", want, stderr)
		}
	}
	if out, _ := h.ok(promote("--dry-run", "--json")...); !strings.Contains(out, `"fingerprint": "f1"`) {
		t.Errorf("--dry-run --json: %s", out)
	}
	h.fails("--yes", promote()...)
	h.fails("add --only database:jobs", promote("--only", "worker", "--yes")...)
	h.fails("can't be promoted: Reconnect", promote("--only", "site", "--yes")...)
	h.fails("nothing to promote", promote("--only", "old", "--yes")...)
	h.fails("service:web, database:web", promote("--only", "web", "--yes")...)
	if w := h.api.Writes(); len(w) != 0 {
		t.Fatalf("sent %v", w)
	}

	h.ok(promote("--yes")...)
	want := apitest.Object{"fingerprint": "f1", "items": []any{"service:web", "service:worker", "database:jobs"}}
	if got := h.lastWrite().Body; !reflect.DeepEqual(got, want) {
		t.Errorf("sent %v, want %v", got, want)
	}
	h.ok(promote("--yes", "--only", "service:web")...)
	if got := h.lastWrite().Body["items"]; !reflect.DeepEqual(got, []any{"service:web"}) {
		t.Errorf("--only sent %v", got)
	}
}

func TestConfigApplyToEnvironment(t *testing.T) {
	h := configHarness(t)
	staging, _ := h.environments()
	h.web(apitest.Object{"public_domain": "tc-shop.tysonjenkins.dev"})
	writeConfig(t, "[[services]]\nname = \"web\"\nimage = \"app:2\"\nport = 80\n\n[[databases]]\nname = \"main\"\nengine = \"postgres\"\n")
	if _, stderr := h.ok("config", "apply", "--yes", "--environment", "staging"); !strings.Contains(stderr, `in environment "staging"`) {
		t.Errorf("plan doesn't name the environment: %s", stderr)
	}
	for _, w := range h.api.Writes() {
		if w.Method != "POST" || w.Body["environment_id"] != staging {
			t.Errorf("sent %v", w)
		}
	}
	h.fails("can't be applied", "config", "apply", "--yes", "--environment", "pr-12")

	writeConfig(t, "[[services]]\nname = \"api\"\nimage = \"app:2\"\nport = 80\ndomain = \"shop\"\n")
	h.fails(`service "web" in production has`, "config", "apply", "--yes", "--environment", "staging")
}

func TestCompleteEnvironments(t *testing.T) {
	h := newHarness(t)
	staging, _ := h.environments()
	h.add("databases", apitest.Object{"name": "copy", "environment_id": staging})
	all := []string{"production", "staging", "pr-12"}
	h.completes(noFiles, all, "environments", "get", "")
	h.completes(noFiles, nil, "environments", "get", "staging", "")
	h.completes(noFiles, all, "environments", "create", "x", "--copy-from", "")
	h.completes(noFiles, all, "projects", "edit", "demo", "--previews-from", "")
	h.api.Add("projects", apitest.Object{"name": "other"})
	h.completes(noFiles, []string{"production"}, "projects", "edit", "other", "--previews-from", "")
	h.completes(noFiles, []string{"staging"}, "services", "get", "web", "--environment", "s")
	h.completes(noFiles, []string{"staging"}, "config", "apply", "--environment", "s")
	h.completes(noFiles, []string{"copy"}, "databases", "get", "--environment", "staging", "")
}
