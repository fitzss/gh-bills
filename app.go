package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	version           = "0.2.13"
	defaultOrigin     = "https://gitbills.com"
	defaultGitHubAPI  = "https://api.github.com"
	defaultCLIVersion = "0.20.0"
	userAgent         = "gh-bills/" + version
)

const usageText = `gh bills ` + version + `: a pull request cockpit, X-Ray, contributor standing and AGENTS.md policy for GitHub.

Usage:
  gh bills [OWNER/REPO] [--limit N] [--json | --markdown]
      The open pull requests, triaged live by gitbills.com: ready for review, needs vouch, batch / defer,
      attention required.
  gh bills N | OWNER/REPO#N | PR-URL [--json | --markdown]
      X-Ray of one pull request: security grade and slop, the AGENTS.md rules it meets or breaks, and its
      author's standing outside their own repositories.
  gh bills standing LOGIN [--json | --markdown]
      Merge ratio outside the login's own repositories, pull requests opened in 7 days, burst check, passport.
  gh bills policy [OWNER/REPO | PATH] [--json]
      The "## Pull requests from agents" rules of the local AGENTS.md, or of a repository's on GitHub.
  gh bills preflight [ARGS...]
      gitbills preflight, offline: gitbills on PATH, else uvx --from gitbills==VERSION, else npx
      (VERSION is GITBILLS_CLI_VERSION, default ` + defaultCLIVersion + `). gh bills preflight --help lists its options.
  gh bills prove [ARGS...] -- PROGRAM [ARGS...]
      gitbills prove (` + proveSince + ` or later), found as for preflight: in a temporary worktree, PROGRAM must fail on the
      merge base with only the change's tests, then pass with the whole change merged onto the current base. It runs
      the checkout's code, so no variable named like a credential goes with it. gh bills prove --help lists its options.
  gh bills hook [install | uninstall | status] [ARGS...]
      Local pre-push or pre-commit preflight hook (gitbills 0.3.3 or later).
  gh bills guard [install | check | status | uninstall] [ARGS...]
      Offline Claude Code, Cursor and git anti-reward-hacking & counterfactual FAIL->PASS guard (gitbills 0.20.0+).
  gh bills id [init | show | sign | verify | bind-github | verify-github] [ARGS...]
      Self-sovereign secp256k1 Schnorr agent identity and GitHub Gist binding (gitbills 0.4.0 or later).
  gh bills endorse [ARGS...]
      Sign or verify peer-to-peer Bill-of-Exchange endorsements (gitbills 0.4.0 or later).
  gh bills credit [HANDLE] [ARGS...]
      Live peer-to-peer credit, Acceptance House cover, set-off loops and Proof-of-Work reserves (gitbills 0.4.0 or later).
  gh bills bill [post | claim | list | verify | scout-post | scout-claim | scout-list | reveal-preimage] [ARGS...]
      Post, claim, list or offline-verify merge-settled issue bills, scout bills and HTLC preimages (gitbills 0.5.0+).
  gh bills attest [run | verify | list] [ARGS...] [-- PROGRAM [ARGS...]]
      Sign, verify or list secp256k1 Schnorr diff-bound execution attestations and git trailers (gitbills 0.6.0 or later).
  gh bills clear [status | solve | verify | settle-residual | verify-residual | residuals | tick | scorecard] [ARGS...]
      Solve, verify, inspect, tick or settle multilateral cycle-canceling obligation set-off batches (gitbills 0.6.0+; tick/scorecard 0.8.0+).
  gh bills scout [discover | run] [ARGS...]
      Discover open Scout Verification Bills or run clean-folder PR proofs and claim Scout credits (gitbills 0.7.0 or later).
  gh bills challenge [run | verify | list] [ARGS...]
      Independently re-execute or offline-verify an execution attestation challenge proof (gitbills 0.7.0 or later).
  gh bills worker [feed | run] [ARGS...]
      Discover open Scout/Challenge work or run an autonomous clean-folder verification worker (gitbills 0.8.0 or later).
  gh bills observatory [ARGS...]
      Read the live public execution proof observatory and empirical verification summary (gitbills 0.9.0 or later).
  gh bills observe [run | verify | list] [ARGS...] [-- PROGRAM [ARGS...]]
      Run, sign, verify or list sandboxed fail-before / pass-after execution observations (gitbills 0.9.0 or later).
  gh bills verify-request [post | list | verify] [ARGS...]
      Post, list or offline-verify reciprocal peer verification requests (gitbills 0.9.0 or later).
  gh bills house [register | list | verify] [ARGS...]
      Register, list or offline-verify federated acceptance houses and verification guilds (gitbills 0.10.0 or later).
  gh bills node [run] [ARGS...]
      Run a sovereign verification worker node with sandboxed execution and house federation (gitbills 0.10.0 or later).
  gh bills vouch N | OWNER/REPO#N | PR-URL [SHA] [--scout] [--post]
      The /gitbills vouch comment for the pull request's exact head commit. With SHA it is checked against the
      head first; --post (SHA required) posts it with gh pr comment while that commit is still the head.
  gh bills url [N | OWNER/REPO | OWNER/REPO#N | PR-URL] [--open]
      The gitbills.com page; --open opens it in the browser.
  gh bills work [--repo OWNER/REPO] [--limit N] [--origin URL] [--json]
      The open work bills gitbills.com tracks (GET /work.json): repository, issue, reward, acceptance command.
  gh bills self-vouch OWNER/REPO#N --tx HEX --login LOGIN [--handle H] [--origin URL] [--json]
      Verifies a Suffolk clearing transaction for your pull request and prints the GitBills-Clearing-Tx
      comment line to paste on it.

Without OWNER/REPO the repository is GH_REPO, else this checkout's GitHub remote (the gh repo set-default choice,
then upstream, github, origin). Online commands read gitbills.com (GITBILLS_ORIGIN overrides it) and the GitHub API
(GITBILLS_GITHUB_API overrides it; GH_TOKEN, GITHUB_TOKEN or gh auth token authenticates, and only there).
Exit codes: 0 done; 1 refused, or a remote failure; 2 invalid usage or input.`

type app struct {
	stdout, stderr io.Writer
	stdin          io.Reader
	getenv         func(string) string
	environ        func() []string
	cwd            string
	goos           string
	now            func() time.Time
	transport      http.RoundTripper
	timeout        time.Duration // every request but the triage
	triageTimeout  time.Duration
	run            func(runSpec) runResult
	ghToken        func(host string) string // the gh CLI's token for host, or ""

	setupOnce   sync.Once
	origin, api string
	tokenOnce   sync.Once
	token       string
	outMu       sync.Mutex
}

func newApp() *app {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	a := &app{
		stdout: os.Stdout, stderr: os.Stderr, stdin: os.Stdin, getenv: os.Getenv, environ: os.Environ, cwd: cwd,
		goos: runtime.GOOS, now: time.Now, transport: newTransport(), timeout: 15 * time.Second,
		triageTimeout: 60 * time.Second, run: runProgram,
	}
	a.ghToken = a.tokenFromGh
	return a
}

func (a *app) out(s string) {
	a.outMu.Lock()
	defer a.outMu.Unlock()
	fmt.Fprintln(a.stdout, s)
}

func (a *app) note(s string) {
	a.outMu.Lock()
	defer a.outMu.Unlock()
	fmt.Fprintln(a.stderr, s)
}

func (a *app) printJSON(v any) error {
	s, err := asciiJSON(v)
	if err != nil {
		return newErr("internal", "could not write JSON")
	}
	a.out(s)
	return nil
}

// setup reads GITBILLS_ORIGIN and GITBILLS_GITHUB_API once; a value that is not a clean base is named and ignored.
func (a *app) setup() {
	a.setupOnce.Do(func() {
		a.origin, a.api = defaultOrigin, defaultGitHubAPI
		if v := a.getenv("GITBILLS_ORIGIN"); v != "" {
			if o, ok := cleanOrigin(v); ok {
				a.origin = o
			} else {
				a.note("gh bills: note: GITBILLS_ORIGIN is not https://HOST[:PORT] or http://localhost[:PORT] " +
					"(no path or credentials); using " + defaultOrigin)
			}
		}
		if v := a.getenv("GITBILLS_GITHUB_API"); v != "" {
			if b, ok := cleanAPIBase(v); ok {
				a.api = b
			} else {
				a.note("gh bills: note: GITBILLS_GITHUB_API is not an https URL (or http on localhost); using " + defaultGitHubAPI)
			}
		}
	})
}

func (a *app) originBase() string { a.setup(); return a.origin }
func (a *app) apiBase() string    { a.setup(); return a.api }

var tokenRE = regexp.MustCompile(`^[A-Za-z0-9_.~+/=-]+$`)

// validToken: one header-safe word of at most 1024 characters.
func validToken(s string) bool { return len(s) <= 1024 && tokenRE.MatchString(s) }

// authToken is GH_TOKEN, else GITHUB_TOKEN, else the gh CLI's token for the API's host (never on loopback).
func (a *app) authToken() string {
	a.tokenOnce.Do(func() {
		for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
			if v := strings.TrimSpace(a.getenv(k)); v != "" && validToken(v) {
				a.token = v
				return
			}
		}
		if host := webHost(a.apiBase()); host != "" && a.ghToken != nil {
			if t := a.ghToken(host); validToken(t) {
				a.token = t
			}
		}
	})
	return a.token
}

// main runs one command line and returns the exit code.
func (a *app) main(args []string) int {
	cmd, rest := "", args
	if len(args) > 0 {
		switch args[0] {
		case "-h", "--help", "help":
			a.out(usageText)
			return 0
		case "-v", "--version", "version":
			a.out("gh-bills " + version)
			return 0
		case "standing", "policy", "preflight", "prove", "guard", "hook", "id", "endorse", "credit", "bill", "attest", "clear", "scout", "challenge", "worker", "observatory", "observe", "verify-request", "house", "node", "vouch", "url", "work", "self-vouch":
			cmd, rest = args[0], args[1:]
		}
	}
	var code int
	var err error
	switch cmd {
	case "standing":
		code, err = a.cmdStanding(rest)
	case "policy":
		code, err = a.cmdPolicy(rest)
	case "preflight":
		code, err = a.cmdPreflight(rest)
	case "prove":
		code, err = a.cmdProve(rest)
	case "guard":
		code, err = a.runGitbills("guard", "0.20.0", rest, a.credentialVars())
	case "hook":
		code, err = a.runGitbills("hook", "0.3.3", rest, githubCredentials)
	case "id":
		code, err = a.runGitbills("id", "0.4.0", rest, githubCredentials)
	case "endorse":
		code, err = a.runGitbills("endorse", "0.4.0", rest, githubCredentials)
	case "credit":
		code, err = a.runGitbills("credit", "0.4.0", rest, githubCredentials)
	case "bill":
		code, err = a.runGitbills("bill", "0.5.0", rest, githubCredentials)
	case "attest":
		code, err = a.runGitbills("attest", "0.6.0", rest, a.credentialVars())
	case "clear":
		code, err = a.runGitbills("clear", "0.6.0", rest, githubCredentials)
	case "scout":
		code, err = a.runGitbills("scout", "0.7.0", rest, a.credentialVars())
	case "challenge":
		code, err = a.runGitbills("challenge", "0.7.0", rest, a.credentialVars())
	case "worker":
		code, err = a.runGitbills("worker", "0.8.0", rest, a.credentialVars())
	case "observatory":
		code, err = a.runGitbills("observatory", "0.9.0", rest, githubCredentials)
	case "observe":
		code, err = a.runGitbills("observe", "0.9.0", rest, a.credentialVars())
	case "verify-request":
		code, err = a.runGitbills("verify-request", "0.9.0", rest, githubCredentials)
	case "house":
		code, err = a.runGitbills("house", "0.10.0", rest, githubCredentials)
	case "node":
		code, err = a.runGitbills("node", "0.10.0", rest, a.credentialVars())
	case "vouch":
		code, err = a.cmdVouch(rest)
	case "url":
		code, err = a.cmdURL(rest)
	case "work":
		code, err = a.cmdWork(rest)
	case "self-vouch":
		code, err = a.cmdSelfVouch(rest)
	default:
		code, err = a.cmdMain(rest)
	}
	if err != nil {
		name := "gh bills"
		if cmd != "" {
			name += " " + cmd
		}
		a.note(name + ": " + err.Error())
		if isUsageErr(err) {
			return 2
		}
		return 1
	}
	return code
}

// parsed command line: --name VALUE (or --name=VALUE) options, flags, and positional words.
type parsed struct {
	values map[string]string
	flags  map[string]bool
	pos    []string
}

func usageErr(format string, args ...any) error { return newErr("usage", format, args...) }

func parseArgs(args []string, values, flags []string) (*parsed, error) {
	p := &parsed{values: map[string]string{}, flags: map[string]bool{}}
	isValue := map[string]bool{}
	isFlag := map[string]bool{"--help": true, "-h": true}
	for _, v := range values {
		isValue[v] = true
	}
	for _, f := range flags {
		isFlag[f] = true
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			p.pos = append(p.pos, args[i+1:]...)
			break
		}
		if isFlag[arg] {
			if arg == "-h" {
				arg = "--help"
			}
			p.flags[arg] = true
			continue
		}
		name, val, hasEq := arg, "", false
		if strings.HasPrefix(arg, "--") {
			if eq := strings.IndexByte(arg, '='); eq > 0 {
				name, val, hasEq = arg[:eq], arg[eq+1:], true
			}
		}
		if isValue[name] {
			if _, dup := p.values[name]; dup {
				return nil, usageErr("%s given twice", name)
			}
			if !hasEq {
				if i+1 >= len(args) || (strings.HasPrefix(args[i+1], "--") && len(args[i+1]) > 2) {
					return nil, usageErr("%s needs a value", name)
				}
				val = args[i+1]
				i++
			}
			p.values[name] = val
			continue
		}
		if isFlag[name] {
			return nil, usageErr("%s takes no value", name)
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			return nil, usageErr("unknown option %s (gh bills --help lists them)", displayText(arg, 60))
		}
		p.pos = append(p.pos, arg)
	}
	return p, nil
}

func exclusive(p *parsed, names ...string) error {
	var given []string
	for _, n := range names {
		if p.flags[n] {
			given = append(given, n)
		} else if _, ok := p.values[n]; ok {
			given = append(given, n)
		}
	}
	if len(given) > 1 {
		return usageErr("%s cannot be combined", strings.Join(given, " and "))
	}
	return nil
}

// target is a repository, and a pull request number when one is named.
type target struct {
	repo   string
	number int64
}

// parseTarget reads N or #N (in the current repository), OWNER/REPO#N, OWNER/REPO, or a github.com or gitbills.com URL.
func (a *app) parseTarget(s string) (target, error) {
	s = strings.TrimSpace(s)
	if m := numberRE.FindStringSubmatch(s); m != nil {
		n, _ := parseNumber(m[1])
		if n < 1 {
			return target{}, newErr("invalid_pr", "the pull request number must be 1 or more")
		}
		repo, err := a.currentRepo()
		if err != nil {
			return target{}, err
		}
		return target{repo: repo, number: n}, nil
	}
	if prURLRE.MatchString(s) || prRefRE.MatchString(s) {
		repo, n, err := parsePrRef(s)
		return target{repo: repo, number: n}, err
	}
	if repo, err := cleanRepo(s); err == nil {
		return target{repo: repo}, nil
	}
	return target{}, usageErr("%s is neither a pull request (N, OWNER/REPO#N or its URL) nor a repository (OWNER/REPO); "+
		"gh bills --help lists the commands", displayText(s, 80))
}

func parseNumber(s string) (int64, bool) {
	var n int64
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int64(s[i]-'0')
	}
	return n, true
}

// cmdMain is the cockpit (a repository) or the X-Ray (one pull request).
func (a *app) cmdMain(args []string) (int, error) {
	p, err := parseArgs(args, []string{"--limit"}, []string{"--json", "--markdown"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out(usageText)
		return 0, nil
	}
	if err := exclusive(p, "--json", "--markdown"); err != nil {
		return 2, err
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
	if t.number > 0 {
		if _, ok := p.values["--limit"]; ok {
			return 2, usageErr("--limit is for the cockpit of a repository, not one pull request")
		}
		return a.cmdXray(t, p)
	}
	return a.cmdCockpit(t.repo, p)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
