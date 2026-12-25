// Package config holds build-time defaults, local settings and the
// tysoncloud.toml format.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Set at build time with -ldflags "-X .../internal/config.Name=value". The Clerk
// values are public identifiers, not secrets.
var (
	Version              = "dev"
	DefaultClerkClientID = ""
	DefaultClerkURL      = ""
)

const (
	DefaultAPIURL = "https://tysoncloud-api.tysonjenkins.dev"
	DashboardURL  = "https://tysoncloud.tysonjenkins.dev"

	EnvAPIURL        = "TYSONCLOUD_API_URL"
	EnvToken         = "TYSONCLOUD_TOKEN"
	EnvProject       = "TYSONCLOUD_PROJECT"
	EnvClerkClientID = "TYSONCLOUD_CLERK_CLIENT_ID"
	EnvClerkURL      = "TYSONCLOUD_CLERK_URL"
)

// Clerk returns the OAuth client ID and Clerk URL, preferring the environment
// over the compiled-in values.
func Clerk() (clientID, clerkURL string, err error) {
	clientID = firstNonEmpty(os.Getenv(EnvClerkClientID), DefaultClerkClientID)
	clerkURL = firstNonEmpty(os.Getenv(EnvClerkURL), DefaultClerkURL)

	var missing []string
	if clientID == "" {
		missing = append(missing, EnvClerkClientID)
	}
	if clerkURL == "" {
		missing = append(missing, EnvClerkURL)
	}
	if len(missing) > 0 {
		return "", "", fmt.Errorf("this build has no login settings: set %s, or use a build with them compiled in", strings.Join(missing, " and "))
	}

	clerkURL, err = CheckURL(clerkURL)
	if err != nil {
		return "", "", fmt.Errorf("Clerk URL: %w", err)
	}
	return clientID, clerkURL, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// CheckURL accepts https URLs, and http only for this machine, because every
// URL checked here receives tokens. It returns the URL without a trailing slash.
func CheckURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not a valid URL (expected https://...)", raw)
	}
	if u.Scheme == "https" || u.Scheme == "http" && isLoopback(u.Hostname()) {
		return raw, nil
	}
	return "", fmt.Errorf("%q must use https", raw)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Dir is where settings, the refresh lock and the fallback credentials live.
func Dir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "tysoncloud"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".config", "tysoncloud"), nil
}

// Settings is the non-secret settings file. Tokens must never be added here.
type Settings struct {
	DefaultProject *ProjectRef `json:"default_project,omitempty"`
}

type ProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func settingsPath() (string, error) {
	dir, err := Dir()
	return filepath.Join(dir, "settings.json"), err
}

func LoadSettings() (Settings, error) {
	var s Settings
	path, err := settingsPath()
	if err != nil {
		return s, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", path, err)
	}
	return s, nil
}

func SaveSettings(s Settings) error {
	path, err := settingsPath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return WritePrivateFile(path, append(data, '\n'))
}

// WritePrivateFile atomically replaces path with a 0600 file in a 0700 directory.
func WritePrivateFile(path string, data []byte) error {
	if err := MakePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	// CreateTemp opens the file with mode 0600.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())

	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func MakePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}
