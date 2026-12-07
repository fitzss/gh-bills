package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurrentRepoFromGHRepo(t *testing.T) {
	h := newHarness(t)
	for in, want := range map[string]string{"Octo/Repo": "octo/repo", "github.com/Octo/Repo": "octo/repo",
		"GitHub.com/octo/repo": "octo/repo", "https://github.com/octo/repo.git": "octo/repo"} {
		h.env["GH_REPO"] = in
		if got, err := h.app().currentRepo(); err != nil || got != want {
			t.Fatalf("GH_REPO=%s: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"octo", "ghe.example.com/octo/repo", "octo/repo/x", "octo/re po", "../x/y"} {
		h.env["GH_REPO"] = bad
		if _, err := h.app().currentRepo(); errCode(err) != "invalid_env" {
			t.Fatalf("GH_REPO=%s: %v", bad, err)
		}
	}
}

func gitCheckout(t *testing.T, config string) (root string, h *harness) {
	t.Helper()
	h = newHarness(t)
	root = h.cwd
	writeFile(t, filepath.Join(root, ".git", "config"), config)
	h.cwd = filepath.Join(root, "a", "b")
	if err := os.MkdirAll(h.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, h
}

func TestCurrentRepoFromTheCheckout(t *testing.T) {
	cases := map[string]string{
		"[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://github.com/Octo/Repo.git\n": "octo/repo",
		"[remote \"origin\"]\n\turl = git@github.com:octo/repo.git\n":                             "octo/repo",
		"[remote \"origin\"]\n\turl = ssh://git@github.com:22/octo/repo\n":                        "octo/repo",
		"[remote \"origin\"]\n\turl = https://x-access-token:abc@github.com/octo/repo\n":          "octo/repo",
		"[remote \"origin\"]\n\turl = \"git@github.com:octo/repo.git\" ; a comment\n":             "octo/repo",
		"[remote.origin]\n\turl = https://github.com/octo/repo\n":                                 "octo/repo",
		// gh's order: the remote gh repo set-default marked, then upstream, github, origin.
		"[remote \"origin\"]\n\turl = https://github.com/me/fork\n[remote \"upstream\"]\n\turl = https://github.com/octo/repo\n":                       "octo/repo",
		"[remote \"upstream\"]\n\turl = https://github.com/octo/repo\n[remote \"origin\"]\n\turl = https://github.com/me/fork\n\tgh-resolved = base\n": "me/fork",
		"[remote \"origin\"]\n\turl = https://github.com/me/fork\n\tgh-resolved = Octo/Parent\n":                                                       "octo/parent",
		"[remote \"mine\"]\n\turl = https://gitlab.com/x/y\n[remote \"other\"]\n\turl = https://github.com/octo/repo\n":                                "octo/repo",
	}
	for config, want := range cases {
		_, h := gitCheckout(t, config)
		if got, err := h.app().currentRepo(); err != nil || got != want {
			t.Fatalf("config %q: %q %v", config, got, err)
		}
	}
	for _, config := range []string{"", "[remote \"origin\"]\n\turl = https://gitlab.com/octo/repo\n",
		"[remote \"origin\"]\n\turl = https://github.com.evil.example/octo/repo\n", "[remote \"origin\"]\n\turl = https://github.com/octo/repo/extra\n"} {
		_, h := gitCheckout(t, config)
		if _, err := h.app().currentRepo(); errCode(err) != "no_repo" {
			t.Fatalf("config %q: %v", config, err)
		}
	}
}

func TestCurrentRepoInAWorktree(t *testing.T) {
	h := newHarness(t)
	base := h.cwd
	writeFile(t, filepath.Join(base, "main", ".git", "config"), "[remote \"origin\"]\n\turl = https://github.com/octo/repo\n")
	writeFile(t, filepath.Join(base, "main", ".git", "worktrees", "wt", "commondir"), "../..\n")
	writeFile(t, filepath.Join(base, "wt", ".git"), "gitdir: ../main/.git/worktrees/wt\n")
	h.cwd = filepath.Join(base, "wt")
	if got, err := h.app().currentRepo(); err != nil || got != "octo/repo" {
		t.Fatalf("worktree: %q %v", got, err)
	}
	for _, bad := range []string{"gitdir: //server/share/repo\n", "gitdir: \\\\server\\share\n", "gitdir: /\\server\\share\\x\n",
		"gitdir: \\/server/share/x\n", "gitdir: x*y\n", "not a gitdir line\n"} {
		writeFile(t, filepath.Join(base, "wt", ".git"), bad)
		if _, err := h.app().currentRepo(); errCode(err) != "no_repo" {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	// A commondir that points at a share is refused the same way.
	writeFile(t, filepath.Join(base, "wt", ".git"), "gitdir: ../main/.git/worktrees/wt\n")
	writeFile(t, filepath.Join(base, "main", ".git", "worktrees", "wt", "commondir"), "/\\server\\share\\x\n")
	if _, err := h.app().currentRepo(); errCode(err) != "no_repo" {
		t.Fatalf("commondir share: %v", err)
	}
	for _, unc := range []string{`\\server\share`, `//server/share`, `/\server\share`, `\/server/share`, `\\?\C:\x`, `\\.\pipe\x`} {
		if localTarget(unc, true) || localTarget(unc, false) {
			t.Fatalf("localTarget(%q) accepted", unc)
		}
	}
	if !localTarget(`C:\repo\.git`, true) || localTarget(`C:\repo\.git:stream`, true) || localTarget("", false) {
		t.Fatal("localTarget")
	}
}

func TestCurrentRepoIgnoresALinkedConfig(t *testing.T) {
	h := newHarness(t)
	elsewhere := filepath.Join(realTemp(t), "config")
	writeFile(t, elsewhere, "[remote \"origin\"]\n\turl = https://github.com/octo/repo\n")
	if err := os.MkdirAll(filepath.Join(h.cwd, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(h.cwd, ".git", "config")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if _, err := h.app().currentRepo(); errCode(err) != "no_repo" {
		t.Fatalf("a linked config must not be read: %v", err)
	}
}

func TestConfigValue(t *testing.T) {
	cases := map[string]string{
		" https://github.com/o/r ": "https://github.com/o/r",
		`"quoted value" # comment`: "quoted value",
		`a\"b`:                     `a"b`,
		"x ; y":                    "x",
		`"semi;colon"`:             "semi;colon",
		"  spaced   words  ":       "spaced   words",
	}
	for in, want := range cases {
		if got := configValue(in); got != want {
			t.Fatalf("configValue(%q) = %q, want %q", in, got, want)
		}
	}
	remotes := parseRemotes("[Remote \"a\"]\nURL = https://github.com/o/a\nurl = https://github.com/o/second\n[branch \"main\"]\nurl = x\n")
	if len(remotes) != 1 || remotes[0].url != "https://github.com/o/a" || !strings.HasPrefix(remotes[0].name, "a") {
		t.Fatalf("remotes: %+v", remotes)
	}
}
