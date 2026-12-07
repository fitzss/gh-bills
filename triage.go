package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// The cockpit: gitbills.com's live triage of a repository's open pull requests (gitbills-triage/1), checked row by row.

var triageBuckets = []struct{ id, label string }{
	{"ready_for_review", "Ready for review"},
	{"needs_vouch", "Needs vouch"},
	{"batch_or_defer", "Batch / defer"},
	{"attention_required", "Attention required"},
}

var bucketAliases = map[string]string{
	"ready_for_review": "ready_for_review", "attention_required": "attention_required",
	"newcomers_awaiting_vouch": "needs_vouch", "needs_vouch_or_bond": "needs_vouch", "needs_vouch": "needs_vouch",
	"batch_triage_bursts_and_vendors": "batch_or_defer", "batch_or_defer": "batch_or_defer",
}

var triageProtocolRE = regexp.MustCompile(`triage`)

type triageRow struct {
	Number       int64    `json:"number"`
	Title        string   `json:"title"`
	Author       *string  `json:"author"`
	Reasons      []string `json:"reasons"`
	HeadSHA      *string  `json:"head_sha"`
	VouchCommand *string  `json:"vouch_command"`
	CommitURL    *string  `json:"commit_url"`
}

type bucketSet struct {
	ReadyForReview    []*triageRow `json:"ready_for_review"`
	NeedsVouch        []*triageRow `json:"needs_vouch"`
	BatchOrDefer      []*triageRow `json:"batch_or_defer"`
	AttentionRequired []*triageRow `json:"attention_required"`
}

func (b *bucketSet) list(id string) *[]*triageRow {
	switch id {
	case "ready_for_review":
		return &b.ReadyForReview
	case "needs_vouch":
		return &b.NeedsVouch
	case "batch_or_defer":
		return &b.BatchOrDefer
	}
	return &b.AttentionRequired
}

type triage struct {
	Protocol        string    `json:"protocol"`
	Repo            string    `json:"repo"`
	SourceURL       string    `json:"source_url"`
	Scanned         int64     `json:"scanned"`
	Buckets         bucketSet `json:"buckets"`
	SkippedTooLarge []int64   `json:"skipped_too_large"`
}

func (t *triage) setHead(r *triageRow, sha string) {
	r.HeadSHA = ptr(sha)
	r.CommitURL = ptr(commitURL(t.Repo, r.Number, sha))
}

// normalizeTriage keeps four buckets of checked rows: numbers, titles for display, logins, codes and full SHAs only.
func normalizeTriage(j any, repo, sourceURL string) *triage {
	o := asObj(j)
	t := &triage{Protocol: "gitbills-triage/1", Repo: repo, SourceURL: sourceURL, SkippedTooLarge: []int64{}}
	for _, b := range triageBuckets {
		*t.Buckets.list(b.id) = []*triageRow{}
	}
	byNumber := map[int64]string{}
	var order []int64
	if bk := asObj(o["buckets"]); bk != nil {
		for _, id := range sortedKeys(bk) {
			b, ok := bucketAliases[id]
			if !ok {
				continue
			}
			for i, n := range asArr(bk[id]) {
				if i == 100 {
					break
				}
				if num, ok := positive(n); ok {
					if _, seen := byNumber[num]; !seen {
						order = append(order, num)
					}
					byNumber[num] = b
				}
			}
		}
	}
	seen := map[int64]bool{}
	rows := asArr(o["prs"])
	if len(rows) > 100 {
		rows = rows[:100]
	}
	for _, raw := range rows {
		row := asObj(raw)
		if row == nil {
			continue
		}
		num, ok := positive(pick(row, "pr_number", "number"))
		if !ok || seen[num] {
			continue
		}
		bucket := ""
		if id, ok := asStr(row["bucket"]); ok {
			bucket = bucketAliases[id]
		}
		if bucket == "" {
			bucket = byNumber[num]
		}
		if bucket == "" {
			continue
		}
		seen[num] = true
		r := &triageRow{Number: num, Title: displayText(strOr(row["title"]), 120), Reasons: []string{}}
		if login := loginOf(pick(row, "author", "user")); login != "" {
			r.Author = ptr(login)
		}
		reasons := codeList(pick(row, "bucket_reasons", "reasons", "attention_reasons"))
		reasons = append(reasons, codeList(row["queue_flags"])...)
		have := map[string]bool{}
		for _, c := range reasons {
			if !have[c] {
				have[c] = true
				r.Reasons = append(r.Reasons, c)
			}
		}
		head := shaOf(row["head_sha"])
		if head == "" && row["head_sha"] == nil {
			head = shaOf(asObj(row["head"])["sha"])
		}
		if head != "" {
			t.setHead(r, head)
			if bucket == "needs_vouch" {
				r.VouchCommand = ptr(vouchCommand(head, false))
			}
		}
		*t.Buckets.list(bucket) = append(*t.Buckets.list(bucket), r)
	}
	for _, n := range order {
		if !seen[n] {
			b := byNumber[n]
			*t.Buckets.list(b) = append(*t.Buckets.list(b), &triageRow{Number: n, Reasons: []string{}})
		}
	}
	for _, s := range asArr(o["skipped_too_large"]) {
		v := s
		if so := asObj(s); so != nil {
			v = pick(so, "pr_number", "number")
		}
		if n, ok := positive(v); ok {
			t.SkippedTooLarge = append(t.SkippedTooLarge, n)
			if len(t.SkippedTooLarge) == 50 {
				break
			}
		}
	}
	total := int64(0)
	for _, b := range triageBuckets {
		total += int64(len(*t.Buckets.list(b.id)))
	}
	t.Scanned = total
	if n, ok := positive(asObj(o["summary"])["total_scanned"]); ok {
		t.Scanned = n
	}
	return t
}

// fetchTriage asks gitbills.com to triage the queue now (POST), or reads its repository page when the POST is not there.
func (a *app) fetchTriage(repo string, limit int) (*triage, error) {
	origin := a.originBase()
	body, _ := json.Marshal(map[string]any{"repo": repo, "limit": limit})
	r, err := a.do("POST", origin+"/pilot/v1/gate/triage-repo", body, map[string]string{"Content-Type": "application/json"},
		a.triageTimeout, maxBody)
	if err != nil {
		return nil, err
	}
	if r.status == 404 || r.status == 405 {
		r, err = a.do("GET", origin+"/"+repo+"?format=json&limit="+strconv.Itoa(limit), nil, nil, a.triageTimeout, maxBody)
		if err != nil {
			return nil, err
		}
	}
	o := asObj(r.json)
	if r.status != 200 || o == nil {
		status := r.status
		if status == 200 {
			status = 502
		}
		return nil, httpFail(status, a.originHost(), "the "+repo+" triage")
	}
	// A scan names its protocol (when it does) as a triage, with buckets of numbers and a list of rows; the repository
	// page's descriptor (buckets as a list of labels) is no scan.
	proto, isStr := asStr(o["protocol"])
	_, prsList := o["prs"].([]any)
	if (isStr && !triageProtocolRE.MatchString(proto)) || asObj(o["buckets"]) == nil || !prsList {
		return nil, newErr("not_available", "gitbills.com has no triage of %s yet", repo)
	}
	return normalizeTriage(o, repo, origin+"/"+repo), nil
}

// fillHeadSHAs reads, from GitHub, the head commit of up to 10 Needs vouch rows that came without one.
func (a *app) fillHeadSHAs(t *triage) {
	var missing []*triageRow
	for _, r := range t.Buckets.NeedsVouch {
		if r.HeadSHA == nil && len(missing) < 10 {
			missing = append(missing, r)
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, r := range missing {
		wg.Add(1)
		go func(r *triageRow) {
			defer wg.Done()
			pr, err := a.fetchPR(t.Repo, r.Number)
			if err != nil || pr.HeadSHA == nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			t.setHead(r, *pr.HeadSHA)
			r.VouchCommand = ptr(vouchCommand(*pr.HeadSHA, false))
		}(r)
	}
	wg.Wait()
}

func (a *app) cmdCockpit(repo string, p *parsed) (int, error) {
	limit := 12
	if v, ok := p.values["--limit"]; ok {
		n, ok := parseNumber(v)
		if !ok || len(v) > 2 || n < 1 || n > 20 {
			return 2, usageErr("--limit must be 1 to 20")
		}
		limit = int(n)
	}
	t, err := a.fetchTriage(repo, limit)
	if err != nil {
		return 1, err
	}
	a.fillHeadSHAs(t)
	switch {
	case p.flags["--json"]:
		if err := a.printJSON(t); err != nil {
			return 1, err
		}
	case p.flags["--markdown"]:
		a.out(formatTriageMarkdown(t))
	default:
		a.out(formatTriageTerminal(t))
	}
	return 0, nil
}

func rowAuthor(r *triageRow) string {
	if r.Author == nil {
		return ""
	}
	return " by @" + *r.Author
}

func formatTriageTerminal(t *triage) string {
	lines := []string{"gh bills: " + t.Repo + ", " + strconv.FormatInt(t.Scanned, 10) + " open pull request(s) triaged by gitbills.com"}
	vouchable := false
	for _, b := range triageBuckets {
		rows := *t.Buckets.list(b.id)
		lines = append(lines, "  "+b.label+" ("+strconv.Itoa(len(rows))+")")
		for _, r := range rows {
			l := "    #" + strconv.FormatInt(r.Number, 10)
			if r.Title != "" {
				l += " " + r.Title
			}
			l += rowAuthor(r)
			if len(r.Reasons) > 0 {
				l += " (" + strings.Join(r.Reasons, ", ") + ")"
			}
			lines = append(lines, l)
			if b.id != "needs_vouch" {
				continue
			}
			if r.HeadSHA != nil {
				vouchable = true
				lines = append(lines, "      gh bills vouch "+t.Repo+"#"+strconv.FormatInt(r.Number, 10)+" "+*r.HeadSHA+" --post")
				lines = append(lines, "        after reading "+*r.CommitURL)
			} else {
				lines = append(lines, "      gh bills vouch "+t.Repo+"#"+strconv.FormatInt(r.Number, 10)+" (names the head commit to vouch for)")
			}
		}
	}
	if vouchable {
		lines = append(lines, "  A vouch names one commit: --post posts it only while that commit is still the head.")
	}
	if len(t.SkippedTooLarge) > 0 {
		lines = append(lines, "  Too large to scan: "+hashList(t.SkippedTooLarge))
	}
	lines = append(lines, "  X-Ray one: gh bills "+t.Repo+"#N", "  Live queue: "+t.SourceURL)
	return strings.Join(lines, "\n")
}

func hashList(ns []int64) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = "#" + strconv.FormatInt(n, 10)
	}
	return strings.Join(parts, ", ")
}

func mdPR(repo string, n int64) string {
	return "[#" + strconv.FormatInt(n, 10) + "](" + prURL(repo, n) + ")"
}

func formatTriageMarkdown(t *triage) string {
	out := []string{"### gh bills cockpit: " + mdCode(t.Repo, 120), "",
		strconv.FormatInt(t.Scanned, 10) + " open pull request(s) triaged by gitbills.com.", "",
		"| Bucket | Pull requests |", "|---|---|"}
	for _, b := range triageBuckets {
		rows := *t.Buckets.list(b.id)
		links := make([]string, len(rows))
		for i, r := range rows {
			links[i] = mdPR(t.Repo, r.Number)
		}
		cell := strings.Join(links, ", ")
		if cell == "" {
			cell = "-"
		}
		out = append(out, "| "+b.label+" ("+strconv.Itoa(len(rows))+") | "+cell+" |")
	}
	var vouch []*triageRow
	for _, r := range t.Buckets.NeedsVouch {
		if r.VouchCommand != nil {
			vouch = append(vouch, r)
		}
	}
	if len(vouch) > 0 {
		out = append(out, "", "Vouch commands (a maintainer comments one after reading that exact commit):", "")
		for _, r := range vouch {
			title := r.Title
			if title == "" {
				title = "?"
			}
			out = append(out, "- "+mdPR(t.Repo, r.Number)+" "+mdCode(title, 80)+": `"+*r.VouchCommand+"` ([commit]("+*r.CommitURL+"))")
		}
	}
	if rows := t.Buckets.AttentionRequired; len(rows) > 0 {
		out = append(out, "", "Attention required:", "")
		for _, r := range rows {
			title := r.Title
			if title == "" {
				title = "?"
			}
			why := "see the receipt"
			if len(r.Reasons) > 0 {
				codes := make([]string, len(r.Reasons))
				for i, c := range r.Reasons {
					codes[i] = mdCode(c, 64)
				}
				why = strings.Join(codes, ", ")
			}
			out = append(out, "- "+mdPR(t.Repo, r.Number)+" "+mdCode(title, 80)+": "+why)
		}
	}
	if len(t.SkippedTooLarge) > 0 {
		links := make([]string, len(t.SkippedTooLarge))
		for i, n := range t.SkippedTooLarge {
			links[i] = mdPR(t.Repo, n)
		}
		out = append(out, "", "Too large to scan: "+strings.Join(links, ", "))
	}
	out = append(out, "", "[Live queue on GitBills]("+t.SourceURL+")")
	return strings.Join(out, "\n")
}
