package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The "## Pull requests from agents" section of AGENTS.md, read exactly as gitbills reads it (gitbills-policy/1).

const (
	policyProtocol          = "gitbills-policy/1"
	policyHeading           = "## Pull requests from agents"
	policyMaxBytes    int64 = 256 << 10
	serverPolicyProto       = "gitbills-agents-policy/1"
)

// policyFiles are the files a change must not rewrite under the rules they set.
var policyFiles = map[string]bool{"AGENTS.md": true, ".github/AGENTS.md": true, "VOUCHED.td": true, ".github/VOUCHED.td": true}

var (
	headingRE   = regexp.MustCompile(`(?i)^(#{2,3})[ \t]+(?:pull[ \t]+requests?[ \t]+from[ \t]+(?:ai[ \t]+)?agents|(?:ai[ \t]+)?agent[ \t]+pull[ \t]+requests?|gitbills(?:[ \t]+policy)?)[ \t]*(?::[ \t]*)?(?:#+[ \t]*)?$`)
	bulletRE    = regexp.MustCompile(`^[ \t]*[-*+][ \t]+(.+)$`)
	directiveRE = regexp.MustCompile("^ {0,3}[A-Za-z*`_][A-Za-z0-9_ `*'-]{0,60}:")
	nextHeadRE  = regexp.MustCompile(`^(#{1,6})[ \t]`)
	fenceRE     = regexp.MustCompile("^[ \t]*(?:```|~~~)")
	commentRE   = regexp.MustCompile(`^ {0,3}<!--`)
	keyStripRE  = regexp.MustCompile("[`*]")
	nonAlnumRE  = regexp.MustCompile(`[^a-z0-9]+`)
	requiredRE  = regexp.MustCompile(`(?i)\b(?:required|require|must|yes|always|on|true)\b`)
	negativeRE  = regexp.MustCompile(`(?i)^(?:optional|not[ \t]+required|no|never|off|false)\b`)
	unlimitedRE = regexp.MustCompile(`(?i)^(?:null|none|unlimited|~)$`)
	pathPattern = regexp.MustCompile(`^[A-Za-z0-9_.*/ -]{1,200}$`)
	noDepsRE    = regexp.MustCompile(`(?i)\b(?:none|no[ \t]+new|not[ \t]+allowed|forbidden|zero|never)\b`)
	choiceCutRE = regexp.MustCompile(`[ \t]#|\(`)
	choiceSepRE = regexp.MustCompile(`[ \t-]+`)
)

var policyKeys = map[string]string{
	"preflight":         "preflight",
	"max-files-changed": "max_files_changed", "max-changed-files": "max_files_changed", "max-files": "max_files_changed",
	"max-lines-changed": "max_lines_changed", "max-changed-lines": "max_lines_changed", "max-lines": "max_lines_changed",
	"max-diff-lines": "max_lines_changed",
	"tests":          "tests", "tests-required": "tests", "require-tests": "tests", "require-tests-for-code": "tests",
	"protected-paths": "protected_paths", "forbidden-paths": "protected_paths", "do-not-touch": "protected_paths",
	"issue-link": "issue_link", "linked-issue": "issue_link", "require-linked-issue": "issue_link",
	"ai-disclosure": "ai_disclosure", "disclose-ai": "ai_disclosure", "disclosure": "ai_disclosure", "require-disclosure": "ai_disclosure",
	"dependencies": "dependencies", "new-dependencies": "dependencies", "runtime-dependencies": "dependencies",
	"vouch": "vouch", "first-time-contributors": "vouch",
	"agents": "agents", "agent-prs": "agents", "ai-prs": "agents",
	"max-open-prs-per-author": "max_open_prs_per_author", "max-open-prs": "max_open_prs_per_author",
	"commercial-vendor-prs": "commercial_vendor_prs", "vendor-prs": "commercial_vendor_prs", "scout-vouches": "scout_vouches",
}

// choices maps each value and its other words to the value.
func choices(spec map[string]string) map[string]string {
	out := map[string]string{}
	for v, words := range spec {
		out[v] = v
		for _, w := range strings.Fields(words) {
			out[w] = v
		}
	}
	return out
}

var policyChoices = map[string]map[string]string{
	"agents": choices(map[string]string{"allowed": "open allow welcome yes true",
		"allowed_with_preflight": "preflight with_preflight require_preflight",
		"vouched_only":           "vouched require_vouch vouch_required",
		"maintainers_only":       "none closed no false disallow forbidden"}),
	"commercial_vendor_prs": choices(map[string]string{"allow": "allowed", "require_vouch": "vouch_required",
		"require_bond": "bond_required", "reject": "rejected"}),
	"scout_vouches": choices(map[string]string{"allow": "allowed", "maintainers_only": "disabled"}),
}

// policyRules is every rule the section can set, in gitbills' order; null when unset.
type policyRules struct {
	Preflight           *bool    `json:"preflight"`
	MaxFilesChanged     *int64   `json:"max_files_changed"`
	MaxLinesChanged     *int64   `json:"max_lines_changed"`
	Tests               *string  `json:"tests"`
	ProtectedPaths      []string `json:"protected_paths"`
	IssueLink           *string  `json:"issue_link"`
	AIDisclosure        *string  `json:"ai_disclosure"`
	Dependencies        *string  `json:"dependencies"`
	Vouch               *string  `json:"vouch"`
	Agents              *string  `json:"agents"`
	MaxOpenPRsPerAuthor *int64   `json:"max_open_prs_per_author"`
	CommercialVendorPRs *string  `json:"commercial_vendor_prs"`
	ScoutVouches        *string  `json:"scout_vouches"`
}

type policyResult struct {
	Protocol     string      `json:"protocol"`
	Found        bool        `json:"found"`
	HeadingLine  *int        `json:"heading_line"`
	Rules        policyRules `json:"rules"`
	Unrecognized []string    `json:"unrecognized"`
}

func keyOf(s string) string {
	k := strings.ToLower(keyStripRE.ReplaceAllString(s, ""))
	return strings.Trim(nonAlnumRE.ReplaceAllString(k, "-"), "-")
}

func trimWS(s string) string { return strings.Trim(s, " \t") }

// plainValue drops backticks and the closing ** (or __) of a bold key, then the spaces around the value.
func plainValue(s string) string {
	s = strings.ReplaceAll(s, "`", "")
	t := strings.TrimLeft(s, " \t")
	if len(t) > 2 && (strings.HasPrefix(t, "**") || strings.HasPrefix(t, "__")) && (t[2] == ' ' || t[2] == '\t') {
		s = t[2:]
	}
	return trimWS(s)
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// choiceOf is a choice as written (lowercase, without quotes, a (note), a # comment or a final period), or "".
func choiceOf(table map[string]string, value string) string {
	v := ""
	if utf16Len(value) <= 200 {
		v = strings.ToLower(value)
		v = strings.NewReplacer("`", "", "*", "", `"`, "", "'", "").Replace(v)
	}
	if loc := choiceCutRE.FindStringIndex(v); loc != nil {
		v = v[:loc[0]]
	}
	v = strings.TrimSuffix(trimWS(v), ".")
	v = strings.Trim(choiceSepRE.ReplaceAllString(v, "_"), "_")
	return table[v]
}

// firstNumber is the first run of 1 to 9 digits standing alone (longer runs are skipped), as gitbills reads a cap.
func firstNumber(s string) (int64, bool) {
	for i := 0; i < len(s); {
		if s[i] < '0' || s[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j-i <= 9 {
			n, _ := strconv.ParseInt(s[i:j], 10, 64)
			return n, true
		}
		i = j
	}
	return 0, false
}

func readRule(r *policyRules, key, value string) bool {
	switch key {
	case "preflight":
		r.Preflight = ptr(!negativeRE.MatchString(value))
		return true
	case "max_files_changed", "max_lines_changed", "max_open_prs_per_author":
		target := map[string]**int64{"max_files_changed": &r.MaxFilesChanged, "max_lines_changed": &r.MaxLinesChanged,
			"max_open_prs_per_author": &r.MaxOpenPRsPerAuthor}[key]
		n, ok := firstNumber(value)
		if !ok && unlimitedRE.MatchString(value) {
			*target = nil
			return true
		}
		if !ok || n < 1 {
			return false
		}
		*target = ptr(n)
		return true
	case "agents", "commercial_vendor_prs", "scout_vouches":
		c := choiceOf(policyChoices[key], value)
		if c == "" {
			return false
		}
		switch key {
		case "agents":
			r.Agents = ptr(c)
		case "commercial_vendor_prs":
			r.CommercialVendorPRs = ptr(c)
		default:
			r.ScoutVouches = ptr(c)
		}
		return true
	case "protected_paths":
		added := 0
		for _, p := range strings.Split(value, ",") {
			p = strings.TrimLeft(strings.TrimPrefix(trimWS(p), "./"), "/")
			if p == "" || !pathPattern.MatchString(p) {
				continue
			}
			dotdot := false
			for _, seg := range strings.Split(p, "/") {
				if seg == ".." {
					dotdot = true
				}
			}
			if dotdot {
				continue
			}
			added++
			dup := false
			for _, q := range r.ProtectedPaths {
				if q == p {
					dup = true
				}
			}
			if !dup && len(r.ProtectedPaths) < 50 {
				r.ProtectedPaths = append(r.ProtectedPaths, p)
			}
		}
		return added > 0
	case "dependencies":
		if noDepsRE.MatchString(value) {
			r.Dependencies = ptr("none")
		} else {
			r.Dependencies = ptr("allowed")
		}
		return true
	}
	v := "optional"
	if !negativeRE.MatchString(value) && requiredRE.MatchString(value) {
		v = "required"
	}
	switch key {
	case "tests":
		r.Tests = ptr(v)
	case "issue_link":
		r.IssueLink = ptr(v)
	case "ai_disclosure":
		r.AIDisclosure = ptr(v)
	case "vouch":
		r.Vouch = ptr(v)
	default:
		return false
	}
	return true
}

// parsePolicy reads the policy section of an AGENTS.md text: every rule (null when unset) and the lines it could not read.
func parsePolicy(text string) policyResult {
	res := policyResult{Protocol: policyProtocol, Rules: policyRules{ProtectedPaths: []string{}}, Unrecognized: []string{}}
	level, inFence, inComment := 0, false, false
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if inComment {
			inComment = !strings.Contains(line, "-->")
			continue
		}
		if fenceRE.MatchString(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if commentRE.MatchString(line) {
			at := strings.Index(line, "<!--") + 4
			inComment = !strings.Contains(line[at:], "-->")
			continue
		}
		if !res.Found {
			if m := headingRE.FindStringSubmatch(line); m != nil {
				res.Found, res.HeadingLine, level = true, ptr(i+1), len(m[1])
			}
			continue
		}
		if m := nextHeadRE.FindStringSubmatch(line); m != nil && len(m[1]) <= level {
			break
		}
		item, bullet := "", false
		if m := bulletRE.FindStringSubmatch(line); m != nil {
			item, bullet = m[1], true
		} else if directiveRE.MatchString(line) {
			item = strings.TrimLeft(line, " ")
		} else {
			continue
		}
		colon := strings.IndexByte(item, ':')
		if !bullet && strings.HasPrefix(item[colon+1:], "//") {
			continue
		}
		key, value := "", ""
		if colon > 0 {
			key = policyKeys[keyOf(item[:colon])]
			value = plainValue(item[colon+1:])
		}
		if key == "" || !readRule(&res.Rules, key, value) {
			if len(res.Unrecognized) < 20 {
				res.Unrecognized = append(res.Unrecognized, displayText(item, 160))
			}
		}
	}
	if r := &res.Rules; r.Agents != nil && *r.Agents == "allowed_with_preflight" && r.Preflight == nil {
		r.Preflight = ptr(true)
	}
	if r := &res.Rules; r.Agents != nil && *r.Agents == "vouched_only" && r.Vouch == nil {
		r.Vouch = ptr("required")
	}
	return res
}

// ruleLines are the set rules as "key: value" in gitbills' order.
func ruleLines(r policyRules) []string {
	var out []string
	add := func(k, v string) { out = append(out, k+": "+v) }
	if r.Preflight != nil {
		if *r.Preflight {
			add("preflight", "required")
		} else {
			add("preflight", "optional")
		}
	}
	addN := func(k string, v *int64) {
		if v != nil {
			add(k, strconv.FormatInt(*v, 10))
		}
	}
	addS := func(k string, v *string) {
		if v != nil {
			add(k, *v)
		}
	}
	addN("max_files_changed", r.MaxFilesChanged)
	addN("max_lines_changed", r.MaxLinesChanged)
	addS("tests", r.Tests)
	if len(r.ProtectedPaths) > 0 {
		shown := make([]string, len(r.ProtectedPaths))
		for i, p := range r.ProtectedPaths {
			shown[i] = displayText(p, 100)
		}
		add("protected_paths", strings.Join(shown, ", "))
	}
	addS("issue_link", r.IssueLink)
	addS("ai_disclosure", r.AIDisclosure)
	addS("dependencies", r.Dependencies)
	addS("vouch", r.Vouch)
	addS("agents", r.Agents)
	addN("max_open_prs_per_author", r.MaxOpenPRsPerAuthor)
	addS("commercial_vendor_prs", r.CommercialVendorPRs)
	addS("scout_vouches", r.ScoutVouches)
	return out
}

func formatPolicyTerminal(p policyResult, source string) string {
	lines := []string{"AGENTS.md policy (" + policyProtocol + "): " + displayText(source, 200)}
	if !p.Found {
		lines = append(lines, `  No "`+policyHeading+`" section (gitbills policy --init prints one).`)
		return strings.Join(lines, "\n")
	}
	lines = append(lines, "  Section at line "+strconv.Itoa(*p.HeadingLine))
	rules := ruleLines(p.Rules)
	for _, r := range rules {
		lines = append(lines, "  - "+r)
	}
	if len(rules) == 0 {
		lines = append(lines, "  (no rule this version reads)")
	}
	for _, u := range p.Unrecognized {
		lines = append(lines, `  Not read: "`+u+`" (shown, not enforced)`)
	}
	return strings.Join(lines, "\n")
}

// serverPolicy is gitbills.com's reading of the same file (gitbills-agents-policy/1), checked field by field.
type serverPolicy struct {
	Protocol      string          `json:"protocol"`
	URL           string          `json:"url"`
	Source        string          `json:"source"`
	Rules         map[string]any  `json:"rules"`
	InferredHints []string        `json:"inferred_hints"`
	ParseWarnings []serverWarning `json:"parse_warnings"`
}

type serverWarning struct {
	Line   *int64  `json:"line"`
	Key    *string `json:"key"`
	Reason string  `json:"reason"`
}

var (
	serverSourceRE = regexp.MustCompile(`^(?:default|prose_only|inferred_prose|explicit_section)$`)
	warnKeyRE      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	warnReasonRE   = regexp.MustCompile(`^[a-z_]{1,40}$`)
)

var serverRuleOrder = []string{"agents", "max_open_prs_per_author", "max_diff_lines", "require_linked_issue",
	"require_disclosure", "require_tests_for_code", "commercial_vendor_prs", "scout_vouches"}

func inSet(v any, set ...string) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	for _, x := range set {
		if s == x {
			return true
		}
	}
	return false
}

func intBetweenOrNull(v any, lo, hi int64) bool {
	if v == nil {
		return true
	}
	n, ok := safeInt(v)
	return ok && n >= lo && n <= hi
}

func serverRuleOK(k string, v any) bool {
	switch k {
	case "agents":
		return inSet(v, "welcome", "allowed_with_preflight", "vouch_required", "maintainers_only")
	case "max_open_prs_per_author":
		return intBetweenOrNull(v, 1, 20)
	case "max_diff_lines":
		return intBetweenOrNull(v, 10, 10000)
	case "require_linked_issue", "require_disclosure", "require_tests_for_code":
		_, ok := v.(bool)
		return ok
	case "commercial_vendor_prs":
		return inSet(v, "allow", "require_vouch", "require_bond")
	case "scout_vouches":
		return inSet(v, "allow", "disabled")
	}
	return false
}

func normalizeServerPolicy(j any, u string) *serverPolicy {
	o := asObj(j)
	if o == nil || o["protocol"] != serverPolicyProto {
		return nil
	}
	p := asObj(o["policy"])
	rules := asObj(p["rules"])
	if p == nil || rules == nil {
		return nil
	}
	s := &serverPolicy{Protocol: serverPolicyProto, URL: u, Source: "unknown", Rules: map[string]any{},
		InferredHints: codeList(p["inferred_hints"]), ParseWarnings: []serverWarning{}}
	if src, ok := asStr(p["source"]); ok && serverSourceRE.MatchString(src) {
		s.Source = src
	}
	for _, k := range serverRuleOrder {
		if v, ok := rules[k]; ok && serverRuleOK(k, v) {
			s.Rules[k] = v
		}
	}
	for _, w := range asArr(p["parse_warnings"]) {
		wo := asObj(w)
		if wo == nil {
			continue
		}
		sw := serverWarning{Reason: "unknown"}
		if n, ok := positive(wo["line"]); ok {
			sw.Line = ptr(n)
		}
		if k, ok := asStr(wo["key"]); ok && warnKeyRE.MatchString(k) {
			sw.Key = ptr(k)
		}
		if r, ok := asStr(wo["reason"]); ok && warnReasonRE.MatchString(r) {
			sw.Reason = r
		}
		s.ParseWarnings = append(s.ParseWarnings, sw)
		if len(s.ParseWarnings) == 20 {
			break
		}
	}
	return s
}

func jsonScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case string:
		return displayText(x, 60)
	default:
		if n, ok := safeInt(v); ok {
			return strconv.FormatInt(n, 10)
		}
		return "?"
	}
}

func formatServerPolicy(s *serverPolicy) string {
	if s == nil {
		return "  gitbills.com reading (" + serverPolicyProto + "): not available"
	}
	lines := []string{"  gitbills.com reading (" + s.Protocol + "): " + s.Source}
	var rules []string
	for _, k := range serverRuleOrder {
		if v, ok := s.Rules[k]; ok {
			rules = append(rules, k+": "+jsonScalar(v))
		}
	}
	if len(rules) > 0 {
		lines = append(lines, "    "+strings.Join(rules, ", "))
	}
	if len(s.InferredHints) > 0 {
		lines = append(lines, "    In prose (advice, never enforced): "+strings.Join(s.InferredHints, ", "))
	}
	for _, w := range s.ParseWarnings {
		l := "    Ignored"
		if w.Line != nil {
			l += " line " + strconv.FormatInt(*w.Line, 10)
		}
		if w.Key != nil {
			l += " (" + *w.Key + ")"
		}
		lines = append(lines, l+": "+w.Reason)
	}
	return strings.Join(lines, "\n")
}

// agentsFile is a repository's AGENTS.md from GitHub's contents API (the default branch, never a fork's copy).
type agentsFile struct {
	repo   string
	source string
	text   *string // nil: the repository has no AGENTS.md
}

func (a *app) fetchAgentsMd(repo string) (*agentsFile, error) {
	r, err := a.githubGet("/repos/"+repo+"/contents/AGENTS.md", 512<<10)
	if err != nil {
		return nil, err
	}
	if r.status == 404 {
		return &agentsFile{repo: repo, source: "https://github.com/" + repo}, nil
	}
	if r.status != 200 {
		return nil, httpFail(r.status, a.apiHost(), repo+" AGENTS.md")
	}
	o := asObj(r.json)
	content, ok := asStr(o["content"])
	if o == nil || o["type"] != "file" || o["encoding"] != "base64" || !ok {
		return nil, newErr("invalid_response", "%s AGENTS.md is not a regular file on the default branch", repo)
	}
	data, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(content), ""))
	if err != nil {
		return nil, newErr("invalid_response", "%s AGENTS.md came back in a form that is not base64", repo)
	}
	if int64(len(data)) > policyMaxBytes {
		return nil, newErr("response_too_large", "%s AGENTS.md is over %d bytes", repo, policyMaxBytes)
	}
	text := strings.ToValidUTF8(string(data), string(utf8.RuneError))
	return &agentsFile{repo: repo, source: "https://github.com/" + repo + "/blob/HEAD/AGENTS.md", text: &text}, nil
}

func (a *app) fetchServerPolicy(repo string) *serverPolicy {
	u := a.originBase() + "/api/v1/policy/" + repo
	r, err := a.do("GET", u, nil, nil, a.timeout, 512<<10)
	if err != nil || r.status != 200 {
		return nil
	}
	return normalizeServerPolicy(r.json, u)
}

type policyOutput struct {
	policyResult
	Source string `json:"source"`
}

type remotePolicyOutput struct {
	policyResult
	Source string        `json:"source"`
	Server *serverPolicy `json:"server"`
}

// cmdPolicy: the local AGENTS.md (or PATH), or OWNER/REPO's from GitHub with gitbills.com's reading beside it.
func (a *app) cmdPolicy(args []string) (int, error) {
	p, err := parseArgs(args, nil, []string{"--json"})
	if err != nil {
		return 2, err
	}
	if p.flags["--help"] {
		a.out("Usage: gh bills policy [OWNER/REPO | PATH] [--json]\n" +
			`Read the "` + policyHeading + `" section of the local AGENTS.md (the checkout's root), of PATH, or of` + "\n" +
			"a repository's AGENTS.md on GitHub, with gitbills.com's reading beside it. Exit 0: found; 1: none; 2: bad input.")
		return 0, nil
	}
	if len(p.pos) > 1 {
		return 2, usageErr("unexpected argument %s", displayText(p.pos[1], 60))
	}
	var file, label, remote string
	if len(p.pos) == 0 {
		root := findRepoRoot(a.cwd)
		if root == "" {
			root = a.cwd
		}
		file, label = filepath.Join(root, "AGENTS.md"), "AGENTS.md"
	} else {
		arg := p.pos[0]
		abs := arg
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(a.cwd, arg)
		}
		if st, err := os.Lstat(abs); err == nil {
			file, label = abs, displayText(arg, 200)
			if st.IsDir() {
				file = filepath.Join(abs, "AGENTS.md")
			}
		} else if repo, err := cleanRepo(arg); err == nil {
			remote = repo
		} else {
			return 2, usageErr("%s: no such file, and not OWNER/REPO", displayText(arg, 200))
		}
	}
	var text, source string
	var server *serverPolicy
	if remote != "" {
		type serverAnswer struct{ s *serverPolicy }
		ch := make(chan serverAnswer, 1)
		go func() { ch <- serverAnswer{a.fetchServerPolicy(remote)} }()
		f, err := a.fetchAgentsMd(remote)
		server = (<-ch).s
		if err != nil {
			return 1, err
		}
		source = f.source
		if f.text == nil {
			source += " (no AGENTS.md)"
		} else {
			text = *f.text
		}
	} else {
		data, code := safeReadFile(file, policyMaxBytes)
		switch code {
		case "":
			text, source = strings.ToValidUTF8(string(data), string(utf8.RuneError)), label
		case readMissing:
			source = label + " (missing)"
		default:
			return 2, usageErr("%s: %s", label, readErrors[code])
		}
	}
	res := parsePolicy(text)
	if p.flags["--json"] {
		var v any = policyOutput{policyResult: res, Source: source}
		if remote != "" {
			v = remotePolicyOutput{policyResult: res, Source: source, Server: server}
		}
		if err := a.printJSON(v); err != nil {
			return 1, err
		}
	} else {
		s := formatPolicyTerminal(res, source)
		if remote != "" {
			s += "\n" + formatServerPolicy(server)
		}
		a.out(s)
	}
	if !res.Found {
		return 1, nil
	}
	return 0, nil
}

// globRE is a protected-path glob as a pattern: * within a folder; **/ any number of folders, none included (so
// docs/**/*.md covers docs/README.md and **/*.pem covers a .pem file at the root); a final /** everything below.
// gitbills reads **/ as one folder or more; gh bills, which only reports, errs on the side of protecting.
func globRE(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); {
		rest := pattern[i:]
		switch {
		case strings.HasPrefix(rest, "**/"):
			b.WriteString(`(?:[^\n\r]*/)?`)
			i += 3
		case rest == "/**":
			b.WriteString(`(?:/[^\n\r]*)?`)
			i += 3
		case strings.HasPrefix(rest, "**"):
			b.WriteString(`[^\n\r]*`)
			i += 2
		case rest[0] == '*':
			b.WriteString(`[^/]*`)
			i++
		default:
			r, size := utf8.DecodeRuneInString(rest)
			b.WriteString(regexp.QuoteMeta(string(r)))
			i += size
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

// matchesProtected: a changed path under a protected pattern (dir/, an exact path or folder, or a * / ** glob).
func matchesProtected(path, pattern string) bool {
	if strings.Contains(pattern, "*") {
		return globRE(pattern).MatchString(path) || globRE(strings.TrimRight(pattern, "/")+"/**").MatchString(path)
	}
	if strings.HasSuffix(pattern, "/") {
		return strings.HasPrefix(path, pattern)
	}
	return path == pattern || strings.HasPrefix(path, pattern+"/")
}
