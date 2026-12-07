package main

import (
	"strings"
	"testing"
)

func TestCleanRepo(t *testing.T) {
	good := map[string]string{
		"Octo/Repo":                         "octo/repo",
		" octo/re.po_x-1 ":                  "octo/re.po_x-1",
		"https://github.com/Octo/Repo":      "octo/repo",
		"https://github.com/octo/repo.git":  "octo/repo",
		"https://www.github.com/octo/repo/": "octo/repo",
		"https://gitbills.com/octo/repo":    "octo/repo",
	}
	for in, want := range good {
		got, err := cleanRepo(in)
		if err != nil || got != want {
			t.Fatalf("cleanRepo(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "octo", "octo/repo/x", "-octo/repo", "octo/..", "octo/.", "octo/repo.git",
		"octo/re po", "octo/repo\x1b", "../etc", "http://github.com/octo/repo", "https://evil.example/octo/repo",
		"octo/" + strings.Repeat("r", 101), strings.Repeat("o", 40) + "/r", "octo/repo?x=1", "octo/repo#1"} {
		if _, err := cleanRepo(bad); errCode(err) != "invalid_repo" {
			t.Fatalf("cleanRepo(%q) accepted", bad)
		}
	}
}

func TestParsePrRef(t *testing.T) {
	good := map[string]struct {
		repo string
		n    int64
	}{
		"octo/repo#7":                                      {"octo/repo", 7},
		"Octo/Repo#123456789":                              {"octo/repo", 123456789},
		"https://github.com/Octo/Repo/pull/7":              {"octo/repo", 7},
		"https://github.com/octo/repo/pull/7/files#diff-1": {"octo/repo", 7},
		"https://gitbills.com/octo/repo/pull/7":            {"octo/repo", 7},
		"https://github.com/octo/repo/pulls/7":             {"octo/repo", 7},
	}
	for in, want := range good {
		repo, n, err := parsePrRef(in)
		if err != nil || repo != want.repo || n != want.n {
			t.Fatalf("parsePrRef(%q) = %q %d %v", in, repo, n, err)
		}
	}
	for _, bad := range []string{"octo/repo#0", "octo/repo#1234567890", "octo#7", "#7", "octo/repo#x",
		"https://evil.example/octo/repo/pull/7", "octo/repo #7"} {
		if _, _, err := parsePrRef(bad); err == nil {
			t.Fatalf("parsePrRef(%q) accepted", bad)
		}
	}
}

func TestLogins(t *testing.T) {
	for _, ok := range []string{"a", "octocat", "Octo-Cat", "a1-b2-c3", strings.Repeat("x", 39)} {
		if !validLogin(ok) {
			t.Fatalf("validLogin(%q) refused", ok)
		}
	}
	for _, bad := range []string{"", "-a", "a-", "a--b", "a_b", "a b", strings.Repeat("x", 40), "a\x1b", "dependabot[bot]"} {
		if validLogin(bad) {
			t.Fatalf("validLogin(%q) accepted", bad)
		}
	}
	if !validAuthor("dependabot[bot]") || validAuthor("[bot]") || validAuthor("x[bot][bot]") {
		t.Fatal("validAuthor")
	}
	if l, err := cleanLogin(" @octocat "); err != nil || l != "octocat" {
		t.Fatalf("cleanLogin: %q %v", l, err)
	}
}

func TestCleanShaRefusesShortAndOddSHAs(t *testing.T) {
	_, err := cleanSha("abc1234")
	if errCode(err) != "invalid_sha" || !strings.Contains(err.Error(), "short SHA") {
		t.Fatalf("short SHA: %v", err)
	}
	for _, bad := range []string{"", "xyz", strings.Repeat("a", 41), strings.Repeat("g", 40), strings.Repeat("a", 39) + " "} {
		if _, err := cleanSha(bad); errCode(err) != "invalid_sha" {
			t.Fatalf("cleanSha(%q) accepted", bad)
		}
	}
	if s, err := cleanSha(strings.ToUpper(shaA)); err != nil || s != shaA {
		t.Fatalf("full SHA: %q %v", s, err)
	}
	if vouchCommand(shaA, true) != "/gitbills vouch "+shaA+" --scout" {
		t.Fatal("vouchCommand")
	}
}

func TestOriginsAndAPIBases(t *testing.T) {
	good := map[string]string{
		"https://GitBills.com/":        "https://gitbills.com",
		"http://localhost:8080":        "http://localhost:8080",
		"http://127.0.0.1:65535":       "http://127.0.0.1:65535",
		"https://staging.gitbills.com": "https://staging.gitbills.com",
	}
	for in, want := range good {
		if got, ok := cleanOrigin(in); !ok || got != want {
			t.Fatalf("cleanOrigin(%q) = %q %v", in, got, ok)
		}
	}
	for _, bad := range []string{"http://gitbills.com", "https://gitbills.com/x", "https://user@gitbills.com",
		"https://user:pw@gitbills.com", "https://xn--gtbills-xya.com", "javascript:alert(1)", "https://gitbills.com:99999",
		"https://gitbills.com?x=1", "https://gitbills.com#x", "http://127.0.0.2", "https://gitbills", "ftp://gitbills.com",
		"https://gitbills.com:0", "http://localhost.evil.example"} {
		if got, ok := cleanOrigin(bad); ok {
			t.Fatalf("cleanOrigin(%q) accepted as %q", bad, got)
		}
	}
	if b, ok := cleanAPIBase("https://ghe.example.com/api/v3/"); !ok || b != "https://ghe.example.com/api/v3" {
		t.Fatalf("GHE base: %q", b)
	}
	for _, bad := range []string{"http://evil.example", "https://a@b.example", "https://api.github.com?x", "file:///etc"} {
		if _, ok := cleanAPIBase(bad); ok {
			t.Fatalf("cleanAPIBase(%q) accepted", bad)
		}
	}
	if webHost(defaultGitHubAPI) != "github.com" || webHost("https://ghe.example.com/api/v3") != "ghe.example.com" ||
		webHost("http://127.0.0.1:9") != "" {
		t.Fatal("webHost")
	}
}

func TestParseArgs(t *testing.T) {
	p, err := parseArgs([]string{"x", "--limit=5", "--json", "--", "--not-a-flag"}, []string{"--limit"}, []string{"--json"})
	if err != nil || p.values["--limit"] != "5" || !p.flags["--json"] || len(p.pos) != 2 || p.pos[1] != "--not-a-flag" {
		t.Fatalf("parseArgs: %+v %v", p, err)
	}
	for _, bad := range [][]string{{"--limit"}, {"--limit", "--json"}, {"--limit", "1", "--limit", "2"}, {"--json=1"}, {"--nope"}, {"-x"}} {
		if _, err := parseArgs(bad, []string{"--limit"}, []string{"--json"}); errCode(err) != "usage" {
			t.Fatalf("parseArgs(%q) accepted", bad)
		}
	}
}
