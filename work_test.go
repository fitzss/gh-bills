package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestWorkValidFlowsAndHostileSanitization(t *testing.T) {
	items := []map[string]any{
		{
			"bill_id":        "gbw_1111222233334444",
			"repo":           "fitzss/gh-bills",
			"number":         1,
			"title":          hostile,
			"url":            "https://github.com/fitzss/gh-bills/issues/1",
			"reward":         "5 Credits",
			"reward_credits": 5,
			"ecosystem":      "go",
		},
		{
			"bill_id":        "gbw_5555666677778888",
			"repo":           "jqlang/jq",
			"number":         3128,
			"title":          "Fix destructuring expression",
			"url":            "https://github.com/jqlang/jq/issues/3128",
			"reward":         "10 Credits",
			"reward_credits": 10,
			"ecosystem":      "c",
		},
		{
			"bill_id":        "gbw_9999aaaabbbbcccc",
			"repo":           "fitzss/gh-bills",
			"number":         2,
			"title":          "Second gh-bills task",
			"url":            "https://github.com/fitzss/gh-bills/issues/2",
			"reward_credits": 8,
		},
	}
	body := mustJSON(t, map[string]any{
		"protocol": "gitbills-work-feed/1",
		"count":    len(items),
		"items":    items,
	})

	cases := []struct {
		name      string
		args      []string
		wantParts []string
		lackParts []string
		wantJSON  bool
	}{
		{
			name:      "default terminal list sanitizes hostile title",
			args:      []string{"work"},
			wantParts: []string{"GitBills work (3 open):", "fitzss/gh-bills#1 [5 Credits]", "jqlang/jq#3128 [10 Credits]", "fitzss/gh-bills#2 [8 Credits]"},
			lackParts: []string{"\x1b["},
		},
		{
			name:      "repo filter and limit",
			args:      []string{"work", "--repo", "Fitzss/GH-Bills", "--limit", "1"},
			wantParts: []string{"GitBills work for fitzss/gh-bills (1 open):", "fitzss/gh-bills#1"},
			lackParts: []string{"jqlang/jq#3128", "fitzss/gh-bills#2"},
		},
		{
			name:      "json output with repo filter",
			args:      []string{"work", "--repo", "jqlang/jq", "--json"},
			wantParts: []string{`"protocol": "gitbills-work-feed/1"`, `"repo": "jqlang/jq"`, `"count": 1`},
			lackParts: []string{"fitzss/gh-bills"},
			wantJSON:  true,
		},
		{
			name:      "help exits 0 without network",
			args:      []string{"work", "--help"},
			wantParts: []string{"Usage: gh bills work"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.json("GET /work.json", 200, body)
			code := w.main(tc.args...)
			if code != 0 {
				t.Fatalf("code=%d stderr=%q stdout=%q", code, w.err.String(), w.out.String())
			}
			out := w.out.String()
			assertSafeTerminal(t, out)
			if tc.wantJSON {
				assertASCII(t, out)
				var parsed map[string]any
				if err := json.Unmarshal([]byte(out), &parsed); err != nil {
					t.Fatalf("invalid json: %v\n%s", err, out)
				}
			}
			contains(t, out, tc.wantParts...)
			lacks(t, out, tc.lackParts...)
		})
	}
}

func TestWorkOriginFlagOverride(t *testing.T) {
	w := newWorld(t)
	custom := newFake(t)
	custom.json("GET /work.json", 200, mustJSON(t, map[string]any{
		"protocol": "gitbills-work-feed/1",
		"items": []map[string]any{
			{"repo": "fitzss/gh-bills", "number": 7, "title": "From custom origin", "reward_credits": 5},
		},
	}))

	code := w.main("work", "--origin", custom.URL)
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, w.err.String())
	}
	if w.origin.count("/work.json") != 0 {
		t.Fatalf("default origin should not be called when --origin is set")
	}
	if custom.count("/work.json") != 1 {
		t.Fatalf("custom origin requests=%d, want 1", custom.count("/work.json"))
	}
	contains(t, w.out.String(), "fitzss/gh-bills#7 [5 Credits] From custom origin")
}

func TestWorkInvalidArgsDoNotTouchNetwork(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"bad repo", []string{"work", "--repo", "not-a-repo"}, "not a repository"},
		{"limit zero", []string{"work", "--limit", "0"}, "--limit must be a whole number from 1 to 100"},
		{"limit over max", []string{"work", "--limit", "101"}, "--limit must be a whole number from 1 to 100"},
		{"limit non numeric", []string{"work", "--limit", "abc"}, "--limit must be a whole number from 1 to 100"},
		{"bad origin", []string{"work", "--origin", "http://evil.example"}, "--origin must be https://"},
		{"unexpected positional", []string{"work", "fitzss/gh-bills"}, "unexpected argument"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			code := w.main(tc.args...)
			if code != 2 {
				t.Fatalf("code=%d want 2 stderr=%q", code, w.err.String())
			}
			contains(t, w.err.String(), tc.want)
			if len(w.origin.requests()) != 0 {
				t.Fatalf("network touched on invalid args: %d requests", len(w.origin.requests()))
			}
		})
	}
}

func TestWorkHTTPErrorsAndRedirectRefusal(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{
			name: "http 404",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"missing"}`))
			},
			wantErr: "HTTP 404",
		},
		{
			name: "http 409",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":"conflict"}`))
			},
			wantErr: "HTTP 409",
		},
		{
			name: "redirect refused",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/other", http.StatusFound)
			},
			wantErr: "redirect (HTTP 302)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.handle("GET /work.json", tc.handler)
			code := w.main("work")
			if code != 1 {
				t.Fatalf("code=%d want 1 stderr=%q", code, w.err.String())
			}
			contains(t, w.err.String(), tc.wantErr)
		})
	}
}

func TestSelfVouchValidFlows(t *testing.T) {
	txHex := "0123456789abcdef0123456789abcdef"
	respBody := mustJSON(t, map[string]any{
		"ok":             true,
		"self_vouch_id":  "gbsv_aabbccddeeff0011",
		"tx_url":         "https://gitbills.com/tx/" + txHex,
		"comment_line":   "GitBills-Clearing-Tx: " + txHex,
		"pr_ref":         "fitzss/gh-bills#1",
		"clearing_tx_id": txHex,
		"github_login":   "foredstudio",
	})

	cases := []struct {
		name       string
		args       []string
		wantHandle string
		wantJSON   bool
	}{
		{
			name: "terminal output without handle",
			args: []string{"self-vouch", "Fitzss/GH-Bills#1", "--tx", txHex, "--login", "@foredstudio"},
		},
		{
			name:       "json output with handle",
			args:       []string{"self-vouch", "https://github.com/fitzss/gh-bills/pull/1", "--tx", txHex, "--login", "foredstudio", "--handle", "@oleg-agent", "--json"},
			wantHandle: "oleg-agent",
			wantJSON:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.env["GH_TOKEN"] = "ghp_secret_must_never_go_to_gitbills"
			w.origin.json("POST /pilot/v1/gitbills/self-vouch", 200, respBody)

			code := w.main(tc.args...)
			if code != 0 {
				t.Fatalf("code=%d stderr=%q stdout=%q", code, w.err.String(), w.out.String())
			}
			reqs := w.origin.requests()
			if len(reqs) != 1 {
				t.Fatalf("requests=%d want 1", len(reqs))
			}
			if reqs[0].Method != "POST" || reqs[0].URL.Path != "/pilot/v1/gitbills/self-vouch" {
				t.Fatalf("unexpected request: %s %s", reqs[0].Method, reqs[0].URL.Path)
			}
			if reqs[0].Header.Get("Authorization") != "" {
				t.Fatalf("Authorization header leaked to gitbills origin")
			}

			var sent map[string]any
			if err := json.Unmarshal([]byte(w.origin.bodies[0]), &sent); err != nil {
				t.Fatalf("sent body not JSON: %v", err)
			}
			if sent["pr_ref"] != "fitzss/gh-bills#1" || sent["clearing_tx_id"] != txHex || sent["github_login"] != "foredstudio" {
				t.Fatalf("unexpected payload: %+v", sent)
			}
			if tc.wantHandle != "" && sent["handle"] != tc.wantHandle {
				t.Fatalf("handle=%v want %q", sent["handle"], tc.wantHandle)
			}

			out := w.out.String()
			assertSafeTerminal(t, out)
			if tc.wantJSON {
				assertASCII(t, out)
				contains(t, out, `"self_vouch_id": "gbsv_aabbccddeeff0011"`, `"tx_url": "https://gitbills.com/tx/`+txHex+`"`)
			} else {
				contains(t, out,
					"Self-vouch verified for fitzss/gh-bills#1",
					"self_vouch_id: gbsv_aabbccddeeff0011",
					"tx_url: https://gitbills.com/tx/"+txHex,
					"GitBills-Clearing-Tx: "+txHex,
				)
			}
		})
	}
}

func TestSelfVouchInvalidArgsDoNotTouchNetwork(t *testing.T) {
	validTx := "abcdef0123456789"
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing pr ref", []string{"self-vouch", "--tx", validTx, "--login", "alice"}, "usage: gh bills self-vouch"},
		{"bad pr ref", []string{"self-vouch", "not-a-pr", "--tx", validTx, "--login", "alice"}, "name the pull request"},
		{"missing tx", []string{"self-vouch", "fitzss/gh-bills#1", "--login", "alice"}, "--tx is required"},
		{"tx too short", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "abc1234", "--login", "alice"}, "8 to 64 lowercase hexadecimal"},
		{"tx uppercase rejected", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "ABCDEF0123456789", "--login", "alice"}, "8 to 64 lowercase hexadecimal"},
		{"tx non hex rejected", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "zzzzzzzz1234", "--login", "alice"}, "8 to 64 lowercase hexadecimal"},
		{"missing login", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", validTx}, "--login is required"},
		{"bad login", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", validTx, "--login", "-bad-"}, "GitHub login"},
		{"bad handle", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", validTx, "--login", "alice", "--handle", "BAD!"}, "--handle must be"},
		{"bad origin", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", validTx, "--login", "alice", "--origin", "http://evil.example"}, "--origin must be https://"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			code := w.main(tc.args...)
			if code != 2 {
				t.Fatalf("code=%d want 2 stderr=%q", code, w.err.String())
			}
			contains(t, w.err.String(), tc.want)
			if len(w.origin.requests()) != 0 {
				t.Fatalf("network touched on invalid args: %d requests", len(w.origin.requests()))
			}
		})
	}
}

func TestSelfVouchHTTPErrorsAndRedirectRefusal(t *testing.T) {
	validTx := "abcdef0123456789"
	cases := []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{
			name: "http 404",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"not_found"}`))
			},
			wantErr: "HTTP 404",
		},
		{
			name: "http 409 conflict",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":"already_vouched"}`))
			},
			wantErr: "HTTP 409",
		},
		{
			name: "redirect refused",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
			},
			wantErr: "redirect (HTTP 307)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.handle("POST /pilot/v1/gitbills/self-vouch", tc.handler)
			code := w.main("self-vouch", "fitzss/gh-bills#1", "--tx", validTx, "--login", "foredstudio")
			if code != 1 {
				t.Fatalf("code=%d want 1 stderr=%q", code, w.err.String())
			}
			contains(t, w.err.String(), tc.wantErr)
		})
	}
}
