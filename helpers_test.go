package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// harness runs gh bills in-process: its own environment, working folder, buffers, and a recorder for programs.
type harness struct {
	t          *testing.T
	env        map[string]string
	cwd        string
	goos       string
	stdin      string
	out        bytes.Buffer
	err        bytes.Buffer
	mu         sync.Mutex
	runs       []recordedRun
	result     func(runSpec) runResult
	askedHosts []string // the hosts gh auth token was asked for
}

type recordedRun struct {
	spec  runSpec
	stdin string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return &harness{t: t, env: map[string]string{"PATH": ""}, cwd: realTemp(t), goos: runtime.GOOS}
}

// realTemp is a fresh folder with links resolved (macOS's /var is a link to /private/var).
func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (h *harness) app() *app {
	a := &app{
		stdout: &h.out, stderr: &h.err, stdin: strings.NewReader(h.stdin), cwd: h.cwd, goos: h.goos,
		getenv:  func(k string) string { return h.env[k] },
		environ: func() []string { return envList(h.env) },
		now:     func() time.Time { return fixedNow }, transport: http.DefaultTransport.(*http.Transport).Clone(),
		timeout: 5 * time.Second, triageTimeout: 5 * time.Second,
	}
	a.run = func(s runSpec) runResult {
		in := ""
		if s.stdin != nil {
			var b bytes.Buffer
			_, _ = b.ReadFrom(s.stdin)
			in = b.String()
		}
		h.mu.Lock()
		h.runs = append(h.runs, recordedRun{spec: s, stdin: in})
		h.mu.Unlock()
		if h.result != nil {
			return h.result(s)
		}
		return runResult{}
	}
	a.ghToken = func(host string) string {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.askedHosts = append(h.askedHosts, host)
		return ""
	}
	return a
}

// main runs one command line with a fresh app and returns its exit code.
func (h *harness) main(args ...string) int {
	h.out.Reset()
	h.err.Reset()
	h.runs = nil
	return h.app().main(args)
}

func envList(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// fake is an httptest server whose handlers are set per path; every request is counted and kept.
type fake struct {
	*httptest.Server
	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	reqs     []*http.Request
	bodies   []string
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{handlers: map[string]http.HandlerFunc{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, r)
		f.bodies = append(f.bodies, b.String())
		hf, ok := f.handlers[r.Method+" "+r.URL.Path]
		if !ok {
			hf, ok = f.handlers[r.URL.Path]
		}
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		hf(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fake) handle(pattern string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[pattern] = h
}

// json serves one status and JSON text at pattern ("GET /path", "POST /path" or "/path").
func (f *fake) json(pattern string, status int, body string) {
	f.handle(pattern, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

func (f *fake) requests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*http.Request(nil), f.reqs...)
}

func (f *fake) count(path string) int {
	n := 0
	for _, r := range f.requests() {
		if r.URL.Path == path {
			n++
		}
	}
	return n
}

// world is a fake GitHub API and a fake gitbills.com wired into a harness.
type world struct {
	*harness
	api    *fake
	origin *fake
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{harness: newHarness(t), api: newFake(t), origin: newFake(t)}
	w.env["GITBILLS_GITHUB_API"] = w.api.URL
	w.env["GITBILLS_ORIGIN"] = w.origin.URL
	return w
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// Hidden characters spelled as UTF-8 bytes, so that the source stays plain ASCII.
const (
	rlo  = "\xe2\x80\xae" // U+202E right-to-left override
	lri  = "\xe2\x81\xa6" // U+2066 left-to-right isolate
	zwsp = "\xe2\x80\x8b" // U+200B zero width space
	csi  = "\xc2\x9b"     // U+009B control sequence introducer
	bom  = "\xef\xbb\xbf" // U+FEFF byte order mark
)

// Hostile text a server or a pull request could send: an ANSI color and screen clear, bidi overrides, a zero-width
// space, a C1 control, a line break and markup.
const hostile = "Fix \x1b[31mred\x1b[2J" + rlo + "evil" + lri + "x" + zwsp + csi + "\nnext <script>alert(1)</script> `tick` | pipe"

// uEsc is the JSON escape of one code point below U+10000: a backslash, u and four hex digits.
func uEsc(cp int) string { return fmt.Sprintf("\\u%04x", cp) }

// assertSafeTerminal: no control character but the newline, no bidi or zero-width character reaches the output.
func assertSafeTerminal(t *testing.T, s string) {
	t.Helper()
	for _, r := range s {
		if r == '\n' {
			continue
		}
		if isHidden(r) {
			t.Fatalf("hidden character U+%04X reached the terminal in:\n%s", r, s)
		}
	}
}

func assertASCII(t *testing.T, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x7f || (s[i] < 0x20 && s[i] != '\n' && s[i] != '\t') {
			t.Fatalf("byte 0x%02x at %d is not plain ASCII in:\n%s", s[i], i, s)
		}
	}
}

func contains(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Fatalf("missing %q in:\n%s", p, s)
		}
	}
}

func lacks(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(s, p) {
			t.Fatalf("unexpected %q in:\n%s", p, s)
		}
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// exeName is name as an executable on the harness's system.
func (h *harness) exeName(name string) string {
	if h.goos == "windows" {
		return name + ".exe"
	}
	return name
}

// plantExe creates an executable file name in dir (its content never runs: the harness records programs).
func (h *harness) plantExe(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, h.exeName(name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("not run"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"
	shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb2"
)

func prJSON(t *testing.T, state, head, login string, extra map[string]any) string {
	t.Helper()
	m := map[string]any{"number": 7, "title": "Add parser", "state": state, "merged": false, "draft": false,
		"user": map[string]any{"login": login}, "author_association": "CONTRIBUTOR",
		"head": map[string]any{"sha": head}, "base": map[string]any{"ref": "main"},
		"changed_files": 2, "additions": 40, "deletions": 2, "body": "Fixes #12"}
	for k, v := range extra {
		m[k] = v
	}
	return mustJSON(t, m)
}
