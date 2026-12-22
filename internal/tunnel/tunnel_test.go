package tunnel

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// serverFrame is an unmasked server frame.
func serverFrame(opcode byte, payload []byte) []byte {
	return append([]byte{0x80 | opcode, byte(len(payload))}, payload...)
}

func TestDialCarriesBytesBothWaysAndReportsTheClose(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/servers/0193aaaa-0000-0000-0000-000000000000/tunnel" || r.URL.Query().Get("port") != "22" {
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
		rw.Write(serverFrame(opBinary, []byte("hello")))
		rw.Flush()
		f, err := readFrame(bufio.NewReader(rw))
		if err != nil || f.opcode != opBinary {
			return
		}
		rw.Write(serverFrame(opBinary, f.payload))
		rw.Write(serverFrame(opClose, closePayload(4502, "The Server did not answer.")))
		rw.Flush()
	}))
	defer srv.Close()

	conn, err := Dial(context.Background(), srv.URL, "0193aaaa-0000-0000-0000-000000000000", 22, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("read %q, %v", buf, err)
	}
	if _, err := conn.Write([]byte("ping!")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping!" {
		t.Fatalf("echo %q, %v", buf, err)
	}
	var ce *CloseError
	if _, err := conn.Read(buf); !errors.As(err, &ce) || ce.Code != 4502 {
		t.Fatalf("want a CloseError 4502, got %v", err)
	}
}

func TestDialRefusalIsWorded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()
	if _, err := Dial(context.Background(), srv.URL, "x", 22, "tok"); err == nil {
		t.Fatal("a 403 must be an error")
	}
}

func TestResolvedFillsTheDefaults(t *testing.T) {
	c, err := Config{ClientID: "a", ClientSecret: "b"}.Resolved()
	if err != nil {
		t.Fatal(err)
	}
	if c.Endpoint != DefaultEndpoint || c.TokenURL != DefaultTokenURL {
		t.Fatalf("got %+v", c)
	}
	if _, err := (Config{ClientID: "a"}).Resolved(); err == nil {
		t.Fatal("a missing secret must be an error")
	}
}
