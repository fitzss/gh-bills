package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePolicyReadsBothDialects(t *testing.T) {
	text := strings.Join([]string{
		"# Project", "Intro text: not a rule because it is above the section.",
		"## Pull requests from agents:", "Some prose.",
		"- Preflight: run the preflight and paste the receipt",
		"- **Max files changed:** 25", "* max_diff_lines: 800", "+ Tests: required for code changes",
		"- Protected paths: ./.github/workflows/, /LICENSE, ../etc, docs/**/*.md", "- Protected paths: LICENSE, bin/",
		"- Dependencies: none (standard library only)", "- agents: Maintainers only (we review by hand).",
		"- commercial_vendor_prs: vouch_required", "- scout_vouches: disabled", "- max_open_prs_per_author: 2",
		"Issue link: required", "    vouch: required", "https://example.com/policy",
		"```", "- ai_disclosure: required", "```", "<!--", "- vouch: required", "-->",
		"- Nonsense rule: maybe", "- agents: no restrictions",
		"### Subsection", "- Max lines changed: 9", "## Next section", "- Tests: optional"}, "\r\n")
	p := parsePolicy(text)
	if !p.Found || *p.HeadingLine != 3 {
		t.Fatalf("heading: %+v", p)
	}
	r := p.Rules
	got := mustJSON(t, r)
	want := `{"preflight":true,"max_files_changed":25,"max_lines_changed":9,"tests":"required",` +
		`"protected_paths":[".github/workflows/","LICENSE","docs/**/*.md","bin/"],"issue_link":"required","ai_disclosure":null,` +
		`"dependencies":"none","vouch":null,"agents":"maintainers_only","max_open_prs_per_author":2,` +
		`"commercial_vendor_prs":"require_vouch","scout_vouches":"maintainers_only"}`
	if got != want {
		t.Fatalf("rules:\n got %s\nwant %s", got, want)
	}
	if strings.Join(p.Unrecognized, "|") != "Nonsense rule: maybe|agents: no restrictions" {
		t.Fatalf("unrecognized: %q", p.Unrecognized)
	}
}

func TestParsePolicyImpliedRulesAndHeadings(t *testing.T) {
	p := parsePolicy("### GitBills policy\n- agents: vouch_required\n- max lines changed: unlimited\n")
	if !p.Found || *p.Rules.Agents != "vouched_only" || *p.Rules.Vouch != "required" || p.Rules.MaxLinesChanged != nil {
		t.Fatalf("vouched_only: %s", mustJSON(t, p))
	}
	p = parsePolicy("## Agent pull requests\n- agents: with preflight\n- Max lines changed: 1234567890 or 40\n")
	if *p.Rules.Preflight != true || *p.Rules.MaxLinesChanged != 40 {
		t.Fatalf("preflight implied, long runs skipped: %s", mustJSON(t, p))
	}
	for _, text := range []string{"# Pull requests from agents\n- tests: required", "#### Pull requests from agents\n- tests: required",
		"```\n## Pull requests from agents\n```\n- tests: required", ""} {
		if parsePolicy(text).Found {
			t.Fatalf("found a section in %q", text)
		}
	}
	if out := formatPolicyTerminal(parsePolicy(""), "AGENTS.md (missing)"); !strings.Contains(out, `No "## Pull requests from agents" section`) {
		t.Fatal(out)
	}
}

// The repository's own AGENTS.md is a policy gitbills reads in full.
func TestOwnAgentsMdIsAReadablePolicy(t *testing.T) {
	data, err := os.ReadFile("AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	p := parsePolicy(string(data))
	if !p.Found || len(p.Unrecognized) != 0 || p.Rules.Preflight == nil || p.Rules.MaxFilesChanged == nil ||
		p.Rules.MaxLinesChanged == nil || p.Rules.Tests == nil || *p.Rules.Dependencies != "none" || len(p.Rules.ProtectedPaths) == 0 {
		t.Fatalf("AGENTS.md: %s", mustJSON(t, p))
	}
}

func TestPolicyLocal(t *testing.T) {
	h := newHarness(t)
	root := h.cwd
	writeFile(t, filepath.Join(root, ".git", "config"), "")
	writeFile(t, filepath.Join(root, "AGENTS.md"), "## Pull requests from agents\n- Max files changed: 5\n- Odd: \x1b[31mx\n")
	h.cwd = filepath.Join(root, "sub", "dir")
	if err := os.MkdirAll(h.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if code := h.main("policy"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	out := h.out.String()
	assertSafeTerminal(t, out)
	contains(t, out, "AGENTS.md policy (gitbills-policy/1): AGENTS.md", "  Section at line 1", "  - max_files_changed: 5",
		`  Not read: "Odd: [U+001B][31mx" (shown, not enforced)`)
	if code := h.main("policy", "--json"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var v map[string]any
	if err := json.Unmarshal(h.out.Bytes(), &v); err != nil || v["source"] != "AGENTS.md" || v["found"] != true {
		t.Fatalf("json: %s", h.out.String())
	}
	if _, has := v["server"]; has {
		t.Fatal("a local policy has no server reading")
	}
	if code := h.main("policy", filepath.Join(root, "nowhere")); code != 2 {
		t.Fatalf("a missing path that is no repository: exit %d", code)
	}
	if err := os.Remove(filepath.Join(root, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if code := h.main("policy"); code != 1 || !strings.Contains(h.out.String(), "AGENTS.md (missing)") {
		t.Fatalf("missing: %d %s", code, h.out.String())
	}
}

func TestPolicyRefusesLinksAndHugeFiles(t *testing.T) {
	h := newHarness(t)
	writeFile(t, filepath.Join(h.cwd, "big", "AGENTS.md"), strings.Repeat("x", int(policyMaxBytes)+1))
	if code := h.main("policy", "big"); code != 2 || !strings.Contains(h.err.String(), "too large") {
		t.Fatalf("big: %d %s", code, h.err.String())
	}
	secret := filepath.Join(h.cwd, "outside.txt")
	writeFile(t, secret, "## Pull requests from agents\n- tests: required\n")
	if err := os.Symlink(secret, filepath.Join(h.cwd, "AGENTS.md")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if code := h.main("policy", "AGENTS.md"); code != 2 || !strings.Contains(h.err.String(), "symbolic link") {
		t.Fatalf("link: %d %s", code, h.err.String())
	}
}

func TestPolicyRemote(t *testing.T) {
	w := newWorld(t)
	w.api.json("/repos/octo/repo/contents/AGENTS.md", 200, mustJSON(t, map[string]any{"type": "file", "encoding": "base64",
		"content": b64("## Pull requests from agents\n- Tests: required\n")[:8] + "\n" + b64("## Pull requests from agents\n- Tests: required\n")[8:]}))
	w.origin.json("/api/v1/policy/octo/repo", 200, `{"protocol":"gitbills-agents-policy/1","policy":{"source":"explicit_section",
		"rules":{"agents":"welcome","max_diff_lines":5,"require_tests_for_code":true,"scout_vouches":"\u001b[31m"},
		"inferred_hints":["needs_issue","Bad Hint"],"parse_warnings":[{"line":4,"key":"max_diff_lines","reason":"out_of_range"},{"line":-1,"reason":"<x>"}]}}`)
	if code := w.main("policy", "Octo/Repo"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	out := w.out.String()
	assertSafeTerminal(t, out)
	contains(t, out, "AGENTS.md policy (gitbills-policy/1): https://github.com/octo/repo/blob/HEAD/AGENTS.md", "  - tests: required",
		"  gitbills.com reading (gitbills-agents-policy/1): explicit_section", "    agents: welcome, require_tests_for_code: true",
		"    In prose (advice, never enforced): needs_issue", "    Ignored line 4 (max_diff_lines): out_of_range", "    Ignored: unknown")
	lacks(t, out, "max_diff_lines: 5", "scout_vouches")
	if code := w.main("policy", "octo/repo", "--json"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	contains(t, w.out.String(), `"server": {`, `"protocol": "gitbills-agents-policy/1"`)

	w.api.json("/repos/octo/repo/contents/AGENTS.md", 404, `{}`)
	w.origin.json("/api/v1/policy/octo/repo", 500, `{}`)
	if code := w.main("policy", "octo/repo"); code != 1 {
		t.Fatalf("no AGENTS.md: exit %d", code)
	}
	contains(t, w.out.String(), "https://github.com/octo/repo (no AGENTS.md)", "gitbills.com reading (gitbills-agents-policy/1): not available")

	w.api.json("/repos/octo/repo/contents/AGENTS.md", 200, `{"type":"dir"}`)
	if code := w.main("policy", "octo/repo"); code != 1 || !strings.Contains(w.err.String(), "not a regular file") {
		t.Fatalf("a folder: %d %s", code, w.err.String())
	}
}

func TestMatchesProtected(t *testing.T) {
	cases := []struct {
		path, pattern string
		want          bool
	}{
		{".github/workflows/ci.yml", ".github/", true}, {".githubx/a", ".github/", false},
		{"LICENSE", "LICENSE", true}, {"LICENSE.md", "LICENSE", false}, {"bin/x", "bin", true},
		{"a/b/c.pem", "**/*.pem", true}, {"c.pem", "*.pem", true}, {"a/c.pem", "*.pem", false},
		{"docs/a/b.md", "docs/*", true}, {"x.go", "x.g?", false}, {"a.b", "a.*", true}, {"aXb", "a.b", false},
		// **/ is any number of folders, none included.
		{"key.pem", "**/*.pem", true}, {"docs/README.md", "docs/**/*.md", true}, {"docs/a/b/c.md", "docs/**/*.md", true},
		{"docsx/a.md", "docs/**/*.md", false}, {"docs/a.txt", "docs/**/*.md", false}, {"src/x/y", "src/**", true},
		{"srcx/y", "src/**", false}, {"a/secrets/b/k", "**/secrets/**", true}, {"secrets/k", "**/secrets/**", true},
	}
	for _, c := range cases {
		if got := matchesProtected(c.path, c.pattern); got != c.want {
			t.Fatalf("matchesProtected(%q, %q) = %v", c.path, c.pattern, got)
		}
	}
}
