package main

import (
	"path/filepath"
	"regexp"
	"strconv"
)

// The page gitbills.com keeps for a repository or a pull request, built only from checked parts.
var pageURLRE = regexp.MustCompile(`^(?:https://[a-z0-9.-]+(?::[0-9]{1,5})?|http://(?:localhost|127\.0\.0\.1|\[::1\])(?::[0-9]{1,5})?)/[A-Za-z0-9._/-]+$`)

func (a *app) cmdURL(args []string) (int, error) {
	p, err := parseArgs(args, nil, []string{"--open"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills url [N | OWNER/REPO | OWNER/REPO#N | PR-URL] [--open]\n" +
			"Prints the gitbills.com page of the repository (default: the current one) or of one pull request;\n" +
			"--open also opens it in the browser.")
		return 0, nil
	}
	if len(p.pos) > 1 {
		return 2, usageErr("unexpected argument %s", displayText(p.pos[1], 60))
	}
	var t target
	if len(p.pos) == 1 {
		t, err = a.parseTarget(p.pos[0])
	} else {
		t.repo, err = a.currentRepo()
	}
	if err != nil {
		return 2, err
	}
	u := a.originBase() + "/" + t.repo
	if t.number > 0 {
		u += "/pull/" + strconv.FormatInt(t.number, 10)
	}
	if !pageURLRE.MatchString(u) {
		return 1, newErr("invalid_url", "refusing to show %s", displayText(u, 200))
	}
	a.out(u)
	if p.flags["--open"] {
		if err := a.openBrowser(u); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

// openBrowser hands the URL, as one argument, to the system's opener: rundll32 url.dll on Windows, open on macOS,
// xdg-open (or wslview) elsewhere. No shell and no start command reads it.
func (a *app) openBrowser(u string) error {
	if !pageURLRE.MatchString(u) {
		return newErr("invalid_url", "refusing to open %s", displayText(u, 200))
	}
	var path string
	var args []string
	switch a.goos {
	case "windows":
		root := a.getenv("SystemRoot")
		if root == "" || !filepath.IsAbs(root) {
			root = `C:\Windows`
		}
		path, args = filepath.Join(root, "System32", "rundll32.exe"), []string{"url.dll,FileProtocolHandler", u}
	case "darwin":
		path, args = "/usr/bin/open", []string{u}
	default:
		if path = a.findExecutable("xdg-open"); path == "" {
			path = a.findExecutable("wslview")
		}
		if path == "" {
			return newErr("no_opener", "no browser opener (xdg-open or wslview) on PATH: open the URL above yourself")
		}
		args = []string{u}
	}
	r := a.run(runSpec{path: path, args: args, env: a.childEnv(nil), detach: true})
	if r.err != nil {
		return newErr("open_failed", "could not start %s: open the URL above yourself", filepath.Base(path))
	}
	return nil
}
