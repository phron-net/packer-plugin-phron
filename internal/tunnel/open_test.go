package tunnel

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Open dials the path it is given, and the session's bytes and close reason
// come through the Conn as they do for a tunnel.
func TestOpenDialsThePathAndCarriesTheBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/servers/abc/console" || r.URL.RawQuery != "" {
			http.Error(w, "wrong path", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
			acceptKey(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n")
		rw.Write(serverFrame(opBinary, []byte("login: ")))
		rw.Write(serverFrame(opClose, closePayload(1000, "")))
		rw.Flush()
	}))
	defer srv.Close()

	conn, err := Open(context.Background(), srv.URL, "/servers/abc/console", nil, "tok", "the serial console")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	got, err := io.ReadAll(conn)
	if err != nil || string(got) != "login: " {
		t.Fatalf("read %q, %v; want the bytes and a normal end", got, err)
	}
}

// A refusal names the session it was for.
func TestOpenRefusalNamesTheSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()

	_, err := Open(context.Background(), srv.URL, "/servers/abc/vnc", nil, "tok", "the screen")
	if err == nil || !strings.Contains(err.Error(), "its Role may not open the screen") {
		t.Fatalf("err %v; want the refusal to name the screen", err)
	}
}
