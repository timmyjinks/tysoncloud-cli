package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/timmyjinks/tysoncloud-cli/internal/clerktest"
)

func TestMain(m *testing.M) {
	// Never touch the real keychain.
	keyring.MockInit()
	if dir := os.Getenv("TEST_REFRESH_DIR"); dir != "" {
		refreshHelper(dir)
		return
	}
	os.Exit(m.Run())
}

// refreshHelper is the body of a child process in the refresh race test.
func refreshHelper(dir string) {
	keyring.MockInitWithError(errors.New("no keychain"))
	token, err := StoredTokens{NewStore(dir, func(string) {})}.Token(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Print(token)
}

func newStore(t *testing.T) (*Store, *[]string) {
	t.Helper()
	keyring.MockInit()
	var warnings []string
	return NewStore(filepath.Join(t.TempDir(), "tysoncloud"), func(s string) { warnings = append(warnings, s) }), &warnings
}

func sample(clerkURL string) Credentials {
	return Credentials{AccessToken: "access", RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour).Round(time.Second), ClerkURL: clerkURL, ClientID: clerktest.ClientID}
}

func same(a, b Credentials) bool {
	return a.AccessToken == b.AccessToken && a.RefreshToken == b.RefreshToken && a.Expiry.Equal(b.Expiry) && a.ClerkURL == b.ClerkURL && a.ClientID == b.ClientID
}

func TestStoreKeychain(t *testing.T) {
	s, warnings := newStore(t)
	if _, err := s.Load(); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("empty Load = %v", err)
	}
	want := sample("https://clerk.example.com")
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Load(); err != nil || !same(got, want) {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	if meta, _ := keyring.Get(keychainService, keyMeta); strings.Contains(meta, `"refresh"`) || strings.Contains(meta, `"access"`) {
		t.Errorf("metadata entry holds a token: %s", meta)
	}
	if _, err := os.Stat(s.file()); err == nil || len(*warnings) > 0 {
		t.Errorf("used the fallback file with a working keychain")
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("Load after Clear = %v", err)
	}
}

func TestStoreFallbackFile(t *testing.T) {
	s, warnings := newStore(t)
	keyring.MockInitWithError(errors.New("no keychain"))
	want := sample("https://clerk.example.com")
	for range 2 {
		if err := s.Save(want); err != nil {
			t.Fatal(err)
		}
	}
	if len(*warnings) != 1 || !strings.Contains((*warnings)[0], s.file()) {
		t.Errorf("warnings = %q, want one naming the file", *warnings)
	}
	if runtime.GOOS != "windows" {
		for path, mode := range map[string]os.FileMode{s.file(): 0o600, s.dir: 0o700} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
				t.Errorf("%s: mode %v, %v; want %v", path, info.Mode().Perm(), err, mode)
			}
		}
	}
	if got, err := s.Load(); err != nil || !same(got, want) {
		t.Fatalf("Load = %+v, %v", got, err)
	}

	// Once the keychain works again, it takes over and the file goes away.
	keyring.MockInit()
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.file()); !os.IsNotExist(err) {
		t.Errorf("fallback file still there: %v", err)
	}
	if got, err := s.Load(); err != nil || !same(got, want) {
		t.Fatalf("Load = %+v, %v", got, err)
	}
}

func TestCredentialsDontPrintTokens(t *testing.T) {
	c := sample("x")
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		if s := fmt.Sprintf(verb, c); strings.Contains(s, "refresh") || strings.Contains(s, "access") {
			t.Errorf("%s printed %s", verb, s)
		}
	}
}

func expiredLogin(t *testing.T, s *Store, clerk *clerktest.Server) Credentials {
	t.Helper()
	c := sample(clerk.URL)
	c.AccessToken, c.RefreshToken = clerk.Issue()
	c.Expiry = time.Now().Add(-time.Minute)
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRefreshRotatesAndSaves(t *testing.T) {
	clerk := clerktest.New(t)
	s, _ := newStore(t)
	old := expiredLogin(t, s, clerk)
	tokens := StoredTokens{s}

	for range 3 { // each forced refresh needs the refresh token saved by the last
		current, err := tokens.Token(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		next, err := tokens.Refresh(context.Background(), current)
		if err != nil || next == current || next == old.AccessToken {
			t.Fatalf("Refresh = %q, %v", next, err)
		}
	}
	if n := clerk.Refreshes(); n != 4 {
		t.Errorf("refreshes = %d, want 4", n)
	}
	// A token someone else already replaced doesn't cost another refresh.
	if _, err := tokens.Refresh(context.Background(), old.AccessToken); err != nil || clerk.Refreshes() != 4 {
		t.Errorf("stale Refresh: err %v, refreshes %d", err, clerk.Refreshes())
	}
}

func TestRefreshSurvivesInterrupt(t *testing.T) {
	clerk := clerktest.New(t)
	clerk.RefreshDelay = 200 * time.Millisecond
	s, _ := newStore(t)
	expiredLogin(t, s, clerk)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel) // in the middle of the exchange
	if _, err := (StoredTokens{s}).Token(ctx); err != nil {
		t.Fatalf("interrupted refresh lost the login: %v", err)
	}
	if c, err := s.Load(); err != nil || c.expired(time.Now()) {
		t.Fatalf("new tokens weren't saved: %v", err)
	}
}

func TestRefreshRejected(t *testing.T) {
	clerk := clerktest.New(t)
	s, _ := newStore(t)
	c := expiredLogin(t, s, clerk)
	clerk.Issue() // makes the stored refresh token stale
	_, err := StoredTokens{s}.Token(context.Background())
	if !errors.Is(err, errSessionEnded) || strings.Contains(err.Error(), c.RefreshToken) {
		t.Fatalf("err = %v", err)
	}
}

func TestTwoProcessesRefreshOnce(t *testing.T) {
	clerk := clerktest.New(t)
	clerk.RefreshDelay = 300 * time.Millisecond
	s, _ := newStore(t)
	keyring.MockInitWithError(errors.New("no keychain")) // share through the file
	expiredLogin(t, s, clerk)

	var outs [2]bytes.Buffer
	var procs [2]*exec.Cmd
	for i := range procs {
		procs[i] = exec.Command(os.Args[0])
		procs[i].Env = append(os.Environ(), "TEST_REFRESH_DIR="+s.dir)
		procs[i].Stdout, procs[i].Stderr = &outs[i], os.Stderr
		if err := procs[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range procs {
		if err := p.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	if n := clerk.Refreshes(); n != 1 {
		t.Errorf("refreshes = %d, want 1", n)
	}
	if outs[0].Len() == 0 || outs[0].String() != outs[1].String() {
		t.Errorf("processes got different tokens")
	}
}

// visit plays the browser, following redirects back to the CLI.
func visit(u string) error {
	go func() {
		if res, err := http.Get(u); err == nil {
			res.Body.Close()
		}
	}()
	return nil
}

func TestBrowserLogin(t *testing.T) {
	clerk := clerktest.New(t)
	var out bytes.Buffer
	c, err := BrowserLogin(context.Background(), LoginOptions{ClerkURL: clerk.URL, ClientID: clerktest.ClientID, Out: &out, Open: visit})
	if err != nil {
		t.Fatal(err)
	}
	if c.AccessToken == "" || c.RefreshToken == "" || c.expired(time.Now()) || c.ClerkURL != clerk.URL {
		t.Errorf("incomplete credentials")
	}
	if !strings.Contains(out.String(), clerk.URL+"/oauth/authorize?") || strings.Contains(out.String(), c.AccessToken) || strings.Contains(out.String(), c.RefreshToken) {
		t.Errorf("output = %s", out.String())
	}
}

func TestBrowserLoginRejectsWrongState(t *testing.T) {
	clerk := clerktest.New(t)
	statuses := make(chan int, 3)
	open := func(authURL string) error {
		u, _ := url.Parse(authURL)
		callback := u.Query().Get("redirect_uri")
		go func() {
			for _, q := range []string{"?code=evil&state=wrong", "?code=evil", "?error=access_denied&state=wrong"} {
				if res, err := http.Get(callback + q); err == nil {
					statuses <- res.StatusCode
					res.Body.Close()
				}
			}
		}()
		return nil
	}
	_, err := BrowserLogin(context.Background(), LoginOptions{ClerkURL: clerk.URL, ClientID: clerktest.ClientID, Out: io.Discard, Open: open, Timeout: 500 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v, want a timeout because no callback was valid", err)
	}
	for range 3 {
		if s := <-statuses; s != http.StatusBadRequest {
			t.Errorf("callback status = %d, want 400", s)
		}
	}
}

func TestBrowserLoginDenied(t *testing.T) {
	clerk := clerktest.New(t)
	open := func(authURL string) error {
		u, _ := url.Parse(authURL)
		return visit(u.Query().Get("redirect_uri") + "?error=access_denied&state=" + u.Query().Get("state"))
	}
	_, err := BrowserLogin(context.Background(), LoginOptions{ClerkURL: clerk.URL, ClientID: clerktest.ClientID, Out: io.Discard, Open: open})
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("err = %v", err)
	}
}

func TestDiscoverRejectsOtherIssuer(t *testing.T) {
	clerk := clerktest.New(t)
	alias := strings.Replace(clerk.URL, "127.0.0.1", "localhost", 1)
	if _, err := discover(context.Background(), alias); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("err = %v", err)
	}
}

func deviceLogin(t *testing.T, clerk *clerktest.Server) (Credentials, string, []time.Duration, error) {
	t.Helper()
	var waits []time.Duration
	old := pollWait
	pollWait = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		return ctx.Err()
	}
	t.Cleanup(func() { pollWait = old })
	var out bytes.Buffer
	c, err := DeviceLogin(context.Background(), LoginOptions{ClerkURL: clerk.URL, ClientID: clerktest.ClientID, Out: &out})
	return c, out.String(), waits, err
}

func TestDeviceLogin(t *testing.T) {
	clerk := clerktest.New(t)
	clerk.DeviceAnswers = []string{"authorization_pending", "slow_down", "hangup", "authorization_pending"}
	c, out, waits, err := deviceLogin(t, clerk)
	if err != nil || c.RefreshToken == "" {
		t.Fatalf("DeviceLogin: %v", err)
	}
	if !strings.Contains(out, "ABCD-EFGH") || !strings.Contains(out, "█") || strings.Contains(out, "device-secret") {
		t.Errorf("output = %s", out)
	}
	if want := []time.Duration{5, 5, 10, 11, 11}; len(waits) != len(want) {
		t.Errorf("waits = %v", waits)
	} else {
		for i := range want {
			if waits[i] != want[i]*time.Second {
				t.Errorf("waits = %v, want %v seconds", waits, want)
				break
			}
		}
	}
}

func TestDeviceLoginFailures(t *testing.T) {
	for code, want := range map[string]string{
		"access_denied":       "denied",
		"expired_token":       "expired",
		"invalid_grant":       "no longer valid",
		"invalid_client":      "client ID",
		"unauthorized_client": "unauthorized_client",
	} {
		clerk := clerktest.New(t)
		clerk.DeviceAnswers = []string{code}
		if _, _, _, err := deviceLogin(t, clerk); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", code, err)
		}
	}

	clerk := clerktest.New(t)
	clerk.NoDevice = true
	if _, _, _, err := deviceLogin(t, clerk); !errors.Is(err, errDeviceNotEnabled) {
		t.Errorf("not enabled: err = %v", err)
	}
}

func TestRevoke(t *testing.T) {
	clerk := clerktest.New(t)
	if err := Revoke(context.Background(), sample(clerk.URL)); err != nil {
		t.Fatal(err)
	}
	got := clerk.Revoked()
	if len(got) != 1 || got[0].Get("token") != "refresh" || got[0].Get("client_id") != clerktest.ClientID || got[0].Get("token_type_hint") != "refresh_token" {
		t.Errorf("revocations = %v", got)
	}
}

func TestParseClaims(t *testing.T) {
	if c, ok := ParseClaims(clerktest.JWT("x")); !ok || c.Subject != "user_1" {
		t.Errorf("claims = %+v, %v", c, ok)
	}
	for _, bad := range []string{"", "opaque", "a.b.c"} {
		if _, ok := ParseClaims(bad); ok {
			t.Errorf("%q parsed as a JWT", bad)
		}
	}
}
