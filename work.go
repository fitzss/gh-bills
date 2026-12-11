package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// The work feed (gitbills-work-feed/1) and the Suffolk self-vouch: the two commands that close the loop between
// finding a paid work bill and vouching for your own pull request once a clearing transaction exists. Both validate
// every argument locally, before any network call, and both go through app.do (https or loopback http, no redirects
// followed, a deadline, a 2 MiB cap, and never a credential).

// originArg is the --origin value checked as a clean origin, or the configured origin when the flag is absent. A bad
// --origin is a usage error: unlike GITBILLS_ORIGIN it is never silently replaced, because the user just typed it.
func (a *app) originArg(p *parsed) (string, error) {
	v, ok := p.values["--origin"]
	if !ok {
		return a.originBase(), nil
	}
	o, ok := cleanOrigin(v)
	if !ok {
		return "", usageErr("--origin must be https://HOST[:PORT] or http://localhost[:PORT], with no path or credentials")
	}
	return o, nil
}

type workItem struct {
	Repo          string   `json:"repo"`
	Number        int64    `json:"number"`
	Title         string   `json:"title"`
	URL           string   `json:"url,omitempty"`
	Reward        string   `json:"reward,omitempty"`
	RewardCredits *int64   `json:"reward_credits,omitempty"`
	AcceptanceCmd string   `json:"acceptance_cmd,omitempty"`
	Ecosystem     string   `json:"ecosystem,omitempty"`
	Labels        []string `json:"labels,omitempty"`
}

type workFeed struct {
	Protocol  string      `json:"protocol"`
	SourceURL string      `json:"source_url"`
	TotalOpen *int64      `json:"total_open,omitempty"`
	Count     int         `json:"count"`
	Items     []*workItem `json:"items"`
}

// workURLRE is an issue page on github.com, the only link a work item may carry to the terminal.
var workURLRE = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}/issues/[0-9]{1,9}$`)

// normalizeWorkFeed keeps checked rows only: a clean repository, a positive number, display-safe text, and a
// github.com issue URL. The repo filter and the limit apply here, after every row has been checked.
func normalizeWorkFeed(j any, sourceURL, repoFilter string, limit int) *workFeed {
	o := asObj(j)
	f := &workFeed{Protocol: "gitbills-work-feed/1", SourceURL: sourceURL, Items: []*workItem{}}
	if n, ok := count(pick(o, "total_open", "count")); ok {
		f.TotalOpen = ptr(n)
	}
	for _, raw := range asArr(o["items"]) {
		row := asObj(raw)
		if row == nil {
			continue
		}
		repo, err := cleanRepo(strOr(row["repo"]))
		if err != nil {
			continue
		}
		num, ok := positive(row["number"])
		if !ok {
			continue
		}
		if repoFilter != "" && repo != repoFilter {
			continue
		}
		it := &workItem{Repo: repo, Number: num, Title: displayText(strOr(row["title"]), 120),
			Reward: displayText(strOr(row["reward"]), 60), AcceptanceCmd: displayText(strOr(row["acceptance_cmd"]), 80),
			Ecosystem: displayText(strOr(row["ecosystem"]), 30)}
		if u := strOr(row["url"]); workURLRE.MatchString(u) {
			it.URL = u
		} else {
			it.URL = "https://github.com/" + repo + "/issues/" + strconv.FormatInt(num, 10)
		}
		if n, ok := count(row["reward_credits"]); ok {
			it.RewardCredits = ptr(n)
		}
		for _, l := range asArr(row["labels"]) {
			if s, ok := l.(string); ok {
				if s = displayText(s, 40); s != "" {
					it.Labels = append(it.Labels, s)
				}
			}
			if len(it.Labels) == 8 {
				break
			}
		}
		f.Items = append(f.Items, it)
		if len(f.Items) == limit {
			break
		}
	}
	f.Count = len(f.Items)
	return f
}

// cmdWork lists the open work bills of gitbills.com (GET /work.json), optionally for one repository.
func (a *app) cmdWork(args []string) (int, error) {
	p, err := parseArgs(args, []string{"--repo", "--limit", "--origin"}, []string{"--json"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills work [--repo OWNER/REPO] [--limit N] [--origin URL] [--json]\n" +
			"Lists the open work bills gitbills.com tracks (GET /work.json): repository, issue, reward and the\n" +
			"acceptance command. --repo keeps one repository; --limit is 1 to 100 (default 20); --json prints\n" +
			"the checked feed as JSON. --origin is another gitbills.com (https://HOST[:PORT], or http on localhost).")
		return 0, nil
	}
	if len(p.pos) > 0 {
		return 2, usageErr("unexpected argument %s (name a repository with --repo OWNER/REPO)", displayText(p.pos[0], 60))
	}
	repoFilter := ""
	if v, ok := p.values["--repo"]; ok {
		if repoFilter, err = cleanRepo(v); err != nil {
			return 2, err
		}
	}
	limit := 20
	if v, ok := p.values["--limit"]; ok {
		n, ok := parseNumber(v)
		if !ok || n < 1 || n > 100 {
			return 2, usageErr("--limit must be 1 to 100")
		}
		limit = int(n)
	}
	origin, err := a.originArg(p)
	if err != nil {
		return 2, err
	}
	r, err := a.do("GET", origin+"/work.json", nil, nil, a.timeout, maxBody)
	if err != nil {
		return 1, err
	}
	o := asObj(r.json)
	if r.status != 200 || o == nil {
		status := r.status
		if status == 200 {
			status = 502
		}
		return 1, httpFail(status, hostOf(origin), "the work feed")
	}
	if _, ok := o["items"].([]any); !ok {
		return 1, newErr("invalid_response", "the work feed from %s came without an items list", hostOf(origin))
	}
	feed := normalizeWorkFeed(o, origin+"/work", repoFilter, limit)
	if p.flags["--json"] {
		if err := a.printJSON(feed); err != nil {
			return 1, err
		}
		return 0, nil
	}
	a.out(formatWorkTerminal(feed, repoFilter))
	return 0, nil
}

func formatWorkTerminal(f *workFeed, repoFilter string) string {
	head := "gh bills work: " + strconv.Itoa(f.Count) + " open work bill(s)"
	if repoFilter != "" {
		head += " in " + repoFilter
	}
	lines := []string{head}
	for _, it := range f.Items {
		l := "  " + it.Repo + "#" + strconv.FormatInt(it.Number, 10)
		if it.Reward != "" {
			l += " [" + it.Reward + "]"
		}
		if it.Title != "" {
			l += " " + it.Title
		}
		lines = append(lines, l, "    "+it.URL)
		if it.AcceptanceCmd != "" {
			lines = append(lines, "    acceptance: "+it.AcceptanceCmd)
		}
	}
	if f.Count == 0 {
		lines = append(lines, "  none open right now")
	}
	lines = append(lines, "  Work board: "+f.SourceURL)
	return strings.Join(lines, "\n")
}

// A clearing transaction id is 8 to 64 lowercase hex characters; a handle is one word of letters, digits, - and _.
var (
	clearingTxRE = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
	handleRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

type selfVouch struct {
	Protocol     string `json:"protocol"`
	PRRef        string `json:"pr_ref"`
	SelfVouchID  string `json:"self_vouch_id"`
	TxURL        string `json:"tx_url,omitempty"`
	ShortTx      string `json:"short_tx,omitempty"`
	CommentLine  string `json:"comment_line"`
	ClearingTxID string `json:"clearing_tx_id"`
	GitHubLogin  string `json:"github_login"`
	Handle       string `json:"handle,omitempty"`
}

// serverCode is a snake_case error code from a server answer, or "".
func serverCode(o map[string]any) string {
	for _, k := range []string{"error", "code"} {
		if s, ok := o[k].(string); ok && codeRE.MatchString(s) {
			return s
		}
	}
	return ""
}

// cmdSelfVouch asks gitbills.com to verify a clearing transaction against a pull request (POST
// /pilot/v1/gitbills/self-vouch) and prints the comment line that carries the proof onto the pull request.
func (a *app) cmdSelfVouch(args []string) (int, error) {
	p, err := parseArgs(args, []string{"--tx", "--login", "--handle", "--origin"}, []string{"--json"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN [--handle H] [--origin URL] [--json]\n" +
			"Verifies a Suffolk clearing transaction (8 to 64 lowercase hex) for your pull request with\n" +
			"gitbills.com (POST /pilot/v1/gitbills/self-vouch) and prints the self-vouch id, its transaction\n" +
			"page, and the GitBills-Clearing-Tx comment line to paste on the pull request. Every argument is\n" +
			"checked locally before any request is sent.")
		return 0, nil
	}
	if len(p.pos) != 1 {
		return 2, usageErr("usage: gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN [--handle H] [--origin URL] [--json]")
	}
	repo, number, err := parsePrRef(p.pos[0])
	if err != nil {
		return 2, err
	}
	prRef := repo + "#" + strconv.FormatInt(number, 10)
	tx, ok := p.values["--tx"]
	if !ok {
		return 2, usageErr("--tx HEX is required: the clearing transaction id (8 to 64 lowercase hex)")
	}
	if !clearingTxRE.MatchString(tx) {
		return 2, usageErr("--tx must be 8 to 64 lowercase hex characters")
	}
	loginArg, ok := p.values["--login"]
	if !ok {
		return 2, usageErr("--login LOGIN is required: your GitHub login")
	}
	login, err := cleanLogin(loginArg)
	if err != nil {
		return 2, err
	}
	handle := ""
	if v, ok := p.values["--handle"]; ok {
		if !handleRE.MatchString(v) {
			return 2, usageErr("--handle must be 1 to 64 letters, digits, - or _, starting with a letter or digit")
		}
		handle = v
	}
	origin, err := a.originArg(p)
	if err != nil {
		return 2, err
	}
	payload := map[string]any{"pr_ref": prRef, "clearing_tx_id": tx, "github_login": login}
	if handle != "" {
		payload["handle"] = handle
	}
	body, _ := json.Marshal(payload)
	r, err := a.do("POST", origin+"/pilot/v1/gitbills/self-vouch", body,
		map[string]string{"Content-Type": "application/json"}, a.timeout, maxBody)
	if err != nil {
		return 1, err
	}
	o := asObj(r.json)
	if r.status != 200 && r.status != 201 {
		what := "the self-vouch for " + prRef
		if code := serverCode(o); code != "" {
			what += " (" + code + ")"
		}
		return 1, httpFail(r.status, hostOf(origin), what)
	}
	id := displayText(strOr(o["self_vouch_id"]), 80)
	if o == nil || id == "" {
		return 1, newErr("invalid_response", "the self-vouch answer from %s came without a self_vouch_id", hostOf(origin))
	}
	v := &selfVouch{Protocol: "gitbills-self-vouch/1", PRRef: prRef, SelfVouchID: id,
		ClearingTxID: tx, GitHubLogin: login, Handle: handle}
	if u := strOr(o["tx_url"]); pageURLRE.MatchString(u) {
		v.TxURL = u
	}
	if s := strOr(o["short_tx"]); clearingTxRE.MatchString(s) {
		v.ShortTx = s
	}
	// The comment line is rebuilt from checked parts, never copied from the server: GitBills-Clearing-Tx: <short_tx>,
	// with the full transaction id when the answer names no short form.
	short := v.ShortTx
	if short == "" {
		short = tx
	}
	v.CommentLine = "GitBills-Clearing-Tx: " + short
	if p.flags["--json"] {
		if err := a.printJSON(v); err != nil {
			return 1, err
		}
		return 0, nil
	}
	lines := []string{"Self-vouch verified for " + prRef + " by @" + login, "  self_vouch_id: " + v.SelfVouchID}
	if v.TxURL != "" {
		lines = append(lines, "  tx_url: "+v.TxURL)
	}
	lines = append(lines, "  Comment on "+prURL(repo, number)+":", "  "+v.CommentLine)
	a.out(strings.Join(lines, "\n"))
	return 0, nil
}
