// Package auth logs in to Clerk, and stores and refreshes the resulting tokens.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"github.com/zalando/go-keyring"

	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

// ErrNotLoggedIn means there are no usable stored credentials.
var ErrNotLoggedIn = errors.New("you are not logged in; run `tysoncloud auth login`")

// Credentials are the tokens from a login, plus the Clerk app that issued them,
// since only that app can refresh or revoke them.
type Credentials struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expiry       time.Time `json:"expiry,omitzero"`
	ClerkURL     string    `json:"clerk_url"`
	ClientID     string    `json:"client_id"`
}

// String keeps tokens out of anything that prints credentials.
func (Credentials) String() string   { return "credentials(redacted)" }
func (Credentials) GoString() string { return "credentials(redacted)" }

func (c Credentials) expired(now time.Time) bool {
	const leeway = 30 * time.Second
	return !c.Expiry.IsZero() && !now.Add(leeway).Before(c.Expiry)
}

const (
	keychainService = "tysoncloud"
	keyAccess       = "access_token"
	keyRefresh      = "refresh_token"
	keyMeta         = "metadata"

	keychainTimeout = 30 * time.Second
	lockTimeout     = 2 * time.Minute
)

// Store keeps credentials in the OS keychain, or in a private file when the
// keychain can't be used. The file only exists while it is the current copy, so
// it wins over the keychain when both are present.
type Store struct {
	dir  string
	warn func(string)
}

// NewStore keeps its lock and fallback file in dir.
func NewStore(dir string, warn func(string)) *Store {
	return &Store{dir: dir, warn: warn}
}

func (s *Store) file() string { return filepath.Join(s.dir, "credentials.json") }

func (s *Store) Load() (Credentials, error) {
	c, err := s.loadFile()
	if !errors.Is(err, fs.ErrNotExist) {
		return c, err
	}
	c, err = loadKeychain()
	if err == nil {
		return c, nil
	}
	// Another process may have just moved the credentials to the file.
	if c, fileErr := s.loadFile(); fileErr == nil {
		return c, nil
	}
	if errors.Is(err, keyring.ErrNotFound) {
		return c, ErrNotLoggedIn
	}
	return c, fmt.Errorf("%w (the OS keychain couldn't be read: %v)", ErrNotLoggedIn, err)
}

func (s *Store) loadFile() (Credentials, error) {
	var c Credentials
	data, err := os.ReadFile(s.file())
	if err != nil {
		return c, err
	}
	if err := os.Chmod(s.file(), 0o600); err != nil {
		return c, err
	}
	if json.Unmarshal(data, &c) != nil || c.AccessToken == "" {
		return Credentials{}, fmt.Errorf("%s is damaged; run `tysoncloud auth login` again", s.file())
	}
	return c, nil
}

func loadKeychain() (Credentials, error) {
	var c Credentials
	meta, err := keychainGet(keyMeta)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(meta), &c); err != nil {
		return c, errors.New("stored login is damaged")
	}
	if c.AccessToken, err = keychainGet(keyAccess); err != nil {
		return c, err
	}
	c.RefreshToken, err = keychainGet(keyRefresh)
	if errors.Is(err, keyring.ErrNotFound) {
		err = nil
	}
	return c, err
}

// Save stores c, preferring the keychain. Callers must hold the lock.
func (s *Store) Save(c Credentials) error {
	keychainErr := saveKeychain(c)
	if keychainErr == nil {
		if err := os.Remove(s.file()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove old credentials file: %w", err)
		}
		return nil
	}

	_, statErr := os.Stat(s.file())
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := config.WritePrivateFile(s.file(), data); err != nil {
		return fmt.Errorf("store credentials: keychain: %v; file: %w", keychainErr, err)
	}
	_ = clearKeychain() // drop anything half-written; the file wins regardless
	if errors.Is(statErr, fs.ErrNotExist) {
		s.warn(fmt.Sprintf("The OS keychain isn't available, so your login is stored unencrypted in %s (readable only by you).", s.file()))
	}
	return nil
}

// saveKeychain writes the refresh token first and the metadata last. If it is
// interrupted, the old expiry stays and the new refresh token is used next.
func saveKeychain(c Credentials) error {
	meta, err := json.Marshal(Credentials{Expiry: c.Expiry, ClerkURL: c.ClerkURL, ClientID: c.ClientID})
	if err != nil {
		return err
	}
	if c.RefreshToken == "" {
		if err := keychainDelete(keyRefresh); err != nil {
			return err
		}
	} else if err := keychainSet(keyRefresh, c.RefreshToken); err != nil {
		return err
	}
	if err := keychainSet(keyAccess, c.AccessToken); err != nil {
		return err
	}
	return keychainSet(keyMeta, string(meta))
}

// Clear removes every stored copy. It only reports a keychain failure when the
// keychain might have been holding the login.
func (s *Store) Clear() error {
	fileErr := os.Remove(s.file())
	keychainErr := clearKeychain()
	if fileErr == nil {
		return nil
	}
	if !errors.Is(fileErr, fs.ErrNotExist) {
		return fileErr
	}
	if keychainErr != nil {
		return fmt.Errorf("clear the OS keychain: %w", keychainErr)
	}
	return nil
}

func clearKeychain() error {
	return errors.Join(keychainDelete(keyMeta), keychainDelete(keyAccess), keychainDelete(keyRefresh))
}

// Lock serialises refresh, login and logout between processes.
func (s *Store) Lock(ctx context.Context) (unlock func(), err error) {
	if err := config.MakePrivateDir(s.dir); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	lock := flock.New(filepath.Join(s.dir, "credentials.lock"), flock.SetPermissions(0o600))
	if _, err := lock.TryLockContext(ctx, 50*time.Millisecond); err != nil {
		return nil, fmt.Errorf("wait for another tysoncloud command to finish updating the login: %w", err)
	}
	return func() { _ = lock.Unlock() }, nil
}

func keychainGet(key string) (string, error) {
	return withTimeout(func() (string, error) { return keyring.Get(keychainService, key) })
}

func keychainSet(key, value string) error {
	_, err := withTimeout(func() (string, error) { return "", keyring.Set(keychainService, key, value) })
	return err
}

func keychainDelete(key string) error {
	_, err := withTimeout(func() (string, error) { return "", keyring.Delete(keychainService, key) })
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// withTimeout guards against a keychain that waits for an unlock prompt nobody
// can see, for example over SSH.
func withTimeout(f func() (string, error)) (string, error) {
	type result struct {
		value string
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		value, err := f()
		ch <- result{value, err}
	}()
	select {
	case r := <-ch:
		return r.value, r.err
	case <-time.After(keychainTimeout):
		return "", errors.New("timed out waiting for the OS keychain")
	}
}
