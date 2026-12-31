package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mdp/qrterminal/v3"
	"golang.org/x/oauth2"
)

// ErrDeviceNotEnabled means Clerk has device login turned off.
var ErrDeviceNotEnabled = errors.New("device login isn't enabled for this Clerk application; use plain `tysoncloud auth login` instead")

// pollWait is replaced in tests, which can't wait real polling intervals.
var pollWait = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// DeviceLogin runs the device authorization grant: the user approves a short
// code on any device while this polls for the tokens.
func DeviceLogin(ctx context.Context, opts LoginOptions) (Credentials, error) {
	p, err := discover(ctx, opts.ClerkURL)
	if err != nil {
		return Credentials{}, err
	}
	// Clerk only advertises this endpoint when the grant is available.
	if p.DeviceAuthURL == "" {
		return Credentials{}, ErrDeviceNotEnabled
	}

	device, err := p.oauth(opts.ClientID, "").DeviceAuth(withHTTPClient(ctx))
	if err != nil {
		err = cleanError(err)
		switch errorCode(err) {
		case "unauthorized_client", "unsupported_grant_type":
			return Credentials{}, ErrDeviceNotEnabled
		}
		return Credentials{}, fmt.Errorf("couldn't start device login: %w", err)
	}
	if device.DeviceCode == "" || device.UserCode == "" || device.VerificationURI == "" {
		return Credentials{}, errors.New("couldn't start device login: Clerk's answer was incomplete")
	}

	fmt.Fprintf(opts.Out, "On any device, visit:\n\n  %s\n\nand enter the code:\n\n  %s\n\n", device.VerificationURI, device.UserCode)
	if device.VerificationURIComplete != "" {
		fmt.Fprintln(opts.Out, "Or scan this:")
		qrterminal.GenerateHalfBlock(device.VerificationURIComplete, qrterminal.L, opts.Out)
	}
	fmt.Fprintln(opts.Out, "Waiting for approval...")

	tok, err := pollDevice(ctx, p, opts.ClientID, device)
	if err != nil {
		return Credentials{}, err
	}
	return credentials(tok, opts.ClerkURL, opts.ClientID), nil
}

// pollDevice is used instead of the oauth2 package's version because that one
// gives up on the first network error.
func pollDevice(ctx context.Context, p provider, clientID string, device *oauth2.DeviceAuthResponse) (*oauth2.Token, error) {
	errExpired := errors.New("the code expired; run `tysoncloud auth login --device` to get a new one")

	interval := time.Duration(max(device.Interval, 1)) * time.Second
	if device.Interval == 0 {
		interval = 5 * time.Second // the default in RFC 8628
	}
	expiry := device.Expiry
	if expiry.IsZero() {
		expiry = time.Now().Add(10 * time.Minute)
	}
	pollCtx, cancel := context.WithDeadline(ctx, expiry)
	defer cancel()

	for {
		if err := pollWait(pollCtx, interval); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errExpired
		}

		tok, err := deviceToken(pollCtx, p.TokenURL, clientID, device.DeviceCode)
		if err == nil {
			return tok, nil
		}
		var refused *oauthError
		if !errors.As(err, &refused) { // network trouble: back off and retry
			interval += time.Second
			continue
		}
		switch refused.Code {
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		case "access_denied":
			return nil, errors.New("login was denied")
		case "expired_token":
			return nil, errExpired
		case "invalid_grant":
			return nil, errors.New("the code is no longer valid; run `tysoncloud auth login --device` to get a new one")
		case "invalid_client":
			return nil, errors.New("Clerk doesn't recognise this CLI's client ID; try updating tysoncloud")
		default:
			if !refused.temporary() {
				return nil, fmt.Errorf("device login failed: %w", refused)
			}
			interval += 5 * time.Second
		}
	}
}

func deviceToken(ctx context.Context, tokenURL, clientID, deviceCode string) (*oauth2.Token, error) {
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {deviceCode},
		"client_id":   {clientID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}

	var body struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Error        string `json:"error"`
		Description  string `json:"error_description"`
	}
	parseErr := json.Unmarshal(data, &body)
	if res.StatusCode != http.StatusOK || body.Error != "" {
		return nil, &oauthError{Status: res.StatusCode, Code: body.Error, Description: body.Description}
	}
	if parseErr != nil || body.AccessToken == "" {
		return nil, &oauthError{Status: res.StatusCode, Code: "invalid_response", Description: "no access token in the answer"}
	}

	tok := &oauth2.Token{AccessToken: body.AccessToken, RefreshToken: body.RefreshToken}
	if body.ExpiresIn > 0 {
		tok.Expiry = time.Now().Add(time.Duration(body.ExpiresIn) * time.Second)
	}
	return tok, nil
}
