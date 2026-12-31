package cmd

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

func writeConfig(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(config.DefaultFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// configHarness runs in an empty directory and doesn't wait between polls.
func configHarness(t *testing.T) *harness {
	h := newHarness(t)
	t.Chdir(t.TempDir())
	poll := credentialsPoll
	credentialsPoll = time.Millisecond
	t.Cleanup(func() { credentialsPoll = poll })
	return h
}

func (h *harness) named(kind, name string) apitest.Object {
	h.t.Helper()
	out, _ := h.ok("get", kind, "--json")
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		h.t.Fatal(err)
	}
	for _, item := range items {
		if item["name"] == name {
			return h.api.Get(kind, item["id"].(string))
		}
	}
	h.t.Fatalf("no %s %q in %s", kind, name, out)
	return nil
}

func writes(h *harness) []string {
	var out []string
	for _, w := range h.api.Writes() {
		parts := strings.Split(w.Path, "/")
		// /projects/<id>/<kind>[/<id>[/volumes]]
		kind := parts[3]
		if len(parts) == 6 {
			kind = parts[5]
		}
		out = append(out, w.Method+" "+kind)
	}
	return out
}

func TestConfigInitAndApply(t *testing.T) {
	h := configHarness(t)
	h.api.CredentialsAfter = 3
	h.ok("config", "init")
	h.fails("already exists", "config", "init")
	h.ok("config", "validate")
	h.fails("--yes", "config", "apply")
	_, stderr := h.ok("config", "apply", "--dry-run")
	if !strings.Contains(stderr, `create     service "web"`) || !strings.Contains(stderr, "env: DATABASE_URL, LOG_LEVEL") {
		t.Errorf("plan = %s", stderr)
	}
	if w := h.api.Writes(); len(w) != 0 {
		t.Fatalf("sent %v before confirming", w)
	}

	// The example refers to a database credential the fake doesn't have.
	writeConfig(t, strings.Replace(config.Example, ".uri}", ".password}", 1))
	h.stdin = "y\n"
	_, stderr = h.ok("config", "apply")
	if strings.Contains(stderr, "db-secret") || !strings.Contains(stderr, "Waiting for") {
		t.Errorf("apply said %s", stderr)
	}
	if got := writes(h); !reflect.DeepEqual(got, []string{"POST databases", "POST docker_services", "POST volumes"}) {
		t.Errorf("writes = %v", got)
	}
	web := h.named("services", "web")
	if want := map[string]string{"LOG_LEVEL": "info", "DATABASE_URL": "db-secret"}; !reflect.DeepEqual(web["env"], want) {
		t.Errorf("env = %v", web["env"])
	}

	// Applying again changes nothing and needs no confirmation.
	h.stdin = ""
	before := len(h.api.Writes())
	_, stderr = h.ok("config", "apply")
	if !strings.Contains(stderr, "Nothing to change") || !strings.Contains(stderr, `unchanged  database "primary"`) || len(h.api.Writes()) != before {
		t.Errorf("second apply wrote %v, said %s", writes(h)[before:], stderr)
	}
}

func TestConfigUpdatesOnlyWhatDiffers(t *testing.T) {
	h := configHarness(t)
	web := h.web(apitest.Object{
		"env":           map[string]string{"KEEP": "kept-value", "LEVEL": "old-value", "SAME": "x"},
		"public_domain": "tc-shop.tysonjenkins.dev",
		"public":        false,
	})
	h.web(apitest.Object{"name": "cache", "env": map[string]string{"A": "b"}})
	h.web(apitest.Object{"name": "old"})
	db := h.add("databases", apitest.Object{"name": "main", "engine": "postgres", "storage": 5})
	h.add("databases", apitest.Object{"name": "legacy", "engine": "postgres", "storage": 5})

	// Trailing spaces and line breaks are dropped by the API, so they aren't a change.
	writeConfig(t, `
[[services]]
name = "web"
image = "app:2"
port = 3000
env = { LEVEL = "new-value", SAME = "x  ", ADDED = "added-value" }

[[services]]
name = "cache"
image = "app:1"
port = 3000
env = { A = "b\n" }

[[databases]]
name = "main"
engine = "postgres"
storage_gb = 20
`)
	_, stderr := h.ok("config", "apply", "--yes")
	for _, want := range []string{
		`change     service "web"`, "image: app:1 -> app:2", "env added: ADDED\n", "env changed: LEVEL\n",
		"variables not in the file: KEEP", `unchanged  service "cache"`, "storage: 5 GB -> 20 GB",
		`kept       service "old"`, `kept       database "legacy"`,
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("plan lacks %q:\n%s", want, stderr)
		}
	}
	for _, secret := range []string{"kept-value", "old-value", "new-value", "added-value"} {
		if strings.Contains(stderr, secret) {
			t.Errorf("plan shows %q", secret)
		}
	}
	if got := writes(h); !reflect.DeepEqual(got, []string{"PUT databases", "PUT docker_services"}) {
		t.Errorf("writes = %v", got)
	}

	got := h.api.Get("services", web)
	wantEnv := map[string]string{"KEEP": "kept-value", "LEVEL": "new-value", "SAME": "x", "ADDED": "added-value"}
	if !reflect.DeepEqual(got["env"], wantEnv) || got["image"] != "app:2" || got["public"] != false || got["public_domain"] != "tc-shop.tysonjenkins.dev" {
		t.Errorf("web = %v", got)
	}
	if _, sent := h.lastWrite().Body["public"]; sent {
		t.Error("sent a visibility the file doesn't set")
	}
	if h.api.Get("databases", db)["storage"] != 20.0 {
		t.Errorf("database = %v", h.api.Get("databases", db))
	}
}

func TestConfigDomainAndVisibility(t *testing.T) {
	h := configHarness(t)
	id := h.web(apitest.Object{"public": false})
	const service = "[[services]]\nname = \"web\"\nimage = \"app:1\"\nport = 3000\n"

	writeConfig(t, service+"domain = \"shop\"\n")
	h.fails("add `public = true`", "config", "apply", "--yes")

	writeConfig(t, service+"domain = \"shop\"\npublic = true\n")
	_, stderr := h.ok("config", "apply", "--yes")
	if !strings.Contains(stderr, "visibility: private -> public") || !strings.Contains(stderr, "domain: (generated) -> shop") {
		t.Errorf("plan = %s", stderr)
	}
	if got := h.api.Get("services", id); got["public"] != true || got["public_domain"] != "tc-shop.tysonjenkins.dev" {
		t.Errorf("web = %v", got)
	}

	writeConfig(t, service+"public = false\n")
	h.ok("config", "apply", "--yes")
	if got := h.api.Get("services", id); got["public"] != false || got["public_domain"] != "tc-shop.tysonjenkins.dev" {
		t.Errorf("web = %v", got)
	}

	h.add("github_services", apitest.Object{"name": "site", "public_domain": "tc-blog.tysonjenkins.dev"})
	writeConfig(t, service+"public = true\ndomain = \"blog\"\n")
	h.fails(`GitHub service "site" has`, "config", "apply", "--yes")
}

func TestConfigReferences(t *testing.T) {
	h := configHarness(t)
	t.Setenv("TC_TEST_KEY", "from-shell")
	if err := os.MkdirAll("conf/secrets", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("conf/secrets/token", []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.add("databases", apitest.Object{"name": "old.db", "engine": "postgres", "port": 5432, "env": map[string]string{"password": "old-secret"}})
	h.add("github_services", apitest.Object{"name": "site", "private_domain": "site.internal"})
	// web refers to api, which is listed later and has to be created first.
	content := `
[[services]]
name = "web"
image = "a"
port = 80
[services.env]
KEY = "${TC_TEST_KEY}"
TOKEN = "${file:secrets/token}"
LITERAL = "$${TC_TEST_KEY} costs $5"
API = "http://${service.api.private_domain}:81"
SITE = "${service.site.private_domain}"
DB = "${database.old.db.password}@${database.old.db.private_domain}:${database.old.db.port}"

[[services]]
name = "api"
image = "a"
port = 81
`
	if err := os.WriteFile("conf/tc.toml", []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr := h.ok("config", "apply", "-f", "conf/tc.toml", "--yes")
	for _, secret := range []string{"from-shell", "from-file", "old-secret"} {
		if strings.Contains(stderr, secret) {
			t.Errorf("plan shows %q", secret)
		}
	}
	api := h.named("services", "api")
	web := h.named("services", "web")
	db := h.named("databases", "old.db")
	want := map[string]string{
		"KEY": "from-shell", "TOKEN": "from-file", "LITERAL": "${TC_TEST_KEY} costs $5",
		"API": "http://" + api["private_domain"].(string) + ":81", "SITE": "site.internal",
		"DB": "old-secret@" + db["internal_domain"].(string) + ":5432",
	}
	if !reflect.DeepEqual(web["env"], want) {
		t.Errorf("env = %v, want %v", web["env"], want)
	}
	before := len(h.api.Writes())
	h.ok("config", "apply", "-f", "conf/tc.toml")
	if len(h.api.Writes()) != before {
		t.Errorf("unchanged references wrote %v", writes(h)[before:])
	}
}

func TestConfigRefusesBeforeChanging(t *testing.T) {
	h := configHarness(t)
	web := h.web(nil)
	h.ok("attach", "volume", "web", "--mount-path", "/data", "--storage", "10")
	h.add("databases", apitest.Object{"name": "main", "engine": "postgres", "storage": 10, "env": map[string]string{"password": "p"}})
	h.add("databases", apitest.Object{"name": "stuck", "engine": "postgres", "storage": 10})
	timeout := credentialsTimeout
	credentialsTimeout = 20 * time.Millisecond
	t.Cleanup(func() { credentialsTimeout = timeout })
	before := len(h.api.Writes())

	const new = "[[databases]]\nname = \"new\"\nengine = \"postgres\"\n"
	const service = "[[services]]\nname = \"web\"\nimage = \"app:2\"\nport = 3000\n"
	for name, tt := range map[string]struct{ content, want string }{
		"shrink":           {"[[databases]]\nname = \"main\"\nengine = \"postgres\"\nstorage_gb = 5\n", "can't shrink"},
		"volume size":      {service + "volume = { mount_path = \"/data\", storage_gb = 20 }\n", "detaching"},
		"volume path":      {service + "volume = { mount_path = \"/srv\", storage_gb = 10 }\n", "detaching"},
		"unset variable":   {service + "env = { A = \"${TC_TEST_UNSET}\" }\n", "TC_TEST_UNSET isn't set"},
		"missing file":     {service + "env = { A = \"${file:nope}\" }\n", "nope"},
		"unknown database": {service + "env = { A = \"${database.nope.uri}\" }\n", "no database \"nope\""},
		"unknown service":  {service + "env = { A = \"${service.nope.private_domain}\" }\n", "no service \"nope\""},
		"missing field":    {service + "env = { A = \"${database.main.uri}\" }\n", "has no uri"},
		"no credentials":   {service + "env = { A = \"${database.stuck.uri}\" }\n", "still has no connection details"},
		"cycle": {"[[services]]\nname = \"a\"\nimage = \"a\"\nport = 1\nenv = { B = \"${service.b.private_domain}\" }\n" +
			"[[services]]\nname = \"b\"\nimage = \"a\"\nport = 1\nenv = { A = \"${service.a.private_domain}\" }\n", "a -> b -> a"},
	} {
		writeConfig(t, new+tt.content)
		if _, stderr, code := h.run("config", "apply", "--yes"); code == 0 || !strings.Contains(stderr, tt.want) || !strings.Contains(stderr, "nothing was changed") {
			t.Errorf("%s: code %d, %s", name, code, stderr)
		}
		if len(h.api.Writes()) != before {
			t.Fatalf("%s: wrote %v", name, writes(h)[before:])
		}
	}

	// A file without the volume leaves it alone.
	writeConfig(t, service)
	if _, stderr := h.ok("config", "apply", "--yes"); !strings.Contains(stderr, "kept: the volume at /data") {
		t.Errorf("plan = %s", stderr)
	}
	if h.api.Get("services", web)["image"] != "app:2" {
		t.Error("not updated")
	}
}

func TestConfigContinuesAfterFailure(t *testing.T) {
	h := configHarness(t)
	writeConfig(t, `
[[databases]]
name = "main"
engine = "postgres"

[[services]]
name = "one"
image = "a"
port = 1

[[services]]
name = "two"
image = "a"
port = 2
volume = { mount_path = "/data", storage_gb = 1 }
`)
	h.api.Fail = func(r apitest.Request) string {
		if r.Body["name"] == "two" {
			return "No room."
		}
		return ""
	}
	_, stderr, code := h.run("config", "apply", "--yes")
	want := `Applied:
  create database "main"
  create service "one"
Failed, and possibly partly applied:
  create service "two"
Not applied:
  attach a volume to service "two"
Run ` + "`tysoncloud config apply`" + ` again to continue.
Error: create service "two": No room.`
	if code == 0 || !strings.Contains(stderr, want) {
		t.Errorf("code %d, said %s", code, stderr)
	}

	h.api.Fail = nil
	before := len(h.api.Writes())
	h.ok("config", "apply", "--yes")
	if got := writes(h)[before:]; !reflect.DeepEqual(got, []string{"POST docker_services", "POST volumes"}) {
		t.Errorf("writes = %v", got)
	}
}

// A service whose first deploy failed may have no deployment to attach to.
func TestConfigRedeploysFailedServiceBeforeAttaching(t *testing.T) {
	h := configHarness(t)
	h.web(apitest.Object{"status": "failed"})
	writeConfig(t, "[[services]]\nname = \"web\"\nimage = \"app:1\"\nport = 3000\n")
	if _, stderr := h.ok("config", "apply"); !strings.Contains(stderr, "its last deploy failed") || len(h.api.Writes()) != 0 {
		t.Errorf("writes %v, said %s", writes(h), stderr)
	}
	writeConfig(t, "[[services]]\nname = \"web\"\nimage = \"app:1\"\nport = 3000\nvolume = { mount_path = \"/d\", storage_gb = 1 }\n")
	h.ok("config", "apply", "--yes")
	if got := writes(h); !reflect.DeepEqual(got, []string{"PUT docker_services", "POST volumes"}) {
		t.Errorf("writes = %v", got)
	}
}

func TestConfigValidateJSON(t *testing.T) {
	h := configHarness(t)
	writeConfig(t, config.Example)
	out, _ := h.ok("config", "validate", "--json")
	if want := "{\n  \"file\": \"tysoncloud.toml\",\n  \"valid\": true,\n  \"issues\": []\n}\n"; out != want {
		t.Errorf("out = %q", out)
	}
	writeConfig(t, "[[services]]\nname = \"a\"\nport = 1\n")
	out, stderr, code := h.run("config", "validate", "--json")
	var got struct {
		Valid  bool
		Issues []config.Issue
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code == 0 || got.Valid || len(got.Issues) != 1 || got.Issues[0].Line != 1 {
		t.Errorf("code %d, out %s, stderr %s, %v", code, out, stderr, err)
	}
}
