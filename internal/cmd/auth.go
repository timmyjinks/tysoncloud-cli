package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/auth"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

// errTokenNotAccepted is not a "log in again" problem, so it must not say so.
var errTokenNotAccepted = errors.New("you are logged in to Clerk, but the TYSONCLOUD API didn't accept the new token. Logging in again won't help: the API and this login may use different Clerk instances, or the API may not accept OAuth access tokens")

func (a *app) loginCmd() *cobra.Command {
	var device, noBrowser bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Log in with your browser",
		Long: `Log in to TYSONCLOUD.

Opens your browser by default. Over SSH, or with --device, shows a link, a short
code and a QR code instead, so you can approve the login from any device.

--no-browser prints the login URL to open yourself. The browser must be on this
machine, or this machine's port forwarded to it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.login(cmd.Context(), device, noBrowser)
		},
	}
	cmd.Flags().BoolVar(&device, "device", false, "log in from another device with a code or QR code")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the login URL without opening it")
	return cmd
}

func (a *app) login(ctx context.Context, device, noBrowser bool) error {
	clientID, clerkURL, err := config.Clerk()
	if err != nil {
		return err
	}
	store, err := a.store()
	if err != nil {
		return err
	}

	opts := auth.LoginOptions{ClerkURL: clerkURL, ClientID: clientID, Out: a.err, Open: a.openBrowser}
	if noBrowser {
		opts.Open = nil
	}
	// The browser flow answers on 127.0.0.1, which a browser at the other end of
	// an SSH connection can't reach.
	remote := !device && !noBrowser && overSSH()
	flow := auth.BrowserLogin
	if device || remote {
		flow = auth.DeviceLogin
	}
	creds, err := flow(ctx, opts)
	if remote && errors.Is(err, auth.ErrDeviceNotEnabled) {
		a.message("Device login isn't available, so this needs a browser on this machine.")
		creds, err = auth.BrowserLogin(ctx, opts)
	}
	if err != nil {
		return err
	}

	if err := saveLogin(ctx, store, creds); err != nil {
		return err
	}
	if _, ok := auth.ParseClaims(creds.AccessToken); !ok {
		a.message("Warning: Clerk issued an opaque access token. The API needs JWTs; turn on JWT access tokens for the OAuth application in Clerk.")
	}
	if creds.RefreshToken == "" {
		a.message("Warning: Clerk sent no refresh token, so this login ends when the access token expires. Check that the offline_access scope is enabled.")
	}

	client, err := a.clientWith(auth.StaticToken{Value: creds.AccessToken, Rejected: errTokenNotAccepted})
	if err != nil {
		return err
	}
	if _, err := client.Projects(ctx); errors.Is(err, errTokenNotAccepted) {
		return err
	} else if err != nil {
		a.message("Warning: you are logged in, but the API couldn't be checked: %v", err)
	}

	who := "."
	if user, err := auth.Userinfo(ctx, clerkURL, creds.AccessToken); err == nil && user.Email != "" {
		who = " as " + output.Clean(user.Email) + "."
	}
	a.message("Logged in%s", who)
	if envToken() != "" {
		a.message("Note: %s is set and overrides this login.", config.EnvToken)
	}
	return nil
}

func overSSH() bool {
	return os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != ""
}

func saveLogin(ctx context.Context, store *auth.Store, creds auth.Credentials) error {
	unlock, err := store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return store.Save(creds)
}

func (a *app) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Log out and remove the stored login",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return a.logout(cmd.Context()) },
	}
}

func (a *app) logout(ctx context.Context) error {
	store, err := a.store()
	if err != nil {
		return err
	}
	if unlock, err := store.Lock(ctx); err == nil {
		defer unlock()
	} else {
		a.message("Warning: %v", err) // still clear the login
	}

	creds, loadErr := store.Load()
	var revokeErr error
	if loadErr == nil {
		revokeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		revokeErr = auth.Revoke(revokeCtx, creds)
	}
	if err := store.Clear(); err != nil {
		// Without a keychain there was nothing to clear in the first place.
		if errors.Is(loadErr, auth.ErrNotLoggedIn) {
			return loadErr
		}
		return fmt.Errorf("couldn't remove the stored login: %w", err)
	}

	switch {
	case errors.Is(loadErr, auth.ErrNotLoggedIn):
		a.message("You weren't logged in.")
	case revokeErr != nil:
		a.message("Logged out on this machine. Warning: the login couldn't be revoked at Clerk: %v", revokeErr)
	default:
		a.message("Logged out.")
	}
	if envToken() != "" {
		a.message("Note: %s is still set and will keep being used.", config.EnvToken)
	}
	return nil
}

type identity struct {
	UserID string `json:"user_id"`
	Email  string `json:"email,omitempty"`
	Name   string `json:"name,omitempty"`
	Source string `json:"source"`
	APIURL string `json:"api_url"`
}

func (a *app) whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show who you are logged in as, after checking with the API",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return a.whoami(cmd.Context()) },
	}
}

func (a *app) whoami(ctx context.Context) error {
	tokens, err := a.tokens()
	if err != nil {
		return err
	}
	client, err := a.clientWith(tokens)
	if err != nil {
		return err
	}
	// The API has no "me" endpoint; any call proves it accepts the token.
	if _, err := client.Projects(ctx); err != nil {
		return err
	}
	token, err := tokens.Token(ctx)
	if err != nil {
		return err
	}

	id := identity{Source: "login"}
	if id.APIURL, err = a.resolvedAPIURL(); err != nil {
		return err
	}
	claims, ok := auth.ParseClaims(token)
	if ok {
		id.UserID, id.Email = claims.Subject, claims.Email
	}
	if envToken() != "" {
		id.Source = config.EnvToken
	} else if stored, ok := tokens.(auth.StoredTokens); ok {
		if creds, err := stored.Store.Load(); err == nil {
			user, err := auth.Userinfo(ctx, creds.ClerkURL, token)
			if err == nil {
				id.UserID = cmp.Or(user.ID, id.UserID)
				id.Email = cmp.Or(user.Email, id.Email)
				id.Name = user.Name
			}
			if errors.Is(err, auth.ErrProfileRefused) || claims.LacksProfile() {
				a.message("Warning: this login isn't allowed to read all of your profile. Run `tysoncloud auth login` again to show your email and name.")
			} else if err != nil {
				a.message("Warning: couldn't get your profile from Clerk: %v", err)
			}
		}
	}

	if a.json {
		return output.JSON(a.out, id)
	}
	return output.Fields(a.out,
		[2]string{"User ID", id.UserID}, [2]string{"Email", id.Email}, [2]string{"Name", id.Name},
		[2]string{"Logged in with", id.Source}, [2]string{"API", id.APIURL})
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
