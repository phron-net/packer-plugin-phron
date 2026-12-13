// Package client signs in to the Phron API and gives the builder and the data
// source one small interface over ServerService, plus the tunnel that carries
// SSH to a Server with no IPv6 path from the machine running Packer.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	phronv1 "github.com/phron-net/api/gen/zonhoren/phron/v1"
	"github.com/phron-net/api/gen/zonhoren/phron/v1/phronv1connect"
	"github.com/phron-net/phron-cli/tunnel"
)

// API is the part of ServerService the plugin calls. phronv1connect's
// ServerServiceClient satisfies it; a test supplies a fake.
type API interface {
	ListOperatingSystems(context.Context, *connect.Request[phronv1.ListOperatingSystemsRequest]) (*connect.Response[phronv1.ListOperatingSystemsResponse], error)
	CreateSshKey(context.Context, *connect.Request[phronv1.CreateSshKeyRequest]) (*connect.Response[phronv1.CreateSshKeyResponse], error)
	DeleteSshKey(context.Context, *connect.Request[phronv1.DeleteSshKeyRequest]) (*connect.Response[phronv1.DeleteSshKeyResponse], error)
	CreateServer(context.Context, *connect.Request[phronv1.CreateServerRequest]) (*connect.Response[phronv1.CreateServerResponse], error)
	GetServer(context.Context, *connect.Request[phronv1.GetServerRequest]) (*connect.Response[phronv1.GetServerResponse], error)
	DeleteServer(context.Context, *connect.Request[phronv1.DeleteServerRequest]) (*connect.Response[phronv1.DeleteServerResponse], error)
	StopServer(context.Context, *connect.Request[phronv1.StopServerRequest]) (*connect.Response[phronv1.StopServerResponse], error)
	ListServerDiskBackups(context.Context, *connect.Request[phronv1.ListServerDiskBackupsRequest]) (*connect.Response[phronv1.ListServerDiskBackupsResponse], error)
	CreateServerDiskBackup(context.Context, *connect.Request[phronv1.CreateServerDiskBackupRequest]) (*connect.Response[phronv1.CreateServerDiskBackupResponse], error)
	DeleteServerDiskBackup(context.Context, *connect.Request[phronv1.DeleteServerDiskBackupRequest]) (*connect.Response[phronv1.DeleteServerDiskBackupResponse], error)
	CreateCustomOperatingSystem(context.Context, *connect.Request[phronv1.CreateCustomOperatingSystemRequest]) (*connect.Response[phronv1.CreateCustomOperatingSystemResponse], error)
	GetCustomOperatingSystem(context.Context, *connect.Request[phronv1.GetCustomOperatingSystemRequest]) (*connect.Response[phronv1.GetCustomOperatingSystemResponse], error)
	ListCustomOperatingSystems(context.Context, *connect.Request[phronv1.ListCustomOperatingSystemsRequest]) (*connect.Response[phronv1.ListCustomOperatingSystemsResponse], error)
	DeleteCustomOperatingSystem(context.Context, *connect.Request[phronv1.DeleteCustomOperatingSystemRequest]) (*connect.Response[phronv1.DeleteCustomOperatingSystemResponse], error)
}

// Client is a signed-in API client.
type Client struct {
	API API
	// DialTunnel opens a tunnel to a port of a Server through the API.
	DialTunnel func(ctx context.Context, serverID string, port int) (net.Conn, error)
}

// Settings is the sign-in part of a builder's or data source's configuration.
// Empty fields fall back to the PHRON_* environment variables, as the
// Terraform provider and the phron command do.
type Settings struct {
	ClientID     string
	ClientSecret string
	Endpoint     string
	TokenURL     string
}

const (
	// DefaultEndpoint is the API's base URL.
	DefaultEndpoint = "https://api.phron.net"
	// DefaultTokenURL is the OAuth token endpoint.
	DefaultTokenURL = "https://api.phron.net/oauth/token"
)

// resolved fills the defaults and checks the required fields.
func (s Settings) resolved() (Settings, error) {
	if s.Endpoint == "" {
		s.Endpoint = DefaultEndpoint
	}
	s.Endpoint = strings.TrimRight(s.Endpoint, "/")
	if s.TokenURL == "" {
		s.TokenURL = DefaultTokenURL
	}
	if s.ClientID == "" {
		return s, errors.New("set PHRON_CLIENT_ID to the API client's client ID")
	}
	if s.ClientSecret == "" {
		return s, errors.New("set PHRON_CLIENT_SECRET to the API client's client secret")
	}
	return s, nil
}

// token is an access token and when it stops being valid (zero when the
// server did not say).
type token struct {
	AccessToken string
	Expiry      time.Time
}

// fetchToken exchanges the client credentials for an access token: a
// client-credentials grant with the client ID and secret as HTTP Basic, and no
// scope.
func fetchToken(ctx context.Context, s Settings) (token, error) {
	form := url.Values{"grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(s.ClientID), url.QueryEscape(s.ClientSecret))
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return token{}, fmt.Errorf("the token request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return token{}, fmt.Errorf("the sign-in was refused (%s); check the client ID and secret", resp.Status)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		return token{}, errors.New("the token response held no access token")
	}
	t := token{AccessToken: out.AccessToken}
	if out.ExpiresIn > 0 {
		t.Expiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	return t, nil
}

// FromEnv fills each empty field from its environment variable.
func (s Settings) FromEnv() Settings {
	pick := func(v *string, name string) {
		if *v == "" {
			*v = strings.TrimSpace(os.Getenv(name))
		}
	}
	pick(&s.ClientID, "PHRON_CLIENT_ID")
	pick(&s.ClientSecret, "PHRON_CLIENT_SECRET")
	pick(&s.Endpoint, "PHRON_ENDPOINT")
	pick(&s.TokenURL, "PHRON_TOKEN_URL")
	return s
}

// Validate reports what is missing, as a list of errors.
func (s Settings) Validate() []error {
	if _, err := s.FromEnv().resolved(); err != nil {
		return []error{err}
	}
	return nil
}

// New builds a client. It signs in lazily: the first call fetches a token, and
// a token about to expire is replaced.
func New(s Settings) (*Client, error) {
	cfg, err := s.FromEnv().resolved()
	if err != nil {
		return nil, err
	}
	ts := &tokenSource{cfg: cfg}
	httpClient := &http.Client{
		Transport: &bearerTransport{base: http.DefaultTransport, ts: ts},
		Timeout:   2 * time.Minute,
	}
	tunnel.UserAgent = "packer-plugin-phron"
	return &Client{
		API: phronv1connect.NewServerServiceClient(httpClient, cfg.Endpoint, connect.WithProtoJSON()),
		DialTunnel: func(ctx context.Context, serverID string, port int) (net.Conn, error) {
			tok, err := ts.token(ctx)
			if err != nil {
				return nil, err
			}
			return tunnel.Dial(ctx, cfg.Endpoint, serverID, port, tok)
		},
	}, nil
}

type tokenSource struct {
	cfg Settings
	mu  sync.Mutex
	tok token
}

func (t *tokenSource) token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tok.AccessToken != "" && time.Until(t.tok.Expiry) > time.Minute {
		return t.tok.AccessToken, nil
	}
	tok, err := fetchToken(ctx, t.cfg)
	if err != nil {
		return "", err
	}
	if tok.Expiry.IsZero() {
		tok.Expiry = time.Now().Add(5 * time.Minute)
	}
	t.tok = tok
	return tok.AccessToken, nil
}

type bearerTransport struct {
	base http.RoundTripper
	ts   *tokenSource
}

func (b *bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tok, err := b.ts.token(r.Context())
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+tok)
	return b.base.RoundTrip(r)
}

// IsNotFound reports whether err is the API's NOT_FOUND.
func IsNotFound(err error) bool {
	var ce *connect.Error
	return errors.As(err, &ce) && ce.Code() == connect.CodeNotFound
}

// Transient reports whether err is the API or the network failing for a
// moment, so a poll can ask again.
func Transient(err error) bool {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return false
	}
	switch ce.Code() {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeInternal, connect.CodeUnknown:
		return true
	}
	return false
}

type apiError struct {
	msg string
	err error
}

func (e *apiError) Error() string { return e.msg }
func (e *apiError) Unwrap() error { return e.err }

// Describe words an API error for a Packer user; the cause stays reachable
// through errors.As.
func Describe(what string, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return &apiError{msg: fmt.Sprintf("%s: %s (%s)", what, ce.Message(), strings.ToLower(ce.Code().String())), err: err}
	}
	return fmt.Errorf("%s: %w", what, err)
}
