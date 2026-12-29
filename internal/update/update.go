// Package update replaces the running binary with one from a GitHub release.
package update

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	releasesURL      = "https://github.com/timmyjinks/tysoncloud-cli/releases"
	maxChecksumsSize = 1 << 20
)

// Updater finds and installs releases. The names of the files it downloads must
// match the ones release.yaml publishes.
type Updater struct {
	URL        string // the repository's releases page
	OS, Arch   string
	Executable func() (string, error)
}

func New() Updater {
	return Updater{URL: releasesURL, OS: runtime.GOOS, Arch: runtime.GOARCH, Executable: os.Executable}
}

// PermissionError means the binary's directory isn't writable by this user.
type PermissionError struct{ Path string }

func (e *PermissionError) Error() string {
	return "you don't have permission to replace " + e.Path
}

// IsRelease reports whether version is a plain vX.Y.Z, as releases are.
func IsRelease(version string) bool {
	_, ok := parse(version)
	return ok
}

// Newer reports whether release a is newer than release b.
func Newer(a, b string) bool {
	x, okA := parse(a)
	y, okB := parse(b)
	if !okA || !okB {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

func parse(version string) (v [3]uint64, ok bool) {
	rest, ok := strings.CutPrefix(version, "v")
	parts := strings.Split(rest, ".")
	if !ok || len(parts) != len(v) {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// Latest returns the newest release's version. It reads it from where the
// "latest" page redirects, because GitHub's API limits anonymous requests.
func (u Updater) Latest(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := send(ctx, client, http.MethodHead, u.URL+"/latest")
	if err != nil {
		return "", fmt.Errorf("look up the latest release: %w", err)
	}
	resp.Body.Close()
	to, err := resp.Location()
	if err != nil {
		return "", fmt.Errorf("look up the latest release: GitHub answered %s", resp.Status)
	}
	version := path.Base(to.Path)
	if !IsRelease(version) {
		return "", errors.New("look up the latest release: GitHub didn't name one")
	}
	return version, nil
}

// Install downloads a release, checks it against the release's checksums and
// puts it in place of the running binary, whose path it returns. If anything
// fails, the old binary stays.
func (u Updater) Install(ctx context.Context, version string) (string, error) {
	target, err := u.Executable()
	if err != nil {
		return "", fmt.Errorf("find the installed binary: %w", err)
	}
	// Replace the binary itself, not a link to it.
	if target, err = filepath.EvalSymlinks(target); err != nil {
		return "", fmt.Errorf("find the installed binary: %w", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", err
	}

	// A rename is only atomic within a directory. Creating the file before the
	// download also finds out early if the directory isn't writable.
	tmp, err := os.CreateTemp(filepath.Dir(target), ".tysoncloud-update-*")
	if errors.Is(err, fs.ErrPermission) {
		return "", &PermissionError{target}
	}
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // does nothing once it's renamed
	defer tmp.Close()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := u.download(ctx, version, tmp); err != nil {
		return "", err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil && u.OS != "windows" {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return target, replace(tmp.Name(), target, u.OS == "windows")
}

// download writes the release's binary for this platform to w and verifies it.
func (u Updater) download(ctx context.Context, version string, w io.Writer) error {
	name := fmt.Sprintf("tysoncloud-%s-%s", u.OS, u.Arch)
	if u.OS == "windows" {
		name += ".exe"
	}
	// Both come from the release's own URL, not "latest", so that a release
	// published in between can't mix two versions.
	base := u.URL + "/download/" + version + "/"

	var sums bytes.Buffer
	if err := fetch(ctx, base+"checksums.txt", &sums, maxChecksumsSize); err != nil {
		return fmt.Errorf("download the checksums of %s: %w", version, err)
	}
	want := checksum(&sums, name)
	if want == "" {
		return fmt.Errorf("%s has no build for %s/%s", version, u.OS, u.Arch)
	}

	hash := sha256.New()
	if err := fetch(ctx, base+name, io.MultiWriter(w, hash), 0); err != nil {
		return fmt.Errorf("download %s: %w", version, err)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("the download of %s doesn't match its checksum, so it wasn't installed; try again", version)
	}
	return nil
}

// checksum finds a file in the output of sha256sum.
func checksum(sums io.Reader, name string) string {
	lines := bufio.NewScanner(sums)
	for lines.Scan() {
		if f := strings.Fields(lines.Text()); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

// fetch copies a URL's content to w, up to limit bytes if limit isn't 0.
func fetch(ctx context.Context, url string, w io.Writer, limit int64) error {
	client := &http.Client{CheckRedirect: checkRedirect}
	resp, err := send(ctx, client, http.MethodGet, url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var body io.Reader = resp.Body
	if limit > 0 {
		body = io.LimitReader(body, limit)
	}
	_, err = io.Copy(w, body)
	return err
}

// checkRedirect follows GitHub to its file storage, but never from https to http.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("refused a redirect away from https")
	}
	return nil
}

func send(ctx context.Context, client *http.Client, method, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

// replace moves tmp over target. Windows can't overwrite a running program but
// can rename it, so there the old one is moved aside. It can't be deleted until it
// exits, so the next update does that.
func replace(tmp, target string, windows bool) error {
	if !windows {
		return os.Rename(tmp, target)
	}
	old := target + ".old"
	if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(target, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return errors.Join(err, os.Rename(old, target))
	}
	return nil
}
