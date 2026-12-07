package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestURLPrintsGitbillsPages(t *testing.T) {
	h := newHarness(t)
	cases := map[string]string{
		"octo/repo":                           "https://gitbills.com/octo/repo",
		"Octo/Repo#5":                         "https://gitbills.com/octo/repo/pull/5",
		"https://github.com/Octo/Repo/pull/5": "https://gitbills.com/octo/repo/pull/5",
		"https://gitbills.com/octo/repo":      "https://gitbills.com/octo/repo",
	}
	for in, want := range cases {
		if code := h.main("url", in); code != 0 || strings.TrimSpace(h.out.String()) != want {
			t.Fatalf("url %s: %d %q", in, code, h.out.String())
		}
	}
	h.env["GH_REPO"] = "octo/repo"
	h.env["GITBILLS_ORIGIN"] = "http://localhost:8080/"
	if code := h.main("url", "5"); code != 0 || strings.TrimSpace(h.out.String()) != "http://localhost:8080/octo/repo/pull/5" {
		t.Fatalf("url 5: %q", h.out.String())
	}
	if code := h.main("url"); code != 0 || strings.TrimSpace(h.out.String()) != "http://localhost:8080/octo/repo" {
		t.Fatalf("url: %q", h.out.String())
	}
	for _, bad := range [][]string{{"url", "a/b", "c/d"}, {"url", "a b"}, {"url", "--nope"}, {"url", "0"}} {
		if code := h.main(bad...); code != 2 {
			t.Fatalf("%v: exit %d", bad, code)
		}
	}
	if len(h.runs) != 0 {
		t.Fatal("url without --open runs nothing")
	}
}

func TestURLOpenHandsTheURLToTheSystemOpener(t *testing.T) {
	h := newHarness(t)
	h.goos = "windows"
	h.env["SystemRoot"] = `C:\Windows`
	if code := h.main("url", "octo/repo#5", "--open"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if len(h.runs) != 1 {
		t.Fatalf("runs: %d", len(h.runs))
	}
	r := h.runs[0].spec
	if !strings.HasSuffix(r.path, "rundll32.exe") || !r.detach ||
		mustJSON(t, r.args) != `["url.dll,FileProtocolHandler","https://gitbills.com/octo/repo/pull/5"]` {
		t.Fatalf("windows: %s %s", r.path, mustJSON(t, r.args))
	}

	h.goos = "darwin"
	if code := h.main("url", "octo/repo", "--open"); code != 0 || h.runs[0].spec.path != "/usr/bin/open" ||
		mustJSON(t, h.runs[0].spec.args) != `["https://gitbills.com/octo/repo"]` {
		t.Fatalf("darwin: %d %+v", code, h.runs)
	}

	h.goos = "linux"
	bin := filepath.Join(realTemp(t), "bin")
	opener := h.plantExe(t, bin, "xdg-open")
	h.env["PATH"] = bin
	if code := h.main("url", "octo/repo", "--open"); code != 0 || h.runs[0].spec.path != opener {
		t.Fatalf("linux: %d %+v", code, h.runs)
	}
	h.env["PATH"] = ""
	if code := h.main("url", "octo/repo", "--open"); code != 1 || !strings.Contains(h.err.String(), "no browser opener") {
		t.Fatalf("no opener: %d %s", code, h.err.String())
	}
	if strings.TrimSpace(h.out.String()) != "https://gitbills.com/octo/repo" {
		t.Fatal("the URL is printed even when no opener exists")
	}
}
