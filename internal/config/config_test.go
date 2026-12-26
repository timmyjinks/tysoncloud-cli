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
		"unknown key":       {service + "replicas = 2\n", 0, "replicas"},
		"env not a string":  {service + "[services.env]\nA = 1\n", 6, ""},
		"env name":          {service + "[services.env]\n\"A-B\" = \"c\"\n", 1, "A-B"},
		"env line break":    {service + "env = { A = \"b\\nc\" }\n", 1, "line break"},
		"open reference":    {service + "env = { A = \"${B\" }\n", 1, "isn't a reference"},
		"shell default":     {service + "env = { A = \"${B:-c}\" }\n", 1, "isn't a reference"},
		"database field":    {service + "env = { A = \"${database.db.pass}\" }\n", 1, "a database has"},
		"service field":     {service + "env = { A = \"${service.web.port}\" }\n", 1, "only has private_domain"},
		"bad domain":        {service + "domain = \"-x\"\n", 1, "invalid domain"},
		"empty domain":      {service + "domain = \"\"\n", 1, "invalid domain"},
		"private domain":    {service + "public = false\ndomain = \"x\"\n", 1, "private"},
		"shared domain":     {service + "domain = \"x\"\n[[services]]\nname = \"b\"\nimage = \"a\"\nport = 80\ndomain = \"tc-x.tysonjenkins.dev\"\n", 6, "another service"},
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

func TestExpand(t *testing.T) {
	lookup := func(r Ref) (string, error) { return "<" + r.String() + ">", nil }
	for value, want := range map[string]string{
		"plain $HOME $$ $} a$":            "plain $HOME $$ $} a$",
		"${A}":                            "<${A}>",
		"x${A}y${B_2}":                    "x<${A}>y<${B_2}>",
		"$${A}":                           "${A}",
		"$${${A}}":                        "${<${A}>}",
		"$$${A}":                          "$${A}",
		"${file:dir/a.txt}":               "<${file:dir/a.txt}>",
		"${database.my.db.uri}":           "<${database.my.db.uri}>",
		"${service.api.private_domain}:1": "<${service.api.private_domain}>:1",
	} {
		if got, err := Expand(value, lookup); err != nil || got != want {
			t.Errorf("Expand(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
	for _, value := range []string{"${", "${}", "${a b}", "${file:}", "${database.uri}", "${secret-value}"} {
		if _, err := Expand(value, lookup); err == nil || strings.Contains(err.Error(), "secret-value") {
			t.Errorf("Expand(%q) = %v; want an error that doesn't repeat the value", value, err)
		}
	}
}
