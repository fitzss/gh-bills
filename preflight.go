package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// gh bills preflight (the 14 security rules, the slop heuristics and the AGENTS.md policy, offline) and gh bills
// prove run the gitbills command of the same name with the arguments given, as an argument list: gitbills from PATH,
// else uvx, else npx, at one pinned release.

var cliVersionRE = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

// githubCredentials never reach gitbills or the code uvx or npx fetches: the preflight sends nothing, and prove runs
// the checkout's tests.
var githubCredentials = []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}

type runner struct {
	path   string
	prefix []string // the arguments before the gitbills command
	via    string
}

// gitbillsRunner picks the gitbills CLI: gitbills on PATH, then uvx --from gitbills==VERSION, then npx (on Windows,
// node with npm's npx-cli.js: npx.cmd is a batch file, and a batch file reads its arguments through cmd.exe).
func (a *app) gitbillsRunner(ver string) (runner, bool) {
	if p := a.findExecutable("gitbills"); p != "" {
		return runner{path: p, via: "gitbills"}, true
	}
	if p := a.findExecutable("uvx"); p != "" {
		return runner{path: p, prefix: []string{"--from", "gitbills==" + ver, "gitbills"}, via: "uvx"}, true
	}
	pkg := "github:fitzss/gitbills#v" + ver
	if a.goos == "windows" {
		if node := a.findExecutable("node"); node != "" {
			cli := filepath.Join(filepath.Dir(node), "node_modules", "npm", "bin", "npx-cli.js")
			if st, err := os.Lstat(cli); err == nil && st.Mode().IsRegular() {
				return runner{path: node, prefix: []string{cli, "--yes", pkg}, via: "npx"}, true
			}
		}
		return runner{}, false
	}
	if p := a.findExecutable("npx"); p != "" {
		return runner{path: p, prefix: []string{"--yes", pkg}, via: "npx"}, true
	}
	return runner{}, false
}

// runGitbills runs gitbills COMMAND ARGS... with standard input and output passed through, only trusted PATH folders,
// and none of the variables in drop. since is the first gitbills release with COMMAND: a GITBILLS_CLI_VERSION below
// it is refused for uvx and npx (a gitbills on PATH runs whatever release it is). gitbills' exit code passes through
// when it is 0, 1 or 2.
func (a *app) runGitbills(command, since string, args, drop []string) (int, error) {
	ver := defaultCLIVersion
	if v := a.getenv("GITBILLS_CLI_VERSION"); v != "" {
		if !cliVersionRE.MatchString(v) {
			return 2, newErr("invalid_env", "GITBILLS_CLI_VERSION must be a release such as %s", defaultCLIVersion)
		}
		ver = v
	}
	r, ok := a.gitbillsRunner(ver)
	if (!ok || r.via != "gitbills") && releaseBefore(ver, since) {
		return 2, newErr("invalid_env", "needs gitbills %s or later, and GITBILLS_CLI_VERSION is %s", since, ver)
	}
	if !ok {
		return 1, newErr("no_runner", "needs the gitbills CLI: put gitbills (pip install gitbills==%s), uv (uvx) or Node.js (npx) on PATH", ver)
	}
	argv := append(append(append([]string{}, r.prefix...), command), args...)
	res := a.run(runSpec{path: r.path, args: argv, stdin: a.stdin, stdout: a.stdout, stderr: a.stderr, env: a.childEnv(nil, drop...)})
	if res.err != nil {
		return 1, newErr("run_failed", "could not run gitbills through %s: %s", r.via, displayText(res.err.Error(), 200))
	}
	if res.code < 0 || res.code > 2 {
		// A signal or a runner's own failure: still within gh bills' exit codes (1: a failure).
		return 1, newErr("run_failed", "gitbills through %s ended with exit code %d", r.via, res.code)
	}
	return res.code, nil
}

// releaseBefore: release v (X.Y.Z) comes before release since; never when since is not a release ("").
func releaseBefore(v, since string) bool {
	x, y := strings.Split(v, "."), strings.Split(since, ".")
	if len(x) != 3 || len(y) != 3 {
		return false
	}
	for i := range x {
		p, _ := strconv.Atoi(x[i])
		q, _ := strconv.Atoi(y[i])
		if p != q {
			return p < q
		}
	}
	return false
}

func (a *app) cmdPreflight(args []string) (int, error) {
	return a.runGitbills("preflight", "", args, githubCredentials)
}
