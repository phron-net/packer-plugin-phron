package tunnel

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// viaProxy makes Dial use proxy for every endpoint until the test ends.
func viaProxy(t *testing.T, proxy string) {
	t.Helper()
	old := proxyFor
	t.Cleanup(func() { proxyFor = old })
	proxyFor = func(*http.Request) (*url.URL, error) { return url.Parse(proxy) }
}

// fakeProxy is an HTTP proxy that accepts CONNECT only. It records the
// requests it saw and answers refuse (200 when zero) before it tunnels.
type fakeProxy struct {
	ln      net.Listener
	refuse  int
	got     chan *http.Request
	tunnels atomic.Int32
}

func newFakeProxy(t *testing.T, refuse int) *fakeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProxy{ln: ln, refuse: refuse, got: make(chan *http.Request, 4)}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *fakeProxy) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	p.got <- req
	if p.refuse != 0 {
		io.WriteString(c, "HTTP/1.1 "+strconv.Itoa(p.refuse)+" "+http.StatusText(p.refuse)+"\r\nContent-Length: 0\r\n\r\n")
		return
	}
	up, err := net.Dial("tcp", req.Host)
	if err != nil {
		io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer up.Close()
	io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
	p.tunnels.Add(1)
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, br); done <- struct{}{} }()
	go func() { io.Copy(c, up); done <- struct{}{} }()
	<-done
}

// wsServer upgrades and sends one binary frame "hello", then closes normally.
func wsServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
			acceptKey(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n")
		rw.Write(serverFrame(opBinary, []byte("hello")))
		rw.Write(serverFrame(opClose, closePayload(1000, "")))
		rw.Flush()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDialConnectsThroughAnHTTPProxyWithBasicAuth(t *testing.T) {
	srv := wsServer(t)
	p := newFakeProxy(t, 0)
	viaProxy(t, "http://user:p%40ss@"+p.ln.Addr().String())

	conn, err := Dial(context.Background(), srv.URL, "x", 22, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("read %q, %v", buf, err)
	}
	req := <-p.got
	if req.Method != http.MethodConnect || req.Host != strings.TrimPrefix(srv.URL, "http://") {
		t.Fatalf("the proxy saw %s %s", req.Method, req.Host)
	}
	if req.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwQHNz" {
		t.Fatalf("Proxy-Authorization = %q", req.Header.Get("Proxy-Authorization"))
	}
	if p.tunnels.Load() != 1 {
		t.Fatalf("tunnels = %d", p.tunnels.Load())
	}
}

func TestDialGoesDirectWhenNoProxyApplies(t *testing.T) {
	srv := wsServer(t)
	p := newFakeProxy(t, 0)
	old := proxyFor
	t.Cleanup(func() { proxyFor = old })
	proxyFor = func(*http.Request) (*url.URL, error) { return nil, nil }

	conn, err := Dial(context.Background(), srv.URL, "x", 22, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("read %q, %v", buf, err)
	}
	select {
	case <-p.got:
		t.Fatal("the proxy must not be used")
	default:
	}
}

func TestDialWordsAProxyRefusal(t *testing.T) {
	srv := wsServer(t)
	p := newFakeProxy(t, http.StatusProxyAuthRequired)
	viaProxy(t, "http://"+p.ln.Addr().String())
	_, err := Dial(context.Background(), srv.URL, "x", 22, "tok")
	if err == nil || !strings.Contains(err.Error(), "407") {
		t.Fatalf("want a 407 refusal, got %v", err)
	}
}

func TestDialRejectsAnUnsupportedProxyScheme(t *testing.T) {
	srv := wsServer(t)
	viaProxy(t, "socks5://127.0.0.1:1080")
	_, err := Dial(context.Background(), srv.URL, "x", 22, "tok")
	if err == nil || !strings.Contains(err.Error(), "socks5") || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("want an unsupported-scheme error, got %v", err)
	}
}
