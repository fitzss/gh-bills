package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

var txHexRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
var prRefRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[0-9]+$`)
var loginRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)

// cmdSelfVouch posts a self-vouch for one pull request against the gitbills pilot API.
// Usage: gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN [--handle H] [--origin URL] [--json]
func (a *app) cmdSelfVouch(args []string) (int, error) {
	p, err := parseArgs(args, map[string]string{"--tx": "", "--login": "", "--handle": "", "--origin": ""}, []string{"--json"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN [--handle H] [--origin URL] [--json]\n" +
			"Posts a self-vouch for one pull request. Validates pr_ref, clearing_tx_id (8..64 lowercase hex)\n" +
			"and github_login locally before calling POST {origin}/pilot/v1/gitbills/self-vouch.")
		return 0, nil
	}
	if len(p.pos) < 1 {
		return 2, usageErr("usage: gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN")
	}
	prRef := p.pos[0]
	if !prRefRe.MatchString(prRef) {
		return 2, usageErr("pr_ref must be OWNER/REPO#N, got %q", prRef)
	}

	tx := p.opts["--tx"]
	if !txHexRe.MatchString(tx) {
		return 2, usageErr("--tx must be 8..64 lowercase hex characters, got %q", tx)
	}

	login := p.opts["--login"]
	if !loginRe.MatchString(login) {
		return 2, usageErr("--login must be a valid GitHub login, got %q", login)
	}

	handle := p.opts["--handle"]
	if handle != "" && !loginRe.MatchString(handle) {
		return 2, usageErr("--handle must be a valid GitHub login, got %q", handle)
	}

	origin := p.opts["--origin"]
	if origin == "" {
		origin = a.originBase()
	}
	if err := validateOriginURL(origin); err != nil {
		return 2, err
	}

	payload := map[string]string{
		"pr_ref":         prRef,
		"clearing_tx_id": tx,
		"github_login":   login,
	}
	if handle != "" {
		payload["handle"] = handle
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 1, newErr("encode_error", "could not encode self-vouch: %v", err)
	}

	url := strings.TrimRight(origin, "/") + "/pilot/v1/gitbills/self-vouch"
	headers := map[string]string{"Content-Type": "application/json"}
	ans, err := a.do("POST", url, body, headers, a.timeout, maxBody)
	if err != nil {
		return 1, err
	}
	if ans.status != 200 && ans.status != 201 {
		return 1, newErr("http_error", "gitbills answered HTTP %d for self-vouch", ans.status)
	}

	if p.flags["--json"] {
		out, err := json.MarshalIndent(ans.json, "", "  ")
		if err != nil {
			return 1, newErr("encode_error", "could not encode answer: %v", err)
		}
		a.out(string(out))
		return 0, nil
	}

	// Extract self_vouch_id, tx_url, and the comment line when present.
	if m, ok := ans.json.(map[string]any); ok {
		if id, ok := m["self_vouch_id"].(string); ok && id != "" {
			a.out("self_vouch_id: " + id)
		}
		if txURL, ok := m["tx_url"].(string); ok && txURL != "" {
			a.out("tx_url: " + txURL)
		}
		if comment, ok := m["comment"].(string); ok && comment != "" {
			a.out("comment: " + comment)
		}
		if commentLine, ok := m["comment_line"].(string); ok && commentLine != "" {
			a.out(commentLine)
		}
	}
	a.out("Self-vouch posted for " + prRef + ".")
	return 0, nil
}

func validateOriginURL(origin string) error {
	if origin == "" {
		return usageErr("origin URL is empty")
	}
	if !strings.HasPrefix(origin, "https://") && !strings.HasPrefix(origin, "http://") {
		return usageErr("origin must be an http(s) URL, got %q", origin)
	}
	return nil
}
