// Package tunnel opens a TCP connection to a Phron Server through the Phron
// API's WebSocket tunnel, so a client with no IPv6 (a typical CI runner) can
// reach the Server's SSH port, and signs in to the API with an OAuth client
// (machine user) of the caller's Organization.
//
// Dial returns a net.Conn: hand it to golang.org/x/crypto/ssh as the transport
// of an SSH client.
package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// DefaultEndpoint is the API's base URL.
	DefaultEndpoint = "https://api.phron.net"
	// DefaultTokenURL is the OAuth token endpoint.
	DefaultTokenURL = "https://api.phron.net/oauth/token"
)

// Config is how a client signs in to the API: an API client of the caller's
// Organization, as the Terraform provider takes it.
type Config struct {
	ClientID     string
	ClientSecret string
	// Endpoint is the API base URL; empty means DefaultEndpoint.
	Endpoint string
	// TokenURL is the OAuth token endpoint; empty means DefaultTokenURL.
	TokenURL string
}

func envOr(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// ConfigFromEnv reads the configuration from PHRON_CLIENT_ID,
// PHRON_CLIENT_SECRET, PHRON_ENDPOINT and PHRON_TOKEN_URL, and checks it.
func ConfigFromEnv() (Config, error) {
	c := Config{
		ClientID:     envOr("PHRON_CLIENT_ID", ""),
		ClientSecret: envOr("PHRON_CLIENT_SECRET", ""),
		Endpoint:     envOr("PHRON_ENDPOINT", ""),
		TokenURL:     envOr("PHRON_TOKEN_URL", ""),
	}
	return c.Resolved()
}

// Resolved fills the defaults and checks the required fields.
func (c Config) Resolved() (Config, error) {
	if c.Endpoint == "" {
		c.Endpoint = DefaultEndpoint
	}
	c.Endpoint = strings.TrimRight(c.Endpoint, "/")
	if c.TokenURL == "" {
		c.TokenURL = DefaultTokenURL
	}
	if c.ClientID == "" {
		return c, errors.New("set PHRON_CLIENT_ID to the API client's client ID")
	}
	if c.ClientSecret == "" {
		return c, errors.New("set PHRON_CLIENT_SECRET to the API client's client secret")
	}
	return c, nil
}

// Token is an access token and when it stops being valid (zero when the
// server did not say).
type Token struct {
	AccessToken string
	Expiry      time.Time
}

// FetchToken exchanges the client credentials for an access token. The Config
// must be Resolved.
func FetchToken(ctx context.Context, c Config) (Token, error) {
	form := url.Values{
		"grant_type": {"client_credentials"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(c.ClientID), url.QueryEscape(c.ClientSecret))
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Token{}, fmt.Errorf("the token request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return Token{}, fmt.Errorf("the sign-in was refused (%s); check the client ID and secret", resp.Status)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		return Token{}, errors.New("the token response held no access token")
	}
	t := Token{AccessToken: out.AccessToken}
	if out.ExpiresIn > 0 {
		t.Expiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	return t, nil
}
