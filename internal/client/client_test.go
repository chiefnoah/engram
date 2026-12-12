package client_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"engram/internal/client"
	"engram/internal/protocol"
)

func TestClientTLSAndURLPolicy(t *testing.T) {
	allowed := []struct {
		url  string
		mode client.TLSMode
	}{
		{"https://engram.example.com", client.TLSStrict},
		{"http://127.0.0.1:8420", client.TLSStrict},
		{"http://localhost:8420", client.TLSStrict},
		{"http://[::1]:8420", client.TLSStrict},
		{"http://engram.example.com", client.TLSAllowInsecure},
	}

	for _, tc := range allowed {
		if _, err := client.New(client.Options{BaseURL: tc.url, Token: "tok", TLSMode: tc.mode}); err != nil {
			t.Fatalf("expected %s (mode %d) allowed, got %v", tc.url, tc.mode, err)
		}
	}

	rejected := []client.Options{
		{BaseURL: "", Token: "tok"},
		{BaseURL: "https://engram.example.com", Token: ""},
		{BaseURL: "ftp://engram.example.com", Token: "tok"},
		{BaseURL: "http://engram.example.com", Token: "tok", TLSMode: client.TLSStrict},
		{BaseURL: "http://10.0.0.5:8420", Token: "tok", TLSMode: client.TLSStrict},
	}

	for _, opts := range rejected {
		if _, err := client.New(opts); err == nil {
			t.Fatalf("expected options %+v rejected", opts)
		}
	}
}

func TestClientRefusesRedirects(t *testing.T) {
	targetHit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	c, err := client.New(client.Options{
		BaseURL: redirector.URL,
		Token:   "secret-token",
		TLSMode: client.TLSStrict,
	})
	if err != nil {
		t.Fatalf("client.New failed: %v", err)
	}

	_, err = c.Init(context.Background(), protocol.InitRequest{Namespace: "/default"})
	if err == nil {
		t.Fatal("expected redirect response to return an API error")
	}
	if targetHit {
		t.Fatal("client followed HTTP redirect and leaked request")
	}
}
