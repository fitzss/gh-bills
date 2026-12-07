package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestHelperProcess is the program runProgram starts in these tests: it prints its arguments and standard input.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GH_BILLS_TEST_HELPER") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	in, _ := io.ReadAll(os.Stdin)
	data, _ := json.Marshal(map[string]any{"args": args, "stdin": string(in)})
	fmt.Println(string(data))
	if len(args) > 0 && args[0] == "sleep" {
		time.Sleep(5 * time.Second)
	}
	os.Exit(3)
}

func helperRun(t *testing.T, args []string, stdin string, timeout time.Duration) (runResult, map[string]any) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r := runProgram(runSpec{path: exe, args: append([]string{"-test.run=^TestHelperProcess$", "--"}, args...),
		stdin: strings.NewReader(stdin), stdout: &out, env: append(os.Environ(), "GH_BILLS_TEST_HELPER=1"), timeout: timeout})
	var got map[string]any
	if out.Len() > 0 {
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &got); err != nil {
			t.Fatalf("helper output %q: %v", out.String(), err)
		}
	}
	return r, got
}

// Arguments reach the program exactly as given: no shell reads $( ), ;, &, |, quotes or %VAR%.
func TestRunProgramPassesArgumentsLiterally(t *testing.T) {
	args := []string{"plain", "two words", `"quoted"`, `back\slash\`, "$(id)", "`id`", "; echo x", "& calc", "| more",
		"%PATH%", "!x!", "^caret", "<in", ">out", "", "\ttab", "--flag=1"}
	r, got := helperRun(t, args, "body text\n", 30*time.Second)
	if r.err != nil || r.code != 3 {
		t.Fatalf("run: %+v", r)
	}
	if mustJSON(t, got["args"]) != mustJSON(t, args) || got["stdin"] != "body text\n" {
		t.Fatalf("helper saw %s", mustJSON(t, got))
	}
}

func TestRunProgramGuards(t *testing.T) {
	if r := runProgram(runSpec{path: "gh"}); r.err == nil {
		t.Fatal("a bare name must be refused")
	}
	if runtime.GOOS == "windows" {
		cmd := filepath.Join(t.TempDir(), "x.cmd")
		writeFile(t, cmd, "@echo off\n")
		if r := runProgram(runSpec{path: cmd, args: []string{"& calc"}}); r.err == nil || !strings.Contains(r.err.Error(), "only .exe") {
			t.Fatalf("a batch file must be refused: %+v", r)
		}
	}
	r, _ := helperRun(t, []string{"sleep"}, "", 300*time.Millisecond)
	if r.err == nil || r.code != -1 {
		t.Fatalf("timeout: %+v", r)
	}
}

func TestFindExecutableSkipsUntrustedFolders(t *testing.T) {
	h := newHarness(t)
	a := h.app()
	work := h.cwd
	writeFile(t, filepath.Join(work, ".git", "config"), "")
	h.plantExe(t, work, "tool")
	h.plantExe(t, filepath.Join(work, "bin"), "tool")
	h.plantExe(t, filepath.Join(realTemp(t), "node_modules", ".bin"), "tool")
	good := h.plantExe(t, filepath.Join(realTemp(t), "usr", "bin"), "tool")
	sep := string(os.PathListSeparator)
	h.env["PATH"] = strings.Join([]string{".", "bin", work, filepath.Join(work, "bin"), filepath.Dir(good)}, sep)
	if got := a.findExecutable("tool"); got != good {
		t.Fatalf("found %q", got)
	}
	if runtime.GOOS != "windows" {
		noExec := filepath.Join(realTemp(t), "noexec")
		writeFile(t, filepath.Join(noExec, "tool"), "x")
		h.env["PATH"] = noExec
		if got := a.findExecutable("tool"); got != "" {
			t.Fatalf("a file without an execute bit was found: %q", got)
		}
	}
	// The home folder as the working folder keeps its own subfolders (~/.local/bin) usable.
	home := realTemp(t)
	inHome := h.plantExe(t, filepath.Join(home, ".local", "bin"), "tool")
	h2 := newHarness(t)
	h2.cwd = home
	h2.env["HOME"], h2.env["USERPROFILE"] = home, home
	h2.env["PATH"] = filepath.Dir(inHome)
	if got := h2.app().findExecutable("tool"); got != inHome {
		t.Fatalf("home: %q", got)
	}
}

func TestEnvWithReplacesAndDropsKeys(t *testing.T) {
	got := envWith([]string{"A=1", "gh_pager=less", "=C:=C:\\", "B=2", "gh_token=x"}, map[string]string{"GH_PAGER": "cat", "A": "x"},
		[]string{"GH_TOKEN"}, true)
	if strings.Join(got, ",") != "=C:=C:\\,B=2,A=x,GH_PAGER=cat" {
		t.Fatalf("windows: %v", got)
	}
	got = envWith([]string{"gh_pager=less", "gh_token=x"}, map[string]string{"GH_PAGER": "cat"}, []string{"GH_TOKEN"}, false)
	if strings.Join(got, ",") != "gh_pager=less,gh_token=x,GH_PAGER=cat" {
		t.Fatalf("posix: %v", got)
	}
}

// What a started program finds on PATH is as trusted as what gh bills starts: no relative entries, nothing from the
// working folder or the checkout around it, no node_modules.
func TestChildEnvCarriesOnlyTrustedPath(t *testing.T) {
	h := newHarness(t)
	writeFile(t, filepath.Join(h.cwd, ".git", "config"), "")
	good := filepath.Join(realTemp(t), "usr", "bin")
	if err := os.MkdirAll(good, 0o755); err != nil {
		t.Fatal(err)
	}
	inRepo := filepath.Join(h.cwd, ".venv", "bin")
	if err := os.MkdirAll(inRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	sep := string(os.PathListSeparator)
	h.env["PATH"] = strings.Join([]string{".", "node_modules" + string(filepath.Separator) + ".bin", h.cwd, inRepo, good}, sep)
	h.env["GH_TOKEN"] = "gho_secretvalue"
	env := h.app().childEnv(map[string]string{"X": "1"}, "GH_TOKEN")
	joined := "\n" + strings.Join(env, "\n") + "\n"
	contains(t, joined, "\nPATH="+good+"\n", "\nX=1\n")
	lacks(t, joined, "gho_secretvalue", inRepo)
}

func TestLimitedBuffer(t *testing.T) {
	b := &limitedBuffer{max: 4}
	n, err := b.Write([]byte("abcdef"))
	if n != 6 || err != nil || b.String() != "abcd" {
		t.Fatalf("%d %v %q", n, err, b.String())
	}
}
