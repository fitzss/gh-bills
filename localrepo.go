package main

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Files are read without following links, from regular files only, up to a cap; git is never run to read them.

const (
	readMissing    = "missing"
	readSymlink    = "symlink"
	readNotRegular = "not_regular"
	readTooLarge   = "too_large"
	readUnreadable = "unreadable"
)

var readErrors = map[string]string{
	readMissing:    "no such file",
	readSymlink:    "a symbolic link is not followed: pass the file itself",
	readNotRegular: "not a regular file",
	readTooLarge:   "the file is too large",
	readUnreadable: "the file cannot be read",
}

// safeReadFile is a regular file's bytes (never through a symbolic link, the same file that was checked) or an error code.
func safeReadFile(path string, max int64) ([]byte, string) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, readMissing
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, readSymlink
	}
	if !st.Mode().IsRegular() {
		return nil, readNotRegular
	}
	if st.Size() > max {
		return nil, readTooLarge
	}
	f, err := openNoFollow(path)
	if err != nil {
		return nil, readUnreadable
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil || !now.Mode().IsRegular() || !os.SameFile(st, now) {
		return nil, readSymlink
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, readUnreadable
	}
	if int64(len(data)) > max {
		return nil, readTooLarge
	}
	return data, ""
}

// findRepoRoot is the nearest folder at or above start that holds .git (a folder, or a worktree's file); "" if none.
func findRepoRoot(start string) string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	for i := 0; i < 64; i++ {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
	return ""
}

// localTarget: a gitdir: or commondir: path on this machine, never a UNC or device path (two leading separators of
// either kind: \\, //, /\ or \/), a wildcard or a stream. Reading a UNC path would open an SMB connection.
func localTarget(p string, windows bool) bool {
	isSep := func(c byte) bool { return c == '/' || c == '\\' }
	if p == "" || (len(p) >= 2 && isSep(p[0]) && isSep(p[1])) || strings.ContainsAny(p, "?*\x00") {
		return false
	}
	if windows {
		rest := p
		if len(p) >= 2 && p[1] == ':' {
			rest = p[2:]
		}
		if strings.Contains(rest, ":") {
			return false
		}
	}
	return true
}

// gitDirOf is the folder holding the checkout's config: .git, or where a worktree's or submodule's .git file points.
func (a *app) gitDirOf(root string) string {
	dotGit := filepath.Join(root, ".git")
	st, err := os.Lstat(dotGit)
	if err != nil || st.Mode()&os.ModeSymlink != 0 {
		return ""
	}
	if st.IsDir() {
		return dotGit
	}
	data, code := safeReadFile(dotGit, 4096)
	if code != "" {
		return ""
	}
	line := strings.SplitN(string(data), "\n", 2)[0]
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	windows := a.goos == "windows"
	if !localTarget(target, windows) {
		return ""
	}
	gitDir := target
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(root, gitDir)
	}
	if common, code := safeReadFile(filepath.Join(gitDir, "commondir"), 4096); code == "" {
		c := strings.TrimSpace(string(common))
		if !localTarget(c, windows) {
			return ""
		}
		if !filepath.IsAbs(c) {
			c = filepath.Join(gitDir, c)
		}
		gitDir = c
	}
	return filepath.Clean(gitDir)
}

var (
	remoteURLRE   = regexp.MustCompile(`(?i)^(?:https://(?:[^@/]+@)?github\.com/|ssh://(?:git@)?github\.com(?::22)?/|git@github\.com:|git://github\.com/)([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9_.-]{1,100}?)(?:\.git)?/?$`)
	sectionRE     = regexp.MustCompile(`^\[\s*([A-Za-z0-9.-]+)(?:\s+"((?:[^"\\]|\\.)*)")?\s*\]`)
	configKeyRE   = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9-]*)\s*(?:=(.*))?$`)
	remotePrecede = map[string]int{"upstream": 3, "github": 2, "origin": 1}
)

type gitRemote struct {
	name, url, resolved string
}

// configValue is a git config value: quotes removed, escapes read, an unquoted # or ; ending it.
func configValue(raw string) string {
	var b strings.Builder
	quoted := false
	pendingSpace := ""
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '\\' && i+1 < len(raw):
			i++
			b.WriteString(pendingSpace)
			pendingSpace = ""
			switch raw[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteByte(raw[i])
			}
		case c == '"':
			b.WriteString(pendingSpace)
			pendingSpace = ""
			quoted = !quoted
		case !quoted && (c == '#' || c == ';'):
			return strings.TrimSpace(b.String())
		case !quoted && (c == ' ' || c == '\t'):
			if b.Len() > 0 {
				pendingSpace += string(c)
			}
		default:
			b.WriteString(pendingSpace)
			pendingSpace = ""
			b.WriteByte(c)
		}
	}
	return b.String()
}

// parseRemotes lists the [remote "NAME"] sections of a git config text with their first url and gh-resolved value.
func parseRemotes(text string) []gitRemote {
	var remotes []gitRemote
	index := map[string]int{}
	current := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			current = ""
			m := sectionRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			section := strings.ToLower(m[1])
			if section == "remote" && m[2] != "" {
				current = m[2]
			} else if strings.HasPrefix(section, "remote.") && len(section) > len("remote.") {
				current = m[1][len("remote."):]
			}
			if current != "" {
				if _, ok := index[current]; !ok {
					index[current] = len(remotes)
					remotes = append(remotes, gitRemote{name: current})
				}
			}
			continue
		}
		if current == "" {
			continue
		}
		m := configKeyRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		r := &remotes[index[current]]
		switch strings.ToLower(m[1]) {
		case "url":
			if r.url == "" {
				r.url = configValue(m[2])
			}
		case "gh-resolved":
			r.resolved = configValue(m[2])
		}
	}
	return remotes
}

// repoFromRemoteURL is owner/repo (lowercase) of a github.com remote URL, or "".
func repoFromRemoteURL(u string) string {
	m := remoteURLRE.FindStringSubmatch(strings.TrimSpace(u))
	if m == nil {
		return ""
	}
	r, err := cleanRepo(m[1] + "/" + m[2])
	if err != nil {
		return ""
	}
	return r
}

// chooseRemote follows gh: the remote gh repo set-default marked, then upstream, github, origin, then the first.
func chooseRemote(remotes []gitRemote) string {
	for _, r := range remotes {
		if r.resolved == "base" {
			if repo := repoFromRemoteURL(r.url); repo != "" {
				return repo
			}
		} else if r.resolved != "" {
			if repo, err := cleanRepo(r.resolved); err == nil {
				return repo
			}
		}
	}
	best, bestScore := "", -1
	for _, r := range remotes {
		repo := repoFromRemoteURL(r.url)
		if repo == "" {
			continue
		}
		score := remotePrecede[strings.ToLower(r.name)]
		if score > bestScore {
			best, bestScore = repo, score
		}
	}
	return best
}

// detectGitHubRepo is owner/repo of the checkout at root, read from its git config; "" if it has no github.com remote.
func (a *app) detectGitHubRepo(root string) string {
	gitDir := a.gitDirOf(root)
	if gitDir == "" {
		return ""
	}
	data, code := safeReadFile(filepath.Join(gitDir, "config"), 256<<10)
	if code != "" {
		return ""
	}
	return chooseRemote(parseRemotes(string(data)))
}

// currentRepo is GH_REPO ([HOST/]OWNER/REPO), else the GitHub repository of the checkout around the working folder.
func (a *app) currentRepo() (string, error) {
	if v := strings.TrimSpace(a.getenv("GH_REPO")); v != "" {
		if r, err := cleanRepo(v); err == nil {
			return r, nil
		}
		parts := strings.Split(v, "/")
		if len(parts) == 3 && strings.EqualFold(parts[0], "github.com") {
			if r, err := cleanRepo(parts[1] + "/" + parts[2]); err == nil {
				return r, nil
			}
		}
		return "", newErr("invalid_env", "GH_REPO is not OWNER/REPO or github.com/OWNER/REPO")
	}
	root := findRepoRoot(a.cwd)
	if root == "" {
		return "", newErr("no_repo", "not inside a git checkout: pass OWNER/REPO (or set GH_REPO)")
	}
	repo := a.detectGitHubRepo(root)
	if repo == "" {
		return "", newErr("no_repo", "this checkout has no github.com remote: pass OWNER/REPO (or set GH_REPO)")
	}
	return repo, nil
}
