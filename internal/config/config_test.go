package config

import (
	"strings"
	"testing"
)

func TestExampleIsValid(t *testing.T) {
	p, issues := ParseProject(Example)
	if len(issues) > 0 || len(p.Services) != 1 || p.Services[0].Volume == nil || len(p.Databases) != 1 {
		t.Fatalf("%+v, %v", p, issues)
	}
}

func TestParseProjectIssues(t *testing.T) {
	const service = "[[services]]\nname = \"web\"\nimage = \"a\"\nport = 80\n"
	tests := map[string]struct {
		content string
		line    int
		want    string
	}{
		"syntax":            {"[[services]]\nname = \n", 2, ""},
		"wrong type":        {"[[services]]\nname = \"web\"\nimage = \"a\"\nport = \"80\"\n", 4, ""},
		"empty":             {"", 0, "no [[services]]"},
		"unknown env":       {service + "[services.env]\nA = \"b\"\n", 0, "services.env"},
		"unknown table":     {service + "[[workers]]\nname = \"x\"\n", 0, "workers"},
		"no name":           {"[[services]]\nimage = \"a\"\nport = 80\n", 1, "missing a name"},
		"no image":          {"\n[[services]]\nname = \"web\"\nport = 80\n", 2, "missing a Docker image"},
		"port zero":         {"[[services]]\nname = \"web\"\nimage = \"a\"\n", 1, "invalid port"},
		"port high":         {"[[services]]\nname = \"web\"\nimage = \"a\"\nport = 70000\n", 1, "invalid port"},
		"duplicate":         {service + service, 5, "more than once"},
		"volume path":       {service + "[services.volume]\nstorage_gb = 1\n", 1, "mount_path"},
		"volume size":       {service + "[services.volume]\nmount_path = \"/d\"\n", 1, "storage_gb"},
		"no engine":         {"[[databases]]\nname = \"db\"\n", 1, "missing an engine"},
		"bad engine":        {"[[databases]]\nname = \"db\"\nengine = \"mysql\"\n", 1, "mysql"},
		"public not a bool": {service + "public = \"no\"\n", 5, "public"},
		"negative storage":  {"[[databases]]\nname = \"db\"\nengine = \"postgres\"\nstorage_gb = -1\n", 1, "storage_gb"},
		"duplicate db name": {"[[databases]]\nname = \"d\"\nengine = \"postgres\"\n[[databases]]\nname = \"d\"\nengine = \"postgres\"\n", 4, "more than once"},
	}
	for name, tt := range tests {
		_, issues := ParseProject(tt.content)
		found := false
		for _, i := range issues {
			found = found || i.Line == tt.line && strings.Contains(i.Message, tt.want)
		}
		if !found {
			t.Errorf("%s: issues = %+v, want line %d with %q", name, issues, tt.line, tt.want)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://api.example.com/": true, "http://127.0.0.1:80": true, "http://localhost:1": true, "http://[::1]:1": true,
		"http://api.example.com": false, "http://localhost.evil.com": false, "ftp://x": false, "api.example.com": false, "": false,
	} {
		got, err := CheckURL(raw)
		if (err == nil) != ok || strings.HasSuffix(got, "/") {
			t.Errorf("CheckURL(%q) = %q, %v", raw, got, err)
		}
	}
}

func TestClerkMissing(t *testing.T) {
	t.Setenv(EnvClerkClientID, "")
	t.Setenv(EnvClerkURL, "")
	defaultID := DefaultClerkClientID
	DefaultClerkClientID = ""
	t.Cleanup(func() { DefaultClerkClientID = defaultID })
	_, _, err := Clerk()
	if err == nil || !strings.Contains(err.Error(), "login isn't available in this build") {
		t.Errorf("err = %v", err)
	}
}
