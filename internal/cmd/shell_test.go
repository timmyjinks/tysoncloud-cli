package cmd

import (
	"strings"
	"testing"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
)

func TestSSH(t *testing.T) {
	h := newHarness(t)
	h.web(nil)
	h.add("github_services", apitest.Object{"name": "site", "port": 80, "status": "running"})
	h.add("services", apitest.Object{"name": "down", "port": 80, "status": "failed"})

	for _, args := range [][]string{{"ssh", "service", "web"}, {"shell", "service", "web"}, {"ssh", "github", "service", "site"}} {
		h.stdin = "hello\n"
		stdout, stderr, code := h.run(append(args, "--", "cat", "--json")...)
		if stdout != "ran cat --json\nhello\n" || stderr != "" || code != 0 {
			t.Errorf("%v: stdout %q, stderr %q, code %d", args, stdout, stderr, code)
		}
	}
	if stdout, stderr, code := h.run("ssh", "service", "web", "--", "fail"); code != 7 || stderr != "" || stdout != "ran fail\nhello\n" {
		t.Errorf("exit code: %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if stdout, _ := h.ok("ssh", "service", "web"); !strings.HasPrefix(stdout, "ran a shell\n") {
		t.Errorf("no command: %q", stdout)
	}
	h.fails("isn't running", "ssh", "service", "down")
	h.fails("no service named", "ssh", "service", "nope")
	h.fails("put -- before", "ssh", "service", "web", "ls")
	h.fails("at least 1 arg", "ssh", "service")
}
