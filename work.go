package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	defaultWorkLimit = 25
	maxWorkLimit     = 100
)

var (
	clearingTxRE = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
	handleRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,38}$`)
)

func (a *app) resolveOriginFlag(p *parsed) (string, error) {
	if raw, ok := p.values["--origin"]; ok {
		o, valid := cleanOrigin(raw)
		if !valid {
			return "", newErr("invalid_origin",
				"--origin must be https://HOST[:PORT] or http://localhost[:PORT] (no path or credentials)")
		}
		return o, nil
	}
	return a.originBase(), nil
}

func cleanClearingTx(v string) (string, error) {
	s := strings.TrimSpace(v)
	if !clearingTxRE.MatchString(s) {
		return "", newErr("invalid_tx", "--tx must be 8 to 64 lowercase hexadecimal characters")
	}
	return s, nil
}

func cleanHandle(v string) (string, error) {
	s := strings.TrimPrefix(strings.TrimSpace(v), "@")
	if !handleRE.MatchString(s) {
		return "", newErr("invalid_handle",
			"--handle must be 1 to 39 lowercase letters, digits, underscores or hyphens, starting with a letter or digit")
	}
	return s, nil
}

func workHTTPFail(status int, host, what string) error {
	switch status {
	case 404:
		return newErr("not_found", "%s was not found on %s (HTTP 404)", what, host)
	case 409:
		return newErr("conflict", "%s was rejected as a conflict on %s (HTTP 409)", what, host)
	case 400, 422:
		return newErr("bad_request", "%s was rejected by %s (HTTP %d)", what, host, status)
	case 403, 429:
		return newErr("rate_limited", "%s refused the request (HTTP %d): rate limited or forbidden; retry shortly", host, status)
	}
	return newErr("http_error", "%s answered HTTP %d for %s", host, status, what)
}

type workItem struct {
	BillID        string `json:"bill_id,omitempty"`
	Repo          string `json:"repo"`
	Number        int64  `json:"number,omitempty"`
	Title         string `json:"title"`
	URL           string `json:"url,omitempty"`
	Reward        string `json:"reward,omitempty"`
	RewardCredits int64  `json:"reward_credits,omitempty"`
	Ecosystem     string `json:"ecosystem,omitempty"`
}

// cmdWork fetches ${origin}/work.json, validates --repo and --limit locally before any network call, and renders
// a clean terminal list or raw JSON.
func (a *app) cmdWork(args []string) (int, error) {
	p, err := parseArgs(args, []string{"--repo", "--limit", "--origin"}, []string{"--json"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills work [--repo OWNER/REPO] [--limit N] [--origin URL] [--json]\n" +
			"Lists open GitBills work items from ${origin}/work.json (bounded read, no redirects).\n" +
			"  --repo OWNER/REPO  Filter items to one repository.\n" +
			"  --limit N          Maximum items to show (1..100, default 25).\n" +
			"  --origin URL       Override GITBILLS_ORIGIN (https://HOST[:PORT] or loopback http).\n" +
			"  --json             Print the JSON response.")
		return 0, nil
	}
	if len(p.pos) > 0 {
		return 2, usageErr("unexpected argument %s (use --repo OWNER/REPO)", displayText(p.pos[0], 60))
	}
	repoFilter := ""
	if rawRepo, ok := p.values["--repo"]; ok {
		repoFilter, err = cleanRepo(rawRepo)
		if err != nil {
			return 2, err
		}
	}
	limit := defaultWorkLimit
	if rawLimit, ok := p.values["--limit"]; ok {
		n, err := strconv.Atoi(strings.TrimSpace(rawLimit))
		if err != nil || n < 1 || n > maxWorkLimit {
			return 2, newErr("invalid_limit", "--limit must be a whole number from 1 to %d", maxWorkLimit)
		}
		limit = n
	}
	origin, err := a.resolveOriginFlag(p)
	if err != nil {
		return 2, err
	}

	ans, err := a.originGetAt(origin, "/work.json", a.timeout, maxBody)
	if err != nil {
		return 1, err
	}
	host := hostOf(origin)
	if ans.status != 200 {
		return 1, workHTTPFail(ans.status, host, "/work.json")
	}
	root := asObj(ans.json)
	if root == nil {
		return 1, newErr("invalid_response", "%s returned /work.json in a form gh bills does not read", host)
	}
	rawItems := asArr(root["items"])
	if rawItems == nil {
		if root["items"] != nil {
			return 1, newErr("invalid_response", "%s returned /work.json with a non-list items field", host)
		}
		rawItems = []any{}
	}

	filteredRaw := make([]any, 0, len(rawItems))
	items := make([]workItem, 0, len(rawItems))
	for _, entry := range rawItems {
		m := asObj(entry)
		if m == nil {
			continue
		}
		repo := strings.ToLower(strings.TrimSpace(strOr(m["repo"])))
		if repoFilter != "" && repo != repoFilter {
			continue
		}
		filteredRaw = append(filteredRaw, m)
		var num int64
		if n, ok := positive(m["number"]); ok {
			num = n
		}
		var credits int64
		if c, ok := count(m["reward_credits"]); ok {
			credits = c
		}
		items = append(items, workItem{
			BillID:        displayText(strOr(m["bill_id"]), 64),
			Repo:          displayText(strOr(m["repo"]), 120),
			Number:        num,
			Title:         displayText(strOr(m["title"]), 120),
			URL:           displayText(strOr(m["url"]), 200),
			Reward:        displayText(strOr(m["reward"]), 80),
			RewardCredits: credits,
			Ecosystem:     displayText(strOr(m["ecosystem"]), 40),
		})
		if len(items) >= limit {
			break
		}
	}

	if p.flags["--json"] {
		if repoFilter == "" && len(filteredRaw) == len(rawItems) {
			if err := a.printJSON(root); err != nil {
				return 1, err
			}
			return 0, nil
		}
		out := make(map[string]any, len(root))
		for k, v := range root {
			out[k] = v
		}
		out["items"] = filteredRaw
		out["count"] = len(filteredRaw)
		if err := a.printJSON(out); err != nil {
			return 1, err
		}
		return 0, nil
	}

	if len(items) == 0 {
		if repoFilter != "" {
			a.out("No open GitBills work items for " + repoFilter + ".")
		} else {
			a.out("No open GitBills work items.")
		}
		return 0, nil
	}
	header := fmt.Sprintf("GitBills work (%d open):", len(items))
	if repoFilter != "" {
		header = fmt.Sprintf("GitBills work for %s (%d open):", repoFilter, len(items))
	}
	a.out(header)
	for _, it := range items {
		ref := it.Repo
		if it.Number > 0 {
			ref = fmt.Sprintf("%s#%d", it.Repo, it.Number)
		}
		if ref == "" {
			ref = it.BillID
		}
		reward := it.Reward
		if reward == "" && it.RewardCredits > 0 {
			reward = fmt.Sprintf("%d Credits", it.RewardCredits)
		}
		line := "  " + ref
		if reward != "" {
			line += " [" + reward + "]"
		}
		if it.Title != "" {
			line += " " + it.Title
		}
		a.out(line)
		if it.URL != "" {
			a.out("    " + it.URL)
		}
	}
	return 0, nil
}

// cmdSelfVouch validates pr_ref, clearing_tx_id, and github_login locally, posts to
// ${origin}/pilot/v1/gitbills/self-vouch, and prints the verified self_vouch_id, tx_url, and comment line.
func (a *app) cmdSelfVouch(args []string) (int, error) {
	p, err := parseArgs(args, []string{"--tx", "--login", "--handle", "--origin"}, []string{"--json"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN [--handle H] [--origin URL] [--json]\n" +
			"Submits a zero-capital self-vouch to POST ${origin}/pilot/v1/gitbills/self-vouch.\n" +
			"  OWNER/REPO#N   Pull request reference (or github.com PR URL).\n" +
			"  --tx HEX       Clearing transaction ID (8..64 lowercase hex characters).\n" +
			"  --login LOGIN  GitHub login of the contributor.\n" +
			"  --handle H     Optional GitBills handle.\n" +
			"  --origin URL   Override GITBILLS_ORIGIN (https://HOST[:PORT] or loopback http).\n" +
			"  --json         Print the JSON response.")
		return 0, nil
	}
	if len(p.pos) != 1 {
		return 2, usageErr("usage: gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN [--handle H] [--origin URL] [--json]")
	}
	repo, num, err := parsePrRef(p.pos[0])
	if err != nil {
		return 2, err
	}
	prRef := fmt.Sprintf("%s#%d", repo, num)

	rawTx, hasTx := p.values["--tx"]
	if !hasTx || strings.TrimSpace(rawTx) == "" {
		return 2, usageErr("--tx is required (8..64 lowercase hex)")
	}
	txID, err := cleanClearingTx(rawTx)
	if err != nil {
		return 2, err
	}

	rawLogin, hasLogin := p.values["--login"]
	if !hasLogin || strings.TrimSpace(rawLogin) == "" {
		return 2, usageErr("--login is required")
	}
	login, err := cleanLogin(rawLogin)
	if err != nil {
		return 2, err
	}

	handle := ""
	if rawHandle, ok := p.values["--handle"]; ok {
		handle, err = cleanHandle(rawHandle)
		if err != nil {
			return 2, err
		}
	}

	origin, err := a.resolveOriginFlag(p)
	if err != nil {
		return 2, err
	}

	payload := map[string]any{
		"pr_ref":         prRef,
		"clearing_tx_id": txID,
		"github_login":   login,
	}
	if handle != "" {
		payload["handle"] = handle
	}

	ans, err := a.originPostAt(origin, "/pilot/v1/gitbills/self-vouch", payload, a.timeout, maxBody)
	if err != nil {
		return 1, err
	}
	host := hostOf(origin)
	if ans.status != 200 && ans.status != 201 {
		return 1, workHTTPFail(ans.status, host, "self-vouch for "+prRef)
	}
	root := asObj(ans.json)
	if root == nil {
		return 1, newErr("invalid_response", "%s returned self-vouch answer in a form gh bills does not read", host)
	}
	svObj := asObj(root["self_vouch"])
	selfVouchID := displayText(strOr(pick(root, "self_vouch_id", "id")), 120)
	if selfVouchID == "" && svObj != nil {
		selfVouchID = displayText(strOr(pick(svObj, "self_vouch_id", "id")), 120)
	}
	txURL := displayText(strOr(pick(root, "tx_url", "clearing_tx_url", "url")), 240)
	if txURL == "" && svObj != nil {
		txURL = displayText(strOr(pick(svObj, "tx_url", "clearing_tx_url", "url")), 240)
	}
	commentLine := displayText(strOr(pick(root, "comment_line", "pr_comment")), 200)
	if commentLine == "" && svObj != nil {
		commentLine = displayText(strOr(pick(svObj, "comment_line", "pr_comment")), 200)
	}
	if commentLine == "" {
		commentLine = "GitBills-Clearing-Tx: " + txID
	}

	if p.flags["--json"] {
		if err := a.printJSON(root); err != nil {
			return 1, err
		}
		return 0, nil
	}

	a.out("Self-vouch verified for " + prRef)
	if selfVouchID != "" {
		a.out("  self_vouch_id: " + selfVouchID)
	}
	if txURL != "" {
		a.out("  tx_url: " + txURL)
	}
	a.out("  " + commentLine)
	return 0, nil
}
