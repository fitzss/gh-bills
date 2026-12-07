package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestNormalizeTriageCleansHostileAnswers(t *testing.T) {
	j := decodeJSON([]byte(mustJSON(t, map[string]any{
		"buckets": map[string]any{"__proto__": []any{1}, "constructor": []any{2}, "ready_for_review": []any{3, -1, "x", 9}},
		"prs": []any{
			map[string]any{"pr_number": 3, "title": strings.Repeat("x", 500), "author": "bad login!", "head_sha": "nothex",
				"bucket_reasons": []any{"ok_reason", "Bad Reason", 5, "ok_reason"}},
			map[string]any{"number": 4, "bucket": "needs_vouch_or_bond", "head": map[string]any{"sha": strings.Repeat("A", 40)},
				"user": map[string]any{"login": "dependabot[bot]"}, "title": hostile},
			map[string]any{"number": 4, "bucket": "attention_required"},
			map[string]any{"number": 5, "bucket": "no_such_bucket"},
			"not a row",
		},
		"skipped_too_large": []any{11, map[string]any{"pr_number": 12}, "x", -3},
	})))
	tr := normalizeTriage(j, "octo/repo", "https://gitbills.com/octo/repo")
	if len(tr.Buckets.ReadyForReview) != 2 || tr.Buckets.ReadyForReview[0].Number != 3 || tr.Buckets.ReadyForReview[1].Number != 9 {
		t.Fatalf("ready: %+v", tr.Buckets.ReadyForReview)
	}
	row := tr.Buckets.ReadyForReview[0]
	if len(row.Title) != 123 || row.Author != nil || row.HeadSHA != nil || strings.Join(row.Reasons, ",") != "ok_reason" {
		t.Fatalf("row: %+v", row)
	}
	nv := tr.Buckets.NeedsVouch
	if len(nv) != 1 || *nv[0].VouchCommand != "/gitbills vouch "+strings.Repeat("a", 40) || *nv[0].Author != "dependabot[bot]" {
		t.Fatalf("needs vouch: %+v", nv)
	}
	assertSafeTerminal(t, nv[0].Title)
	if len(tr.Buckets.AttentionRequired) != 0 || len(tr.Buckets.BatchOrDefer) != 0 {
		t.Fatal("a duplicate or unknown bucket must be dropped")
	}
	if tr.Scanned != 3 || mustJSON(t, tr.SkippedTooLarge) != "[11,12]" {
		t.Fatalf("scanned %d skipped %v", tr.Scanned, tr.SkippedTooLarge)
	}
}

const triageAnswer = `{
  "protocol": "gitbills-triage/1",
  "summary": {"total_scanned": 4},
  "buckets": {"ready_for_review": [1], "newcomers_awaiting_vouch": [2, 3], "attention_required": [4]},
  "prs": [
    {"pr_number": 1, "title": "Docs: fix typo", "author": "alice", "head_sha": "` + shaA + `"},
    {"pr_number": 2, "title": "HOSTILE", "author": {"login": "mallory"}, "head_sha": "` + shaB + `", "bucket_reasons": ["first_time_contributor"]},
    {"pr_number": 3, "title": "Add cache", "author": "carol"},
    {"pr_number": 4, "title": "<script>alert(1)</script>", "author": "dave", "attention_reasons": ["secret_leak", "workflow_injection"]}
  ]
}`

func cockpitWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.origin.json("POST /pilot/v1/gate/triage-repo", 200, strings.Replace(triageAnswer, "HOSTILE", jsonEscape(t, hostile), 1))
	w.api.json("/repos/octo/repo/pulls/3", 200, prJSON(t, "open", shaA, "carol", nil))
	return w
}

func jsonEscape(t *testing.T, s string) string {
	t.Helper()
	b, _ := json.Marshal(s)
	return strings.Trim(string(b), `"`)
}

func TestCockpitTerminal(t *testing.T) {
	w := cockpitWorld(t)
	w.env["GH_REPO"] = "Octo/Repo"
	if code := w.main(); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	out := w.out.String()
	assertSafeTerminal(t, out)
	contains(t, out, "gh bills: octo/repo, 4 open pull request(s) triaged by gitbills.com",
		"  Ready for review (1)", "    #1 Docs: fix typo by @alice",
		"  Needs vouch (2)", "[U+001B][31mred", "[U+202E]evil", "by @mallory (first_time_contributor)",
		"gh bills vouch octo/repo#2 "+shaB+" --post", "after reading https://github.com/octo/repo/pull/2/commits/"+shaB,
		"gh bills vouch octo/repo#3 "+shaA+" --post",
		"  Attention required (1)", "#4 <script>alert(1)</script> by @dave (secret_leak, workflow_injection)",
		"Live queue: "+w.origin.URL+"/octo/repo")
	var body map[string]any
	if err := json.Unmarshal([]byte(w.origin.bodies[0]), &body); err != nil || body["repo"] != "octo/repo" || body["limit"] != 12.0 {
		t.Fatalf("triage request body: %s", w.origin.bodies[0])
	}
	if w.api.count("/repos/octo/repo/pulls/3") != 1 || w.api.count("/repos/octo/repo/pulls/2") != 0 {
		t.Fatal("only the Needs vouch row without a head is read from GitHub")
	}
}

func TestCockpitJSONAndMarkdown(t *testing.T) {
	w := cockpitWorld(t)
	if code := w.main("octo/repo", "--json", "--limit", "5"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	out := w.out.String()
	assertASCII(t, out)
	contains(t, out, `[U+001B][31mred`, `[U+202E]evil`, uEsc(0x3c)+"script"+uEsc(0x3e))
	lacks(t, out, "<script>")
	var tr triage
	if err := json.Unmarshal([]byte(out), &tr); err != nil {
		t.Fatal(err)
	}
	if tr.Protocol != "gitbills-triage/1" || len(tr.Buckets.NeedsVouch) != 2 || *tr.Buckets.NeedsVouch[1].HeadSHA != shaA {
		t.Fatalf("json: %+v", tr)
	}
	if !strings.Contains(w.origin.bodies[0], `"limit":5`) {
		t.Fatalf("limit: %s", w.origin.bodies[0])
	}

	if code := w.main("https://github.com/octo/repo", "--markdown"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	md := w.out.String()
	assertSafeTerminal(t, md)
	contains(t, md, "### gh bills cockpit: `octo/repo`", "| Needs vouch (2) | [#2](https://github.com/octo/repo/pull/2), [#3]",
		"`/gitbills vouch "+shaB+"`", "- [#4](https://github.com/octo/repo/pull/4) `<script>alert(1)</script>`: `secret_leak`, `workflow_injection`")
	for _, line := range strings.Split(md, "\n") {
		if i := strings.Index(line, "<script>"); i >= 0 && strings.Count(line[:i], "`")%2 == 0 {
			t.Fatalf("markup outside a code span: %s", line)
		}
	}
}

func TestCockpitFallsBackToTheRepositoryPage(t *testing.T) {
	w := newWorld(t)
	w.origin.json("POST /pilot/v1/gate/triage-repo", 405, `{}`)
	w.origin.handle("GET /octo/repo", func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" || r.URL.Query().Get("limit") != "12" {
			http.Error(rw, "bad", 400)
			return
		}
		_, _ = rw.Write([]byte(`{"buckets":{"batch_or_defer":[8]},"prs":[{"number":8,"title":"Vendor","author":"bot-co"}]}`))
	})
	if code := w.main("octo/repo"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	contains(t, w.out.String(), "  Batch / defer (1)", "#8 Vendor by @bot-co")
}

func TestCockpitRefusesAnswersThatAreNoScan(t *testing.T) {
	w := newWorld(t)
	for _, body := range []string{`{"protocol":"gitbills-repo/1","buckets":{},"prs":[]}`, `{"buckets":["ready"],"prs":[]}`,
		`{"buckets":{}}`, `[1,2]`, `not json`} {
		w.origin.json("POST /pilot/v1/gate/triage-repo", 200, body)
		code := w.main("octo/repo")
		if code != 1 || !(strings.Contains(w.err.String(), "has no triage") || strings.Contains(w.err.String(), "HTTP 502")) {
			t.Fatalf("%s: exit %d %s", body, code, w.err.String())
		}
	}
	w.origin.json("POST /pilot/v1/gate/triage-repo", 429, `{}`)
	if code := w.main("octo/repo"); code != 1 || !strings.Contains(w.err.String(), "rate limited") {
		t.Fatalf("429: %s", w.err.String())
	}
}

func TestCockpitUsage(t *testing.T) {
	w := newWorld(t)
	for _, args := range [][]string{{"octo/repo", "--limit", "0"}, {"octo/repo", "--limit", "21"}, {"octo/repo", "--limit", "x"},
		{"octo/repo", "--json", "--markdown"}, {"octo/repo", "extra"}, {"not-a-repo"}, {"octo/repo#7", "--limit", "3"}} {
		if code := w.main(args...); code != 2 {
			t.Fatalf("%v: exit %d", args, code)
		}
	}
	if len(w.origin.requests()) != 0 || len(w.api.requests()) != 0 {
		t.Fatal("bad usage must not reach the network")
	}
	if findRepoRoot(w.cwd) != "" {
		t.Skip("the temporary folder is inside a git checkout")
	}
	if code := w.main(); code != 2 || !strings.Contains(w.err.String(), "not inside a git checkout") {
		t.Fatalf("no repository: %d %s", code, w.err.String())
	}
}
