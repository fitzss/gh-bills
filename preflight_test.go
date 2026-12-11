package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func preflightArgv(t *testing.T, h *harness) (string, string) {
	t.Helper()
	if len(h.runs) != 1 {
		t.Fatalf("runs: %d (%s)", len(h.runs), h.err.String())
	}
	return h.runs[0].spec.path, mustJSON(t, h.runs[0].spec.args)
}

func TestPreflightPrefersGitbillsOnPath(t *testing.T) {
	h := newHarness(t)
	one, two := filepath.Join(realTemp(t), "one"), filepath.Join(realTemp(t), "two")
	uvx := h.plantExe(t, one, "uvx")
	gitbills := h.plantExe(t, two, "gitbills")
	h.env["PATH"] = one + string(os.PathListSeparator) + two
	h.env["GH_TOKEN"], h.env["GITHUB_TOKEN"] = "gho_one", "ghp_two"
	args := []string{"preflight", "--base", "origin/main", "--title", "$(touch x); rm -rf / & echo %PATH% | more", "--json"}
	if code := h.main(args...); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	path, argv := preflightArgv(t, h)
	if path != gitbills || argv != mustJSON(t, args) {
		t.Fatalf("gitbills: %s %s", path, argv)
	}
	if h.runs[0].spec.stdout != &h.out || h.runs[0].spec.stdin == nil {
		t.Fatal("preflight streams through standard input and output")
	}
	env := strings.Join(h.runs[0].spec.env, "\n")
	lacks(t, env, "gho_one", "ghp_two")
	contains(t, env, "PATH="+one+string(os.PathListSeparator)+two)

	if err := os.Remove(gitbills); err != nil {
		t.Fatal(err)
	}
	if code := h.main("preflight", "--markdown"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if path, argv := preflightArgv(t, h); path != uvx || argv != `["--from","gitbills==0.20.0","gitbills","preflight","--markdown"]` {
		t.Fatalf("uvx: %s %s", path, argv)
	}
	h.env["GITBILLS_CLI_VERSION"] = "0.3.10"
	if code := h.main("preflight"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if _, argv := preflightArgv(t, h); argv != `["--from","gitbills==0.3.10","gitbills","preflight"]` {
		t.Fatalf("pinned: %s", argv)
	}
}

func TestPreflightRefusesABadVersionPin(t *testing.T) {
	h := newHarness(t)
	bin := filepath.Join(realTemp(t), "bin")
	h.plantExe(t, bin, "uvx")
	h.env["PATH"] = bin
	for _, v := range []string{"0.2", "0.2.2.1", "0.2.2; rm -rf /", "latest", "v0.2.2", "0.2.2 ", "../0.2.2"} {
		h.env["GITBILLS_CLI_VERSION"] = v
		if code := h.main("preflight"); code != 2 || len(h.runs) != 0 {
			t.Fatalf("%q: exit %d, %d run(s)", v, code, len(h.runs))
		}
	}
}

func TestPreflightFallsBackToNpx(t *testing.T) {
	h := newHarness(t)
	h.goos = "linux"
	if os.PathSeparator == '\\' {
		t.Skip("POSIX npx")
	}
	bin := filepath.Join(realTemp(t), "bin")
	npx := h.plantExe(t, bin, "npx")
	h.env["PATH"] = bin
	if code := h.main("preflight", "--diff", "-"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if path, argv := preflightArgv(t, h); path != npx || argv != `["--yes","github:fitzss/gitbills#v0.20.0","preflight","--diff","-"]` {
		t.Fatalf("npx: %s %s", path, argv)
	}
}

// On Windows npx is a batch file; gh bills runs node with npm's npx-cli.js instead, never cmd.exe.
func TestPreflightOnWindowsRunsNpxThroughNode(t *testing.T) {
	h := newHarness(t)
	h.goos = "windows"
	bin := filepath.Join(realTemp(t), "nodejs")
	node := h.plantExe(t, bin, "node")
	writeFile(t, filepath.Join(bin, "npx.cmd"), "@echo off\n")
	cli := filepath.Join(bin, "node_modules", "npm", "bin", "npx-cli.js")
	writeFile(t, cli, "// npx\n")
	h.env["PATH"] = bin
	if code := h.main("preflight", "--json"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if path, argv := preflightArgv(t, h); path != node || argv != mustJSON(t, []string{cli, "--yes", "github:fitzss/gitbills#v0.20.0", "preflight", "--json"}) {
		t.Fatalf("node: %s %s", path, argv)
	}
	if err := os.Remove(cli); err != nil {
		t.Fatal(err)
	}
	if code := h.main("preflight"); code != 1 || len(h.runs) != 0 || !strings.Contains(h.err.String(), "needs the gitbills CLI") {
		t.Fatalf("npx.cmd alone is never run: %d %d %s", code, len(h.runs), h.err.String())
	}
}

func TestPreflightPassesTheExitCodeThrough(t *testing.T) {
	h := newHarness(t)
	bin := filepath.Join(realTemp(t), "bin")
	h.plantExe(t, bin, "gitbills")
	h.env["PATH"] = bin
	for want := 0; want <= 2; want++ {
		h.result = func(runSpec) runResult { return runResult{code: want} }
		if code := h.main("preflight"); code != want || h.err.Len() != 0 {
			t.Fatalf("exit %d passed through as %d: %q", want, code, h.err.String())
		}
	}
	// A signal (-1) or a runner's own code outside 0-2 is a failure: 1, never 255 or 127.
	for _, odd := range []int{-1, 3, 127, 255} {
		h.result = func(runSpec) runResult { return runResult{code: odd} }
		if code := h.main("preflight"); code != 1 || !strings.Contains(h.err.String(), "ended with exit code") {
			t.Fatalf("exit %d: %d %q", odd, code, h.err.String())
		}
	}
	h.result = func(runSpec) runResult { return runResult{code: -1, err: os.ErrNotExist} }
	if code := h.main("preflight"); code != 1 || !strings.Contains(h.err.String(), "could not run gitbills through gitbills") {
		t.Fatalf("not started: %d %q", code, h.err.String())
	}
	h.env["PATH"] = ""
	if code := h.main("preflight"); code != 1 || !strings.Contains(h.err.String(), "needs the gitbills CLI") {
		t.Fatalf("none: %d %q", code, h.err.String())
	}
}

// A gitbills planted in the working folder or the checkout never runs.
func TestPreflightIgnoresProgramsInTheCheckout(t *testing.T) {
	h := newHarness(t)
	root := h.cwd
	writeFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	h.plantExe(t, root, "gitbills")
	h.plantExe(t, filepath.Join(root, "tools"), "gitbills")
	h.plantExe(t, filepath.Join(root, "node_modules", ".bin"), "gitbills")
	safe := filepath.Join(realTemp(t), "safe")
	uvx := h.plantExe(t, safe, "uvx")
	sep := string(os.PathListSeparator)
	h.env["PATH"] = strings.Join([]string{"", ".", "tools", root, filepath.Join(root, "tools"), filepath.Join(root, "node_modules", ".bin"),
		`"` + safe + `"`}, sep)
	if code := h.main("preflight"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if path, _ := preflightArgv(t, h); path != uvx {
		t.Fatalf("ran %s", path)
	}
}
