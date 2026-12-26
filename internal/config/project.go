package config

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Project is a config file. The dashboard sends the same format to
// POST /projects/{id}/config, so the backend's structs must match.
type Project struct {
	Services  []Service  `toml:"services"`
	Databases []Database `toml:"databases"`
}

// Service leaves out what it doesn't set: applying keeps the current value.
type Service struct {
	Name   string            `toml:"name"`
	Image  string            `toml:"image"`
	Port   int               `toml:"port"`
	Public *bool             `toml:"public"` // nil means public for a new service
	Domain *string           `toml:"domain"`
	Env    map[string]string `toml:"env"` // values may hold references, see Expand
	Volume *Volume           `toml:"volume"`
}

type Volume struct {
	MountPath string `toml:"mount_path"`
	StorageGB int    `toml:"storage_gb"`
}

type Database struct {
	Name      string `toml:"name"`
	Engine    string `toml:"engine"`
	StorageGB int    `toml:"storage_gb"`
}

const DefaultFile = "tysoncloud.toml"

const Example = `[[services]]
name = "web"
image = "myorg/web:latest"
port = 3000
# public = false     # no public domain, only reachable inside the project
# domain = "shop"    # tc-shop.tysonjenkins.dev

  # Keep secrets out of this file with references. Write $${ for a literal ${.
  [services.env]
  LOG_LEVEL = "info"
  DATABASE_URL = "${database.primary.uri}"
  # API_KEY = "${API_KEY}"                 # a variable from your shell
  # TOKEN = "${file:secrets/token}"        # a file, relative to this one
  # CACHE_HOST = "${service.cache.private_domain}"

  [services.volume]
  mount_path = "/data"
  storage_gb = 10

[[databases]]
name = "primary"
engine = "postgres"
storage_gb = 20
`

// Issue is one problem in a config file. Line is 0 when unknown.
type Issue struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// ParseProject decodes and validates a config. The issues are everything that
// can be found wrong without asking the API.
func ParseProject(content string) (Project, []Issue) {
	var p Project
	meta, err := toml.Decode(content, &p)
	if err != nil {
		return p, []Issue{decodeIssue(err)}
	}

	var issues []Issue
	for _, key := range meta.Undecoded() {
		issues = append(issues, Issue{Message: fmt.Sprintf("Unknown key %q.", key.String())})
	}
	return p, append(issues, p.validate(content)...)
}

// typeError matches decode errors that aren't a toml.ParseError, such as a
// string where a number belongs.
var typeError = regexp.MustCompile(`(?s)^(?:toml: )?line (\d+) (.*)$`)

func decodeIssue(err error) Issue {
	var parseErr toml.ParseError
	if errors.As(err, &parseErr) && parseErr.Message != "" {
		return Issue{Line: parseErr.Position.Line, Message: parseErr.Message}
	}
	if m := typeError.FindStringSubmatch(err.Error()); m != nil {
		line, _ := strconv.Atoi(m[1])
		return Issue{Line: line, Message: m[2]}
	}
	return Issue{Message: strings.TrimPrefix(err.Error(), "toml: ")}
}

func (p Project) validate(content string) []Issue {
	var issues []Issue
	if len(p.Services) == 0 && len(p.Databases) == 0 {
		issues = append(issues, Issue{Message: "The config has no [[services]] or [[databases]]."})
	}

	serviceLines := tableLines(content, "services")
	seen := map[string]bool{}
	domains := map[string]bool{}
	for i, s := range p.Services {
		add := func(format string, args ...any) {
			issues = append(issues, Issue{Line: lineAt(serviceLines, i), Message: fmt.Sprintf(format, args...)})
		}
		label := fmt.Sprintf("Service %q", s.Name)
		if s.Name == "" {
			label = fmt.Sprintf("Service #%d", i+1)
			add("%s is missing a name.", label)
		} else if seen[s.Name] {
			add("%s is defined more than once.", label)
		}
		seen[s.Name] = true

		if s.Image == "" {
			add("%s is missing a Docker image.", label)
		}
		if s.Port < 1 || s.Port > 65535 {
			add("%s has an invalid port (must be 1 to 65535).", label)
		}
		if s.Domain != nil {
			domain, ok := ParseDomain(*s.Domain)
			switch {
			case !ok:
				add("%s has an invalid domain: use 1-63 lowercase letters, numbers and hyphens, or leave it out.", label)
			case s.Public != nil && !*s.Public:
				add("%s is private, so it can't have a domain.", label)
			case domains[domain]:
				add("%s uses domain %q, which another service in the file has.", label, domain)
			}
			domains[domain] = true
		}
		for _, key := range slices.Sorted(maps.Keys(s.Env)) {
			if !EnvKey.MatchString(key) {
				add("%s has a variable named %q; use letters, digits and underscores.", label, key)
			}
			if _, err := Refs(s.Env[key]); err != nil {
				add("%s: %s %s.", label, key, err)
			}
			if strings.Contains(strings.Trim(s.Env[key], "\r\n"), "\n") {
				add("%s: %s has a line break in it, which the API can't store.", label, key)
			}
		}
		if s.Volume != nil {
			if !strings.HasPrefix(s.Volume.MountPath, "/") {
				add("%s has a volume whose mount_path isn't an absolute path.", label)
			}
			if s.Volume.StorageGB < 1 {
				add("%s has a volume with an invalid storage_gb (must be 1 or greater).", label)
			}
		}
	}

	databaseLines := tableLines(content, "databases")
	seen = map[string]bool{}
	for i, d := range p.Databases {
		add := func(format string, args ...any) {
			issues = append(issues, Issue{Line: lineAt(databaseLines, i), Message: fmt.Sprintf(format, args...)})
		}
		label := fmt.Sprintf("Database %q", d.Name)
		if d.Name == "" {
			label = fmt.Sprintf("Database #%d", i+1)
			add("%s is missing a name.", label)
		} else if seen[d.Name] {
			add("%s is defined more than once.", label)
		}
		seen[d.Name] = true

		if d.Engine == "" {
			add("%s is missing an engine.", label)
		} else if d.Engine != "postgres" {
			add("%s uses unsupported engine %q (supported: postgres).", label, d.Engine)
		}
		if d.StorageGB < 0 {
			add("%s has an invalid storage_gb (must be 0 or greater).", label)
		}
	}
	return issues
}

var domainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// ParseDomain reads a custom domain, which may be a label or a whole
// hostname, the way the API does.
func ParseDomain(raw string) (label string, ok bool) {
	label = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "tc-")
	label, _, _ = strings.Cut(label, ".")
	return label, domainLabel.MatchString(label)
}

var tableHeader = regexp.MustCompile(`^\s*\[\[\s*(\w+)\s*\]\]`)

// tableLines finds the line of each [[name]] header. The decoder doesn't expose
// positions, and inline arrays simply get no line number.
func tableLines(content, name string) []int {
	var lines []int
	for i, line := range strings.Split(content, "\n") {
		if m := tableHeader.FindStringSubmatch(line); m != nil && strings.EqualFold(m[1], name) {
			lines = append(lines, i+1)
		}
	}
	return lines
}

func lineAt(lines []int, i int) int {
	if i < len(lines) {
		return lines[i]
	}
	return 0
}
