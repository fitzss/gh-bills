package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func vouchWorld(t *testing.T, state string) (*world, string) {
	t.Helper()
	w := newWorld(t)
	w.api.json("/repos/octo/repo/pulls/7", 200, prJSON(t, state, shaA, "alice", nil))
	gh := w.plantExe(t, filepath.Join(realTemp(t), "gh-cli"), "gh")
	w.env["GH_PATH"] = gh
	return w, gh
}

func TestVouchRefusesShortSHAsBeforeAnyRequest(t *testing.T) {
	w, _ := vouchWorld(t, "open")
	for _, sha := range []string{"abc1234", shaA[:39], "deadbeef"} {
		code := w.main("vouch", "octo/repo#7", sha, "--post")
		if code != 2 || !strings.Contains(w.err.String(), "short SHA") {
			t.Fatalf("%s: exit %d %s", sha, code, w.err.String())
		}
	}
	if code := w.main("vouch", "octo/repo#7", "not-a-sha"); code != 2 || !strings.Contains(w.err.String(), "full 40-hex") {
		t.Fatalf("not hex: %d %s", code, w.err.String())
	}
	if len(w.api.requests()) != 0 || len(w.runs) != 0 {
		t.Fatal("a refused SHA must not reach GitHub or gh")
	}
}

func TestVouchPrintsTheHeadCommand(t *testing.T) {
	w, _ := vouchWorld(t, "open")
	if code := w.main("vouch", "https://github.com/octo/repo/pull/7", "--scout"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	if strings.TrimSpace(w.out.String()) != "/gitbills vouch "+shaA+" --scout" {
		t.Fatalf("stdout: %q", w.out.String())
	}
	contains(t, w.err.String(), "Read https://github.com/octo/repo/pull/7/commits/"+shaA+" first",
		"gh bills vouch octo/repo#7 "+shaA+" --post --scout")
	if code := w.main("vouch", "octo/repo#7", strings.ToUpper(shaA)); code != 0 || !strings.Contains(w.out.String(), shaA) {
		t.Fatalf("matching SHA: %d", code)
	}
	if len(w.runs) != 0 {
		t.Fatal("printing must not run gh")
	}
}

func TestVouchPostRefusesAMovedHead(t *testing.T) {
	w, _ := vouchWorld(t, "open")
	code := w.main("vouch", "octo/repo#7", shaB, "--post")
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	contains(t, w.err.String(), "not posted: octo/repo#7 is now at "+shaA+", not "+shaB)
	if len(w.runs) != 0 || w.out.Len() != 0 {
		t.Fatal("nothing may be posted or printed for a moved head")
	}
	if code := w.main("vouch", "octo/repo#7", shaB); code != 1 || !strings.Contains(w.err.String(), "not printed") {
		t.Fatalf("print mode: %d %s", code, w.err.String())
	}
}

func TestVouchPostNeedsTheReviewedSHAAndAnOpenPullRequest(t *testing.T) {
	w, _ := vouchWorld(t, "open")
	w.env["GH_REPO"] = "octo/repo"
	if code := w.main("vouch", "7", "--post"); code != 2 || !strings.Contains(w.err.String(), "--post needs the full 40-hex SHA") {
		t.Fatalf("no SHA: %d %s", code, w.err.String())
	}
	if code := w.main("vouch", "octo/repo", shaA); code != 2 {
		t.Fatalf("a repository is no pull request: %d", code)
	}
	w2, _ := vouchWorld(t, "closed")
	if code := w2.main("vouch", "octo/repo#7", shaA, "--post"); code != 1 || !strings.Contains(w2.err.String(), "not posted: octo/repo#7 is closed") {
		t.Fatalf("closed: %d %s", code, w2.err.String())
	}
	if len(w.runs)+len(w2.runs) != 0 {
		t.Fatal("gh must not run")
	}
}

func TestVouchPostRunsGhWithAnArgumentList(t *testing.T) {
	w, gh := vouchWorld(t, "open")
	w.env["GH_REPO"] = "octo/repo"
	w.env["GH_PROMPT_DISABLED"] = "0"
	if code := w.main("vouch", "#7", shaA, "--post", "--scout"); code != 0 {
		t.Fatalf("exit %d: %s", code, w.err.String())
	}
	if len(w.runs) != 1 {
		t.Fatalf("runs: %d", len(w.runs))
	}
	r := w.runs[0]
	if r.spec.path != gh || mustJSON(t, r.spec.args) != `["pr","comment","7","--repo","octo/repo","--body-file","-"]` {
		t.Fatalf("argv: %s %s", r.spec.path, mustJSON(t, r.spec.args))
	}
	if r.stdin != "/gitbills vouch "+shaA+" --scout\n" {
		t.Fatalf("body: %q", r.stdin)
	}
	env := strings.Join(r.spec.env, "\n")
	contains(t, env, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	lacks(t, env, "GH_PROMPT_DISABLED=0")
	contains(t, w.out.String(), "Posted on octo/repo#7: /gitbills vouch "+shaA+" --scout")

	w.result = func(runSpec) runResult { return runResult{code: 1} }
	if code := w.main("vouch", "octo/repo#7", shaA, "--post"); code != 1 || !strings.Contains(w.err.String(), "gh pr comment failed") {
		t.Fatalf("gh failing: %d %s", code, w.err.String())
	}
}

func TestVouchPostWithoutGh(t *testing.T) {
	w, _ := vouchWorld(t, "open")
	delete(w.env, "GH_PATH")
	if code := w.main("vouch", "octo/repo#7", shaA, "--post"); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if strings.TrimSpace(w.out.String()) != "/gitbills vouch "+shaA || !strings.Contains(w.err.String(), "gh (the GitHub CLI) was not found") {
		t.Fatalf("out %q err %q", w.out.String(), w.err.String())
	}
}
