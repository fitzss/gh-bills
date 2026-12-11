package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCmdWork_ValidFlow(t *testing.T) {
	items := []map[string]any{
		{"id": "1", "title": "Fix bug", "repo": "owner/repo", "status": "open", "reward": "5 Credits", "url": "https://github.com/owner/repo/issues/1"},
		{"id": "2", "title": "Add feature", "repo": "owner/repo", "status": "open", "reward": "", "url": ""},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/work.json" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"items": items})
	}))
	defer srv.Close()

	var out bytes.Buffer
	a := newApp()
	a.origin = srv.URL
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"work", "--json"})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (output: %s)", code, out.String())
	}
}

func TestCmdWork_InvalidRepo(t *testing.T) {
	var out bytes.Buffer
	a := newApp()
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"work", "--repo", "invalid"})
	if code != 2 {
		t.Fatalf("expected exit 2 for invalid repo, got %d", code)
	}
}

func TestCmdWork_InvalidLimit(t *testing.T) {
	var out bytes.Buffer
	a := newApp()
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"work", "--limit", "0"})
	if code != 2 {
		t.Fatalf("expected exit 2 for invalid limit, got %d", code)
	}
	code = a.main([]string{"work", "--limit", "101"})
	if code != 2 {
		t.Fatalf("expected exit 2 for limit > 100, got %d", code)
	}
}

func TestCmdWork_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	var out bytes.Buffer
	a := newApp()
	a.origin = srv.URL
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"work"})
	if code != 1 {
		t.Fatalf("expected exit 1 for HTTP 404, got %d", code)
	}
}

func TestCmdWork_RedirectRefused(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer srv.Close()

	var out bytes.Buffer
	a := newApp()
	a.origin = srv.URL
	a.stdout = &out
	a.stderr = &out
	code := a.main([]string{"work"})
	if code != 1 {
		t.Fatalf("expected exit 1 for redirect, got %d", code)
	}
}

func TestValidateRepoRef(t *testing.T) {
	cases := []struct {
		repo  string
		valid bool
	}{
		{"owner/repo", true},
		{"Owner-Name/repo.name", true},
		{"owner/repo_extra", true},
		{"invalid", false},
		{"owner/", false},
		{"/repo", false},
		{"own er/repo", false},
		{"owner/re po", false},
	}
	for _, c := range cases {
		err := validateRepoRef(c.repo)
		if c.valid && err != nil {
			t.Errorf("expected %q valid, got error %v", c.repo, err)
		}
		if !c.valid && err == nil {
			t.Errorf("expected %q invalid, got nil", c.repo)
		}
	}
}

func TestParseWorkItems(t *testing.T) {
	items, err := parseWorkItems([]any{
		map[string]any{"id": "1", "title": "T"},
	})
	if err != nil || len(items) != 1 || items[0].Title != "T" {
		t.Fatalf("array parse failed: %v %v", items, err)
	}

	items, err = parseWorkItems(map[string]any{
		"items": []any{map[string]any{"id": "2", "title": "U"}},
	})
	if err != nil || len(items) != 1 || items[0].ID != "2" {
		t.Fatalf("object parse failed: %v %v", items, err)
	}

	items, err = parseWorkItems(nil)
	if err != nil || items != nil {
		t.Fatalf("nil parse failed: %v %v", items, err)
	}

	_, err = parseWorkItems("not a list")
	if err == nil {
		t.Fatal("expected error for invalid response")
	}
}
