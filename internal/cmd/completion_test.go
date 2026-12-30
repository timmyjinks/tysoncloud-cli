package cmd

import (
	"strings"
	"testing"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

const (
	files   = ":0"
	noFiles = ":4"
)

// completes checks the suggested values, without descriptions, and the directive.
func (h *harness) completes(directive string, want []string, args ...string) {
	h.t.Helper()
	stdout, _ := h.ok(append([]string{"__complete"}, args...)...)
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	var got []string
	for _, line := range lines[:len(lines)-1] {
		value, _, _ := strings.Cut(line, "\t")
		got = append(got, value)
	}
	if strings.Join(got, "|") != strings.Join(want, "|") || lines[len(lines)-1] != directive {
		h.t.Errorf("%q completes to %q %s, want %q %s", args, got, lines[len(lines)-1], want, directive)
	}
}

func TestCompleteProjects(t *testing.T) {
	h := newHarness(t)
	h.api.Add("projects", apitest.Object{"name": "shop"})
	for _, sub := range []string{"use", "get", "delete"} {
		h.completes(noFiles, []string{"demo", "shop"}, sub, "project", "")
		h.completes(noFiles, []string{"shop"}, sub, "project", "s")
	}
	// cobra offers required flags too.
	h.completes(noFiles, []string{"--name", "--previews-from", "demo", "shop"}, "edit", "project", "")
	h.completes(noFiles, nil, "use", "project", "demo", "")
	h.completes(noFiles, nil, "get", "projects", "demo", "")
	h.completes(noFiles, []string{"shop"}, "get", "services", "--project", "s")
	h.completes(noFiles, []string{"shop"}, "get", "service", "web", "-p", "s")
}

func TestCompleteDuplicateNamesAsIDs(t *testing.T) {
	h := newHarness(t)
	a := h.api.Add("projects", apitest.Object{"name": "twin"})
	b := h.api.Add("projects", apitest.Object{"name": "twin"})
	h.completes(noFiles, []string{"demo", a, b}, "use", "project", "")
}

func TestCompleteInProject(t *testing.T) {
	h := newHarness(t)
	h.web(nil)
	h.add("github_services", apitest.Object{"name": "site"})
	h.add("databases", apitest.Object{"name": "primary"})
	other := h.api.Add("projects", apitest.Object{"name": "other"})
	h.api.Add("services", apitest.Object{"name": "api", "project_id": other})

	for group, c := range map[string]struct{ name, subs string }{
		"service":        {"web", "get edit delete logs"},
		"volume":         {"web", "get detach"},
		"github service": {"site", "get edit redeploy delete logs"},
		"database":       {"primary", "get edit delete"},
	} {
		for _, sub := range strings.Fields(c.subs) {
			command := append([]string{sub}, strings.Fields(group)...)
			h.completes(noFiles, []string{c.name}, append(command, "")...)
			h.completes(noFiles, nil, append(command, c.name, "")...)
		}
	}
	h.completes(noFiles, []string{"api"}, "get", "service", "-p", "other", "")
}

func TestCompleteFiles(t *testing.T) {
	h := newHarness(t)
	h.completes(files, nil, "config", "apply", "--file", "")
	h.completes(files, nil, "create", "service", "web", "--env-file", "")
	h.completes(files, nil, "create", "github", "service", "web", "--root-dir", "")
}

func TestCompleteIsQuietOnErrors(t *testing.T) {
	h := newHarness(t)
	t.Setenv(config.EnvToken, "") // logged out
	h.completes(noFiles, nil, "use", "project", "")
	t.Setenv(config.EnvToken, "bad")
	h.completes(noFiles, nil, "use", "project", "")
}
