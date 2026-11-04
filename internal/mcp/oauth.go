package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OAuth device-code + authorization-code core flow (Plan 09 §6, RFC 8628).
// The UI only displays codes/URLs and forwards redirects; all token handling
// stays in Core and lands in the secret store via TokenSink.

// OAuthConfig is the per-server IdP wiring (from [mcp.servers.<id>.oauth]).
type OAuthConfig struct {
	ClientID      string
	Scopes        []string
	DeviceAuthURL string
	TokenURL      string
	AuthURL       string // optional: authorization endpoint for the code flow
}

// DeviceCode is one pending user authorization.
type DeviceCode struct {
	DeviceCode              string
	UserCode                string
	VerificationURI         string
	VerificationCompleteURI string
	ExpiresInSec            int64
	IntervalSec             int64
}

// Token is an issued token set. ExpiresAtMs is 0 when the IdP omits expiry.
type Token struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	ExpiresInSec int64
	ObtainedAtMs int64
}

// HTTPDoer is the injectable HTTP transport (stdlib only, like the provider
// and tool packages' own definitions).
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// TokenSink persists an issued token (secret store + live header wiring are
// installed by the caller via closure).
type TokenSink func(server string, tok Token) error

func defaultDoer() HTTPDoer { return http.DefaultClient }

func doForm(ctx context.Context, doer HTTPDoer, endpoint string, form url.Values) (map[string]any, int, error) {
	if doer == nil {
		doer = defaultDoer()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := doer.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("oauth: bad json: %w", err)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, resp.StatusCode, nil
}

func strField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func intField(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	}
	return 0
}

// ValidateOAuthConfig rejects unusable wiring before any network use.
func ValidateOAuthConfig(cfg OAuthConfig) error {
	if cfg.ClientID == "" {
		return fmt.Errorf("oauth: client_id required")
	}
	if cfg.TokenURL == "" {
		return fmt.Errorf("oauth: token_url required")
	}
	return nil
}

// StartDeviceFlow performs the RFC 8628 device authorization request.
func StartDeviceFlow(ctx context.Context, doer HTTPDoer, cfg OAuthConfig) (DeviceCode, error) {
	if err := ValidateOAuthConfig(cfg); err != nil {
		return DeviceCode{}, err
	}
	if cfg.DeviceAuthURL == "" {
		return DeviceCode{}, fmt.Errorf("oauth: device_url required for device flow")
	}
	form := url.Values{"client_id": {cfg.ClientID}}
	if len(cfg.Scopes) > 0 {
		form.Set("scope", strings.Join(cfg.Scopes, " "))
	}
	out, status, err := doForm(ctx, doer, cfg.DeviceAuthURL, form)
	if err != nil {
		return DeviceCode{}, err
	}
	if status >= 400 {
		return DeviceCode{}, fmt.Errorf("oauth: device authorization failed: http %d (%v)", status, out["error"])
	}
	dc := DeviceCode{
		DeviceCode:              strField(out, "device_code"),
		UserCode:                strField(out, "user_code"),
		VerificationURI:         strField(out, "verification_uri"),
		VerificationCompleteURI: strField(out, "verification_uri_complete"),
		ExpiresInSec:            intField(out, "expires_in"),
		IntervalSec:             intField(out, "interval"),
	}
	if dc.DeviceCode == "" || dc.UserCode == "" || dc.VerificationURI == "" {
		return DeviceCode{}, fmt.Errorf("oauth: device authorization response missing fields")
	}
	if dc.ExpiresInSec <= 0 {
		dc.ExpiresInSec = 600
	}
	if dc.IntervalSec < 1 {
		dc.IntervalSec = 5
	}
	if dc.VerificationCompleteURI == "" {
		dc.VerificationCompleteURI = dc.VerificationURI
	}
	return dc, nil
}

// PollOutcome is one device-poll result.
type PollOutcome string

const (
	PollAuthorized PollOutcome = "authorized"
	PollPending    PollOutcome = "pending"
	PollSlowDown   PollOutcome = "slow_down"
	PollDenied     PollOutcome = "denied"
	PollExpired    PollOutcome = "expired"
)

// PollDeviceToken performs a single RFC 8628 token poll. slow_down is
// reported (not applied) so the caller owns pacing; expired/denied are
// terminal failures.
func PollDeviceToken(ctx context.Context, doer HTTPDoer, cfg OAuthConfig, deviceCode string) (Token, PollOutcome, error) {
	if err := ValidateOAuthConfig(cfg); err != nil {
		return Token{}, "", err
	}
	if deviceCode == "" {
		return Token{}, "", fmt.Errorf("oauth: device_code required")
	}
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {deviceCode},
		"client_id":   {cfg.ClientID},
	}
	out, status, err := doForm(ctx, doer, cfg.TokenURL, form)
	if err != nil {
		return Token{}, "", err
	}
	if status < 400 {
		tok, err := tokenFrom(out)
		if err != nil {
			return Token{}, "", err
		}
		return tok, PollAuthorized, nil
	}
	switch strField(out, "error") {
	case "authorization_pending":
		return Token{}, PollPending, nil
	case "slow_down":
		return Token{}, PollSlowDown, nil
	case "access_denied":
		return Token{}, PollDenied, fmt.Errorf("oauth: access denied by user")
	case "expired_token":
		return Token{}, PollExpired, fmt.Errorf("oauth: device code expired")
	default:
		return Token{}, "", fmt.Errorf("oauth: token poll failed: http %d (%v)", status, out["error"])
	}
}

// ExchangeCode performs the authorization-code exchange (Plan 09 §6
// redirect callback: mcp/oauthCallback{server, code, state}).
func ExchangeCode(ctx context.Context, doer HTTPDoer, cfg OAuthConfig, code, redirectURI string) (Token, error) {
	if err := ValidateOAuthConfig(cfg); err != nil {
		return Token{}, err
	}
	if code == "" {
		return Token{}, fmt.Errorf("oauth: code required")
	}
	return tokenGrant(ctx, doer, cfg.TokenURL, url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"client_id":    {cfg.ClientID},
		"redirect_uri": {redirectURI},
	})
}

// RefreshToken rotates an expired access token via the stored refresh token
// (RFC 6749 §6). A rotated refresh token replaces the old one.
func RefreshToken(ctx context.Context, doer HTTPDoer, cfg OAuthConfig, refreshToken string) (Token, error) {
	if err := ValidateOAuthConfig(cfg); err != nil {
		return Token{}, err
	}
	if refreshToken == "" {
		return Token{}, fmt.Errorf("oauth: refresh_token required")
	}
	return tokenGrant(ctx, doer, cfg.TokenURL, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {cfg.ClientID},
	})
}

func tokenGrant(ctx context.Context, doer HTTPDoer, tokenURL string, form url.Values) (Token, error) {
	out, status, err := doForm(ctx, doer, tokenURL, form)
	if err != nil {
		return Token{}, err
	}
	if status >= 400 {
		return Token{}, fmt.Errorf("oauth: token grant failed: http %d (%v)", status, out["error"])
	}
	return tokenFrom(out)
}

func tokenFrom(out map[string]any) (Token, error) {
	tok := Token{
		AccessToken:  strField(out, "access_token"),
		RefreshToken: strField(out, "refresh_token"),
		TokenType:    strField(out, "token_type"),
		ExpiresInSec: intField(out, "expires_in"),
		ObtainedAtMs: time.Now().UTC().UnixMilli(),
	}
	if tok.AccessToken == "" {
		return Token{}, fmt.Errorf("oauth: token response missing access_token")
	}
	if tok.TokenType == "" {
		tok.TokenType = "Bearer"
	}
	return tok, nil
}
