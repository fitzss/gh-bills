package main

import (
	"strconv"
	"strings"
	"time"
)

// cmdVouch prints, or posts with gh pr comment, the /gitbills vouch command for one exact commit: the pull request's
// head as GitHub reports it now. A named SHA must be that head; --post needs the SHA the maintainer reviewed.
func (a *app) cmdVouch(args []string) (int, error) {
	p, err := parseArgs(args, nil, []string{"--scout", "--post"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills vouch N | OWNER/REPO#N | PR-URL [SHA] [--scout] [--post]\n" +
			"Prints /gitbills vouch <sha> for the pull request's head commit (GitHub's answer now). With SHA (all 40 hex\n" +
			"characters; short SHAs are refused) the head must still be that commit. --post (SHA required) posts the\n" +
			"comment with gh pr comment, and only while that commit is the head. --scout adds a Scout co-sign.")
		return 0, nil
	}
	if len(p.pos) < 1 || len(p.pos) > 2 {
		return 2, usageErr("usage: gh bills vouch N | OWNER/REPO#N [SHA] [--scout] [--post]")
	}
	t, err := a.parseTarget(p.pos[0])
	if err != nil {
		return 2, err
	}
	if t.number == 0 {
		return 2, usageErr("name a pull request (N, OWNER/REPO#N or its URL), not a repository")
	}
	sha := ""
	if len(p.pos) == 2 {
		if sha, err = cleanSha(p.pos[1]); err != nil {
			return 2, err
		}
	}
	post, scout := p.flags["--post"], p.flags["--scout"]
	if post && sha == "" {
		return 2, usageErr("--post needs the full 40-hex SHA you reviewed (gh bills vouch %s#%d SHA --post): a vouch pins one exact commit",
			t.repo, t.number)
	}
	ref := t.repo + "#" + strconv.FormatInt(t.number, 10)
	pr, err := a.fetchPR(t.repo, t.number)
	if err != nil {
		return 1, err
	}
	if pr.HeadSHA == nil {
		return 1, newErr("invalid_response", "%s came without a head commit", ref)
	}
	head := *pr.HeadSHA
	if sha != "" && sha != head {
		what := "not printed"
		if post {
			what = "not posted"
		}
		return 1, newErr("head_moved", "%s: %s is now at %s, not %s; read that commit, then vouch for it", what, ref, head, sha)
	}
	command := vouchCommand(head, scout)
	if !post {
		a.out(command)
		a.note("Read " + commitURL(t.repo, t.number, head) + " first; then: gh bills vouch " + ref + " " + head + " --post" +
			map[bool]string{true: " --scout", false: ""}[scout])
		return 0, nil
	}
	if pr.State != "open" {
		return 1, newErr("not_open", "not posted: %s is %s", ref, pr.State)
	}
	gh := a.findGh()
	if gh == "" {
		a.out(command)
		return 1, newErr("no_gh", "not posted: gh (the GitHub CLI) was not found on PATH outside this checkout; paste the comment above yourself")
	}
	repoArg := t.repo
	if host := webHost(a.apiBase()); host != "" {
		repoArg = host + "/" + t.repo
	}
	stderr := &limitedBuffer{max: 4096}
	r := a.run(runSpec{path: gh, args: []string{"pr", "comment", strconv.FormatInt(t.number, 10), "--repo", repoArg, "--body-file", "-"},
		stdin: strings.NewReader(command + "\n"), stdout: &limitedBuffer{max: 4096}, stderr: stderr, env: a.ghEnv(),
		timeout: 60 * time.Second})
	if r.err != nil || r.code != 0 {
		detail := displayText(stderr.String(), 200)
		switch {
		case detail != "":
		case r.err != nil:
			detail = displayText(r.err.Error(), 200)
		default:
			detail = "exit code " + strconv.Itoa(r.code)
		}
		return 1, newErr("post_failed", "gh pr comment failed for %s: %s", ref, detail)
	}
	a.out("Posted on " + ref + ": " + command)
	return 0, nil
}
