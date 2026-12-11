package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const workFeedJSON = `{"protocol":"gitbills-work-feed/1","total_open":3,"count":3,"items":[
{"repo":"fitzss/gh-bills","number":1,"title":"Add work and self-vouch commands","url":"https://github.com/fitzss/gh-bills/issues/1","reward":"5 Credits","reward_credits":5,"acceptance_cmd":"go test -v ./...","ecosystem":"go","labels":["bounty","help wanted"]},
{"repo":"octo/repo","number":7,"title":"Fix the parser","url":"https://evil.example/octo/repo/issues/7","reward":"10 Credits","acceptance_cmd":"make check"},
{"repo":"not a repo","number":9,"title":"dropped: bad repository"},
{"repo":"octo/other","number":0,"title":"dropped: bad number"}
]}`

func TestWorkListsTheFeed(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
		lack []string
	}{
		{"all", []string{"work"}, []string{"2 open work bill(s)", "fitzss/gh-bills#1 [5 Credits] Add work and self-vouch commands",
			"https://github.com/fitzss/gh-bills/issues/1", "acceptance: go test -v ./...", "octo/repo#7 [10 Credits] Fix the parser",
			"https://github.com/octo/repo/issues/7"}, []string{"evil.example", "dropped"}},
		{"repo filter", []string{"work", "--repo", "FitzSS/GH-Bills"}, []string{"1 open work bill(s) in fitzss/gh-bills", "fitzss/gh-bills#1"},
			[]string{"octo/repo#7"}},
		{"limit", []string{"work", "--limit", "1"}, []string{"1 open work bill(s)", "fitzss/gh-bills#1"}, []string{"octo/repo#7"}},
		{"limit at the cap", []string{"work", "--limit=100"}, []string{"2 open work bill(s)"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.json("GET /work.json", 200, workFeedJSON)
			if code := w.main(c.args...); code != 0 {
				t.Fatalf("exit %d: %s", code, w.err.String())
			}
			contains(t, w.out.String(), c.want...)
			lacks(t, w.out.String(), c.lack...)
			assertSafeTerminal(t, w.out.String())
			if len(w.origin.requests()) != 1 || w.origin.requests()[0].Method != "GET" ||
				w.origin.requests()[0].URL.Path != "/work.json" {
				t.Fatalf("requests: %v", w.origin.requests())
			}
			if w.origin.requests()[0].Header.Get("Authorization") != "" {
				t.Fatal("the origin received a credential")
			}
		})
	}
}

func TestWorkJSONIsTheCheckedFeed(t *testing.T) {
	w := newWorld(t)
	w.origin.json("GET /work.json", 200, workFeedJSON)
	if code := w.main("work", "--repo", "octo/repo", "--json"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	assertASCII(t, w.out.String())
	var feed workFeed
	if err := json.Unmarshal([]byte(w.out.String()), &feed); err != nil {
		t.Fatal(err)
	}
	if feed.Protocol != "gitbills-work-feed/1" || feed.Count != 1 || len(feed.Items) != 1 ||
		feed.Items[0].Repo != "octo/repo" || feed.Items[0].Number != 7 ||
		feed.Items[0].URL != "https://github.com/octo/repo/issues/7" || feed.TotalOpen == nil || *feed.TotalOpen != 3 {
		t.Fatalf("feed: %+v", feed)
	}
}

func TestWorkValidatesLocallyBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"repo without owner", []string{"work", "--repo", "gh-bills"}, "not a repository"},
		{"repo with a path", []string{"work", "--repo", "a/b/c"}, "not a repository"},
		{"limit zero", []string{"work", "--limit", "0"}, "--limit must be 1 to 100"},
		{"limit over the cap", []string{"work", "--limit", "101"}, "--limit must be 1 to 100"},
		{"limit not a number", []string{"work", "--limit", "many"}, "--limit must be 1 to 100"},
		{"limit negative", []string{"work", "--limit=-1"}, "--limit must be 1 to 100"},
		{"origin with a path", []string{"work", "--origin", "https://gitbills.com/work"}, "--origin must be"},
		{"origin plain http", []string{"work", "--origin", "http://gitbills.com"}, "--origin must be"},
		{"origin with credentials", []string{"work", "--origin", "https://user:pw@gitbills.com"}, "--origin must be"},
		{"positional repository", []string{"work", "fitzss/gh-bills"}, "unexpected argument"},
		{"unknown option", []string{"work", "--all"}, "unknown option"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.json("GET /work.json", 200, workFeedJSON)
			if code := w.main(c.args...); code != 2 {
				t.Fatalf("exit %d, want 2: %s", code, w.err.String())
			}
			contains(t, w.err.String(), c.want)
			if len(w.origin.requests()) != 0 || len(w.api.requests()) != 0 {
				t.Fatal("invalid local input must make zero network calls")
			}
		})
	}
}

func TestWorkOriginFlagOverridesTheEnvironment(t *testing.T) {
	w := newWorld(t)
	other := newFake(t)
	other.json("GET /work.json", 200, `{"items":[]}`)
	w.origin.json("GET /work.json", 200, workFeedJSON)
	if code := w.main("work", "--origin", other.URL); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	contains(t, w.out.String(), "0 open work bill(s)", "none open right now")
	if len(other.requests()) != 1 || len(w.origin.requests()) != 0 {
		t.Fatalf("other %d, origin %d", len(other.requests()), len(w.origin.requests()))
	}
}

func TestWorkRemoteFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"not found", 404, `{"error":"not_found"}`, "was not found"},
		{"conflict", 409, `{"error":"conflict"}`, "HTTP 409"},
		{"server error", 500, `{}`, "HTTP 500"},
		{"not json", 200, `hello`, "HTTP 502"},
		{"no items", 200, `{"protocol":"gitbills-work-feed/1"}`, "without an items list"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.json("GET /work.json", c.status, c.body)
			if code := w.main("work"); code != 1 {
				t.Fatalf("exit %d, want 1", code)
			}
			contains(t, w.err.String(), c.want)
			if w.out.Len() != 0 {
				t.Fatalf("stdout: %q", w.out.String())
			}
		})
	}
}

func TestWorkRefusesRedirects(t *testing.T) {
	w := newWorld(t)
	target := newFake(t)
	target.json("/work.json", 200, workFeedJSON)
	w.origin.handle("GET /work.json", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, target.URL+"/work.json", http.StatusFound)
	})
	if code := w.main("work"); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	contains(t, w.err.String(), "redirect")
	if len(target.requests()) != 0 {
		t.Fatal("the redirect target was contacted")
	}
}

func TestWorkHelp(t *testing.T) {
	w := newWorld(t)
	if code := w.main("work", "--help"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	contains(t, w.out.String(), "gh bills work [--repo OWNER/REPO] [--limit N] [--origin URL] [--json]")
	if len(w.origin.requests()) != 0 {
		t.Fatal("help must not reach the network")
	}
}

const selfVouchJSON = `{"self_vouch_id":"sv_0123456789abcdef","tx_url":"https://gitbills.com/clearing/abcdef0123456789abcdef","short_tx":"abcdef0123456789","comment_line":"GitBills-Clearing-Tx: abcdef0123456789"}`

func TestSelfVouchPrintsTheVerifiedCommentLine(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
		body map[string]any
	}{
		{"plain", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789abcdef", "--login", "octocat"},
			[]string{"Self-vouch verified for fitzss/gh-bills#1 by @octocat", "self_vouch_id: sv_0123456789abcdef",
				"tx_url: https://gitbills.com/clearing/abcdef0123456789abcdef", "GitBills-Clearing-Tx: abcdef0123456789"},
			map[string]any{"pr_ref": "fitzss/gh-bills#1", "clearing_tx_id": "abcdef0123456789abcdef", "github_login": "octocat"}},
		{"handle and at-login", []string{"self-vouch", "FitzSS/GH-Bills#1", "--tx", "abcdef01", "--login", "@octocat", "--handle", "octo-agent_1"},
			[]string{"GitBills-Clearing-Tx: abcdef0123456789"},
			map[string]any{"pr_ref": "fitzss/gh-bills#1", "clearing_tx_id": "abcdef01", "github_login": "octocat", "handle": "octo-agent_1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.json("POST /pilot/v1/gitbills/self-vouch", 200, selfVouchJSON)
			if code := w.main(c.args...); code != 0 {
				t.Fatalf("exit %d: %s", code, w.err.String())
			}
			contains(t, w.out.String(), c.want...)
			assertSafeTerminal(t, w.out.String())
			reqs := w.origin.requests()
			if len(reqs) != 1 || reqs[0].Method != "POST" || reqs[0].URL.Path != "/pilot/v1/gitbills/self-vouch" {
				t.Fatalf("requests: %v", reqs)
			}
			if reqs[0].Header.Get("Authorization") != "" || reqs[0].Header.Get("Content-Type") != "application/json" {
				t.Fatalf("headers: %v", reqs[0].Header)
			}
			var sent map[string]any
			if err := json.Unmarshal([]byte(w.origin.bodies[0]), &sent); err != nil {
				t.Fatal(err)
			}
			if mustJSON(t, sent) != mustJSON(t, c.body) {
				t.Fatalf("sent %s, want %s", mustJSON(t, sent), mustJSON(t, c.body))
			}
		})
	}
}

func TestSelfVouchJSON(t *testing.T) {
	w := newWorld(t)
	w.origin.json("POST /pilot/v1/gitbills/self-vouch", 201, selfVouchJSON)
	code := w.main("self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789abcdef", "--login", "octocat", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	assertASCII(t, w.out.String())
	var v selfVouch
	if err := json.Unmarshal([]byte(w.out.String()), &v); err != nil {
		t.Fatal(err)
	}
	if v.SelfVouchID != "sv_0123456789abcdef" || v.CommentLine != "GitBills-Clearing-Tx: abcdef0123456789" ||
		v.PRRef != "fitzss/gh-bills#1" || v.GitHubLogin != "octocat" {
		t.Fatalf("vouch: %+v", v)
	}
}

// A hostile or sloppy answer cannot smuggle its own comment line or link to the terminal: the line is rebuilt from
// the checked short transaction, and an unclean tx_url is dropped.
func TestSelfVouchRebuildsTheCommentLine(t *testing.T) {
	w := newWorld(t)
	w.origin.json("POST /pilot/v1/gitbills/self-vouch", 200,
		`{"self_vouch_id":"sv_x","tx_url":"javascript:alert(1)","short_tx":"not hex!","comment_line":"evil"}`)
	if code := w.main("self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789", "--login", "octocat"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	contains(t, w.out.String(), "GitBills-Clearing-Tx: abcdef0123456789")
	lacks(t, w.out.String(), "evil", "javascript:", "tx_url:")
}

func TestSelfVouchValidatesLocallyBeforeAnyRequest(t *testing.T) {
	base := []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789", "--login", "octocat"}
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no pull request", []string{"self-vouch", "--tx", "abcdef0123456789", "--login", "octocat"}, "usage: gh bills self-vouch"},
		{"repository only", []string{"self-vouch", "fitzss/gh-bills", "--tx", "abcdef0123456789", "--login", "octocat"}, "name the pull request"},
		{"number zero", []string{"self-vouch", "fitzss/gh-bills#0", "--tx", "abcdef0123456789", "--login", "octocat"}, "1 or more"},
		{"tx missing", []string{"self-vouch", "fitzss/gh-bills#1", "--login", "octocat"}, "--tx HEX is required"},
		{"tx too short", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "abc123", "--login", "octocat"}, "8 to 64 lowercase hex"},
		{"tx uppercase", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "ABCDEF0123456789", "--login", "octocat"}, "8 to 64 lowercase hex"},
		{"tx not hex", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "zzzzzzzz", "--login", "octocat"}, "8 to 64 lowercase hex"},
		{"tx too long", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", strings.Repeat("a", 65), "--login", "octocat"}, "8 to 64 lowercase hex"},
		{"login missing", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789"}, "--login LOGIN is required"},
		{"login with a path", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789", "--login", "../evil"}, "a GitHub login is"},
		{"login double hyphen", []string{"self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789", "--login", "oc--tocat"}, "a GitHub login is"},
		{"handle with a space", append(append([]string{}, base...), "--handle", "two words"), "--handle must be"},
		{"origin plain http", append(append([]string{}, base...), "--origin", "http://gitbills.com"), "--origin must be"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.json("POST /pilot/v1/gitbills/self-vouch", 200, selfVouchJSON)
			if code := w.main(c.args...); code != 2 {
				t.Fatalf("exit %d, want 2: %s", code, w.err.String())
			}
			contains(t, w.err.String(), c.want)
			if len(w.origin.requests()) != 0 || len(w.api.requests()) != 0 {
				t.Fatal("invalid local input must make zero network calls")
			}
		})
	}
}

func TestSelfVouchRemoteFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"not found", 404, `{"error":"tx_not_found"}`, "tx_not_found"},
		{"conflict", 409, `{"error":"already_vouched"}`, "already_vouched"},
		{"conflict status", 409, `{}`, "HTTP 409"},
		{"server error", 500, `{}`, "HTTP 500"},
		{"no id", 200, `{"tx_url":"https://gitbills.com/clearing/abcdef0123456789"}`, "without a self_vouch_id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.origin.json("POST /pilot/v1/gitbills/self-vouch", c.status, c.body)
			code := w.main("self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789", "--login", "octocat")
			if code != 1 {
				t.Fatalf("exit %d, want 1", code)
			}
			contains(t, w.err.String(), c.want)
			if w.out.Len() != 0 {
				t.Fatalf("stdout: %q", w.out.String())
			}
		})
	}
}

func TestSelfVouchRefusesRedirects(t *testing.T) {
	w := newWorld(t)
	target := newFake(t)
	target.json("/pilot/v1/gitbills/self-vouch", 200, selfVouchJSON)
	w.origin.handle("POST /pilot/v1/gitbills/self-vouch", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, target.URL+"/pilot/v1/gitbills/self-vouch", http.StatusTemporaryRedirect)
	})
	code := w.main("self-vouch", "fitzss/gh-bills#1", "--tx", "abcdef0123456789", "--login", "octocat")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	contains(t, w.err.String(), "redirect")
	if len(target.requests()) != 0 {
		t.Fatal("the redirect target was contacted")
	}
}

func TestSelfVouchHelp(t *testing.T) {
	w := newWorld(t)
	if code := w.main("self-vouch", "--help"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	contains(t, w.out.String(), "gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN")
	if len(w.origin.requests()) != 0 {
		t.Fatal("help must not reach the network")
	}
}
