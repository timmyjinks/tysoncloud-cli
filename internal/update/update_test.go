package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"v0.9.0", "v0.8.0", true},
		{"v0.10.0", "v0.9.0", true}, // not compared as text
		{"v1.0.0", "v0.99.99", true},
		{"v0.8.1", "v0.8.0", true},
		{"v0.8.0", "v0.8.0", false},
		{"v0.8.0", "v0.9.0", false},
		{"v0.9.0", "dev", false},
	}
	for _, tt := range tests {
		if got := Newer(tt.a, tt.b); got != tt.want {
			t.Errorf("Newer(%s, %s) = %v", tt.a, tt.b, got)
		}
	}
}

func TestIsRelease(t *testing.T) {
	for version, want := range map[string]bool{
		"v0.8.0": true, "dev": false, "": false, "0.8.0": false, "v0.8": false,
		"v0.8.0-3-gcc75362": false, "v0.8.0-dirty": false, "v0.8.1-0.20261228015323-cc75362e60ba": false,
	} {
		if got := IsRelease(version); got != want {
			t.Errorf("IsRelease(%q) = %v", version, got)
		}
	}
}

func TestChecksum(t *testing.T) {
	sums := "AA  tysoncloud-linux-amd64\nbb *tysoncloud-windows-amd64.exe\n"
	for name, want := range map[string]string{
		"tysoncloud-linux-amd64": "aa", "tysoncloud-windows-amd64.exe": "bb", "tysoncloud-linux": "",
	} {
		if got := checksum(strings.NewReader(sums), name); got != want {
			t.Errorf("checksum of %s = %q, want %q", name, got, want)
		}
	}
}

// The Windows steps are plain renames, so they can run anywhere.
func TestReplaceOnWindows(t *testing.T) {
	dir := t.TempDir()
	target, tmp := filepath.Join(dir, "tysoncloud.exe"), filepath.Join(dir, "tmp")
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, want string) {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", filepath.Base(path), got, err, want)
		}
	}

	write(target, "1")
	for _, next := range []string{"2", "3"} { // the second one finds a .old file
		write(tmp, next)
		if err := replace(tmp, target, true); err != nil {
			t.Fatal(err)
		}
	}
	check(target, "3")
	check(target+".old", "2")

	if err := replace(filepath.Join(dir, "missing"), target, true); err == nil {
		t.Error("replacing with a missing file succeeded")
	}
	check(target, "3") // put back
}
