package cmd

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

func TestPrivateService(t *testing.T) {
	h := newHarness(t)
	h.ok("create", "service", "web", "--image", "nginx", "--port", "80")
	if public, sent := h.lastWrite().Body["public"]; sent {
		t.Errorf("sent public = %v without being asked", public)
	}
	out, _ := h.ok("create", "service", "cache", "--image", "redis", "--port", "6379", "--private")
	id := strings.TrimSpace(out)
	domain := "tc-" + id + ".tysonjenkins.dev"

	if out, _ := h.ok("get", "services"); !strings.Contains(out, "(private)") || strings.Contains(out, domain) {
		t.Errorf("list = %s", out)
	}
	if out, _ := h.ok("get", "service", "cache"); !strings.Contains(out, "private") || strings.Contains(out, domain) {
		t.Errorf("get = %s", out)
	}
	if out, _ := h.ok("get", "service", "web"); !strings.Contains(out, "public\n") {
		t.Errorf("get public = %s", out)
	}
	for _, args := range [][]string{{"get", "service", "cache", "--json"}, {"get", "services", "--json"}} {
		if out, _ := h.ok(args...); !strings.Contains(out, `"public": false`) {
			t.Errorf("%v = %s", args, out)
		}
	}
	h.ok("logs", "service", "cache")

	public := func() any { return h.api.Get("services", id)["public"] }
	h.ok("edit", "service", "cache", "--image", "redis:8")
	if _, sent := h.lastWrite().Body["public"]; sent || public() != false {
		t.Errorf("an unrelated edit sent public (%v), now %v", sent, public())
	}
	h.fails("add --public", "edit", "service", "cache", "--domain", "shop")
	h.fails("add --public", "edit", "service", "web", "--domain", "shop", "--public=false")
	h.ok("edit", "service", "cache", "--public", "--domain", "shop")
	if public() != true {
		t.Error("--public didn't make it public")
	}
	h.ok("edit", "service", "cache", "--private")
	if got := h.api.Get("services", id); got["public"] != false || got["public_domain"] != "tc-shop.tysonjenkins.dev" {
		t.Errorf("made private: %v; want the custom domain kept", got)
	}
	if out, _ := h.ok("get", "service", "cache"); !strings.Contains(out, "none (tc-shop.tysonjenkins.dev is reserved)") {
		t.Errorf("get = %s", out)
	}
	h.ok("edit", "service", "cache", "--no-domain")
	if got := h.api.Get("services", id); got["public"] != false || got["public_domain"] != domain {
		t.Errorf("--no-domain: %v; want private with the generated domain", got)
	}
}

func TestVisibilityFlagConflicts(t *testing.T) {
	h := newHarness(t)
	h.web(nil)
	h.fails("none of the others can be", "create", "service", "x", "--image", "a", "--port", "1", "--private", "--domain", "shop")
	h.fails("none of the others can be", "edit", "service", "web", "--private", "--domain", "shop")
	h.fails("none of the others can be", "edit", "service", "web", "--private", "--public")
	h.fails("none of the others can be", "create", "github", "service", "x", "--repo", "me/site", "--port", "1", "--private", "--domain", "shop")
	if w := h.api.Writes(); len(w) != 0 {
		t.Errorf("sent %v", w)
	}
}

func TestPrivateGithubService(t *testing.T) {
	h := newHarness(t)
	out, _ := h.ok("create", "github", "service", "worker", "--repo", "me/site", "--port", "3000", "--private")
	id := strings.TrimSpace(out)
	h.api.Get("github_services", id)["status"] = "running"
	if out, _ := h.ok("get", "github", "services"); !strings.Contains(out, "(private)") {
		t.Errorf("list = %s", out)
	}
	h.ok("edit", "github", "service", "worker", "--port", "80")
	if h.api.Get("github_services", id)["public"] != false {
		t.Error("an unrelated edit made it public")
	}
	h.ok("edit", "github", "service", "worker", "--public")
	h.ok("edit", "github", "service", "worker", "--private")
	if out, _ := h.ok("get", "github", "service", "worker", "--json"); !strings.Contains(out, `"public": false`) {
		t.Errorf("get = %s", out)
	}
}

func TestPrivateOnOlderAPI(t *testing.T) {
	h := newHarness(t)
	h.api.NoVisibility = true
	h.web(nil)
	h.add("github_services", apitest.Object{"name": "site", "port": 80, "status": "running", "branch": "main"})
	t.Chdir(t.TempDir())
	if err := os.WriteFile(config.DefaultFile, []byte("[[services]]\nname = \"cache\"\nimage = \"redis\"\nport = 6379\npublic = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const want = "doesn't support private services"
	h.fails(want, "create", "service", "cache", "--image", "redis", "--port", "6379", "--private")
	h.fails(want, "edit", "service", "web", "--private")
	h.fails(want, "create", "github", "service", "worker", "--repo", "me/site", "--port", "3000", "--private")
	h.fails(want, "edit", "github", "service", "site", "--private")
	h.fails(want, "config", "apply", "--yes")
	if w := h.api.Writes(); len(w) != 0 {
		t.Fatalf("sent %v", w)
	}

	h.ok("edit", "service", "web", "--port", "81", "--public")
	if out, _ := h.ok("get", "service", "web"); !strings.Contains(out, "public") {
		t.Errorf("get = %s", out)
	}
	out, _ := h.ok("get", "service", "web", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if _, known := got["public"]; known {
		t.Errorf("--json made up a visibility: %s", out)
	}
}

func TestConfirmPrivate(t *testing.T) {
	yes, no := true, false
	if confirmPrivate("a", &no) != nil || confirmPrivate("a", &yes) == nil || confirmPrivate("a", nil) == nil {
		t.Error("only an explicit false counts as private")
	}
}

func TestConfigPrivateService(t *testing.T) {
	h := newHarness(t)
	t.Chdir(t.TempDir())
	content := "[[services]]\nname = \"cache\"\nimage = \"redis\"\nport = 6379\npublic = false\n\n[[services]]\nname = \"site\"\nimage = \"nginx\"\nport = 80\n"
	if err := os.WriteFile(config.DefaultFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr := h.ok("config", "apply", "--yes"); !strings.Contains(stderr, "port 6379\n               private\n") || strings.Count(stderr, "private\n") != 1 {
		t.Errorf("apply said %s", stderr)
	}
	if out, _ := h.ok("get", "services"); strings.Count(out, "(private)") != 1 {
		t.Errorf("list = %s", out)
	}
}
