package socks

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"

	"golang.org/x/net/proxy"
)

func TestConnectGoesThroughTheDialFunc(t *testing.T) {
	var mu sync.Mutex
	var gotHost string
	var gotPort int
	srv, err := Listen(func(ctx context.Context, host string, port int) (net.Conn, error) {
		mu.Lock()
		gotHost, gotPort = host, port
		mu.Unlock()
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			_, _ = io.Copy(b, b) // echo
		}()
		return a, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	host, port := srv.Addr()
	d, err := proxy.SOCKS5("tcp", net.JoinHostPort(host, itoa(port)), nil, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"[2a01:4f8:1:2::10]:22", "192.0.2.7:22", "server.example:2222"} {
		c, err := d.Dial("tcp", target)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if _, err := c.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 4)
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
			t.Fatalf("%s: echo %q, %v", target, buf, err)
		}
		c.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	if gotHost != "server.example" || gotPort != 2222 {
		t.Fatalf("last dial = %s:%d", gotHost, gotPort)
	}
}

func TestADialFailureIsAHostUnreachableReply(t *testing.T) {
	srv, err := Listen(func(ctx context.Context, host string, port int) (net.Conn, error) {
		return nil, io.ErrClosedPipe
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	host, port := srv.Addr()
	d, _ := proxy.SOCKS5("tcp", net.JoinHostPort(host, itoa(port)), nil, proxy.Direct)
	if _, err := d.Dial("tcp", "192.0.2.7:22"); err == nil {
		t.Fatal("a failed dial must reach the client as an error")
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
