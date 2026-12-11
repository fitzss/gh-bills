package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The gh-bills launcher, run by sh with stand-in programs on PATH that print the arguments they receive.
type launcher struct {
	t      *testing.T
	sh     string
	script string
	bin    string
	cwd    string
	env    map[string]string
}

func newLauncher(t *testing.T) *launcher {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the launcher runs under sh; Windows runs the release binary")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	src, err := os.ReadFile("gh-bills")
	if err != nil {
		t.Fatal(err)
	}
	dir := realTemp(t)
	l := &launcher{t: t, sh: sh, script: filepath.Join(dir, "ext", "gh-bills"), bin: filepath.Join(dir, "bin"), cwd: filepath.Join(dir, "work")}
	writeFile(t, l.script, string(src))
	tools := filepath.Join(dir, "tools")
	for _, d := range []string{l.bin, l.cwd, tools} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Only the tools the launcher uses, so that no real go, gitbills, uvx or npx is found.
	for _, name := range []string{"uname", "find", "mkdir", "mv", "rm", "cat", "chmod", "awk"} {
		if p, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(p, filepath.Join(tools, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	l.env = map[string]string{"PATH": l.bin + ":" + tools, "HOME": dir, "GH_REPO": "octo/repo"}
	return l
}

// fake puts a stand-in program on PATH: it prints [arg] for each argument, then exits with code.
func (l *launcher) fake(name, code string) {
	l.t.Helper()
	p := filepath.Join(l.bin, name)
	body := "#!/bin/sh\nfor a in \"$@\"; do printf '[%s]' \"$a\"; done\necho\nexit " + code + "\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		l.t.Fatal(err)
	}
}

func (l *launcher) run(args ...string) (string, string, int) {
	l.t.Helper()
	cmd := exec.Command(l.sh, append([]string{l.script}, args...)...)
	cmd.Dir = l.cwd
	cmd.Env = envList(l.env)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		l.t.Fatal(err)
	}
	return strings.TrimSpace(out.String()), errb.String(), code
}

func TestLauncherMapsCommandsToGitbills(t *testing.T) {
	l := newLauncher(t)
	l.fake("gitbills", "0")
	cases := map[string][]string{
		"[standing][@octocat]":                          {"standing", "@octocat"},
		"[policy][octo/other][--json]":                  {"policy", "octo/other", "--json"},
		"[receipt][octo/repo#7][--json]":                {"7", "--json"},
		"[receipt][octo/repo#8]":                        {"#8"},
		"[receipt][octo/x#9]":                           {"octo/x#9"},
		"[receipt][https://github.com/octo/x/pull/9]":   {"https://github.com/octo/x/pull/9"},
		"[triage][octo/other][--limit][3]":              {"octo/other", "--limit", "3"},
		"[triage][octo/repo]":                           {},
		"[triage][octo/repo][--markdown]":               {"--markdown"},
		"[vouch][octo/repo#7][" + shaA + "][--post]":    {"vouch", "7", shaA, "--post"},
		"[vouch][octo/x#7][" + shaA + "]":               {"vouch", "octo/x#7", shaA},
		"[preflight][--title][$(id); rm -rf / & `x` *]": {"preflight", "--title", "$(id); rm -rf / & `x` *"},
	}
	for want, args := range cases {
		out, errText, code := l.run(args...)
		if code != 0 || out != want {
			t.Fatalf("%q: exit %d, %q (want %q) %s", args, code, out, want, errText)
		}
	}
	if out, _, code := l.run("url", "7"); code != 0 || out != "https://gitbills.com/octo/repo/pull/7" {
		t.Fatalf("url 7: %d %q", code, out)
	}
	if out, _, code := l.run("url", "octo/x"); code != 0 || out != "https://gitbills.com/octo/x" {
		t.Fatalf("url: %d %q", code, out)
	}
	for _, bad := range []string{"a/b;c", "a/b/c", "../x", "a/..", "a/b#x"} {
		if _, _, code := l.run("url", bad); code != 2 {
			t.Fatalf("url %q: exit %d", bad, code)
		}
	}
}

// With Go on PATH the launcher builds the checkout once, runs the build with the arguments, and reuses it.
func TestLauncherBuildsWithGoAndReusesTheBuild(t *testing.T) {
	l := newLauncher(t)
	goBody := "#!/bin/sh\n[ \"$1 $2 $3 $5\" = \"build -trimpath -o .\" ] || exit 9\ncat > \"$4\" <<'X'\n#!/bin/sh\n" +
		"for a in \"$@\"; do printf '<%s>' \"$a\"; done\necho\nX\nchmod +x \"$4\"\n"
	if err := os.WriteFile(filepath.Join(l.bin, "go"), []byte(goBody), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, errText, code := l.run("standing", "a b"); code != 0 || out != "<standing><a b>" {
		t.Fatalf("build: %d %q %q", code, out, errText)
	}
	l.fake("go", "1")
	if out, errText, code := l.run("7"); code != 0 || out != "<7>" || errText != "" {
		t.Fatalf("reuse: %d %q %q", code, out, errText)
	}
}

func TestLauncherPinsAndFallsBack(t *testing.T) {
	l := newLauncher(t)
	l.fake("uvx", "0")
	if out, _, code := l.run("standing", "x"); code != 0 || out != "[--from][gitbills==0.19.0][gitbills][standing][x]" {
		t.Fatalf("uvx: %d %q", code, out)
	}
	l.env["GITBILLS_CLI_VERSION"] = "0.3.1"
	if out, _, _ := l.run("preflight"); out != "[--from][gitbills==0.3.1][gitbills][preflight]" {
		t.Fatalf("pinned: %q", out)
	}
	for _, bad := range []string{"0.3", "0.3.1.2", "0.3.1;x", "v0.3.1", "..1"} {
		l.env["GITBILLS_CLI_VERSION"] = bad
		if _, _, code := l.run("preflight"); code != 2 {
			t.Fatalf("%q: exit %d", bad, code)
		}
	}
	delete(l.env, "GITBILLS_CLI_VERSION")
	if err := os.Remove(filepath.Join(l.bin, "uvx")); err != nil {
		t.Fatal(err)
	}
	l.fake("npx", "0")
	if out, _, _ := l.run("standing", "x"); out != "[--yes][github:fitzss/gitbills#v0.19.0][standing][x]" {
		t.Fatalf("npx: %q", out)
	}
	// A failing Go build falls back to gitbills; a gitbills in the working folder never runs.
	l.fake("go", "1")
	l.env["PATH"] = l.cwd + ":" + l.env["PATH"]
	if err := os.WriteFile(filepath.Join(l.cwd, "gitbills"), []byte("#!/bin/sh\necho planted\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, errText, code := l.run("standing", "x")
	if code != 0 || !strings.Contains(errText, "go build failed") || !strings.HasPrefix(out, "[build][-trimpath][-o]") ||
		!strings.HasSuffix(out, "[--yes][github:fitzss/gitbills#v0.19.0][standing][x]") || strings.Contains(out, "planted") {
		t.Fatalf("go fallback: %d %q %q", code, out, errText)
	}
	if err := os.Remove(filepath.Join(l.bin, "npx")); err != nil {
		t.Fatal(err)
	}
	if _, errText, code := l.run("standing", "x"); code != 1 || !strings.Contains(errText, "needs Go") {
		t.Fatalf("nothing on PATH: %d %q", code, errText)
	}
}

// Programs below the working folder (an activated .venv, a trailing-slash entry, node_modules/.bin, a relative
// entry) are neither run nor passed on in PATH to what the launcher starts.
func TestLauncherTrustsNoProgramInTheWorkingFolder(t *testing.T) {
	l := newLauncher(t)
	plant := func(dir string) string {
		d := filepath.Join(l.cwd, dir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "gitbills"), []byte("#!/bin/sh\necho planted\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	venv, nm := plant(".venv/bin"), plant("node_modules/.bin")
	plant("rel")
	// The stand-in gitbills reports the PATH it was given.
	if err := os.WriteFile(filepath.Join(l.bin, "gitbills"), []byte("#!/bin/sh\necho \"PATH=$PATH\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	l.env["PATH"] = strings.Join([]string{venv, l.cwd + "/", nm, "rel", l.env["PATH"]}, ":")
	out, errText, code := l.run("standing", "x")
	if code != 0 || out != "PATH="+l.bin+":"+filepath.Dir(l.bin)+"/tools" {
		t.Fatalf("exit %d, %q %q", code, out, errText)
	}
}

// prove reaches gitbills with every argument as given (after -- too), and with no variable named like a credential in
// any case; the preflight goes without the GitHub credentials only.
func TestLauncherProveKeepsCredentialsOut(t *testing.T) {
	l := newLauncher(t)
	// The stand-in gitbills prints its arguments, then the four variables below as it received them.
	body := "#!/bin/sh\nfor a in \"$@\"; do printf '[%s]' \"$a\"; done\n" +
		"printf '{%s}' \"${GH_TOKEN-}\" \"${OPENAI_API_KEY-}\" \"${my_db_password-}\" \"${TOKENIZER_PATH-}\"\necho\n"
	if err := os.WriteFile(filepath.Join(l.bin, "gitbills"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	l.env["GH_TOKEN"], l.env["OPENAI_API_KEY"], l.env["my_db_password"], l.env["TOKENIZER_PATH"] = "gho_x", "sk_y", "pw_z", "/m"
	out, errText, code := l.run("prove", "--base", "origin/main", "--", "go", "test", "./...", "$(id); rm -rf / & `x` *")
	if code != 0 || out != "[prove][--base][origin/main][--][go][test][./...][$(id); rm -rf / & `x` *]{}{}{}{/m}" {
		t.Fatalf("prove: %d %q %q", code, out, errText)
	}
	if out, _, code := l.run("observe", "run", "--", "pytest", "-q"); code != 0 || out != "[observe][run][--][pytest][-q]{}{}{}{/m}" {
		t.Fatalf("observe: %d %q", code, out)
	}
	if out, _, code := l.run("observatory", "--json"); code != 0 || out != "[observatory][--json]{}{sk_y}{pw_z}{/m}" {
		t.Fatalf("observatory: %d %q", code, out)
	}
	if out, _, code := l.run("verify-request", "list"); code != 0 || out != "[verify-request][list]{}{sk_y}{pw_z}{/m}" {
		t.Fatalf("verify-request: %d %q", code, out)
	}
	if out, _, code := l.run("house", "list", "--json"); code != 0 || out != "[house][list][--json]{}{sk_y}{pw_z}{/m}" {
		t.Fatalf("house: %d %q", code, out)
	}
	if out, _, code := l.run("node", "run", "--once"); code != 0 || out != "[node][run][--once]{}{}{}{/m}" {
		t.Fatalf("node: %d %q", code, out)
	}
	if out, _, code := l.run("preflight", "--json"); code != 0 || out != "[preflight][--json]{}{sk_y}{pw_z}{/m}" {
		t.Fatalf("preflight: %d %q", code, out)
	}
	if err := os.Remove(filepath.Join(l.bin, "gitbills")); err != nil {
		t.Fatal(err)
	}
	l.fake("uvx", "0")
	if out, _, code := l.run("prove", "--", "pytest", "-q"); code != 0 || out != "[--from][gitbills==0.19.0][gitbills][prove][--][pytest][-q]" {
		t.Fatalf("uvx: %d %q", code, out)
	}
}
