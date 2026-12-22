package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// proxyFor reports the proxy to use for a request to u, from HTTPS_PROXY,
// HTTP_PROXY and NO_PROXY (and their lower-case forms), as every Go HTTP client
// reads them. A variable so a test can name a proxy for a loopback address,
// which http.ProxyFromEnvironment never proxies.
var proxyFor = http.ProxyFromEnvironment

// dialTransport opens the connection the WebSocket handshake runs over: TLS
// for an https endpoint, plain TCP for an http one, through the proxy the
// environment names (an HTTP CONNECT tunnel to host) or directly when none
// applies. host is the endpoint's host:port.
func dialTransport(ctx context.Context, u *url.URL, host string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	proxy, err := proxyFor(&http.Request{URL: u})
	if err != nil {
		return nil, fmt.Errorf("the proxy settings are not valid: %w", err)
	}
	var conn net.Conn
	if proxy != nil {
		conn, err = connectThrough(ctx, dialer, proxy, host)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" {
		return conn, nil
	}
	tc := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
	hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := tc.HandshakeContext(hctx); err != nil {
		conn.Close()
		return nil, err
	}
	return tc, nil
}

// connectThrough opens a TCP connection to target (host:port) by asking the
// HTTP proxy at proxy to CONNECT to it.
func connectThrough(ctx context.Context, dialer *net.Dialer, proxy *url.URL, target string) (net.Conn, error) {
	if proxy.Scheme != "http" {
		return nil, fmt.Errorf("the proxy %s://%s is not supported; use an http:// proxy URL in HTTPS_PROXY", proxy.Scheme, proxy.Host)
	}
	addr := proxy.Host
	if proxy.Port() == "" {
		addr = net.JoinHostPort(proxy.Hostname(), "80")
	}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("could not reach the proxy %s: %w", addr, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: target},
		Host:   target,
		Header: http.Header{"User-Agent": {UserAgent}},
	}
	if proxy.User != nil {
		pw, _ := proxy.User.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(proxy.User.Username() + ":" + pw))
		req.Header.Set("Proxy-Authorization", "Basic "+cred)
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("could not send the request to the proxy: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("the proxy did not answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer conn.Close()
		return nil, fmt.Errorf("the proxy refused to connect to %s (%d %s)", target, resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	if br.Buffered() > 0 {
		conn.Close()
		return nil, fmt.Errorf("the proxy sent data before the tunnel was used")
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}
