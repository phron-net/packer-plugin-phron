package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResolvedDefaultsAndRequiredFields(t *testing.T) {
	if _, err := (Settings{ClientSecret: "s"}).resolved(); err == nil {
		t.Fatal("a missing client ID must be refused")
	}
	if _, err := (Settings{ClientID: "i"}).resolved(); err == nil {
		t.Fatal("a missing client secret must be refused")
	}
	s, err := Settings{ClientID: "i", ClientSecret: "s", Endpoint: "https://x.example/"}.resolved()
	if err != nil {
		t.Fatal(err)
	}
	if s.TokenURL != "https://api.phron.net/oauth/token" || s.Endpoint != "https://x.example" {
		t.Fatalf("defaults: %+v", s)
	}
}

func TestFetchTokenSendsNoScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	tok, err := fetchToken(context.Background(), Settings{ClientID: "i", ClientSecret: "s", TokenURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "tok" || tok.Expiry.IsZero() {
		t.Fatalf("token: %+v", tok)
	}
}
