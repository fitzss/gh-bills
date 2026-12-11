package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// cmdWork lists gitbills work items for a repository (or all), bounded and read-only.
// Usage: gh bills work [--repo OWNER/REPO] [--limit N] [--origin URL] [--json]
func (a *app) cmdWork(args []string) (int, error) {
	p, err := parseArgs(args, []string{"--repo", "--limit", "--origin"}, []string{"--json"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills work [--repo OWNER/REPO] [--limit N] [--origin URL] [--json]\n" +
			"Lists gitbills work items for a repository (or all). Bounded read: GET {origin}/work.json,\n" +
			"strict no-redirect, validated locally before any network call. --repo must be OWNER/REPO;\n" +
			"--limit must be 1..100.")
		return 0, nil
	}

	repo := p.values["--repo"]
	if repo != "" {
		if err := validateRepoRef(repo); err != nil {
			return 2, err
		}
	}

	limit := 20
	if l := p.values["--limit"]; l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > 100 {
			return 2, usageErr("--limit must be an integer 1..100, got %q", l)
		}
		limit = n
	}

	origin := p.values["--origin"]
	if origin == "" {
		origin = a.originBase()
	}
	if err := validateOriginURL(origin); err != nil {
		return 2, err
	}

	// Build the query string correctly: '?' for the first param, '&' after.
	queryParts := []string{}
	if repo != "" {
		queryParts = append(queryParts, "repo="+repo)
	}
	queryParts = append(queryParts, "limit="+strconv.Itoa(limit))
	url := strings.TrimRight(origin, "/") + "/work.json?" + strings.Join(queryParts, "&")

	ans, err := a.do("GET", url, nil, nil, a.timeout, maxBody)
	if err != nil {
		return 1, err
	}
	if ans.status != 200 {
		return 1, newErr("http_error", "gitbills answered HTTP %d for %s", ans.status, url)
	}

	items, err := parseWorkItems(ans.json)
	if err != nil {
		return 1, err
	}
	if len(items) > limit {
		items = items[:limit]
	}

	if p.flags["--json"] {
		out, err := json.MarshalIndent(items, "", "  ")
		if err != nil {
			return 1, newErr("encode_error", "could not encode work items: %v", err)
		}
		a.out(string(out))
		return 0, nil
	}

	if len(items) == 0 {
		a.out("No work items found.")
		return 0, nil
	}

	a.out(fmt.Sprintf("%d work item(s):", len(items)))
	for i, it := range items {
		a.out(fmt.Sprintf("%2d. [%s] %s (%s)", i+1, it.Status, it.Title, it.Repo))
		if it.Reward != "" {
			a.out("    reward: " + it.Reward)
		}
		if it.URL != "" {
			a.out("    " + it.URL)
		}
	}
	return 0, nil
}

type workItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Repo   string `json:"repo"`
	Status string `json:"status"`
	Reward string `json:"reward"`
	URL    string `json:"url"`
}

func parseWorkItems(v any) ([]workItem, error) {
	if v == nil {
		return nil, nil
	}
	// The answer may be a top-level array or an object with a "items"/"work" key.
	var arr []any
	switch t := v.(type) {
	case []any:
		arr = t
	case map[string]any:
		for _, key := range []string{"items", "work", "data"} {
			if sub, ok := t[key].([]any); ok {
				arr = sub
				break
			}
		}
	}
	if arr == nil {
		return nil, newErr("invalid_response", "gitbills work answer was not a list of items")
	}
	items := make([]workItem, 0, len(arr))
	for _, raw := range arr {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		it := workItem{}
		if s, ok := m["id"].(string); ok {
			it.ID = s
		}
		if s, ok := m["title"].(string); ok {
			it.Title = s
		}
		if s, ok := m["repo"].(string); ok {
			it.Repo = s
		}
		if s, ok := m["status"].(string); ok {
			it.Status = s
		}
		if s, ok := m["reward"].(string); ok {
			it.Reward = s
		}
		if s, ok := m["url"].(string); ok {
			it.URL = s
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, nil
}

func validateRepoRef(repo string) error {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return usageErr("--repo must be OWNER/REPO, got %q", repo)
	}
	for _, part := range parts {
		for _, r := range part {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
				return usageErr("--repo contains an invalid character in %q", repo)
			}
		}
	}
	return nil
}
