package tunnel

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// pingEvery keeps a quiet tunnel alive through a proxy that drops an idle
// WebSocket (100 seconds at the edge in front of the API).
const pingEvery = 25 * time.Second

// UserAgent is sent on the handshake; a caller may set it before Dial.
var UserAgent = "phron-tunnel"

// CloseError is the reason the API closed a tunnel with a code other than a
// normal end (the Server stopped, was locked, or its SSH port did not answer).
type CloseError struct {
	Code   uint16
	Reason string
}

func (e *CloseError) Error() string {
	return fmt.Sprintf("the tunnel closed: %s (code %d)", e.Reason, e.Code)
}

// Dial opens a tunnel to port of the Server serverID through the API at
// endpoint, signed in with the access token, and returns it as a net.Conn that
// carries the bytes of one TCP connection. Closing it ends the tunnel. A Read
// ends with io.EOF on a normal close and with a *CloseError otherwise.
func Dial(ctx context.Context, endpoint, serverID string, port int, token string) (net.Conn, error) {
	return Open(ctx, endpoint, "/servers/"+serverID+"/tunnel", url.Values{"port": {strconv.Itoa(port)}}, token, "a tunnel to a Server")
}

// Open opens a WebSocket to path of the API at endpoint (a route such as
// /servers/<id>/console), signed in with the access token, and returns it as a
// net.Conn: the payload of the server's frames is the next bytes of the
// stream, and a Write sends binary frames. what names the session in a refusal
// ("the serial console"). A Read ends with io.EOF on a normal close and with a
// *CloseError when the API closed with a reason. Closing the Conn ends it.
func Open(ctx context.Context, endpoint, path string, query url.Values, token, what string) (net.Conn, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("the endpoint %q is not a URL", endpoint)
	}
	host := u.Host
	switch u.Scheme {
	case "https":
		if u.Port() == "" {
			host = net.JoinHostPort(u.Hostname(), "443")
		}
	case "http":
		if u.Port() == "" {
			host = net.JoinHostPort(u.Hostname(), "80")
		}
	default:
		return nil, fmt.Errorf("the endpoint %q must start with https://", endpoint)
	}
	conn, err := dialTransport(ctx, u, host)
	if err != nil {
		return nil, fmt.Errorf("could not reach the API: %w", err)
	}
	key, err := newClientKey()
	if err != nil {
		conn.Close()
		return nil, err
	}
	req := &http.Request{
		Method: http.MethodGet,
		URL:    &url.URL{Path: path, RawQuery: query.Encode()},
		Host:   u.Host,
		Header: http.Header{
			"Upgrade":               {"websocket"},
			"Connection":            {"Upgrade"},
			"Sec-Websocket-Key":     {key},
			"Sec-Websocket-Version": {"13"},
			"Authorization":         {"Bearer " + token},
			"User-Agent":            {UserAgent},
		},
	}
	deadline := time.Now().Add(60 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("could not send the request: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("the API did not answer: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer conn.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<12))
		return nil, refusal(resp.StatusCode, string(body), what)
	}
	if resp.Header.Get("Sec-Websocket-Accept") != acceptKey(key) {
		conn.Close()
		return nil, errors.New("the API's WebSocket answer was not valid")
	}
	_ = conn.SetDeadline(time.Time{})
	c := &Conn{raw: conn, br: br, fw: &frameWriter{w: conn}, stop: make(chan struct{})}
	go c.pinger()
	return c, nil
}

// refusal words an HTTP answer to the handshake; what names the session.
func refusal(status int, body, what string) error {
	switch status {
	case http.StatusUnauthorized:
		return errors.New("the API refused the sign-in (401); check the client ID and secret")
	case http.StatusForbidden:
		return fmt.Errorf("the API refused this API client (403); its Role may not open %s, or the token carries no Organization", what)
	case http.StatusTooManyRequests:
		return errors.New("too many sessions are open (429); close one and try again")
	case http.StatusNotFound:
		return errors.New("the API has no such address (404)")
	}
	if len(body) > 200 {
		body = body[:200]
	}
	return fmt.Errorf("the API refused %s (%d): %s", what, status, body)
}

// Conn is a tunnel as a net.Conn. Read must be called from one goroutine at a
// time; Write and Close may be called from any.
type Conn struct {
	raw net.Conn
	br  *bufio.Reader
	fw  *frameWriter

	pending []byte
	readErr error

	stop      chan struct{}
	closeOnce sync.Once
}

func (c *Conn) pinger() {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			if err := c.fw.write(opPing, nil); err != nil {
				return
			}
		case <-c.stop:
			return
		}
	}
}

// Read returns the next bytes of the stream.
func (c *Conn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(c.pending) == 0 {
		if c.readErr != nil {
			return 0, c.readErr
		}
		f, err := readFrame(c.br)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				err = io.EOF
			}
			c.readErr = err
			return 0, err
		}
		switch f.opcode {
		case opText, opBinary, opContinuation:
			c.pending = f.payload
		case opPing:
			_ = c.fw.write(opPong, f.payload)
		case opClose:
			code, reason := parseClose(f.payload)
			_ = c.fw.write(opClose, f.payload[:min(len(f.payload), 2)])
			if code == 1000 || code == 1005 {
				c.readErr = io.EOF
			} else {
				c.readErr = &CloseError{Code: code, Reason: reason}
			}
		}
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

// maxWrite is the most one frame carries.
const maxWrite = 16 * 1024

// Write sends p as binary frames.
func (c *Conn) Write(p []byte) (int, error) {
	sent := 0
	for len(p) > 0 {
		n := min(len(p), maxWrite)
		if err := c.fw.write(opBinary, p[:n]); err != nil {
			return sent, err
		}
		sent += n
		p = p[n:]
	}
	return sent, nil
}

// Close says goodbye and closes the connection.
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.stop)
		_ = c.fw.write(opClose, closePayload(1000, ""))
		err = c.raw.Close()
	})
	return err
}

func (c *Conn) LocalAddr() net.Addr                { return c.raw.LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr               { return c.raw.RemoteAddr() }
func (c *Conn) SetDeadline(t time.Time) error      { return c.raw.SetDeadline(t) }
func (c *Conn) SetReadDeadline(t time.Time) error  { return c.raw.SetReadDeadline(t) }
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.raw.SetWriteDeadline(t) }
