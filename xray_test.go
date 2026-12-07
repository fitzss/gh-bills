package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const xrayPolicyText = `# Notes for agents

## Pull requests from agents
- Agents: maintainers only
- Max files changed: 2
- Max lines changed: 500
- Tests: required for code changes
- Protected paths: .github/, LICENSE
- Issue link: required
- AI disclosure: required
- Dependencies: none
`

// searchHandler answers GitHub's search with counts by query: merged, closed unmerged, opened in 7 days.
func searchHandler(merged, closed, recent int, repos ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		total, items := recent, []map[string]any{}
		switch {
		case strings.Contains(q, "is:merged"):
			total = merged
			for _, repo := range repos {
				items = append(items, map[string]any{"repository_url": "https://api.github.com/repos/" + repo})
			}
		case strings.Contains(q, "is:unmerged"):
			total = closed
		}
		b, _ := json.Marshal(map[string]any{"total_count": total, "incomplete_results": false, "items": items})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
}

func xrayWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.api.json("/repos/octo/repo/pulls/7", 200, prJSON(t, "open", shaA, "alice", map[string]any{
		"title": hostile, "author_association": "FIRST_TIME_CONTRIBUTOR", "changed_files": 3, "additions": 100,
		"deletions": 5, "body": "Fixes #12. Written with Claude."}))
	w.api.json("/repos/octo/repo/pulls/7/files", 200, `[{"filename":".github/workflows/ci.yml","status":"modified"},
		{"filename":"src/parse.go","status":"added"},{"filename":"AGENTS.md","status":"modified"}]`)
	w.api.json("/repos/octo/repo/contents/AGENTS.md", 200, mustJSON(t, map[string]any{"type": "file", "encoding": "base64",
		"content": b64(xrayPolicyText)}))
	w.api.handle("/search/issues", searchHandler(6, 1, 2, "a/b", "a/b", "c/d"))
	w.origin.json("/octo/repo/pull/7", 200, mustJSON(t, map[string]any{"protocol": "gitbills-receipt/1",
		"verdict": "awaiting_maintainer_vouch", "verdict_label": "Awaiting \x1b[31m vouch", "state": "open", "head_sha": shaB,
		"security": map[string]any{"risk_grade": "B", "signal_count": 2}, "layer1": map[string]any{"score": 12},
		"attention_reasons": []string{"first_time_contributor"}, "author": "alice", "og_png_url": "https://evil.example/x.png"}))
	w.origin.json("/contributors/alice", 200, `{"protocol":"gitbills-standing/1","known":true,
		"stats":{"merged_prs":2,"scouted_merged_prs":3,"scouted_rejected_prs":1},"merge_receipts":[{"repo":"a/b","pr_number":4}],
		"circuit_breaker":{"tripped":false}}`)
	return w
}

func TestXrayTerminal(t *testing.T) {
	w := xrayWorld(t)
	if code := w.main("octo/repo#7"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	out := w.out.String()
	assertSafeTerminal(t, out)
	contains(t, out,
		"gh bills X-Ray: octo/repo#7 (open) Fix [U+001B][31mred",
		"  Head commit: "+shaA+" by @alice (FIRST_TIME_CONTRIBUTOR); 3 file(s), +100 -5",
		"  Security: grade B, 2 signal(s); slop 12/100; verdict awaiting_maintainer_vouch (Awaiting [U+001B][31m vouch): first_time_contributor",
		"  Stale: the receipt is for commit bbbbbbbbbbbb, not the head aaaaaaaaaaaa",
		"  AGENTS.md (https://github.com/octo/repo/blob/HEAD/AGENTS.md): agents maintainers_only",
		"    VIOLATION  agents: maintainers only; the author is FIRST_TIME_CONTRIBUTOR",
		"    VIOLATION  max_files_changed: 3 file(s) changed, at most 2",
		"    OK         max_lines_changed: 105 line(s) changed, at most 500",
		"    VIOLATION  protected_paths: .github/workflows/ci.yml (matches .github/)",
		"    VIOLATION  policy_file_modified: changes AGENTS.md",
		"    VIOLATION  tests: code changes without a test change",
		"    OK         issue_link",
		"    OK         ai_disclosure",
		"    UNCHECKED  dependencies",
		"  Author @alice: proven_contributor: 6 merged and 1 closed unmerged outside their own repositories (merge rate 0.8571), 2 opened in 7 days",
		"    Burst check: clear",
		"    Verified merge receipts: 2 (recent: a/b#4)",
		"    Passport: "+w.origin.URL+"/contributors/alice",
		"  Receipt: "+w.origin.URL+"/octo/repo/pull/7",
		"  Vouch, after reading https://github.com/octo/repo/pull/7/commits/"+shaA+":",
		"    gh bills vouch octo/repo#7 "+shaA+" --post")
	lacks(t, out, "evil.example")
}

func TestXrayJSONAndMarkdown(t *testing.T) {
	w := xrayWorld(t)
	if code := w.main("https://github.com/octo/repo/pull/7", "--json"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	assertASCII(t, w.out.String())
	var x xray
	if err := json.Unmarshal(w.out.Bytes(), &x); err != nil {
		t.Fatal(err)
	}
	if x.Protocol != "gh-bills-xray/1" || !x.ReceiptStale || x.PR == nil || *x.PR.HeadSHA != shaA || x.Receipt.BadgePNGURL != nil ||
		x.Standing == nil || x.Standing.Tier != "proven_contributor" || len(x.Errors) != 0 || x.Policy == nil || !x.Policy.Found {
		t.Fatalf("xray: %s", w.out.String())
	}
	status := map[string]string{}
	for _, c := range x.Policy.Checks {
		status[c.Rule] = c.Status
	}
	want := map[string]string{"agents": "violation", "max_files_changed": "violation", "max_lines_changed": "ok",
		"protected_paths": "violation", "policy_file_modified": "violation", "tests": "violation", "issue_link": "ok",
		"ai_disclosure": "ok", "dependencies": "unchecked"}
	if mustJSON(t, status) != mustJSON(t, want) {
		t.Fatalf("checks: %v", status)
	}
	if x.VouchCommand == nil || *x.VouchCommand != "gh bills vouch octo/repo#7 "+shaA+" --post" {
		t.Fatalf("vouch: %v", x.VouchCommand)
	}

	if code := w.main("octo/repo#7", "--markdown"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	md := w.out.String()
	assertSafeTerminal(t, md)
	contains(t, md, "### gh bills X-Ray: [octo/repo#7](https://github.com/octo/repo/pull/7)",
		"| Pull request | `open` at commit `aaaaaaaaaaaa` by `alice` |",
		"verdict `awaiting_maintainer_vouch` (**stale**: for commit `bbbbbbbbbbbb`)",
		"| AGENTS.md | 5 violation(s): `agents`, `max_files_changed`, `protected_paths`, `policy_file_modified`, `tests` |",
		"| Author | `alice` is `proven_contributor`, merge rate 0.8571")
	lacks(t, md, "<script>", "\x1b")
}

func TestXrayDegradesPartByPart(t *testing.T) {
	w := xrayWorld(t)
	w.origin.json("/octo/repo/pull/7", 404, `{}`)
	w.api.json("/repos/octo/repo/pulls/7/files", 500, `{}`)
	w.api.json("/repos/octo/repo/contents/AGENTS.md", 404, `{}`)
	if code := w.main("octo/repo#7"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	contains(t, w.out.String(), "  Security: not available (octo/repo#7 was not found on 127.0.0.1",
		`  AGENTS.md: no "## Pull requests from agents" section (https://github.com/octo/repo)`)
	lacks(t, w.out.String(), "Vouch, after reading", "Stale")

	w.api.json("/repos/octo/repo/contents/AGENTS.md", 200, mustJSON(t, map[string]any{"type": "file", "encoding": "base64",
		"content": b64(xrayPolicyText)}))
	if code := w.main("octo/repo#7"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	contains(t, w.out.String(), "    UNCHECKED  protected_paths: the changed files could not be read",
		"    UNCHECKED  tests: the changed files could not be read")

	w.api.json("/repos/octo/repo/pulls/7", 404, `{}`)
	if code := w.main("octo/repo#7"); code != 1 {
		t.Fatalf("both GitHub and gitbills.com failing must exit 1, got %d", code)
	}
	contains(t, w.out.String(), "  GitHub: not available (octo/repo#7 was not found")
	contains(t, w.err.String(), "octo/repo#7 was not found")
}

func TestXraySkipsStandingForBots(t *testing.T) {
	w := xrayWorld(t)
	w.api.json("/repos/octo/repo/pulls/7", 200, prJSON(t, "open", shaA, "dependabot[bot]", nil))
	if code := w.main("octo/repo#7"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	contains(t, w.out.String(), "  Author standing: not computed for a bot account")
	if w.api.count("/search/issues") != 0 {
		t.Fatal("no search for a bot account")
	}
}

func TestXrayCurrentRepoNumber(t *testing.T) {
	w := xrayWorld(t)
	w.env["GH_REPO"] = "github.com/octo/repo"
	if code := w.main("#7", "--json"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	contains(t, w.out.String(), `"repo": "octo/repo"`, `"pr_number": 7`)
}

func TestCheckPolicyEdges(t *testing.T) {
	r := parsePolicy("## Pull requests from agents\n- Tests: required\n- Protected paths: docs/**/*.md, LICENSE\n").Rules
	pr := &prInfo{ChangedFiles: ptr(int64(150))}
	files := []prFile{{path: "src/a.go", status: "modified"}}
	got := checkPolicy(r, pr, files, nil)
	if mustJSON(t, got) != mustJSON(t, []policyCheck{
		{Rule: "protected_paths", Status: "unchecked", Detail: "only the first 100 changed files were read; none is protected"},
		{Rule: "tests", Status: "unchecked", Detail: "only the first 100 changed files were read"}}) {
		t.Fatalf("incomplete list: %s", mustJSON(t, got))
	}
	pr.ChangedFiles = ptr(int64(2))
	files = []prFile{{path: "docs/x/y.md", previous: "old.md", status: "renamed"}, {path: "pkg/a_test.go"}}
	got = checkPolicy(r, pr, files, nil)
	if got[0].Status != "violation" || !strings.Contains(got[0].Detail, "docs/x/y.md (matches docs/**/*.md)") || got[1].Status != "ok" {
		t.Fatalf("complete list: %s", mustJSON(t, got))
	}
	// An issue reference: #N or an issue URL is OK; a KEY-123 token alone (UTF-8, SHA-256, PROJ-7) is UNCHECKED.
	r = parsePolicy("## Pull requests from agents\n- Issue link: required\n").Rules
	for body, want := range map[string]string{"Fixes #12": "ok", "See https://github.com/o/r/issues/3": "ok",
		"Encodes UTF-8 and SHA-256": "unchecked", "PROJ-7": "unchecked", "No reference here": "violation", "C#7 and a&#9;b": "violation"} {
		got := checkPolicy(r, &prInfo{ChangedFiles: ptr(int64(0)), body: body}, nil, nil)
		if len(got) != 1 || got[0].Rule != "issue_link" || got[0].Status != want {
			t.Fatalf("%q: %s", body, mustJSON(t, got))
		}
	}
}

const shaF = "f0e12cb" + "ddddddddddddddddddddddddddddddddd" // 40 hex: f0e12cb, then 33 d

const fbpa = "Fail-before / pass-after execution review"

// reviewsWorld is xrayWorld with the pull request at head on GitHub, and a receipt at receiptHead with public_reviews.
func reviewsWorld(t *testing.T, head, receiptHead string, reviews any) *world {
	t.Helper()
	w := xrayWorld(t)
	w.api.json("/repos/octo/repo/pulls/7", 200, prJSON(t, "open", head, "alice", nil))
	w.origin.json("/octo/repo/pull/7", 200, mustJSON(t, map[string]any{"protocol": "gitbills-receipt/1", "verdict": "ready_for_review",
		"state": "open", "head_sha": receiptHead, "author": "alice", "security": map[string]any{"risk_grade": "A", "signal_count": 0},
		"public_reviews": reviews}))
	return w
}

// review is one entry of public_reviews as gitbills.com writes it (gitbills-public-reviews/1).
func review(login, kind, label, prefix, url string) map[string]any {
	return map[string]any{"comment_id": 3051, "comment_url": url, "reviewer": login, "reviewer_id": 108477283, "kind": kind,
		"kind_label": label, "matched_sha_prefix": prefix, "created_at": "2026-12-06T10:00:00Z"}
}

func TestXrayShowsVerifiedPublicReviews(t *testing.T) {
	w := reviewsWorld(t, shaF, shaF, map[string]any{"protocol": "gitbills-public-reviews/1", "head_sha": shaF, "verified_count": 1,
		"reviews": []any{review("fitzss", "fail_before_pass_after", fbpa, "f0e12cb", "https://github.com/Octo/Repo/pull/7#issuecomment-3051")}})
	if code := w.main("octo/repo#7"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	out := w.out.String()
	contains(t, out, "    Passport: "+w.origin.URL+"/contributors/alice\n"+
		"  Execution reviews: 1 verified (@fitzss: Fail-before / pass-after execution review at f0e12cb)\n"+
		"  Receipt: "+w.origin.URL+"/octo/repo/pull/7")
	lacks(t, out, "Stale")

	if code := w.main("octo/repo#7", "--json"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var x xray
	if err := json.Unmarshal(w.out.Bytes(), &x); err != nil {
		t.Fatal(err)
	}
	want := &publicReviews{VerifiedCount: 1, Reviews: []publicReview{{Reviewer: "fitzss", Kind: "fail_before_pass_after",
		KindLabel: fbpa, MatchedSHAPrefix: "f0e12cb", CommentURL: ptr("https://github.com/octo/repo/pull/7#issuecomment-3051")}}}
	if x.Receipt == nil || mustJSON(t, x.Receipt.PublicReviews) != mustJSON(t, want) {
		t.Fatalf("public_reviews: %s", w.out.String())
	}

	if code := w.main("octo/repo#7", "--markdown"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	contains(t, w.out.String(), "| Execution reviews | 1 verified: `fitzss` (`"+fbpa+"` at `f0e12cb`) |")
}

// Only well-formed reviews of the head commit count: one per reviewer, none by the author, no bot, no older commit, no
// short prefix; the label reaches the terminal through displayText, and a comment URL elsewhere is dropped.
func TestXrayPublicReviewsAreCheckedAndSanitized(t *testing.T) {
	hostileLabel := "Execution proof \x1b[31m(gitbills-proof/1)" + rlo + "\n"
	w := reviewsWorld(t, shaF, shaF, map[string]any{"head_sha": shaF, "verified_count": 12, "reviews": []any{
		review("fitzss", "fail_before_pass_after", fbpa, "f0e12cb", "https://github.com/octo/repo/pull/7#issuecomment-1"),
		review("bob-2", "gitbills_proof", hostileLabel, "F0E12CBDDDD", "https://evil.example/octo/repo/pull/7#issuecomment-2"),
		review("alice", "scout_cosign", "Public co-sign (--scout)", "f0e12cb", ""),
		review("ALICE", "scout_cosign", "Public co-sign (--scout)", "f0e12cb", ""),
		review("FitzSS", "scout_cosign", "Public co-sign (--scout)", "f0e12cb", ""),
		review("dependabot[bot]", "scout_cosign", "x", "f0e12cb", ""),
		review("old-review", "fail_before_pass_after", fbpa, "bbbbbbb", ""),
		review("short-prefix", "fail_before_pass_after", fbpa, "f0e12c", ""),
		review("evil\x1b[2J", "fail_before_pass_after", fbpa, "f0e12cb", ""),
		review("bad-kind", "Fail\x1b", fbpa, "f0e12cb", ""),
		"junk", 5, nil,
		review("carol", "scout_cosign", "Public co-sign (--scout)", "f0e12cbd", "https://github.com/octo/repo/pull/8#issuecomment-3"),
		review("dave", "fail_before_pass_after", "", "f0e12cb", ""),
		review("erin", "fail_before_pass_after", fbpa, shaF, ""),
	}})
	if code := w.main("octo/repo#7"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	out := w.out.String()
	assertSafeTerminal(t, out)
	contains(t, out, "  Execution reviews: 5 verified (@fitzss: "+fbpa+" at f0e12cb; "+
		"@bob-2: Execution proof [U+001B][31m(gitbills-proof/1)[U+202E] at f0e12cbdddd; @carol: Public co-sign (--scout) at f0e12cbd; and 2 more)")
	lacks(t, out, "evil", "\x1b", "@alice: Public", "@ALICE", "@FitzSS", "old-review", "short-prefix", "bad-kind", "dependabot")

	if code := w.main("octo/repo#7", "--json"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	assertASCII(t, w.out.String())
	var x xray
	if err := json.Unmarshal(w.out.Bytes(), &x); err != nil {
		t.Fatal(err)
	}
	p := x.Receipt.PublicReviews
	if p == nil || p.VerifiedCount != 5 || len(p.Reviews) != 5 || p.Reviews[1].CommentURL != nil || p.Reviews[2].CommentURL != nil ||
		*p.Reviews[0].CommentURL != "https://github.com/octo/repo/pull/7#issuecomment-1" || p.Reviews[3].KindLabel != "fail_before_pass_after" ||
		p.Reviews[4].MatchedSHAPrefix != shaF {
		t.Fatalf("public_reviews: %s", mustJSON(t, p))
	}

	if code := w.main("octo/repo#7", "--markdown"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	md := w.out.String()
	assertSafeTerminal(t, md)
	contains(t, md, "| Execution reviews | 5 verified: `fitzss` (`"+fbpa+"` at `f0e12cb`), "+
		"`bob-2` (`Execution proof [U+001B][31m(gitbills-proof/1)[U+202E]` at `f0e12cbdddd`), "+
		"`carol` (`Public co-sign (--scout)` at `f0e12cbd`), and 2 more |")
}

// Reviews of the receipt's commit say so when GitHub's head has moved on since.
func TestXrayPublicReviewsOfAnOlderCommit(t *testing.T) {
	w := reviewsWorld(t, shaA, shaB, map[string]any{"head_sha": shaB, "verified_count": 1,
		"reviews": []any{review("fitzss", "fail_before_pass_after", fbpa, "bbbbbbb", "")}})
	if code := w.main("octo/repo#7"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	contains(t, w.out.String(), "  Stale: the receipt is for commit bbbbbbbbbbbb",
		"  Execution reviews: 1 verified for commit bbbbbbbbbbbb, not the head aaaaaaaaaaaa (@fitzss: "+fbpa+" at bbbbbbb)")
	if code := w.main("octo/repo#7", "--markdown"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	contains(t, w.out.String(), "| Execution reviews | 1 verified: `fitzss` (`"+fbpa+"` at `bbbbbbb`) (**stale**: for commit `bbbbbbbbbbbb`) |")
}

// No line without a verified review: public_reviews absent, null, empty, malformed, or about another commit.
func TestXrayWithoutPublicReviews(t *testing.T) {
	one := []any{review("fitzss", "fail_before_pass_after", fbpa, "f0e12cb", "")}
	cases := map[string]struct {
		receiptHead string
		reviews     any
		wantNull    bool
	}{
		"absent":           {shaF, "<absent>", true},
		"null":             {shaF, nil, true},
		"not an object":    {shaF, []any{one}, true},
		"zero":             {shaF, map[string]any{"head_sha": shaF, "verified_count": 0, "reviews": []any{}}, false},
		"count as text":    {shaF, map[string]any{"head_sha": shaF, "verified_count": "1", "reviews": one}, false},
		"negative count":   {shaF, map[string]any{"head_sha": shaF, "verified_count": -1, "reviews": one}, false},
		"another head":     {shaF, map[string]any{"head_sha": shaB, "verified_count": 1, "reviews": one}, false},
		"reviews not list": {shaF, map[string]any{"head_sha": shaF, "verified_count": 1, "reviews": "fitzss"}, false},
		"no receipt head":  {"", map[string]any{"verified_count": 1, "reviews": one}, false},
	}
	for name, c := range cases {
		w := reviewsWorld(t, shaF, c.receiptHead, c.reviews)
		if c.reviews == "<absent>" {
			w.origin.json("/octo/repo/pull/7", 200, mustJSON(t, map[string]any{"verdict": "ready_for_review", "head_sha": shaF}))
		}
		if code := w.main("octo/repo#7"); code != 0 {
			t.Fatalf("%s: exit %d: %s", name, code, w.err.String())
		}
		lacks(t, w.out.String(), "Execution reviews")
		if code := w.main("octo/repo#7", "--markdown"); code != 0 {
			t.Fatalf("%s: exit %d", name, code)
		}
		lacks(t, w.out.String(), "Execution reviews")
		if code := w.main("octo/repo#7", "--json"); code != 0 {
			t.Fatalf("%s: exit %d", name, code)
		}
		var x xray
		if err := json.Unmarshal(w.out.Bytes(), &x); err != nil || x.Receipt == nil {
			t.Fatalf("%s: %v %s", name, err, w.out.String())
		}
		if p := x.Receipt.PublicReviews; (p == nil) != c.wantNull || (p != nil && (p.VerifiedCount != 0 || len(p.Reviews) != 0)) {
			t.Fatalf("%s: public_reviews %s", name, mustJSON(t, p))
		}
	}
}
