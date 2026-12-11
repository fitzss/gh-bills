package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCmdSelfVouch_ValidFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pilot/v1/gitbills/self-vouch" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Method != "POST" {
			t.Errorf("expected POST, got %s", r.Method)
		}
		var payload map[string]string
		json.NewDecoder(r.Body).Decode(&payload)
		if payload["pr_ref"] != "owner/repo#1" {
			t.Errorf("unexpected pr_ref %q", payload["pr_ref"])
		}
		if payload["clearing_tx_id"] != "abc123def456" {
			t.Errorf("unexpected tx %q", payload["clearing_tx_id"])
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"self_vouch_id": "sv_123",
			"tx_url":        "https://gitbills.com/tx/sv_123",
		})
	}))
	defer srv.Close()

	var out bytes.Buffer
	a := newApp()
	a.origin = srv.URL
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"self-vouch", "owner/repo#1", "--tx", "abc123def456", "--login", "octocat", "--json"})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (output: %s)", code, out.String())
	}
}

func TestCmdSelfVouch_InvalidPrRef(t *testing.T) {
	var out bytes.Buffer
	a := newApp()
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"self-vouch", "invalid", "--tx", "abc123def456", "--login", "octocat"})
	if code != 2 {
		t.Fatalf("expected exit 2 for invalid pr_ref, got %d", code)
	}
}

func TestCmdSelfVouch_InvalidTx(t *testing.T) {
	var out bytes.Buffer
	a := newApp()
	a.stdout = &out
	a.stderr = &out
	// Too short
	code := a.main([]string{"self-vouch", "owner/repo#1", "--tx", "abc", "--login", "octocat"})
	if code != 2 {
		t.Fatalf("expected exit 2 for short tx, got %d", code)
	}
	// Uppercase
	code = a.main([]string{"self-vouch", "owner/repo#1", "--tx", "ABC123DEF456", "--login", "octocat"})
	if code != 2 {
		t.Fatalf("expected exit 2 for uppercase tx, got %d", code)
	}
	// Too long (65 chars)
	code = a.main([]string{"self-vouch", "owner/repo#1", "--tx", "abc123def456abc123def456abc123def456abc123def456abc123def45", "--login", "octocat"})
	if code != 2 {
		t.Fatalf("expected exit 2 for long tx, got %d", code)
	}
}

func TestCmdSelfVouch_InvalidLogin(t *testing.T) {
	var out bytes.Buffer
	a := newApp()
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"self-vouch", "owner/repo#1", "--tx", "abc123def456", "--login", "-invalid"})
	if code != 2 {
		t.Fatalf("expected exit 2 for invalid login, got %d", code)
	}
}

func TestCmdSelfVouch_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer srv.Close()

	var out bytes.Buffer
	a := newApp()
	a.origin = srv.URL
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"self-vouch", "owner/repo#1", "--tx", "abc123def456", "--login", "octocat"})
	if code != 1 {
		t.Fatalf("expected exit 1 for HTTP 409, got %d", code)
	}
}

func TestValidateOriginURL(t *testing.T) {
	cases := []struct {
		origin string
		valid  bool
	}{
		{"https://gitbills.com", true},
		{"http://127.0.0.1:8080", true},
		{"", false},
		{"ftp://example.com", false},
		{"gitbills.com", false},
	}
	for _, c := range cases {
		err := validateOriginURL(c.origin)
		if c.valid && err != nil {
			t.Errorf("expected %q valid, got error %v", c.origin, err)
		}
		if !c.valid && err == nil {
			t.Errorf("expected %q invalid, got nil", c.origin)
		}
	}
}
