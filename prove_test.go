package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gh bills prove hands gitbills prove every argument as given (after -- too), streams standard input and output, and
// runs nothing from the checkout: the preflight's own path.
func TestProveRunsGitbillsProveAsGiven(t *testing.T) {
	h := newHarness(t)
	writeFile(t, filepath.Join(h.cwd, ".git", "HEAD"), "ref: refs/heads/main\n")
	h.plantExe(t, h.cwd, "gitbills")
	bin := filepath.Join(realTemp(t), "bin")
	gitbills := h.plantExe(t, bin, "gitbills")
	h.env["PATH"] = h.cwd + string(os.PathListSeparator) + bin
	args := []string{"prove", "--base", "origin/main", "--test-file", "pkg/a_test.go", "--markdown", "--", "go", "test", "./...",
		"$(touch x); rm -rf / & echo %PATH% | more", "--help"}
	if code := h.main(args...); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	path, argv := preflightArgv(t, h)
	if path != gitbills || argv != mustJSON(t, args) {
		t.Fatalf("gitbills: %s %s", path, argv)
	}
	spec := h.runs[0].spec
	if spec.stdout != &h.out || spec.stderr != &h.err || spec.stdin == nil || spec.timeout != 0 {
		t.Fatal("prove streams through standard input and output, and gitbills keeps its own time limit")
	}
	env := "\n" + strings.Join(spec.env, "\n") + "\n"
	contains(t, env, "\nPATH="+bin+"\n")
	if code := h.main("prove", "--help"); code != 0 {
		t.Fatalf("help: exit %d", code)
	}
	if _, argv := preflightArgv(t, h); argv != `["prove","--help"]` {
		t.Fatalf("gitbills prove --help lists the options: %s", argv)
	}
}

// The tests prove runs are the checkout's code: no variable named like a credential, in any case, reaches gitbills
// (whichever release it is); every other variable does. The preflight goes without the GitHub credentials only.
func TestProveKeepsCredentialVariablesOut(t *testing.T) {
	h := newHarness(t)
	bin := filepath.Join(realTemp(t), "bin")
	h.plantExe(t, bin, "gitbills")
	h.env["PATH"] = bin
	secret := []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITBILLS_TOKEN", "NPM_TOKEN",
		"NODE_AUTH_TOKEN", "PYPI_API_TOKEN", "TWINE_PASSWORD", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "OPENAI_API_KEY",
		"ANTHROPIC_API_KEY", "CARGO_REGISTRY_TOKEN", "DJANGO_SECRET_KEY", "PGPASSWORD", "my_db_password", "Stripe_Secret",
		"GOOGLE_APPLICATION_CREDENTIALS", "DEPLOY_PRIVATE_KEY", "SENDGRID_APIKEY", "GPG_PASSPHRASE", "LDAP_PASSWD"}
	kept := []string{"HOME", "VIRTUAL_ENV", "CI", "GOFLAGS", "TOKENIZER_PATH", "SECRETS_DIR", "PASSWORD_STORE_DIR",
		"KEYBOARD", "GIT_ASKPASS"}
	for _, k := range append(append([]string{}, secret...), kept...) {
		h.env[k] = "value-of-" + k
	}
	if code := h.main("prove", "--", "go", "test", "./..."); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	env := "\n" + strings.Join(h.runs[0].spec.env, "\n") + "\n"
	for _, k := range secret {
		lacks(t, env, "\n"+k+"=", "value-of-"+k+"\n")
	}
	for _, k := range kept {
		contains(t, env, "\n"+k+"=value-of-"+k+"\n")
	}
	if code := h.main("preflight"); code != 0 {
		t.Fatalf("preflight: exit %d", code)
	}
	env = "\n" + strings.Join(h.runs[0].spec.env, "\n") + "\n"
	lacks(t, env, "\nGH_TOKEN=", "\nGITHUB_TOKEN=", "\nGH_ENTERPRISE_TOKEN=", "\nGITHUB_ENTERPRISE_TOKEN=")
	contains(t, env, "\nOPENAI_API_KEY=value-of-OPENAI_API_KEY\n", "\nNPM_TOKEN=value-of-NPM_TOKEN\n")
}

// prove came with gitbills 0.3.0: an older GITBILLS_CLI_VERSION is refused before uvx or npx fetches it (the preflight
// still runs at it), while a gitbills on PATH runs whatever release it is.
func TestProveNeedsGitbills030(t *testing.T) {
	h := newHarness(t)
	one, two := filepath.Join(realTemp(t), "one"), filepath.Join(realTemp(t), "two")
	uvx := h.plantExe(t, one, "uvx")
	h.env["PATH"] = one
	for _, v := range []string{"0.2.2", "0.2.99", "0.0.9"} {
		h.env["GITBILLS_CLI_VERSION"] = v
		if code := h.main("prove", "--", "go", "test"); code != 2 || len(h.runs) != 0 ||
			!strings.Contains(h.err.String(), "gh bills prove: needs gitbills 0.3.0 or later, and GITBILLS_CLI_VERSION is "+v) {
			t.Fatalf("%s: exit %d, %d run(s): %q", v, code, len(h.runs), h.err.String())
		}
		if code := h.main("preflight"); code != 0 || len(h.runs) != 1 {
			t.Fatalf("preflight at %s: exit %d", v, code)
		}
	}
	for _, v := range []string{"0.3.0", "0.3.10", "0.10.0", "1.0.0"} {
		h.env["GITBILLS_CLI_VERSION"] = v
		if code := h.main("prove", "--", "go", "test"); code != 0 {
			t.Fatalf("%s: exit %d: %s", v, code, h.err.String())
		}
		if path, argv := preflightArgv(t, h); path != uvx || argv != mustJSON(t, []string{"--from", "gitbills==" + v, "gitbills", "prove", "--", "go", "test"}) {
			t.Fatalf("%s: %s %s", v, path, argv)
		}
	}
	for _, v := range []string{"0.3", "v0.3.0", "0.3.0; rm -rf /", "latest", "0.3.0 "} {
		h.env["GITBILLS_CLI_VERSION"] = v
		if code := h.main("prove"); code != 2 || len(h.runs) != 0 || !strings.Contains(h.err.String(), "must be a release such as 0.19.0") {
			t.Fatalf("%q: exit %d, %d run(s): %q", v, code, len(h.runs), h.err.String())
		}
	}
	h.env["GITBILLS_CLI_VERSION"] = "0.2.2"
	gitbills := h.plantExe(t, two, "gitbills")
	h.env["PATH"] = two + string(os.PathListSeparator) + one
	if code := h.main("prove", "--", "go", "test"); code != 0 {
		t.Fatalf("gitbills on PATH: exit %d: %s", code, h.err.String())
	}
	if path, _ := preflightArgv(t, h); path != gitbills {
		t.Fatalf("ran %s", path)
	}
	h.env["PATH"] = ""
	if code := h.main("prove"); code != 2 || !strings.Contains(h.err.String(), "needs gitbills 0.3.0 or later") {
		t.Fatalf("no runner, old pin: exit %d: %q", code, h.err.String())
	}
	delete(h.env, "GITBILLS_CLI_VERSION")
	if code := h.main("prove"); code != 1 || !strings.Contains(h.err.String(), "pip install gitbills==0.19.0") {
		t.Fatalf("no runner: exit %d: %q", code, h.err.String())
	}
}

func TestProveFallsBackToNpx(t *testing.T) {
	h := newHarness(t)
	h.goos = "windows"
	bin := filepath.Join(realTemp(t), "nodejs")
	node := h.plantExe(t, bin, "node")
	cli := filepath.Join(bin, "node_modules", "npm", "bin", "npx-cli.js")
	writeFile(t, cli, "// npx\n")
	h.env["PATH"] = bin
	if code := h.main("prove", "--json", "--", "npm", "test"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	want := mustJSON(t, []string{cli, "--yes", "github:fitzss/gitbills#v0.19.0", "prove", "--json", "--", "npm", "test"})
	if path, argv := preflightArgv(t, h); path != node || argv != want {
		t.Fatalf("node: %s %s", path, argv)
	}
	if os.PathSeparator == '\\' {
		return
	}
	h = newHarness(t)
	h.goos = "linux"
	npx := h.plantExe(t, bin, "npx")
	h.env["PATH"] = bin
	if code := h.main("prove", "--", "npm", "test"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if path, argv := preflightArgv(t, h); path != npx || argv != `["--yes","github:fitzss/gitbills#v0.19.0","prove","--","npm","test"]` {
		t.Fatalf("npx: %s %s", path, argv)
	}
}

// gitbills prove exits 0 (proven), 1 (not proven) or 2 (usage, or nothing to prove); anything else is a failure: 1.
func TestProvePassesTheExitCodeThrough(t *testing.T) {
	h := newHarness(t)
	bin := filepath.Join(realTemp(t), "bin")
	h.plantExe(t, bin, "gitbills")
	h.env["PATH"] = bin
	for want := 0; want <= 2; want++ {
		h.result = func(runSpec) runResult { return runResult{code: want} }
		if code := h.main("prove", "--", "go", "test"); code != want || h.err.Len() != 0 {
			t.Fatalf("exit %d passed through as %d: %q", want, code, h.err.String())
		}
	}
	for _, odd := range []int{-1, 3, 130, 255} {
		h.result = func(runSpec) runResult { return runResult{code: odd} }
		if code := h.main("prove", "--", "go", "test"); code != 1 || !strings.Contains(h.err.String(), "gh bills prove: gitbills through gitbills ended with exit code") {
			t.Fatalf("exit %d: %d %q", odd, code, h.err.String())
		}
	}
}

func TestHelpAndVersionNameProve(t *testing.T) {
	h := newHarness(t)
	if code := h.main("--help"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	contains(t, h.out.String(), "gh bills 0.2.12: ", "gh bills prove [ARGS...] -- PROGRAM [ARGS...]", "gitbills prove (0.3.0 or later)",
		"(VERSION is GITBILLS_CLI_VERSION, default 0.19.0)", "gh bills house [register | list | verify] [ARGS...]",
		"gh bills node [run] [ARGS...]")
	assertASCII(t, h.out.String())
	if code := h.main("--version"); code != 0 || h.out.String() != "gh-bills 0.2.12\n" {
		t.Fatalf("version: %d %q", code, h.out.String())
	}
}

func TestCreditIdEndorseBillAttestAndClearMinimumVersions(t *testing.T) {
	h := newHarness(t)
	bin := filepath.Join(realTemp(t), "bin")
	uvx := h.plantExe(t, bin, "uvx")
	h.env["PATH"] = bin
	for _, sub := range []string{"id", "endorse", "credit"} {
		h.env["GITBILLS_CLI_VERSION"] = "0.3.3"
		if code := h.main(sub); code != 2 || !strings.Contains(h.err.String(), "needs gitbills 0.4.0 or later") {
			t.Fatalf("%s at 0.3.3: exit %d: %q", sub, code, h.err.String())
		}
		delete(h.env, "GITBILLS_CLI_VERSION")
		if code := h.main(sub, "--json"); code != 0 {
			t.Fatalf("%s at 0.10.0: exit %d: %s", sub, code, h.err.String())
		}
		if path, argv := preflightArgv(t, h); path != uvx || argv != mustJSON(t, []string{"--from", "gitbills==0.19.0", "gitbills", sub, "--json"}) {
			t.Fatalf("%s: %s %s", sub, path, argv)
		}
	}
	h.env["GITBILLS_CLI_VERSION"] = "0.4.1"
	if code := h.main("bill", "list"); code != 2 || !strings.Contains(h.err.String(), "needs gitbills 0.5.0 or later") {
		t.Fatalf("bill at 0.4.1: exit %d: %q", code, h.err.String())
	}
	delete(h.env, "GITBILLS_CLI_VERSION")
	if code := h.main("bill", "list", "--json"); code != 0 {
		t.Fatalf("bill at 0.10.0: exit %d: %s", code, h.err.String())
	}
	if path, argv := preflightArgv(t, h); path != uvx || argv != mustJSON(t, []string{"--from", "gitbills==0.19.0", "gitbills", "bill", "list", "--json"}) {
		t.Fatalf("bill: %s %s", path, argv)
	}
	for _, sub := range []string{"attest", "clear"} {
		h.env["GITBILLS_CLI_VERSION"] = "0.5.0"
		if code := h.main(sub, "list"); code != 2 || !strings.Contains(h.err.String(), "needs gitbills 0.6.0 or later") {
			t.Fatalf("%s at 0.5.0: exit %d: %q", sub, code, h.err.String())
		}
		delete(h.env, "GITBILLS_CLI_VERSION")
		h.env["OPENAI_API_KEY"] = "sk_secret"
		if code := h.main(sub, "--json"); code != 0 {
			t.Fatalf("%s at 0.10.0: exit %d: %s", sub, code, h.err.String())
		}
		if sub == "attest" {
			lacks(t, strings.Join(h.runs[0].spec.env, "\n"), "sk_secret")
		}
		if path, argv := preflightArgv(t, h); path != uvx || argv != mustJSON(t, []string{"--from", "gitbills==0.19.0", "gitbills", sub, "--json"}) {
			t.Fatalf("%s: %s %s", sub, path, argv)
		}
	}
	for _, sub := range []string{"scout", "challenge"} {
		h.env["GITBILLS_CLI_VERSION"] = "0.6.0"
		if code := h.main(sub, "--json"); code != 2 || !strings.Contains(h.err.String(), "needs gitbills 0.7.0 or later") {
			t.Fatalf("%s at 0.6.0: exit %d: %q", sub, code, h.err.String())
		}
		delete(h.env, "GITBILLS_CLI_VERSION")
		h.env["OPENAI_API_KEY"] = "sk_secret"
		if code := h.main(sub, "--json"); code != 0 {
			t.Fatalf("%s at 0.10.0: exit %d: %s", sub, code, h.err.String())
		}
		lacks(t, strings.Join(h.runs[0].spec.env, "\n"), "sk_secret")
		if path, argv := preflightArgv(t, h); path != uvx || argv != mustJSON(t, []string{"--from", "gitbills==0.19.0", "gitbills", sub, "--json"}) {
			t.Fatalf("%s: %s %s", sub, path, argv)
		}
	}
	h.env["GITBILLS_CLI_VERSION"] = "0.7.0"
	if code := h.main("worker", "--json"); code != 2 || !strings.Contains(h.err.String(), "needs gitbills 0.8.0 or later") {
		t.Fatalf("worker at 0.7.0: exit %d: %q", code, h.err.String())
	}
	delete(h.env, "GITBILLS_CLI_VERSION")
	h.env["OPENAI_API_KEY"] = "sk_secret"
	if code := h.main("worker", "feed", "--json"); code != 0 {
		t.Fatalf("worker at 0.10.0: exit %d: %s", code, h.err.String())
	}
	lacks(t, strings.Join(h.runs[0].spec.env, "\n"), "sk_secret")
	if path, argv := preflightArgv(t, h); path != uvx || argv != mustJSON(t, []string{"--from", "gitbills==0.19.0", "gitbills", "worker", "feed", "--json"}) {
		t.Fatalf("worker: %s %s", path, argv)
	}
	for _, sub := range []string{"observatory", "observe", "verify-request"} {
		h.env["GITBILLS_CLI_VERSION"] = "0.8.0"
		if code := h.main(sub, "--json"); code != 2 || !strings.Contains(h.err.String(), "needs gitbills 0.9.0 or later") {
			t.Fatalf("%s at 0.8.0: exit %d: %q", sub, code, h.err.String())
		}
		delete(h.env, "GITBILLS_CLI_VERSION")
		h.env["GH_TOKEN"] = "gho_secret"
		h.env["OPENAI_API_KEY"] = "sk_secret"
		if code := h.main(sub, "--json"); code != 0 {
			t.Fatalf("%s at 0.10.0: exit %d: %s", sub, code, h.err.String())
		}
		envText := strings.Join(h.runs[0].spec.env, "\n")
		lacks(t, envText, "gho_secret")
		if sub == "observe" {
			lacks(t, envText, "sk_secret")
		} else {
			contains(t, envText, "OPENAI_API_KEY=sk_secret")
		}
		if path, argv := preflightArgv(t, h); path != uvx || argv != mustJSON(t, []string{"--from", "gitbills==0.19.0", "gitbills", sub, "--json"}) {
			t.Fatalf("%s: %s %s", sub, path, argv)
		}
	}
	for _, sub := range []string{"house", "node"} {
		h.env["GITBILLS_CLI_VERSION"] = "0.9.0"
		if code := h.main(sub, "--json"); code != 2 || !strings.Contains(h.err.String(), "needs gitbills 0.10.0 or later") {
			t.Fatalf("%s at 0.9.0: exit %d: %q", sub, code, h.err.String())
		}
		delete(h.env, "GITBILLS_CLI_VERSION")
		h.env["GH_TOKEN"] = "gho_secret"
		h.env["OPENAI_API_KEY"] = "sk_secret"
		if code := h.main(sub, "--json"); code != 0 {
			t.Fatalf("%s at 0.10.0: exit %d: %s", sub, code, h.err.String())
		}
		envText := strings.Join(h.runs[0].spec.env, "\n")
		lacks(t, envText, "gho_secret")
		if sub == "node" {
			lacks(t, envText, "sk_secret")
		} else {
			contains(t, envText, "OPENAI_API_KEY=sk_secret")
		}
		if path, argv := preflightArgv(t, h); path != uvx || argv != mustJSON(t, []string{"--from", "gitbills==0.19.0", "gitbills", sub, "--json"}) {
			t.Fatalf("%s: %s %s", sub, path, argv)
		}
	}
}
