package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Repository rules, checked on every test run: plain ASCII everywhere, none of the words below, the standard library
// only, every action pinned to a commit, and a launcher that never hands an argument to a shell.

// The words this repository never uses, kept reversed so that this list does not name them either.
var reversedWords = []string{"ogre", "greonan", "nioctib", "hsacz", "tellaw", "snekot", "tenniam", "tentset", "niahckcolb", "stas", "nulav"}

func reverse(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

// repoFiles are the files under the repository root, without .git and local build output.
func repoFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != "." && (name == ".git" || name == "dist" || name == ".gh-bills-build") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".exe") || strings.HasSuffix(name, ".test") || strings.HasPrefix(name, "gh-bills_") ||
			strings.HasSuffix(name, ".out") {
			return nil
		}
		files = append(files, filepath.ToSlash(p))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 10 {
		t.Fatalf("only %d files found: run the tests from the repository root", len(files))
	}
	return files
}

func TestFilesArePlainASCIIWithoutTheForbiddenWords(t *testing.T) {
	for _, f := range repoFiles(t) {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, c := range data {
			if c >= 0x7f || (c < 0x20 && c != '\n' && c != '\t') {
				t.Fatalf("%s: byte 0x%02x at offset %d is not plain ASCII (write it as an escape)", f, c, i)
			}
		}
		low := strings.ToLower(string(data))
		for _, w := range reversedWords {
			if strings.Contains(low, reverse(w)) {
				t.Fatalf("%s uses a word this repository keeps out (reversed: %s)", f, w)
			}
		}
		if strings.Contains(string(data), "\r") {
			t.Fatalf("%s has a carriage return: keep LF line ends", f)
		}
	}
}

func TestGoModIsStandardLibraryOnly(t *testing.T) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "module github.com/fitzss/gh-bills\n\ngo 1.22\n" {
		t.Fatalf("go.mod must name the module and go 1.22 only (no require, no toolchain):\n%s", data)
	}
	if _, err := os.Stat("go.sum"); err == nil {
		t.Fatal("go.sum exists: a dependency was added")
	}
}

var usesRE = regexp.MustCompile(`^\s*(?:-\s*)?uses:\s*(\S+)(.*)$`)
var pinnedRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$`)

func TestWorkflowActionsArePinnedToCommits(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(".github", "workflows", "*.yml"))
	if len(files) != 2 {
		t.Fatalf("workflows: %v", files)
	}
	pins := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			m := usesRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			if strings.HasPrefix(m[1], "./") {
				continue
			}
			if !pinnedRE.MatchString(m[1]) || !regexp.MustCompile(`#\s*v[0-9]`).MatchString(m[2]) {
				t.Fatalf("%s:%d: %s is not pinned to a 40-hex commit with its version in a comment", f, i+1, strings.TrimSpace(line))
			}
			pins++
		}
		if strings.Contains(string(data), "pull_request_target") || strings.Contains(string(data), "github.event.") {
			t.Fatalf("%s reads pull request event text or runs on pull_request_target", f)
		}
	}
	if pins < 5 {
		t.Fatalf("only %d pinned actions", pins)
	}
}

func TestReleaseWorkflowShape(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, target := range []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64"} {
		if !strings.Contains(s, target) {
			t.Fatalf("release.yml does not build %s", target)
		}
	}
	contains(t, s, "checksums.txt", `gh-bills_${GITHUB_REF_NAME}_`, "tags:", "CGO_ENABLED")
	if strings.Count(s, "contents: write") != 1 {
		t.Fatal("exactly one job (the release upload) may hold contents: write")
	}
	build := s[strings.Index(s, "\n  build:"):strings.Index(s, "\n  release:")]
	release := s[strings.Index(s, "\n  release:"):]
	if regexp.MustCompile(`:\s*write`).MatchString(build) || !strings.Contains(release, "contents: write") ||
		strings.Contains(release, "actions/checkout") {
		t.Fatal("the build job holds no write permission; the release job checks out nothing")
	}
}

func TestLauncherNeverUsesAShell(t *testing.T) {
	data, err := os.ReadFile("gh-bills")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.HasPrefix(s, "#!/bin/sh\n") {
		t.Fatal("the launcher is a POSIX sh script")
	}
	code := regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(s, "")
	for _, bad := range []string{"eval", "sh -c", "bash -c", "cmd /c", "cmd.exe", "$*", "`"} {
		if strings.Contains(code, bad) {
			t.Fatalf("the launcher contains %q", bad)
		}
	}
	contains(t, s, `exec "$bin" "$@"`, "gitbills==$ver", "github:fitzss/gitbills#v$ver")
	// A release bumps both together: the launcher's version line and default pin are app.go's.
	contains(t, s, "ver=${GITBILLS_CLI_VERSION:-"+defaultCLIVersion+"}", "such as "+defaultCLIVersion+`"`,
		`echo "gh-bills `+version+` (source install`)
}
