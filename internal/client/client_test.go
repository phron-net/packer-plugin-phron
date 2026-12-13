package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConfigDefaultsAndRequiredFields(t *testing.T) {
	if _, err := (Settings{ClientSecret: "s"}).config(); err == nil {
		t.Fatal("a missing client ID must be refused")
	}
	if _, err := (Settings{ClientID: "i"}).config(); err == nil {
		t.Fatal("a missing client secret must be refused")
	}
	c, err := Settings{ClientID: "i", ClientSecret: "s", Endpoint: "https://x.example/"}.config()
	if err != nil {
		t.Fatal(err)
	}
	if c.TokenURL != "https://api.phron.net/oauth/token" || c.Endpoint != "https://x.example" {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestTokenSourceSignsInOnceWithNoScope(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		id, secret, ok := r.BasicAuth()
		if !ok || id != "i" || secret != "s" {
			t.Errorf("basic auth: %q %q %v", id, secret, ok)
		}
		if r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Has("scope") {
			t.Errorf("form: %v", r.PostForm)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok","token_type":"Bearer","expires_in":3600}`))
	}))
	defer srv.Close()
	cfg, err := Settings{ClientID: "i", ClientSecret: "s", TokenURL: srv.URL}.config()
	if err != nil {
		t.Fatal(err)
	}
	ts := &tokenSource{cfg: cfg}
	for range 2 {
		tok, err := ts.token(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if tok != "tok" {
			t.Fatalf("token: %q", tok)
		}
	}
	if calls != 1 {
		t.Fatalf("a valid token must be reused; the endpoint was called %d times", calls)
	}
}
