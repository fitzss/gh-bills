package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRequestsRefuseRedirects(t *testing.T) {
	h := newHarness(t)
	target := newFake(t)
	target.json("/landing", 200, `{"ok":true}`)
	src := newFake(t)
	src.handle("/hop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/landing", http.StatusFound)
	})
	_, err := h.app().do("GET", src.URL+"/hop", nil, nil, 5*time.Second, maxBody)
	if errCode(err) != "redirect_refused" || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("redirect: %v", err)
	}
	if n := len(target.requests()); n != 0 {
		t.Fatalf("the redirect target was contacted %d time(s)", n)
	}
}

func TestRequestsCapTheBody(t *testing.T) {
	h := newHarness(t)
	f := newFake(t)
	big := strings.Repeat("x", int(maxBody)+1)
	f.handle("/sized", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(big)) })
	f.handle("/streamed", func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < 3; i++ {
			_, _ = w.Write([]byte(strings.Repeat("y", 1<<20)))
			w.(http.Flusher).Flush()
		}
	})
	f.json("/exact", 200, `"`+strings.Repeat("z", int(maxBody)-2)+`"`)
	a := h.app()
	for _, p := range []string{"/sized", "/streamed"} {
		if _, err := a.do("GET", f.URL+p, nil, nil, 5*time.Second, maxBody); errCode(err) != "response_too_large" {
			t.Fatalf("%s: %v", p, err)
		}
	}
	r, err := a.do("GET", f.URL+"/exact", nil, nil, 5*time.Second, maxBody)
	if err != nil || r.json == nil {
		t.Fatalf("a body of exactly the cap must be read: %v", err)
	}
}

func TestRequestsTimeOut(t *testing.T) {
	h := newHarness(t)
	f := newFake(t)
	release := make(chan struct{})
	defer close(release)
	f.handle("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	start := time.Now()
	_, err := h.app().do("GET", f.URL+"/slow", nil, nil, 200*time.Millisecond, maxBody)
	if errCode(err) != "timeout" {
		t.Fatalf("timeout: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("the deadline was not kept")
	}
}

func TestRequestsRefuseUnsafeURLs(t *testing.T) {
	a := newHarness(t).app()
	for _, u := range []string{"http://example.com/x", "file:///etc/passwd", "https://user:pw@example.com/", "ftp://x/"} {
		if _, err := a.do("GET", u, nil, nil, time.Second, maxBody); errCode(err) != "invalid_url" {
			t.Fatalf("%s: %v", u, err)
		}
	}
}

func TestDecodeJSONTakesExactlyOneValue(t *testing.T) {
	if decodeJSON([]byte(`{"a":1} {"b":2}`)) != nil || decodeJSON([]byte(`{"a":1} x`)) != nil || decodeJSON([]byte(bom+"{}")) != nil {
		t.Fatal("trailing data or a BOM must not decode")
	}
	if n, ok := safeInt(asObj(decodeJSON([]byte(` {"a": 9007199254740991} `)))["a"]); !ok || n != maxSafeInt {
		t.Fatal("safe integer")
	}
	for _, s := range []string{`9007199254740992`, `1.5`, `1e400`, `"7"`} {
		if _, ok := safeInt(decodeJSON([]byte(s))); ok {
			t.Fatalf("safeInt(%s) accepted", s)
		}
	}
	if n, ok := safeInt(decodeJSON([]byte(`2e3`))); !ok || n != 2000 {
		t.Fatal("a whole number in exponent form")
	}
}

// The token goes to the GitHub API and nowhere else; every request names gh-bills.
func TestTokenReachesOnlyTheGitHubAPI(t *testing.T) {
	w := newWorld(t)
	w.env["GH_TOKEN"] = "gho_testvalue"
	w.api.json("/search/issues", 200, `{"total_count":0,"incomplete_results":false,"items":[]}`)
	w.origin.json("/contributors/octo", 200, `{"protocol":"gitbills-standing/1","stats":{}}`)
	if code := w.main("standing", "octo"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	if len(w.api.requests()) != 3 || len(w.origin.requests()) != 1 {
		t.Fatalf("requests: api %d, origin %d", len(w.api.requests()), len(w.origin.requests()))
	}
	for _, r := range w.api.requests() {
		if r.Header.Get("Authorization") != "Bearer gho_testvalue" || r.Header.Get("User-Agent") != "gh-bills/"+version {
			t.Fatalf("api headers: %v", r.Header)
		}
	}
	for _, r := range w.origin.requests() {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatalf("the origin received a credential: %v", r.Header)
		}
	}
	if len(w.askedHosts) != 0 {
		t.Fatal("gh auth token must not run when GH_TOKEN is set")
	}
}

func TestGhTokenIsNeverAskedForLoopbackAPIs(t *testing.T) {
	w := newWorld(t)
	w.api.json("/search/issues", 200, `{"total_count":0,"items":[]}`)
	if code := w.main("standing", "octo"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	if len(w.askedHosts) != 0 {
		t.Fatalf("gh auth token was asked for %v", w.askedHosts)
	}
	for _, r := range w.api.requests() {
		if r.Header.Get("Authorization") != "" {
			t.Fatal("no token was set, yet one was sent")
		}
	}
}

func TestBadOriginEnvironmentFallsBackWithANote(t *testing.T) {
	h := newHarness(t)
	h.env["GITBILLS_ORIGIN"] = "http://evil.example"
	h.env["GITBILLS_GITHUB_API"] = "http://evil.example"
	if code := h.main("url", "octo/repo"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if strings.TrimSpace(h.out.String()) != "https://gitbills.com/octo/repo" {
		t.Fatalf("url: %q", h.out.String())
	}
	contains(t, h.err.String(), "GITBILLS_ORIGIN is not", "using https://gitbills.com")
	lacks(t, h.err.String(), "evil.example")
}
