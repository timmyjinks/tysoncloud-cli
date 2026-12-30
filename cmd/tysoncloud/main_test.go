package main

import (
	"bufio"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
	"github.com/timmyjinks/tysoncloud-cli/internal/clerktest"
)

const configPackage = "github.com/timmyjinks/tysoncloud-cli/internal/config"

type binary struct {
	t    *testing.T
	path string
	dir  string
	env  []string
}

// build compiles the CLI, with ldflags like a release, into a private home.
func build(t *testing.T, apiURL, ldflags string) *binary {
	dir := t.TempDir()
	b := &binary{t: t, path: filepath.Join(dir, "tysoncloud"), dir: dir}
	if out, err := exec.Command("go", "build", "-ldflags", ldflags, "-o", b.path, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	b.env = []string{
		"HOME=" + dir,
		"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
		"PATH=" + dir, // no browser openers
		// Keeps the child away from the real Secret Service.
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(dir, "none"),
		"TYSONCLOUD_API_URL=" + apiURL,
	}
	return b
}

func (b *binary) command(args ...string) *exec.Cmd {
	b.t.Logf("$ tysoncloud %s", strings.Join(args, " "))
	cmd := exec.Command(b.path, args...)
	cmd.Dir, cmd.Env = b.dir, b.env
	return cmd
}

func (b *binary) run(wantOK bool, args ...string) (stdout, stderr string) {
	b.t.Helper()
	var out, errOut strings.Builder
	cmd := b.command(args...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	b.t.Logf("%s%s", errOut.String(), out.String())
	if (err == nil) != wantOK {
		b.t.Fatalf("%v: %v", args, err)
	}
	return out.String(), errOut.String()
}

func TestEndToEnd(t *testing.T) {
	api := apitest.New(t)
	b := build(t, api.URL, "-X "+configPackage+".Version=v9.9.9 -X "+configPackage+".DefaultClerkClientID=")
	b.env = append(b.env, "TYSONCLOUD_TOKEN=good")

	if out, _ := b.run(true, "--version"); !strings.Contains(out, "v9.9.9") {
		t.Errorf("version = %s", out)
	}
	b.run(true, "create", "project", "demo")
	b.run(true, "use", "project", "demo")
	b.run(true, "create", "service", "web", "--image", "app:1", "--port", "80", "--env", "KEY=s3cret", "--domain", "shop")
	b.run(true, "edit", "service", "web", "--image", "app:2")
	out, _ := b.run(true, "get", "service", "web", "--json", "--show-secrets")
	for _, want := range []string{`"app:2"`, `"s3cret"`, `"tc-shop.tysonjenkins.dev"`} {
		if !strings.Contains(out, want) {
			t.Errorf("after edit, %s is missing", want)
		}
	}
	b.run(true, "logs", "service", "web")
	b.run(true, "attach", "volume", "web", "--mount-path", "/data", "--storage", "1")
	b.run(true, "create", "database", "main", "--storage", "5")
	b.run(true, "get", "databases")
	b.run(true, "config", "init")
	if _, stderr := b.run(false, "config", "apply", "--yes"); !strings.Contains(stderr, `service "web"`) {
		t.Errorf("apply didn't refuse: %s", stderr)
	}
	b.run(false, "delete", "project", "demo")
	b.run(true, "delete", "project", "demo", "--yes")
	if _, stderr := b.run(false, "auth", "login"); !strings.Contains(stderr, "login isn't available in this build") {
		t.Errorf("login without settings said %s", stderr)
	}
}

// TestEndToEndLogin uses compiled-in Clerk settings and the fallback file.
func TestEndToEndLogin(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux lets a test hide the real keychain from a child process")
	}
	api, clerk := apitest.New(t), clerktest.New(t)
	api.Accept(func(token string) bool { return strings.Count(token, ".") == 2 })
	b := build(t, api.URL, "-X "+configPackage+".DefaultClerkClientID="+clerktest.ClientID+" -X "+configPackage+".DefaultClerkURL="+clerk.URL)

	cmd := b.command("auth", "login", "--no-browser")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(stderr)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		t.Log(line)
		if strings.HasPrefix(line, clerk.URL) {
			res, err := http.Get(line) // approve, following the redirect to the CLI
			if err != nil {
				t.Fatal(err)
			}
			page, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if !strings.Contains(string(page), "You can close this tab") {
				t.Errorf("callback page = %s", page)
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(b.dir, "config", "tysoncloud", "credentials.json")
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file: %v, %v", info, err)
	}
	b.run(true, "auth", "whoami")
	b.run(true, "auth", "logout")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("credentials survived logout: %v", err)
	}
	if len(clerk.Revoked()) != 1 {
		t.Error("logout didn't revoke")
	}
	b.run(false, "auth", "whoami")
}
