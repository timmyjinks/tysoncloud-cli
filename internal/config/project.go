package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Project mirrors the config the API accepts at POST /projects/{id}/config.
type Project struct {
	Services  []Service  `toml:"services"`
	Databases []Database `toml:"databases"`
}

type Service struct {
	Name   string  `toml:"name"`
	Image  string  `toml:"image"`
	Port   int     `toml:"port"`
	Public *bool   `toml:"public"` // nil means public
	Volume *Volume `toml:"volume"`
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
# public = false   # no public domain, only reachable inside the project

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
	Line    int
	Message string
}

// ParseProject decodes and validates a config. The issues are everything the
// API rejects, plus mistakes it would silently accept.
func ParseProject(content string) (Project, []Issue) {
	var p Project
	meta, err := toml.Decode(content, &p)
	if err != nil {
		return p, []Issue{decodeIssue(err)}
	}

	var issues []Issue
	for _, key := range meta.Undecoded() {
		msg := fmt.Sprintf("Unknown key %q; the API would ignore it.", key.String())
		if key[len(key)-1] == "env" {
			msg += " Set variables with `tysoncloud services edit --env` after applying."
		}
		issues = append(issues, Issue{Message: msg})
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
