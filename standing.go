package main

import (
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Standing: a login's pull requests outside their own repositories on GitHub (merged, closed unmerged, opened in the
// last 7 days) and gitbills.com's passport (gitbills-standing/1), as gitbills-standing/2.

const (
	standingProtocol = "gitbills-standing/1"
	standingView     = "gitbills-standing/2"
	breakerPct       = 22
	breakerMinJudged = 3
)

var avalStatusRE = regexp.MustCompile(`^[a-z_]{1,32}$`)

type repoCount struct {
	Repo   string `json:"repo"`
	Merged int64  `json:"merged"`
}

type scoutCounts struct {
	Merged   *int64 `json:"merged"`
	Rejected *int64 `json:"rejected"`
	Judged   *int64 `json:"judged"`
}

type breaker struct {
	Server       *string  `json:"server"`
	Local        string   `json:"local"`
	AdverseRate  *float64 `json:"adverse_rate"`
	AdversePct   *float64 `json:"adverse_pct"`
	ThresholdPct int      `json:"threshold_pct"`
	MinJudged    int      `json:"min_judged"`
}

type passport struct {
	Protocol          string      `json:"protocol"`
	Login             string      `json:"login"`
	ProfileURL        string      `json:"profile_url"`
	Known             *bool       `json:"known"`
	MergedPRs         int64       `json:"merged_prs"`
	RecentReceipts    []string    `json:"recent_receipts"`
	Scout             scoutCounts `json:"scout"`
	RecentAvals       []string    `json:"recent_avals"`
	VouchLineCapacity *int64      `json:"vouch_line_capacity"`
	CircuitBreaker    breaker     `json:"circuit_breaker"`
}

type standing struct {
	Protocol               string      `json:"protocol"`
	Login                  string      `json:"login"`
	ProfileURL             string      `json:"profile_url"`
	Tier                   string      `json:"tier"`
	ExternalMerged         int64       `json:"external_merged"`
	ExternalClosedUnmerged int64       `json:"external_closed_unmerged"`
	ExternalMergeRate      *float64    `json:"external_merge_rate"`
	Recent7dPRs            int64       `json:"recent_7d_prs"`
	BurstWarning           bool        `json:"burst_warning"`
	TopRepos               []repoCount `json:"top_repos"`
	IncompleteResults      bool        `json:"incomplete_results"`
	Passport               *passport   `json:"passport"`
}

// breakerHealth is the Scout circuit breaker from the counts: tripped once 3 avals are judged and over 22% were rejected
// as slop (whole numbers decide: rejected * 10,000 > judged * 2,200).
func breakerHealth(judged, rejected *int64) (string, *float64) {
	if judged == nil || rejected == nil || *judged < 0 || *rejected < 0 || *rejected > *judged {
		return "unknown", nil
	}
	pct := 0.0
	if *judged > 0 {
		pct = math.Floor(float64(*rejected)/float64(*judged)*1000+0.5) / 10
	}
	if *judged < breakerMinJudged {
		return "warming_up", &pct
	}
	// rejected * 10,000 > judged * 2,200 (22%), both sides divided by 200 so that counts up to 2^53 cannot overflow.
	if *rejected*50 > *judged*11 {
		return "tripped", &pct
	}
	return "clear", &pct
}

// standingTier: the merge rate in basis points rounds half up, then the first tier that holds.
func standingTier(merged, closedUnmerged, recent7d int64) (string, *float64, bool) {
	resolved := merged + closedUnmerged
	bp := int64(-1)
	if resolved > 0 {
		bp = (merged*20000 + resolved) / (resolved * 2)
	}
	burst := recent7d >= 15 && (bp < 0 || bp < 2500)
	var rate *float64
	if bp >= 0 {
		rate = ptr(float64(bp) / 10000)
	}
	switch {
	case merged >= 5 && bp >= 7000 && !burst:
		return "proven_contributor", rate, burst
	case burst || (resolved >= 5 && bp < 2500):
		return "high_volume_low_merge", rate, burst
	case merged >= 1:
		return "emerging_contributor", rate, burst
	}
	return "newcomer", rate, burst
}

func recordRef(o map[string]any) string {
	n, ok := positive(o["pr_number"])
	repo, isStr := asStr(o["repo"])
	if !ok || !isStr {
		return ""
	}
	r, err := cleanRepo(repo)
	if err != nil {
		return ""
	}
	return r + "#" + strconv.FormatInt(n, 10)
}

func rate(v any) *float64 {
	f, ok := number(v)
	if !ok || f < 0 || f > 1 {
		return nil
	}
	return &f
}

// normalizePassport is gitbills.com's passport as checked counts, and the breaker as gitbills.com and the counts see it.
func normalizePassport(j any, login, origin string) *passport {
	o := asObj(j)
	st := asObj(o["stats"])
	cb := asObj(o["circuit_breaker"])
	records := func(k string) []map[string]any {
		var out []map[string]any
		for _, x := range asArr(o[k]) {
			if m := asObj(x); m != nil {
				out = append(out, m)
			}
		}
		return out
	}
	p := &passport{Protocol: standingProtocol, Login: login, ProfileURL: origin + "/contributors/" + login,
		RecentReceipts: []string{}, RecentAvals: []string{}}
	if k, ok := o["known"].(bool); ok {
		p.Known = ptr(k)
	}
	receipts := records("merge_receipts")
	p.MergedPRs = int64(len(receipts))
	if n, ok := count(st["merged_prs"]); ok {
		p.MergedPRs = n
	}
	for _, r := range receipts {
		if ref := recordRef(r); ref != "" && len(p.RecentReceipts) < 5 {
			p.RecentReceipts = append(p.RecentReceipts, ref)
		}
	}
	if n, ok := count(st["scouted_merged_prs"]); ok {
		p.Scout.Merged = ptr(n)
	}
	if n, ok := count(st["scouted_rejected_prs"]); ok {
		p.Scout.Rejected = ptr(n)
	}
	if p.Scout.Merged != nil && p.Scout.Rejected != nil {
		p.Scout.Judged = ptr(*p.Scout.Merged + *p.Scout.Rejected)
	}
	for _, x := range records("scout_avals") {
		ref := recordRef(x)
		if ref == "" || len(p.RecentAvals) == 5 {
			continue
		}
		if s, ok := asStr(x["status"]); ok && avalStatusRE.MatchString(s) {
			ref += " " + s
		}
		p.RecentAvals = append(p.RecentAvals, ref)
	}
	if n, ok := count(o["vouch_line_capacity"]); ok {
		p.VouchLineCapacity = ptr(n)
	}
	local, pct := breakerHealth(p.Scout.Judged, p.Scout.Rejected)
	p.CircuitBreaker = breaker{Local: local, AdversePct: pct, ThresholdPct: breakerPct, MinJudged: breakerMinJudged}
	if t, ok := cb["tripped"].(bool); ok {
		p.CircuitBreaker.Server = ptr(map[bool]string{true: "tripped", false: "clear"}[t])
	}
	p.CircuitBreaker.AdverseRate = rate(st["adverse_rate"])
	if p.CircuitBreaker.AdverseRate == nil {
		p.CircuitBreaker.AdverseRate = rate(cb["adverse_rate"])
	}
	return p
}

type searchAnswer struct {
	total      int64
	items      []any
	incomplete bool
}

// searchPRs counts GitHub's pull requests for one query (per page above 1 also lists the newest ones).
func (a *app) searchPRs(q string, perPage int, login string) (*searchAnswer, error) {
	v := url.Values{}
	v.Set("q", "is:pr "+q)
	v.Set("per_page", strconv.Itoa(perPage))
	if perPage > 1 {
		v.Set("sort", "created")
		v.Set("order", "desc")
	}
	r, err := a.githubGet("/search/issues?"+v.Encode(), maxBody)
	if err != nil {
		if perPage > 1 && errCode(err) == "response_too_large" {
			return a.searchPRs(q, 1, login)
		}
		return nil, err
	}
	if r.status == 422 {
		return nil, newErr("not_found", "@%s was not found on GitHub", login)
	}
	if r.status != 200 {
		return nil, httpFail(r.status, a.apiHost(), "the pull request search")
	}
	o := asObj(r.json)
	total, ok := count(o["total_count"])
	if !ok || total > 1e12 {
		return nil, newErr("invalid_response", "GitHub search answered without a usable total_count")
	}
	inc, _ := o["incomplete_results"].(bool)
	return &searchAnswer{total: total, items: asArr(o["items"]), incomplete: inc}, nil
}

// fetchStanding runs the three searches and reads the passport at once; any search failing fails the standing.
func (a *app) fetchStanding(login string) (*standing, error) {
	who := login
	ext := "author:" + who + " -user:" + who
	since := a.now().UTC().Add(-7*24*time.Hour).Format("2006-01-02T15:04:05") + "+00:00"
	queries := []struct {
		q    string
		page int
	}{{"is:merged " + ext, 30}, {"is:closed is:unmerged " + ext, 1}, {ext + " created:>=" + since, 1}}
	results := make([]*searchAnswer, len(queries))
	errs := make([]error, len(queries))
	var pass *passport
	var wg sync.WaitGroup
	for i, q := range queries {
		wg.Add(1)
		go func(i int, q string, page int) {
			defer wg.Done()
			results[i], errs[i] = a.searchPRs(q, page, who)
		}(i, q.q, q.page)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		r, err := a.originGet("/contributors/"+who+"?format=json", a.timeout, maxBody)
		if err != nil || r.status != 200 {
			return
		}
		o := asObj(r.json)
		if o != nil && o["protocol"] == standingProtocol && asObj(o["stats"]) != nil {
			pass = normalizePassport(o, who, a.originBase())
		}
	}()
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	m, c, w := results[0], results[1], results[2]
	tally := map[string]int64{}
	for _, it := range m.items {
		u := strOr(asObj(it)["repository_url"])
		if i := strings.LastIndex(u, "/repos/"); i >= 0 {
			if r, err := cleanRepo(u[i+len("/repos/"):]); err == nil {
				tally[r]++
			}
		}
	}
	top := make([]repoCount, 0, len(tally))
	for r, n := range tally {
		top = append(top, repoCount{Repo: r, Merged: n})
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Merged != top[j].Merged {
			return top[i].Merged > top[j].Merged
		}
		return top[i].Repo < top[j].Repo
	})
	if len(top) > 5 {
		top = top[:5]
	}
	tier, mergeRate, burst := standingTier(m.total, c.total, w.total)
	return &standing{Protocol: standingView, Login: who, ProfileURL: a.originBase() + "/contributors/" + who, Tier: tier,
		ExternalMerged: m.total, ExternalClosedUnmerged: c.total, ExternalMergeRate: mergeRate, Recent7dPRs: w.total,
		BurstWarning: burst, TopRepos: top, IncompleteResults: m.incomplete || c.incomplete || w.incomplete, Passport: pass}, nil
}

func fmtRate(r *float64) string {
	if r == nil {
		return "none yet"
	}
	return strconv.FormatFloat(*r, 'f', -1, 64)
}

func optInt(v *int64) string {
	if v == nil {
		return "?"
	}
	return strconv.FormatInt(*v, 10)
}

func burstLine(s *standing) string {
	if s.BurstWarning {
		return "Burst warning: " + strconv.FormatInt(s.Recent7dPRs, 10) + " opened in 7 days at a merge rate under 0.25"
	}
	return "Burst check: clear (a warning takes 15 or more in 7 days at a merge rate under 0.25)"
}

func countsPhrase(s *standing) string {
	return strconv.FormatInt(s.ExternalMerged, 10) + " merged and " + strconv.FormatInt(s.ExternalClosedUnmerged, 10) +
		" closed unmerged outside their own repositories (merge rate " + fmtRate(s.ExternalMergeRate) + "), " +
		strconv.FormatInt(s.Recent7dPRs, 10) + " opened in 7 days"
}

func passportLines(p *passport, indent string) []string {
	if p == nil {
		return []string{indent + "gitbills.com passport: not available yet"}
	}
	cb, sc := p.CircuitBreaker, p.Scout
	shown := cb.Local
	if cb.Server != nil {
		shown = *cb.Server
	} else if cb.Local == "warming_up" {
		shown = "clear"
	}
	recent := func(l []string) string {
		if len(l) == 0 {
			return ""
		}
		return " (recent: " + strings.Join(l, ", ") + ")"
	}
	head := indent + "gitbills.com passport"
	if p.Known != nil && !*p.Known {
		head += " (no record yet: every count starts at 0)"
	}
	b := indent + "Circuit breaker: " + shown
	if cb.Server == nil {
		b += " (from the counts)"
	} else if cb.Local != "unknown" && (*cb.Server == "tripped") != (cb.Local == "tripped") {
		b += "; the counts here say " + cb.Local
	}
	if cb.AdversePct == nil {
		b += " (adverse rate unknown"
	} else {
		b += " (" + strconv.FormatFloat(*cb.AdversePct, 'f', -1, 64) + "% of " + optInt(sc.Judged) + " judged avals rejected as slop"
	}
	b += "; trips above " + strconv.Itoa(cb.ThresholdPct) + "% once " + strconv.Itoa(cb.MinJudged) + " are judged)"
	return []string{head + ":",
		indent + "Verified merge receipts: " + strconv.FormatInt(p.MergedPRs, 10) + recent(p.RecentReceipts),
		indent + "Scout avals: " + optInt(sc.Merged) + " merged, " + optInt(sc.Rejected) + " rejected as slop" +
			recent(p.RecentAvals) + "; vouch line " + optInt(p.VouchLineCapacity),
		b}
}

func formatStandingTerminal(s *standing) string {
	lines := []string{"gh bills standing: @" + s.Login + ": " + s.Tier,
		"  External merge ratio: " + fmtRate(s.ExternalMergeRate) + " (" + strconv.FormatInt(s.ExternalMerged, 10) +
			" merged, " + strconv.FormatInt(s.ExternalClosedUnmerged, 10) + " closed unmerged, outside their own repositories)",
		"  7-day velocity: " + strconv.FormatInt(s.Recent7dPRs, 10) + " pull request(s) opened outside their own repositories",
		"  " + burstLine(s)}
	if len(s.TopRepos) > 0 {
		parts := make([]string, len(s.TopRepos))
		for i, r := range s.TopRepos {
			parts[i] = r.Repo + " (" + strconv.FormatInt(r.Merged, 10) + ")"
		}
		lines = append(lines, "  Merged into: "+strings.Join(parts, ", "))
	}
	if s.IncompleteResults {
		lines = append(lines, "  Note: GitHub marked a search incomplete, so a count may be low.")
	}
	lines = append(lines, passportLines(s.Passport, "  ")...)
	lines = append(lines, "  Passport: "+s.ProfileURL)
	return strings.Join(lines, "\n")
}

func formatStandingMarkdown(s *standing) string {
	top := make([]string, len(s.TopRepos))
	for i, r := range s.TopRepos {
		top[i] = "`" + r.Repo + "` (" + strconv.FormatInt(r.Merged, 10) + ")"
	}
	burst := ""
	if s.BurstWarning {
		burst = " (**burst warning**)"
	}
	second := ""
	if len(top) > 0 {
		second = "Merged into " + strings.Join(top, ", ") + ". "
	}
	return "**GitBills standing:** `" + s.Login + "` is `" + s.Tier + "`" + burst + ": " + countsPhrase(s) + ".\n" +
		second + "From public GitHub data: [Contributor Passport](" + s.ProfileURL + ")"
}

func (a *app) cmdStanding(args []string) (int, error) {
	p, err := parseArgs(args, nil, []string{"--json", "--markdown"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills standing LOGIN [--json | --markdown]\n" +
			"Pull requests outside LOGIN's own repositories on GitHub: merge ratio, opened in the last 7 days, burst check\n" +
			"(15 or more in 7 days at a merge rate under 0.25), and the gitbills.com Contributor Passport.")
		return 0, nil
	}
	if err := exclusive(p, "--json", "--markdown"); err != nil {
		return 2, err
	}
	if len(p.pos) != 1 {
		return 2, usageErr("name one GitHub login: gh bills standing LOGIN")
	}
	login, err := cleanLogin(p.pos[0])
	if err != nil {
		return 2, err
	}
	s, err := a.fetchStanding(login)
	if err != nil {
		return 1, err
	}
	switch {
	case p.flags["--json"]:
		if err := a.printJSON(s); err != nil {
			return 1, err
		}
	case p.flags["--markdown"]:
		a.out(formatStandingMarkdown(s))
	default:
		a.out(formatStandingTerminal(s))
	}
	return 0, nil
}
