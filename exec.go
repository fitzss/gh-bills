package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Programs run from an absolute path with an argument list: never through sh -c, cmd /c or a batch file, so no
// argument is ever read by a shell.

type runSpec struct {
	path    string
	args    []string
	stdin   io.Reader // nil: the null device
	stdout  io.Writer // nil: discarded
	stderr  io.Writer
	env     []string
	timeout time.Duration // 0: none
	detach  bool          // start it and return (a browser opener)
}

type runResult struct {
	code int // the exit code; -1 when it did not run to the end
	err  error
}

func runProgram(s runSpec) runResult {
	if !filepath.IsAbs(s.path) {
		return runResult{code: -1, err: errors.New("not an absolute path")}
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(s.path), ".exe") {
		return runResult{code: -1, err: errors.New("only .exe programs are run on Windows (a batch file would hand the arguments to cmd.exe)")}
	}
	ctx, cancel := context.Background(), func() {}
	if s.timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, s.timeout)
	}
	defer cancel()
	var cmd *exec.Cmd
	if s.detach {
		cmd = exec.Command(s.path, s.args...)
	} else {
		cmd = exec.CommandContext(ctx, s.path, s.args...)
	}
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = s.env, s.stdin, s.stdout, s.stderr
	if s.detach {
		if err := cmd.Start(); err != nil {
			return runResult{code: -1, err: err}
		}
		_ = cmd.Process.Release()
		return runResult{}
	}
	err := cmd.Run()
	if err == nil {
		return runResult{}
	}
	if ctx.Err() != nil {
		return runResult{code: -1, err: errors.New("it did not finish in time")}
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return runResult{code: ee.ExitCode()}
	}
	return runResult{code: -1, err: err}
}

// limitedBuffer keeps the first max bytes written to it and drops the rest.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { return l.buf.String() }

// envWith is base with each key of set replaced (Windows compares keys without case).
// envWith is base without the keys in drop and with each key of set replaced (Windows compares keys without case).
func envWith(base []string, set map[string]string, drop []string, windows bool) []string {
	same := func(x, y string) bool { return x == y || (windows && strings.EqualFold(x, y)) }
	out := make([]string, 0, len(base)+len(set))
	for _, kv := range base {
		key := kv
		if i := strings.IndexByte(kv, '='); i > 0 {
			key = kv[:i]
		}
		gone := false
		for name := range set {
			gone = gone || same(key, name)
		}
		for _, name := range drop {
			gone = gone || same(key, name)
		}
		if !gone {
			out = append(out, kv)
		}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+set[k])
	}
	return out
}

// childEnv is the environment for a program gh bills starts: PATH holds only the folders findExecutable trusts, so
// what that program looks up on PATH in turn (env node, xdg-open's helpers, git) cannot come from the checkout either.
func (a *app) childEnv(set map[string]string, drop ...string) []string {
	all := map[string]string{"PATH": strings.Join(a.trustedPath(), string(os.PathListSeparator))}
	for k, v := range set {
		all[k] = v
	}
	return envWith(a.environ(), all, drop, a.goos == "windows")
}

// ghEnv is the environment for gh: no prompts, update notices, colors or pager.
func (a *app) ghEnv() []string {
	return a.childEnv(map[string]string{"GH_PROMPT_DISABLED": "1", "GH_NO_UPDATE_NOTIFIER": "1", "NO_COLOR": "1",
		"GH_PAGER": "cat", "CLICOLOR": "0"})
}

func realOrClean(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func (a *app) samePath(x, y string) bool {
	if a.goos == "windows" || a.goos == "darwin" {
		return strings.EqualFold(x, y)
	}
	return x == y
}

// within: dir is root or below it.
func (a *app) within(dir, root string) bool {
	if a.goos == "windows" || a.goos == "darwin" {
		dir, root = strings.ToLower(dir), strings.ToLower(root)
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	return rel == "." || !(rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel))
}

func (a *app) homeDir() string {
	for _, k := range []string{"HOME", "USERPROFILE"} {
		if v := a.getenv(k); v != "" && filepath.IsAbs(v) {
			return realOrClean(v)
		}
	}
	return ""
}

func hasNodeModules(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if strings.EqualFold(seg, "node_modules") {
			return true
		}
	}
	return false
}

// trustedPath is PATH (resolved) without the entries a cloned repository could plant a program in: empty or relative
// ones, the working folder and the checkout around it, anything below either (unless that is the home folder or a
// drive root), and node_modules folders.
func (a *app) trustedPath() []string {
	home := a.homeDir()
	var untrusted []string
	for _, d := range []string{a.cwd, findRepoRoot(a.cwd)} {
		if d != "" {
			untrusted = append(untrusted, realOrClean(d))
		}
	}
	var dirs []string
	for _, dir := range filepath.SplitList(a.getenv("PATH")) {
		dir = strings.Trim(dir, `"`)
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		real := realOrClean(dir)
		if hasNodeModules(real) || a.untrustedDir(real, untrusted, home) {
			continue
		}
		dirs = append(dirs, real)
	}
	return dirs
}

// findExecutable is name (name.exe on Windows) from the trusted PATH entries: a cloned repository cannot plant the
// gitbills, uvx, gh or browser opener that runs. "" when there is none.
func (a *app) findExecutable(name string) string {
	ext := ""
	if a.goos == "windows" {
		ext = ".exe"
	}
	for _, real := range a.trustedPath() {
		cand := filepath.Join(real, name+ext)
		st, err := os.Stat(cand)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		if runtime.GOOS != "windows" && st.Mode().Perm()&0o111 == 0 {
			continue
		}
		return cand
	}
	return ""
}

func (a *app) untrustedDir(dir string, untrusted []string, home string) bool {
	for _, u := range untrusted {
		if a.samePath(dir, u) {
			return true
		}
		if (home != "" && a.samePath(u, home)) || filepath.Dir(u) == u {
			continue
		}
		if a.within(dir, u) {
			return true
		}
	}
	return false
}

// findGh is GH_PATH (an absolute path to the gh program) or gh from PATH.
func (a *app) findGh() string {
	if p := a.getenv("GH_PATH"); p != "" && filepath.IsAbs(p) {
		if a.goos != "windows" || strings.EqualFold(filepath.Ext(p), ".exe") {
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				return p
			}
		}
	}
	return a.findExecutable("gh")
}

// tokenFromGh asks gh for its token for host (gh auth token --hostname HOST): no prompt, at most 10 seconds.
func (a *app) tokenFromGh(host string) string {
	gh := a.findGh()
	if gh == "" {
		return ""
	}
	out := &limitedBuffer{max: 4096}
	r := a.run(runSpec{path: gh, args: []string{"auth", "token", "--hostname", host}, stdout: out, env: a.ghEnv(),
		timeout: 10 * time.Second})
	if r.code != 0 || r.err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}
