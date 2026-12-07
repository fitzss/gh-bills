package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// [merged, closed unmerged, opened in 7 days, tier, merge rate (-1: none), burst]; gitbills' own table.
var tierTable = []struct {
	m, c, w int64
	tier    string
	rate    float64
	burst   bool
}{
	{0, 0, 0, "newcomer", -1, false}, {1, 0, 0, "emerging_contributor", 1, false}, {5, 2, 0, "proven_contributor", 0.7143, false},
	{5, 3, 0, "emerging_contributor", 0.625, false}, {7, 3, 0, "proven_contributor", 0.7, false}, {4, 0, 0, "emerging_contributor", 1, false},
	{0, 5, 0, "high_volume_low_merge", 0, false}, {0, 4, 0, "newcomer", 0, false}, {0, 0, 15, "high_volume_low_merge", -1, true},
	{0, 0, 14, "newcomer", -1, false}, {1, 9, 20, "high_volume_low_merge", 0.1, true}, {10, 0, 20, "proven_contributor", 1, false},
	{1, 3, 15, "emerging_contributor", 0.25, false}, {1, 4, 15, "high_volume_low_merge", 0.2, true}, {1, 31, 0, "high_volume_low_merge", 0.0313, false},
	{1, 2, 0, "emerging_contributor", 0.3333, false}, {2, 1, 0, "emerging_contributor", 0.6667, false}, {1, 15, 0, "high_volume_low_merge", 0.0625, false},
}

func TestStandingTiers(t *testing.T) {
	for _, c := range tierTable {
		tier, rate, burst := standingTier(c.m, c.c, c.w)
		gotRate := -1.0
		if rate != nil {
			gotRate = *rate
		}
		if tier != c.tier || gotRate != c.rate || burst != c.burst {
			t.Fatalf("%d merged, %d closed, %d in 7 days: %s %v %v", c.m, c.c, c.w, tier, gotRate, burst)
		}
	}
}

func TestBreakerHealth(t *testing.T) {
	cases := []struct {
		judged, rejected int64
		status           string
		pct              float64
	}{{2, 2, "warming_up", 100}, {5, 1, "clear", 20}, {100, 22, "clear", 22}, {100, 23, "tripped", 23}, {9, 2, "tripped", 22.2},
		{4537, 1000, "tripped", 22}}
	for _, c := range cases {
		status, pct := breakerHealth(ptr(c.judged), ptr(c.rejected))
		if status != c.status || pct == nil || *pct != c.pct {
			t.Fatalf("%d/%d: %s %v", c.rejected, c.judged, status, pct)
		}
	}
	if status, pct := breakerHealth(ptr(int64(5)), ptr(int64(9))); status != "unknown" || pct != nil {
		t.Fatal("more rejected than judged is unknown")
	}
}

func TestNormalizePassport(t *testing.T) {
	j := decodeJSON([]byte(`{"protocol":"gitbills-standing/1","circuit_breaker":{"tripped":true,"adverse_rate":7},
		"stats":{"merged_prs":"x","scouted_merged_prs":30,"scouted_rejected_prs":10,"adverse_rate":0.25},
		"merge_receipts":[{"repo":"a/b","pr_number":3},{"repo":"../x","pr_number":4},"junk"],
		"scout_avals":[{"repo":"c/d","pr_number":5,"status":"merged"},{"repo":"e/f","pr_number":6,"status":"Bad Status"}]}`))
	p := normalizePassport(j, "x", "https://gitbills.com")
	if *p.Scout.Judged != 40 || p.MergedPRs != 2 || strings.Join(p.RecentReceipts, ",") != "a/b#3" ||
		strings.Join(p.RecentAvals, ",") != "c/d#5 merged,e/f#6" {
		t.Fatalf("passport: %s", mustJSON(t, p))
	}
	want := `{"server":"tripped","local":"tripped","adverse_rate":0.25,"adverse_pct":25,"threshold_pct":22,"min_judged":3}`
	if got := mustJSON(t, p.CircuitBreaker); got != want {
		t.Fatalf("breaker: %s", got)
	}
}

func TestStandingCommand(t *testing.T) {
	w := newWorld(t)
	var mu sync.Mutex // the three searches arrive at once
	var queries []string
	inner := searchHandler(3, 1, 16, "a/b", "a/b", "C/D", "not a repo url")
	w.api.handle("/search/issues", func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.Query().Get("q")+" per_page="+r.URL.Query().Get("per_page"))
		answer := inner
		mu.Unlock()
		answer(rw, r)
	})
	if code := w.main("standing", "@octo-cat"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	mu.Lock()
	joined := strings.Join(queries, "\n")
	mu.Unlock()
	contains(t, joined, "is:pr is:merged author:octo-cat -user:octo-cat per_page=30",
		"is:pr is:closed is:unmerged author:octo-cat -user:octo-cat per_page=1",
		"is:pr author:octo-cat -user:octo-cat created:>=2026-11-30T12:00:00+00:00 per_page=1")
	out := w.out.String()
	contains(t, out, "gh bills standing: @octo-cat: emerging_contributor",
		"  External merge ratio: 0.75 (3 merged, 1 closed unmerged, outside their own repositories)",
		"  7-day velocity: 16 pull request(s) opened outside their own repositories",
		"  Burst check: clear", "  Merged into: a/b (2), c/d (1)",
		"  gitbills.com passport: not available yet", "  Passport: "+w.origin.URL+"/contributors/octo-cat")

	mu.Lock()
	inner = searchHandler(0, 9, 30)
	mu.Unlock()
	if code := w.main("standing", "octo-cat", "--json"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var s standing
	if err := json.Unmarshal(w.out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Protocol != "gitbills-standing/2" || s.Tier != "high_volume_low_merge" || !s.BurstWarning || *s.ExternalMergeRate != 0 {
		t.Fatalf("json: %s", w.out.String())
	}
	if code := w.main("standing", "octo-cat", "--markdown"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	contains(t, w.out.String(), "**GitBills standing:** `octo-cat` is `high_volume_low_merge` (**burst warning**): 0 merged and 9 closed unmerged",
		"[Contributor Passport]("+w.origin.URL+"/contributors/octo-cat)")
}

func TestStandingFailures(t *testing.T) {
	w := newWorld(t)
	w.api.json("/search/issues", 422, `{"message":"Validation Failed"}`)
	if code := w.main("standing", "ghost-user"); code != 1 || !strings.Contains(w.err.String(), "@ghost-user was not found on GitHub") {
		t.Fatalf("422: %d %s", code, w.err.String())
	}
	for _, body := range []string{`{"items":[]}`, `{"total_count":-1}`, `{"total_count":9007199254740991}`, `{"total_count":"5"}`} {
		w.api.json("/search/issues", 200, body)
		if code := w.main("standing", "octo"); code != 1 || !strings.Contains(w.err.String(), "without a usable total_count") {
			t.Fatalf("%s: %d %s", body, code, w.err.String())
		}
	}
	// Whole numbers decide the breaker even at the largest counts JSON carries exactly (no overflow).
	if status, _ := breakerHealth(ptr(int64(maxSafeInt)), ptr(int64(maxSafeInt/2))); status != "tripped" {
		t.Fatalf("huge counts: %s", status)
	}
	for _, bad := range []string{"bad--login", "-x-", "a_b", strings.Repeat("a", 40)} {
		if code := w.main("standing", bad); code != 2 {
			t.Fatalf("%s: exit %d", bad, code)
		}
	}
	if code := w.main("standing"); code != 2 {
		t.Fatal("a login is required")
	}
}

func TestStandingRetriesAnOversizedSearchAsACount(t *testing.T) {
	w := newWorld(t)
	inner := searchHandler(4, 0, 1)
	w.api.handle("/search/issues", func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("per_page") == "30" {
			_, _ = rw.Write([]byte(strings.Repeat(" ", int(maxBody)+10)))
			return
		}
		inner(rw, r)
	})
	if code := w.main("standing", "octo", "--json"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	contains(t, w.out.String(), `"external_merged": 4`, `"top_repos": []`)
}
