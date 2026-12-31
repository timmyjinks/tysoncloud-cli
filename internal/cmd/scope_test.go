package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

// scopeHarness has three projects: demo with staging and the preview pr-12,
// shop with staging, and bare with only production.
func scopeHarness(t *testing.T) (h *harness, shop string) {
	h = newHarness(t)
	staging, preview := h.environments()
	h.web(nil)
	h.add("github_services", apitest.Object{"name": "site", "status": "running"})
	h.add("databases", apitest.Object{"name": "main", "engine": "postgres"})
	h.web(apitest.Object{"name": "web-staging", "environment_id": staging})
	h.web(apitest.Object{"name": "web-pr", "environment_id": preview})

	shop = h.api.Add("projects", apitest.Object{"name": "shop"})
	shopStaging := h.api.Add("environments", apitest.Object{"name": "staging", "project_id": shop})
	h.api.Add("services", apitest.Object{"name": "api", "project_id": shop})
	h.api.Add("services", apitest.Object{"name": "api-staging", "project_id": shop, "environment_id": shopStaging})
	h.api.Add("databases", apitest.Object{"name": "orders", "project_id": shop})

	bare := h.api.Add("projects", apitest.Object{"name": "bare"})
	h.api.Add("services", apitest.Object{"name": "lone", "project_id": bare})
	return h, shop
}

// lists checks the first columns of a table, including its header.
func (h *harness) lists(want []string, args ...string) {
	h.t.Helper()
	out, _ := h.ok(args...)
	var got []string
	columns := len(strings.Fields(want[0]))
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		got = append(got, strings.Join(fields[:min(columns, len(fields))], " "))
	}
	if !reflect.DeepEqual(got, want) {
		h.t.Errorf("%v listed %q, want %q\n%s", args, got, want, out)
	}
}

func TestScope(t *testing.T) {
	h, _ := scopeHarness(t)

	h.lists([]string{"NAME", "web"}, "get", "services")
	h.lists([]string{"NAME", "web-staging"}, "get", "services", "--environment", "staging")
	h.lists([]string{"PROJECT NAME", "demo web", "shop api", "bare lone"}, "get", "services", "-A")
	h.lists([]string{"ENVIRONMENT NAME", "production web", "staging web-staging", "pr-12 web-pr"}, "get", "services", "-E")
	everything := []string{"PROJECT ENVIRONMENT NAME", "demo production web", "demo staging web-staging", "demo pr-12 web-pr",
		"shop production api", "shop staging api-staging", "bare production lone"}
	h.lists(everything, "get", "services", "-A", "-E")
	h.lists(everything, "get", "service", "--all-projects", "--all-environments")

	h.lists([]string{"PROJECT NAME", "demo site"}, "get", "github", "services", "-A")
	h.lists([]string{"PROJECT ENVIRONMENT NAME", "demo production main", "shop production orders"}, "get", "db", "-A", "-E")

	h.lists([]string{"NAME TYPE", "web service", "site GitHub", "main database"}, "get", "all")
	h.lists([]string{"PROJECT NAME TYPE", "demo web service", "demo site GitHub", "demo main database",
		"shop api service", "shop orders database", "bare lone service"}, "get", "all", "-A")
	h.lists([]string{"ENVIRONMENT NAME", "production web", "production site", "production main",
		"staging web-staging", "pr-12 web-pr"}, "get", "all", "-E")
	h.lists([]string{"PROJECT ENVIRONMENT NAME", "demo production web", "demo production site", "demo production main",
		"demo staging web-staging", "demo pr-12 web-pr", "shop production api", "shop production orders",
		"shop staging api-staging", "bare production lone"}, "get", "all", "-A", "-E")

	h.lists([]string{"PROJECT NAME KIND", "demo production production", "demo staging custom", "demo pr-12 preview",
		"shop production production", "shop staging custom", "bare production production"}, "get", "environments", "-A")
}

func TestScopeEnvironment(t *testing.T) {
	h, _ := scopeHarness(t)
	staging := []string{"PROJECT NAME", "demo web-staging", "shop api-staging"} // bare has none
	h.lists(staging, "get", "services", "-A", "--environment", "staging")

	t.Setenv(config.EnvEnvironment, "staging")
	h.lists(staging, "get", "services", "-A")
	h.lists([]string{"ENVIRONMENT NAME", "production web", "staging web-staging", "pr-12 web-pr"}, "get", "services", "-E")

	t.Setenv(config.EnvEnvironment, "nope")
	h.fails(`no environment named "nope" in any project`, "get", "services", "-A")
	h.fails(`no environment named "nope" in any project`, "get", "all", "-A")
}

func TestScopeIgnoresSelectedProject(t *testing.T) {
	h, _ := scopeHarness(t)
	want := []string{"PROJECT NAME", "demo web", "shop api", "bare lone"}
	t.Setenv(config.EnvProject, "shop")
	h.lists(want, "get", "services", "-A")

	t.Setenv(config.EnvProject, "")
	h.lists(want, "get", "services", "-A") // none selected at all
	h.ok("use", "project", "shop")
	h.lists(want, "get", "services", "-A")
}

// items decodes a JSON array and takes out where each item is.
func items(t *testing.T, data []byte) (all []map[string]any, places []string) {
	t.Helper()
	if err := json.Unmarshal(data, &all); err != nil || all == nil {
		t.Fatalf("not an array: %v: %s", err, data)
	}
	for _, item := range all {
		places = append(places, fmt.Sprint(item["project"], "/", item["environment"], "/", item["name"]))
		delete(item, "project")
		delete(item, "environment")
	}
	return all, places
}

func TestScopeJSON(t *testing.T) {
	h, _ := scopeHarness(t)
	out, _ := h.ok("get", "services", "--json")
	if strings.Contains(out, `"project"`) || strings.Contains(out, `"environment"`) {
		t.Errorf("unscoped output changed: %s", out)
	}
	plain, _ := items(t, []byte(out))

	out, _ = h.ok("get", "services", "--json", "-A")
	wide, places := items(t, []byte(out))
	if want := []string{"demo/production/web", "shop/production/api", "bare/production/lone"}; !reflect.DeepEqual(places, want) {
		t.Errorf("-A: %v, want %v", places, want)
	}
	if !reflect.DeepEqual(wide[0], plain[0]) {
		t.Errorf("-A changed the item: %v, want %v", wide[0], plain[0])
	}

	out, _ = h.ok("get", "services", "--json", "-E")
	_, places = items(t, []byte(out))
	if want := []string{"demo/production/web", "demo/staging/web-staging", "demo/pr-12/web-pr"}; !reflect.DeepEqual(places, want) {
		t.Errorf("-E: %v, want %v", places, want)
	}

	out, _ = h.ok("get", "environments", "--json", "-A")
	var environments []struct{ Project, Name string }
	if err := json.Unmarshal([]byte(out), &environments); err != nil || len(environments) != 6 || environments[0].Project != "demo" || strings.Contains(out, `"environment":`) {
		t.Errorf("environments -A: %v: %s", err, out)
	}

	for _, args := range [][]string{{"get", "all", "--json"}, {"get", "all", "--json", "-A"}} {
		out, _ := h.ok(args...)
		var all map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &all); err != nil || len(all) != 3 {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		for _, kind := range []string{"services", "github_services", "databases"} {
			_, places := items(t, all[kind])
			if scoped := len(args) > 3; strings.HasPrefix(places[0], "demo/production/") != scoped {
				t.Errorf("%v %s: %v", args, kind, places)
			}
		}
	}
}

func TestScopeEmpty(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{{"get", "services"}, {"get", "services", "-A"}, {"get", "databases", "-E"}, {"get", "github", "services", "-A", "-E"}} {
		if out, _ := h.ok(append(args, "--json")...); strings.TrimSpace(out) != "[]" {
			t.Errorf("%v = %q", args, out)
		}
	}
	for _, args := range [][]string{{"get", "all"}, {"get", "all", "-A"}} {
		out, _ := h.ok(append(args, "--json")...)
		if strings.Count(out, "[]") != 3 {
			t.Errorf("%v = %s", args, out)
		}
	}
}

func TestScopeFlagErrors(t *testing.T) {
	h, _ := scopeHarness(t)
	before := len(h.api.Requests())
	for _, object := range [][]string{{"services"}, {"github", "services"}, {"databases"}} {
		get := append([]string{"get"}, object...)
		with := func(args ...string) []string { return append(append([]string{}, get...), args...) }
		h.fails("a name can't be used with -A or -E", with("web", "-A")...)
		h.fails("a name can't be used with -A or -E", with("web", "-E")...)
		h.fails("-A and --project", with("-A", "--project", "demo")...)
		h.fails("-A and --project", with("-A", "-p", "demo")...)
		h.fails("-E and --environment", with("-E", "--environment", "staging")...)
		h.fails("--show-secrets needs a name", with("--show-secrets")...)
		h.fails("--show-secrets needs a name", with("--show-secrets", "-A")...)
	}
	h.fails("-A and --project", "get", "all", "-A", "-p", "demo")
	h.fails("-E and --environment", "get", "all", "-E", "--environment", "staging")
	h.fails("unknown command", "get", "all", "web")
	h.fails("a name can't be used", "get", "environment", "staging", "-A")
	h.fails("-A and --project", "get", "environments", "-A", "-p", "demo")
	h.fails("unknown shorthand flag", "get", "environments", "-E")
	h.fails("unknown shorthand flag", "get", "projects", "-A")
	if sent := h.api.Requests()[before:]; len(sent) != 0 {
		t.Errorf("sent %v", sent)
	}
}

func TestScopeWithoutLists(t *testing.T) {
	h, _ := scopeHarness(t)
	h.api.NoLists = true
	for _, args := range [][]string{{"get", "services"}, {"get", "github", "services"}, {"get", "databases"}, {"get", "environments"}, {"get", "services", "--environment", "staging"}} {
		h.ok(args...)
	}
	for _, args := range [][]string{{"get", "all"}, {"get", "services", "-A"}, {"get", "services", "-E"}, {"get", "environments", "-A"}} {
		h.fails("This TYSONCLOUD API doesn't support `get all`, -A or -E yet.", args...)
	}
}

func TestScopeFails(t *testing.T) {
	h, _ := scopeHarness(t)
	h.api.OnRead = func(string) string { return "Something broke." }
	for _, args := range [][]string{{"get", "services", "-A"}, {"get", "all"}, {"get", "environments", "-A"}} {
		stdout, stderr, code := h.run(args...)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "Something broke.") {
			t.Errorf("%v: code %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}

func TestScopeSelectedProject(t *testing.T) {
	h, shop := scopeHarness(t)
	want := []string{"NAME TYPE", "api service", "orders database"}
	h.lists(want, "get", "all", "-p", "shop")
	h.lists(want, "get", "all", "-p", shop)
	h.lists([]string{"NAME TYPE", "api-staging service"}, "get", "all", "-p", "shop", "--environment", "staging")
	h.fails(`no project named "nope"`, "get", "all", "-p", "nope")
	h.fails(`no environment named "nope"`, "get", "all", "-p", "shop", "--environment", "nope")
	h.fails(`no environment named "staging"`, "get", "all", "-p", "bare", "--environment", "staging")

	t.Setenv(config.EnvProject, "")
	h.fails("no project selected", "get", "all")
	h.ok("use", "project", "shop")
	h.lists(want, "get", "all")
	req, _ := http.NewRequest("DELETE", h.api.URL+"/projects/"+shop, nil) // somewhere else
	req.Header.Set("Authorization", "Bearer good")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	h.fails("your default project (shop) may be gone", "get", "all")
}

func TestScopeInterrupted(t *testing.T) {
	h, _ := scopeHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	h.api.OnRead = func(path string) string {
		if path == "/services" {
			cancel()
			<-release
		}
		return ""
	}
	var out, errOut bytes.Buffer
	a := &app{in: strings.NewReader(""), out: &out, err: &errOut}
	if code := a.run(ctx, []string{"get", "services", "-A"}); code != 130 || errOut.String() != "Interrupted.\n" {
		t.Errorf("code %d, stderr %q", code, errOut.String())
	}
}

// The API limits how fast it can be asked, so the number of requests must not
// depend on how much there is.
func TestScopeRequests(t *testing.T) {
	h, shop := scopeHarness(t)
	want := []string{"PROJECT NAME", "demo web", "shop api", "bare lone"}
	for i := range 200 {
		name := fmt.Sprintf("p%d", i)
		project := h.api.Add("projects", apitest.Object{"name": name})
		h.api.Add("services", apitest.Object{"name": fmt.Sprintf("s%d", i), "project_id": project})
		want = append(want, fmt.Sprintf("%s s%d", name, i))
	}
	h.lists(want, "get", "services", "-A")

	t.Setenv(config.EnvProject, "")
	h.ok("use", "project", "demo") // which stores its ID
	demo := "/projects/" + h.project
	for command, requests := range map[string][]string{
		"get all":                                    {demo + "?environment=production&include=services"},
		"get all --environment staging":              {demo + "?environment=staging&include=services"},
		"get all -E":                                 {demo + "?include=environments,services"},
		"get databases -E":                           {demo + "?include=environments,services"},
		"get all -p " + shop:                         {"/projects/" + shop + "?environment=production&include=services"},
		"get all -p shop":                            {"/projects?", "/projects/" + shop + "?environment=production&include=services"},
		"get all -A":                                 {"/services?environment=production"},
		"get all -A -E":                              {"/services?"},
		"get services -A":                            {"/services?environment=production&kind=docker"},
		"get services -A --environment staging":      {"/services?environment=staging&kind=docker"},
		"get github services -A -E":                  {"/services?kind=github"},
		"get databases -A -E":                        {"/services?kind=database"},
		"get github services -A --environment pr-12": {"/services?environment=pr-12&kind=github", "/environments?"},
		"get environments -A":                        {"/environments?"},
		"get services":                               {"/projects?", demo + "/docker_services?"},
	} {
		before := len(h.api.Requests())
		h.ok(strings.Fields(command)...)
		var sent []string
		for _, r := range h.api.Requests()[before:] {
			sent = append(sent, r.Path+"?"+r.Query)
		}
		if !reflect.DeepEqual(sent, requests) {
			t.Errorf("%s sent %q, want %q", command, sent, requests)
		}
	}
}

func TestScopeProjectNamedLikeAnID(t *testing.T) {
	h, _ := scopeHarness(t)
	const name = "11111111-2222-3333-4444-555555555555"
	project := h.api.Add("projects", apitest.Object{"name": name})
	h.api.Add("services", apitest.Object{"name": "odd", "project_id": project})
	h.lists([]string{"NAME TYPE", "odd service"}, "get", "all", "-p", name)
	h.fails(`no environment named "nope"`, "get", "all", "-p", name, "--environment", "nope")
	h.fails(`no project named "99999999-2222-3333-4444-555555555555"`, "get", "all", "-p", "99999999-2222-3333-4444-555555555555")
}

func TestScopeCompletion(t *testing.T) {
	h, _ := scopeHarness(t)
	h.completes(noFiles, []string{"web"}, "get", "services", "")
	for _, object := range [][]string{{"services"}, {"github", "services"}, {"databases"}} {
		for _, flag := range []string{"-A", "-E"} {
			h.completes(noFiles, nil, append(append([]string{"get"}, object...), flag, "")...)
		}
	}
	h.completes(noFiles, nil, "get", "environments", "-A", "")
}

func TestOtherSpellings(t *testing.T) {
	h := newHarness(t)
	h.web(nil)
	h.add("databases", apitest.Object{"name": "main"})
	for _, args := range [][]string{
		{"get", "service"}, {"get", "services", "web"}, {"get", "db", "main"}, {"get", "database"}, {"get", "project"},
		{"get", "environment"}, {"edit", "services", "web", "--port", "81"}, {"logs", "db", "main"},
		{"attach", "volumes", "web", "--mount-path", "/data", "--storage", "1"}, {"get", "volumes", "web"},
		{"delete", "databases", "main", "--yes"},
	} {
		h.ok(args...)
	}
}

func TestOldWording(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"login"}, {"logout"}, {"whoami"}, {"projects", "list"}, {"projects", "use", "demo"}, {"services", "list"},
		{"service", "get", "web"}, {"github", "services", "list"}, {"databases", "proxy", "main"}, {"db", "list"},
		{"volumes", "get", "web"}, {"environments", "promote", "staging"},
	} {
		h.fails("unknown command", args...)
	}
	if sent := h.api.Requests(); len(sent) != 0 {
		t.Errorf("sent %v", sent)
	}
}

func TestCompleteCommands(t *testing.T) {
	h := newHarness(t)
	offered := func(args ...string) string {
		out, _ := h.ok(append([]string{"__complete"}, args...)...)
		var names []string
		for _, line := range strings.Split(out, "\n") {
			if name, _, described := strings.Cut(line, "\t"); described {
				names = append(names, name)
			}
		}
		return " " + strings.Join(names, " ") + " "
	}
	root := offered("")
	for _, action := range []string{"get", "create", "edit", "delete", "logs", "proxy", "ssh", "redeploy", "promote", "attach", "detach", "use", "auth", "config", "update"} {
		if !strings.Contains(root, " "+action+" ") {
			t.Errorf("%s isn't offered: %s", action, root)
		}
	}
	for _, old := range []string{"services", "projects", "databases", "login", "whoami"} {
		if strings.Contains(root, " "+old+" ") {
			t.Errorf("%s is still offered: %s", old, root)
		}
	}
	if got := offered("get", ""); got != " all databases environments github projects services volume " {
		t.Errorf("get offers%s", got)
	}
}
