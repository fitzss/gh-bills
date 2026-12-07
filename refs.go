package main

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// The syntax every command checks before a value reaches a URL, an argument list or the terminal.
var (
	ownerRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	nameRE     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	shaRE      = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	shortShaRE = regexp.MustCompile(`^[0-9a-fA-F]{4,39}$`)
	prURLRE    = regexp.MustCompile(`(?i)^https://(?:www\.)?(?:github|gitbills)\.com/([^/?#\x00-\x20\x7f]+)/([^/?#\x00-\x20\x7f]+)/pulls?/([0-9]{1,9})(?:[/?#][^\x00-\x20\x7f]*)?$`)
	repoURLRE  = regexp.MustCompile(`(?i)^https://(?:www\.)?(?:github|gitbills)\.com/([^/?#\x00-\x20\x7f]+)/([^/?#\x00-\x20\x7f]+?)(?:\.git)?/?$`)
	prRefRE    = regexp.MustCompile(`^([^#\x00-\x20\x7f]+)#([0-9]{1,9})$`)
	numberRE   = regexp.MustCompile(`^#?([0-9]{1,9})$`)
	codeRE     = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	originRE   = regexp.MustCompile(`^https://(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,62}(?::([1-9][0-9]{0,4}))?$|^http://(?:localhost|127\.0\.0\.1|\[::1\])(?::([1-9][0-9]{0,4}))?$`)
	apiBaseRE  = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(?::([0-9]{1,5}))?(?:/[A-Za-z0-9._~/-]*)?$|^http://(?:localhost|127\.0\.0\.1|\[::1\])(?::([0-9]{1,5}))?(?:/[A-Za-z0-9._~/-]*)?$`)
	punycodeRE = regexp.MustCompile(`(?:^|[./])xn--`)
)

const repoHelp = "use OWNER/REPO (or https://github.com/OWNER/REPO): letters, digits, ., _ and -"

// cleanRepo is owner/repo, lowercased, from OWNER/REPO or a github.com or gitbills.com repository URL.
func cleanRepo(v string) (string, error) {
	s := strings.TrimSpace(v)
	if m := repoURLRE.FindStringSubmatch(s); m != nil {
		s = m[1] + "/" + m[2]
	}
	parts := strings.Split(s, "/")
	if len(parts) != 2 || !ownerRE.MatchString(parts[0]) || !nameRE.MatchString(parts[1]) || parts[1] == "." ||
		parts[1] == ".." || strings.HasSuffix(parts[1], ".git") {
		return "", newErr("invalid_repo", "not a repository: %s", repoHelp)
	}
	return strings.ToLower(s), nil
}

// parsePrRef is the repository and number of OWNER/REPO#N or a pull request URL on github.com or gitbills.com.
func parsePrRef(v string) (string, int64, error) {
	s := strings.TrimSpace(v)
	var repo, num string
	if m := prURLRE.FindStringSubmatch(s); m != nil {
		repo, num = m[1]+"/"+m[2], m[3]
	} else if m := prRefRE.FindStringSubmatch(s); m != nil {
		repo, num = m[1], m[2]
	} else {
		return "", 0, newErr("invalid_pr", "name the pull request as N, OWNER/REPO#N or https://github.com/OWNER/REPO/pull/N")
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n < 1 {
		return "", 0, newErr("invalid_pr", "the pull request number must be 1 or more")
	}
	r, err := cleanRepo(repo)
	if err != nil {
		return "", 0, err
	}
	return r, n, nil
}

// validLogin: 1 to 39 letters, digits or single hyphens, not starting or ending with a hyphen.
func validLogin(s string) bool {
	if len(s) < 1 || len(s) > 39 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-':
			if i == 0 || i == len(s)-1 || s[i-1] == '-' {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// validAuthor is a login or an app's bot account (dependabot[bot]).
func validAuthor(s string) bool { return validLogin(strings.TrimSuffix(s, "[bot]")) }

// cleanLogin is a GitHub login without its leading @.
func cleanLogin(v string) (string, error) {
	s := strings.TrimPrefix(strings.TrimSpace(v), "@")
	if !validLogin(s) {
		return "", newErr("invalid_login", "a GitHub login is 1 to 39 letters, digits or single hyphens, not starting or ending with a hyphen")
	}
	return s, nil
}

// cleanSha is a full 40-hex commit SHA, lowercased. Short prefixes are refused: a vouch pins one exact commit.
func cleanSha(v string) (string, error) {
	s := strings.TrimSpace(v)
	if !shaRE.MatchString(s) {
		if shortShaRE.MatchString(s) {
			return "", newErr("invalid_sha", "%s is a short SHA: a vouch pins one exact commit, so pass all 40 hex characters", s)
		}
		return "", newErr("invalid_sha", "pass the full 40-hex commit SHA of the pull request head (gh bills vouch N prints it)")
	}
	return strings.ToLower(s), nil
}

// vouchCommand is the comment a maintainer posts for one exact commit, with --scout for a Scout co-sign.
func vouchCommand(sha string, scout bool) string {
	if scout {
		return "/gitbills vouch " + sha + " --scout"
	}
	return "/gitbills vouch " + sha
}

func validPort(p string) bool {
	if p == "" {
		return true
	}
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

// cleanOrigin is a gitbills.com-style origin: https://HOST[:PORT], or http on loopback; no path, query or credentials.
func cleanOrigin(v string) (string, bool) {
	s := strings.TrimRight(strings.ToLower(strings.TrimSpace(v)), "/")
	m := originRE.FindStringSubmatch(s)
	if m == nil || len(s) > 253 || punycodeRE.MatchString(s) || !validPort(m[1]+m[2]) {
		return "", false
	}
	return s, true
}

// cleanAPIBase is a GitHub API base: https on any host (GitHub Enterprise: https://HOST/api/v3), or http on loopback.
func cleanAPIBase(v string) (string, bool) {
	s := strings.TrimRight(strings.TrimSpace(v), "/")
	m := apiBaseRE.FindStringSubmatch(s)
	if m == nil || !validPort(m[1]+m[2]) {
		return "", false
	}
	return s, true
}

func isLoopbackHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// webHost is the host whose pull requests the API base serves (github.com for api.github.com); "" on loopback.
func webHost(apiBase string) string {
	if apiBase == defaultGitHubAPI {
		return "github.com"
	}
	u, err := url.Parse(apiBase)
	if err != nil || isLoopbackHost(u.Hostname()) {
		return ""
	}
	return u.Host
}

// prURL and commitURL are the github.com pages a maintainer reads before vouching.
func prURL(repo string, n int64) string {
	return "https://github.com/" + repo + "/pull/" + strconv.FormatInt(n, 10)
}

func commitURL(repo string, n int64, sha string) string {
	return prURL(repo, n) + "/commits/" + sha
}
