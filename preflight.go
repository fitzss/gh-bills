package main

import (
	"os"
	"path/filepath"
	"regexp"
)

// gh bills preflight runs the gitbills preflight (offline: the 14 security rules, the slop heuristics and the
// AGENTS.md policy) with the arguments given, as an argument list: gitbills from PATH, else uvx, else npx.

var cliVersionRE = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

type runner struct {
	path   string
	prefix []string // the arguments before "preflight"
	via    string
}

// preflightRunner picks the gitbills CLI: gitbills on PATH, then uvx --from gitbills==VERSION, then npx (on Windows,
// node with npm's npx-cli.js: npx.cmd is a batch file, and a batch file reads its arguments through cmd.exe).
func (a *app) preflightRunner(ver string) (runner, bool) {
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

func (a *app) cmdPreflight(args []string) (int, error) {
	ver := defaultCLIVersion
	if v := a.getenv("GITBILLS_CLI_VERSION"); v != "" {
		if !cliVersionRE.MatchString(v) {
			return 2, newErr("invalid_env", "GITBILLS_CLI_VERSION must be a release such as %s", defaultCLIVersion)
		}
		ver = v
	}
	r, ok := a.preflightRunner(ver)
	if !ok {
		return 1, newErr("no_runner", "needs the gitbills CLI: put gitbills (pip install gitbills==%s), uv (uvx) or Node.js (npx) on PATH", ver)
	}
	argv := append(append(append([]string{}, r.prefix...), "preflight"), args...)
	// The preflight is offline: the code uvx or npx fetches gets no GitHub token, and only trusted PATH folders.
	env := a.childEnv(nil, "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN")
	res := a.run(runSpec{path: r.path, args: argv, stdin: a.stdin, stdout: a.stdout, stderr: a.stderr, env: env})
	if res.err != nil {
		return 1, newErr("run_failed", "could not run gitbills through %s: %s", r.via, displayText(res.err.Error(), 200))
	}
	if res.code < 0 || res.code > 2 {
		// A signal or a runner's own failure: still within gh bills' exit codes (1: a failure).
		return 1, newErr("run_failed", "gitbills through %s ended with exit code %d", r.via, res.code)
	}
	return res.code, nil
}
