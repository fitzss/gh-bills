package main

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// The X-Ray of one pull request: GitHub's own record of it, gitbills.com's commit-pinned receipt (security grade, slop,
// verdict), the base repository's AGENTS.md rules checked against it, and its author's standing, fetched at once.

var (
	assocRE     = regexp.MustCompile(`^[A-Z_]{1,32}$`)
	refNameRE   = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,255}$`)
	verdictRE   = regexp.MustCompile(`^[a-z_]{1,48}$`)
	gradeRE     = regexp.MustCompile(`^[A-F]$`)
	sameOrigRE  = regexp.MustCompile(`^[A-Za-z0-9:/._~%?=&-]{1,400}$`)
	issueLinkRE = regexp.MustCompile(`(?:^|[^A-Za-z0-9_&])#[0-9]+\b|https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/issues/[0-9]+`)
	issueKeyRE  = regexp.MustCompile(`\b[A-Z][A-Z0-9]{1,9}-[0-9]+\b`) // PROJ-123, but also UTF-8 or SHA-256
	disclosRE   = regexp.MustCompile(`(?i)\b(?:ai|llm|agent|agents|copilot|claude|codex|cursor|gpt|gemini|generated|assisted|co-authored-by)\b`)
	codeFileRE  = regexp.MustCompile(`\.(?:js|mjs|cjs|ts|tsx|jsx|py|rs|go|zig|java|kt|scala|swift|c|cc|cpp|h|hpp|rb|php|cs|lua|ex|exs)$`)
	testLeafRE  = regexp.MustCompile(`(?:_test\.|\.test\.|_spec\.|\.spec\.|^test_)`)
	shaPrefixRE = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	reviewURLRE = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/(?:pull|issues)/([0-9]{1,9})#issuecomment-([0-9]{1,19})$`)
)

var maintainerAssoc = map[string]bool{"OWNER": true, "MEMBER": true, "COLLABORATOR": true}

// prInfo is GitHub's record of a pull request, checked field by field.
type prInfo struct {
	Number            int64   `json:"number"`
	URL               string  `json:"url"`
	Title             string  `json:"title"`
	State             string  `json:"state"`
	Draft             bool    `json:"draft"`
	Author            *string `json:"author"`
	AuthorAssociation *string `json:"author_association"`
	HeadSHA           *string `json:"head_sha"`
	BaseRef           *string `json:"base_ref"`
	ChangedFiles      *int64  `json:"changed_files"`
	Additions         *int64  `json:"additions"`
	Deletions         *int64  `json:"deletions"`
	body              string
	rawTitle          string
}

func (a *app) fetchPR(repo string, n int64) (*prInfo, error) {
	r, err := a.githubGet("/repos/"+repo+"/pulls/"+strconv.FormatInt(n, 10), maxBody)
	if err != nil {
		return nil, err
	}
	if r.status != 200 {
		return nil, httpFail(r.status, a.apiHost(), repo+"#"+strconv.FormatInt(n, 10))
	}
	o := asObj(r.json)
	if o == nil {
		return nil, newErr("invalid_response", "%s#%d came back in a form that is not a pull request", repo, n)
	}
	p := &prInfo{Number: n, URL: prURL(repo, n), State: "unknown", rawTitle: strOr(o["title"]), body: strOr(o["body"])}
	p.Title = displayText(p.rawTitle, 120)
	if merged, _ := o["merged"].(bool); merged {
		p.State = "merged"
	} else if s := strOr(o["state"]); s == "open" || s == "closed" {
		p.State = s
	}
	p.Draft, _ = o["draft"].(bool)
	if login := loginOf(o["user"]); login != "" {
		p.Author = ptr(login)
	}
	if s := strOr(o["author_association"]); assocRE.MatchString(s) {
		p.AuthorAssociation = ptr(s)
	}
	if sha := shaOf(asObj(o["head"])["sha"]); sha != "" {
		p.HeadSHA = ptr(sha)
	}
	if ref := strOr(asObj(o["base"])["ref"]); refNameRE.MatchString(ref) && !strings.Contains(ref, "..") {
		p.BaseRef = ptr(ref)
	}
	for k, dst := range map[string]**int64{"changed_files": &p.ChangedFiles, "additions": &p.Additions, "deletions": &p.Deletions} {
		if v, ok := count(o[k]); ok {
			*dst = ptr(v)
		}
	}
	return p, nil
}

// prFile is one changed path (and the path it was renamed from).
type prFile struct {
	path, previous, status string
}

// fetchPRFiles is the first 100 files of a pull request.
func (a *app) fetchPRFiles(repo string, n int64) ([]prFile, error) {
	r, err := a.githubGet("/repos/"+repo+"/pulls/"+strconv.FormatInt(n, 10)+"/files?per_page=100", maxBody)
	if err != nil {
		return nil, err
	}
	if r.status != 200 {
		return nil, httpFail(r.status, a.apiHost(), "the files of "+repo+"#"+strconv.FormatInt(n, 10))
	}
	list, ok := r.json.([]any)
	if !ok {
		return nil, newErr("invalid_response", "the files of %s#%d came back in a form that is not a list", repo, n)
	}
	var files []prFile
	for _, x := range list {
		o := asObj(x)
		name := strOr(o["filename"])
		if name == "" || len(name) > 4096 {
			continue
		}
		f := prFile{path: name, status: strOr(o["status"])}
		if prev := strOr(o["previous_filename"]); prev != "" && len(prev) <= 4096 {
			f.previous = prev
		}
		files = append(files, f)
		if len(files) == 100 {
			break
		}
	}
	return files, nil
}

// receipt is gitbills.com's commit-pinned receipt (gitbills-receipt/1): checked fields only, URLs rebuilt.
type receipt struct {
	Protocol     string   `json:"protocol"`
	Repo         string   `json:"repo"`
	PRNumber     int64    `json:"pr_number"`
	ReceiptURL   string   `json:"receipt_url"`
	PRURL        string   `json:"pr_url"`
	Verdict      string   `json:"verdict"`
	VerdictLabel string   `json:"verdict_label"`
	Reasons      []string `json:"reasons"`
	State        string   `json:"state"`
	Title        string   `json:"title"`
	Author       *string  `json:"author"`
	HeadSHA      *string  `json:"head_sha"`
	RiskGrade    string   `json:"risk_grade"`
	SignalCount  int64    `json:"signal_count"`
	SlopScore    *int64   `json:"slop_score"`
	Standing     string   `json:"standing"`
	VouchCommand *string  `json:"vouch_command"`
	CommitURL    *string  `json:"commit_url"`
	BadgeSVGURL  string   `json:"badge_svg_url"`
	BadgePNGURL  *string  `json:"badge_png_url"`

	PublicReviews *publicReviews `json:"public_reviews"` // null when gitbills.com sent none
}

// publicReviews are the commit-pinned reviews gitbills.com found among the pull request's public GitHub comments
// (gitbills-public-reviews/1): a fail-before / pass-after execution review, a gitbills-proof/1 PROVEN stamp or a
// --scout co-sign, each by a person other than the author and naming a prefix of the receipt's head commit. Checked
// fields only: the reviewer is a login, the kind snake_case, the prefix hex, the label went through displayText, and
// the comment URL is rebuilt; nothing else gitbills.com sends reaches the terminal.
type publicReviews struct {
	VerifiedCount int64          `json:"verified_count"`
	Reviews       []publicReview `json:"reviews"`
}

type publicReview struct {
	Reviewer         string  `json:"reviewer"`
	Kind             string  `json:"kind"`
	KindLabel        string  `json:"kind_label"`
	MatchedSHAPrefix string  `json:"matched_sha_prefix"`
	CommentURL       *string `json:"comment_url"`
}

// normalizePublicReviews keeps at most 10 reviews, one per reviewer and none by the author, that name a 7 to 40 hex
// prefix of head (a review of an older commit stops counting once the head moves); the comment URL is rebuilt for
// this pull request. nil when gitbills.com sent no public_reviews object.
func normalizePublicReviews(v any, repo string, n int64, head, author string) *publicReviews {
	o := asObj(v)
	if o == nil {
		return nil
	}
	p := &publicReviews{Reviews: []publicReview{}}
	if _, ok := positive(o["verified_count"]); !ok || head == "" {
		return p
	}
	if s, ok := o["head_sha"]; ok && s != nil && shaOf(s) != head {
		return p // reviews of another commit
	}
	seen := map[string]bool{strings.ToLower(author): true} // one review per reviewer, none by the author
	for _, x := range asArr(o["reviews"]) {
		rv := asObj(x)
		login, kind := strOr(rv["reviewer"]), strOr(rv["kind"])
		prefix := strings.ToLower(strOr(rv["matched_sha_prefix"]))
		if !validLogin(login) || seen[strings.ToLower(login)] || !codeRE.MatchString(kind) || !shaPrefixRE.MatchString(prefix) ||
			!strings.HasPrefix(head, prefix) {
			continue
		}
		seen[strings.ToLower(login)] = true
		review := publicReview{Reviewer: login, Kind: kind, KindLabel: displayText(strOr(rv["kind_label"]), 80), MatchedSHAPrefix: prefix}
		if review.KindLabel == "" {
			review.KindLabel = kind
		}
		if m := reviewURLRE.FindStringSubmatch(strOr(rv["comment_url"])); m != nil && strings.EqualFold(m[1], repo) &&
			m[2] == strconv.FormatInt(n, 10) {
			review.CommentURL = ptr(prURL(repo, n) + "#issuecomment-" + m[3])
		}
		p.Reviews = append(p.Reviews, review)
		if len(p.Reviews) == 10 {
			break
		}
	}
	p.VerifiedCount = int64(len(p.Reviews))
	return p
}

func sameOrigin(v any, origin string) bool {
	s, ok := v.(string)
	return ok && strings.HasPrefix(s, origin+"/") && sameOrigRE.MatchString(s) && !strings.Contains(s, "..")
}

func normalizeReceipt(j any, repo string, n int64, origin string) *receipt {
	o := asObj(j)
	sec := asObj(o["security"])
	l1 := asObj(o["layer1"])
	if l1 == nil {
		l1 = asObj(o["slop"])
	}
	num := strconv.FormatInt(n, 10)
	r := &receipt{Protocol: "gitbills-receipt/1", Repo: repo, PRNumber: n, ReceiptURL: origin + "/" + repo + "/pull/" + num,
		PRURL: prURL(repo, n), Verdict: "unknown", Reasons: codeList(o["attention_reasons"]), State: "unknown", RiskGrade: "?",
		BadgeSVGURL: origin + "/og/pr/" + repo + "/" + num + ".svg"}
	if v := strOr(o["verdict"]); verdictRE.MatchString(v) {
		r.Verdict = v
	}
	r.VerdictLabel = displayText(strOr(o["verdict_label"]), 80)
	merged, _ := o["merged"].(bool)
	state := strOr(o["state"])
	switch {
	case merged:
		r.State = "merged"
	case state == "open" || state == "closed":
		r.State = state
	}
	r.Title = displayText(strOr(o["title"]), 120)
	if login := loginOf(o["author"]); login != "" {
		r.Author = ptr(login)
	}
	head := shaOf(o["head_sha"])
	if head != "" {
		r.HeadSHA = ptr(head)
		r.CommitURL = ptr(commitURL(repo, n, head))
		if state == "open" && !merged && r.Verdict == "awaiting_maintainer_vouch" {
			r.VouchCommand = ptr(vouchCommand(head, false))
		}
	}
	r.PublicReviews = normalizePublicReviews(o["public_reviews"], repo, n, head, derefOr(r.Author, ""))
	if g := strOr(sec["risk_grade"]); gradeRE.MatchString(g) {
		r.RiskGrade = g
	}
	if c, ok := positive(sec["signal_count"]); ok {
		r.SignalCount = c
	}
	if s, ok := safeInt(l1["score"]); ok && s >= 0 && s <= 100 {
		r.SlopScore = ptr(s)
	}
	if st := asObj(o["standing"]); st != nil {
		r.Standing = displayText(strOr(st["label"]), 60)
	} else {
		r.Standing = displayText(strOr(o["standing"]), 60)
	}
	if sameOrigin(o["og_png_url"], origin) {
		r.BadgePNGURL = ptr(o["og_png_url"].(string))
	} else if sameOrigin(o["badge_png_url"], origin) {
		r.BadgePNGURL = ptr(o["badge_png_url"].(string))
	}
	return r
}

func (a *app) fetchReceipt(repo string, n int64) (*receipt, error) {
	path := "/" + repo + "/pull/" + strconv.FormatInt(n, 10) + "?format=json"
	r, err := a.originGet(path, a.timeout, maxBody)
	if err != nil {
		return nil, err
	}
	o := asObj(r.json)
	if r.status != 200 || o == nil {
		status := r.status
		if status == 200 {
			status = 502
		}
		return nil, httpFail(status, a.originHost(), repo+"#"+strconv.FormatInt(n, 10))
	}
	proto, isStr := asStr(o["protocol"])
	if _, hasVerdict := o["verdict"]; (isStr && !strings.Contains(proto, "receipt")) || !hasVerdict {
		return nil, newErr("not_available", "gitbills.com has no receipt for %s#%d yet", repo, n)
	}
	return normalizeReceipt(o, repo, n, a.originBase()), nil
}

// policyCheck is one AGENTS.md rule against the pull request: ok, violation, or unchecked (and why).
type policyCheck struct {
	Rule   string `json:"rule"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type xrayPolicy struct {
	Source string        `json:"source"`
	Found  bool          `json:"found"`
	Rules  policyRules   `json:"rules"`
	Checks []policyCheck `json:"checks"`
}

type partError struct {
	Part    string `json:"part"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type xray struct {
	Protocol     string      `json:"protocol"`
	Repo         string      `json:"repo"`
	PRNumber     int64       `json:"pr_number"`
	PRURL        string      `json:"pr_url"`
	ReceiptURL   string      `json:"receipt_url"`
	PR           *prInfo     `json:"pr"`
	Receipt      *receipt    `json:"receipt"`
	ReceiptStale bool        `json:"receipt_stale"`
	Policy       *xrayPolicy `json:"policy"`
	Standing     *standing   `json:"standing"`
	VouchCommand *string     `json:"vouch_command"`
	Errors       []partError `json:"errors"`
}

func isTestPath(p string) bool {
	parts := strings.Split(strings.ToLower(p), "/")
	for _, s := range parts {
		switch s {
		case "test", "tests", "__tests__", "spec", "specs":
			return true
		}
	}
	return testLeafRE.MatchString(parts[len(parts)-1])
}

func isCodePath(p string) bool {
	l := strings.ToLower(p)
	return !strings.HasSuffix(l, ".d.ts") && codeFileRE.MatchString(l)
}

// checkPolicy holds the pull request to the rules gh bills can check from GitHub's record (gitbills preflight and
// the GitHub Action check the diff itself).
func checkPolicy(rules policyRules, pr *prInfo, files []prFile, filesErr error) []policyCheck {
	var out []policyCheck
	add := func(rule, status, detail string) {
		out = append(out, policyCheck{Rule: rule, Status: status, Detail: detail})
	}
	complete := filesErr == nil && pr.ChangedFiles != nil && int64(len(files)) >= *pr.ChangedFiles
	if rules.Agents != nil && *rules.Agents == "maintainers_only" {
		switch {
		case pr.AuthorAssociation == nil:
			add("agents", "unchecked", "maintainers only; GitHub did not say how the author is associated")
		case maintainerAssoc[*pr.AuthorAssociation]:
			add("agents", "ok", "maintainers only; the author is "+*pr.AuthorAssociation)
		default:
			add("agents", "violation", "maintainers only; the author is "+*pr.AuthorAssociation)
		}
	}
	if rules.MaxFilesChanged != nil {
		limit := *rules.MaxFilesChanged
		if pr.ChangedFiles == nil {
			add("max_files_changed", "unchecked", "GitHub did not give the file count")
		} else {
			status := "ok"
			if *pr.ChangedFiles > limit {
				status = "violation"
			}
			add("max_files_changed", status, strconv.FormatInt(*pr.ChangedFiles, 10)+" file(s) changed, at most "+strconv.FormatInt(limit, 10))
		}
	}
	if rules.MaxLinesChanged != nil {
		limit := *rules.MaxLinesChanged
		if pr.Additions == nil || pr.Deletions == nil {
			add("max_lines_changed", "unchecked", "GitHub did not give the line counts")
		} else {
			lines := *pr.Additions + *pr.Deletions
			status := "ok"
			if lines > limit {
				status = "violation"
			}
			add("max_lines_changed", status, strconv.FormatInt(lines, 10)+" line(s) changed, at most "+strconv.FormatInt(limit, 10))
		}
	}
	paths := func(f prFile) []string {
		if f.previous != "" && f.previous != f.path {
			return []string{f.path, f.previous}
		}
		return []string{f.path}
	}
	if len(rules.ProtectedPaths) > 0 {
		var hits []string
		for _, f := range files {
			for _, p := range paths(f) {
				for _, pat := range rules.ProtectedPaths {
					if matchesProtected(p, pat) {
						hits = append(hits, displayText(p, 120)+" (matches "+displayText(pat, 60)+")")
						break
					}
				}
			}
		}
		switch {
		case len(hits) > 0:
			if len(hits) > 5 {
				hits = append(hits[:5], "and "+strconv.Itoa(len(hits)-5)+" more")
			}
			add("protected_paths", "violation", strings.Join(hits, ", "))
		case filesErr != nil:
			add("protected_paths", "unchecked", "the changed files could not be read")
		case !complete:
			add("protected_paths", "unchecked", "only the first 100 changed files were read; none is protected")
		default:
			add("protected_paths", "ok", "no protected path changes")
		}
	}
	var touched []string
	for _, f := range files {
		for _, p := range paths(f) {
			if policyFiles[p] {
				touched = append(touched, p)
			}
		}
	}
	if len(touched) > 0 {
		add("policy_file_modified", "violation", "changes "+strings.Join(touched, ", ")+", the rules it is judged by")
	}
	if rules.Tests != nil && *rules.Tests == "required" {
		code, tests := false, false
		for _, f := range files {
			if isTestPath(f.path) {
				tests = true
			} else if isCodePath(f.path) && f.status != "removed" {
				code = true
			}
		}
		switch {
		case filesErr != nil:
			add("tests", "unchecked", "the changed files could not be read")
		case tests:
			add("tests", "ok", "a test file changes")
		case !code && complete:
			add("tests", "ok", "no code file changes")
		case !complete:
			add("tests", "unchecked", "only the first 100 changed files were read")
		default:
			add("tests", "violation", "code changes without a test change")
		}
	}
	if rules.IssueLink != nil && *rules.IssueLink == "required" {
		text := pr.rawTitle + "\n" + pr.body
		switch {
		case issueLinkRE.MatchString(text):
			add("issue_link", "ok", "the title or body links an issue")
		case issueKeyRE.MatchString(text):
			add("issue_link", "unchecked", "only a KEY-123 style reference (an issue key, or text such as UTF-8)")
		default:
			add("issue_link", "violation", "no issue reference in the title or body")
		}
	}
	if rules.AIDisclosure != nil && *rules.AIDisclosure == "required" {
		if disclosRE.MatchString(pr.body) {
			add("ai_disclosure", "ok", "the body discloses AI assistance")
		} else {
			add("ai_disclosure", "violation", "the body does not disclose AI assistance")
		}
	}
	if rules.Dependencies != nil && *rules.Dependencies == "none" {
		add("dependencies", "unchecked", "no new runtime dependency: gh bills preflight checks the diff")
	}
	return out
}

func (a *app) buildXray(repo string, n int64) *xray {
	num := strconv.FormatInt(n, 10)
	x := &xray{Protocol: "gh-bills-xray/1", Repo: repo, PRNumber: n, PRURL: prURL(repo, n),
		ReceiptURL: a.originBase() + "/" + repo + "/pull/" + num, Errors: []partError{}}
	var mu sync.Mutex
	fail := func(part string, err error) {
		mu.Lock()
		defer mu.Unlock()
		msg := err.Error()
		x.Errors = append(x.Errors, partError{Part: part, Code: errCode(err), Message: msg})
	}
	var files []prFile
	var filesErr error
	var agents *agentsFile
	var wg sync.WaitGroup
	authorCh := make(chan string, 1)
	wg.Add(4)
	go func() {
		defer wg.Done()
		pr, err := a.fetchPR(repo, n)
		if err != nil {
			authorCh <- ""
			fail("pr", err)
			return
		}
		x.PR = pr
		if pr.Author != nil {
			authorCh <- *pr.Author
		} else {
			authorCh <- ""
		}
	}()
	go func() {
		defer wg.Done()
		r, err := a.fetchReceipt(repo, n)
		if err != nil {
			fail("receipt", err)
			return
		}
		x.Receipt = r
	}()
	go func() {
		defer wg.Done()
		files, filesErr = a.fetchPRFiles(repo, n)
	}()
	go func() {
		defer wg.Done()
		f, err := a.fetchAgentsMd(repo)
		if err != nil {
			fail("policy", err)
			return
		}
		agents = f
	}()
	// The author's standing starts as soon as GitHub names the author.
	var st *standing
	var stErr error
	stDone := make(chan struct{})
	go func() {
		defer close(stDone)
		login := <-authorCh
		if login == "" || strings.HasSuffix(login, "[bot]") {
			return
		}
		st, stErr = a.fetchStanding(login)
	}()
	wg.Wait()
	<-stDone
	if stErr != nil {
		fail("standing", stErr)
	}
	x.Standing = st
	if x.PR != nil && x.Receipt != nil && x.PR.HeadSHA != nil && x.Receipt.HeadSHA != nil && *x.PR.HeadSHA != *x.Receipt.HeadSHA {
		x.ReceiptStale = true
	}
	if agents != nil {
		pol := &xrayPolicy{Source: agents.source, Checks: []policyCheck{}, Rules: policyRules{ProtectedPaths: []string{}}}
		if agents.text != nil {
			res := parsePolicy(*agents.text)
			pol.Found, pol.Rules = res.Found, res.Rules
			if res.Found && x.PR != nil {
				pol.Checks = checkPolicy(res.Rules, x.PR, files, filesErr)
			}
		}
		x.Policy = pol
	}
	if x.PR != nil && x.PR.State == "open" && x.PR.HeadSHA != nil && x.Receipt != nil && x.Receipt.Verdict == "awaiting_maintainer_vouch" {
		x.VouchCommand = ptr("gh bills vouch " + repo + "#" + num + " " + *x.PR.HeadSHA + " --post")
	}
	return x
}

func (a *app) cmdXray(t target, p *parsed) (int, error) {
	x := a.buildXray(t.repo, t.number)
	switch {
	case p.flags["--json"]:
		if err := a.printJSON(x); err != nil {
			return 1, err
		}
	case p.flags["--markdown"]:
		a.out(formatXrayMarkdown(x))
	default:
		a.out(formatXrayTerminal(x))
	}
	if x.PR == nil && x.Receipt == nil {
		for _, e := range x.Errors {
			if e.Part == "pr" {
				return 1, newErr(e.Code, "%s", e.Message)
			}
		}
		return 1, newErr("not_found", "%s#%d could not be read", t.repo, t.number)
	}
	return 0, nil
}

func errorOf(x *xray, part string) string {
	for _, e := range x.Errors {
		if e.Part == part {
			return e.Message
		}
	}
	return ""
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func formatXrayTerminal(x *xray) string {
	num := strconv.FormatInt(x.PRNumber, 10)
	head := "gh bills X-Ray: " + x.Repo + "#" + num
	var lines []string
	if pr := x.PR; pr != nil {
		state := pr.State
		if pr.Draft {
			state += ", draft"
		}
		head += " (" + state + ")"
		if pr.Title != "" {
			head += " " + pr.Title
		}
		l := "  Head commit: " + derefOr(pr.HeadSHA, "unknown")
		if pr.Author != nil {
			l += " by @" + *pr.Author
			if pr.AuthorAssociation != nil {
				l += " (" + *pr.AuthorAssociation + ")"
			}
		}
		if pr.ChangedFiles != nil && pr.Additions != nil && pr.Deletions != nil {
			l += "; " + strconv.FormatInt(*pr.ChangedFiles, 10) + " file(s), +" + strconv.FormatInt(*pr.Additions, 10) +
				" -" + strconv.FormatInt(*pr.Deletions, 10)
		}
		lines = append(lines, head, l)
	} else {
		lines = append(lines, head, "  GitHub: not available ("+errorOf(x, "pr")+")")
	}
	if r := x.Receipt; r != nil {
		l := "  Security: grade " + r.RiskGrade + ", " + strconv.FormatInt(r.SignalCount, 10) + " signal(s); slop " +
			optInt(r.SlopScore) + "/100; verdict " + r.Verdict
		if r.VerdictLabel != "" {
			l += " (" + r.VerdictLabel + ")"
		}
		if len(r.Reasons) > 0 {
			l += ": " + strings.Join(r.Reasons, ", ")
		}
		lines = append(lines, l)
		if x.ReceiptStale {
			lines = append(lines, "  Stale: the receipt is for commit "+short(*r.HeadSHA)+", not the head "+short(*x.PR.HeadSHA)+
				"; it says nothing about the newer commits")
		}
	} else {
		lines = append(lines, "  Security: not available ("+errorOf(x, "receipt")+")")
	}
	switch pol := x.Policy; {
	case pol == nil:
		lines = append(lines, "  AGENTS.md: not available ("+errorOf(x, "policy")+")")
	case !pol.Found:
		lines = append(lines, "  AGENTS.md: no \""+policyHeading+"\" section ("+pol.Source+")")
	default:
		l := "  AGENTS.md (" + pol.Source + ")"
		if pol.Rules.Agents != nil {
			l += ": agents " + *pol.Rules.Agents
		}
		lines = append(lines, l)
		switch {
		case x.PR == nil:
			lines = append(lines, "    (not checked: GitHub's record of the pull request is not available)")
		case len(pol.Checks) == 0:
			lines = append(lines, "    (no rule gh bills can check from GitHub's record)")
		}
		for _, c := range pol.Checks {
			lines = append(lines, "    "+padRight(strings.ToUpper(c.Status), 10)+" "+c.Rule+": "+c.Detail)
		}
	}
	switch s := x.Standing; {
	case s != nil:
		lines = append(lines, "  Author @"+s.Login+": "+s.Tier+": "+countsPhrase(s), "    "+burstLine(s))
		if s.Passport != nil {
			lines = append(lines, passportLines(s.Passport, "    ")...)
		}
		lines = append(lines, "    Passport: "+s.ProfileURL)
	case errorOf(x, "standing") != "":
		lines = append(lines, "  Author standing: not available ("+errorOf(x, "standing")+")")
	case x.PR != nil && x.PR.Author != nil && strings.HasSuffix(*x.PR.Author, "[bot]"):
		lines = append(lines, "  Author standing: not computed for a bot account")
	}
	if r := x.Receipt; r != nil && r.PublicReviews != nil && r.PublicReviews.VerifiedCount > 0 {
		l := "  Execution reviews: " + strconv.FormatInt(r.PublicReviews.VerifiedCount, 10) + " verified"
		if x.ReceiptStale {
			l += " for commit " + short(*r.HeadSHA) + ", not the head " + short(*x.PR.HeadSHA)
		}
		lines = append(lines, l+" ("+reviewList(r.PublicReviews, "; ", func(rv publicReview) string {
			return "@" + rv.Reviewer + ": " + rv.KindLabel + " at " + rv.MatchedSHAPrefix
		})+")")
	}
	lines = append(lines, "  Receipt: "+x.ReceiptURL)
	if x.VouchCommand != nil {
		lines = append(lines, "  Vouch, after reading "+commitURL(x.Repo, x.PRNumber, *x.PR.HeadSHA)+":", "    "+*x.VouchCommand)
	}
	return strings.Join(lines, "\n")
}

// reviewList names the first 3 reviews, each as one(review), then how many more there are.
func reviewList(p *publicReviews, sep string, one func(publicReview) string) string {
	var parts []string
	for i, rv := range p.Reviews {
		if i == 3 {
			parts = append(parts, "and "+strconv.Itoa(len(p.Reviews)-3)+" more")
			break
		}
		parts = append(parts, one(rv))
	}
	return strings.Join(parts, sep)
}

func padRight(s string, n int) string {
	if len(s) >= n {
		return s
	}
	return s + strings.Repeat(" ", n-len(s))
}

func derefOr(p *string, d string) string {
	if p == nil {
		return d
	}
	return *p
}

func formatXrayMarkdown(x *xray) string {
	num := strconv.FormatInt(x.PRNumber, 10)
	out := []string{"### gh bills X-Ray: [" + x.Repo + "#" + num + "](" + x.PRURL + ")", "", "| Check | Result |", "|---|---|"}
	if pr := x.PR; pr != nil {
		l := "| Pull request | " + mdCode(pr.State, 20)
		if pr.HeadSHA != nil {
			l += " at commit `" + short(*pr.HeadSHA) + "`"
		}
		if pr.Author != nil {
			l += " by `" + *pr.Author + "`"
		}
		out = append(out, l+" |")
	}
	if r := x.Receipt; r != nil {
		l := "| Security | grade `" + r.RiskGrade + "`, " + strconv.FormatInt(r.SignalCount, 10) + " signal(s), slop " +
			optInt(r.SlopScore) + "/100, verdict `" + r.Verdict + "`"
		if x.ReceiptStale {
			l += " (**stale**: for commit `" + short(*r.HeadSHA) + "`)"
		}
		out = append(out, l+" |")
	} else {
		out = append(out, "| Security | not available |")
	}
	if pol := x.Policy; pol != nil && pol.Found {
		var bad []string
		for _, c := range pol.Checks {
			if c.Status == "violation" {
				bad = append(bad, "`"+c.Rule+"`")
			}
		}
		if len(bad) > 0 {
			out = append(out, "| AGENTS.md | "+strconv.Itoa(len(bad))+" violation(s): "+strings.Join(bad, ", ")+" |")
		} else {
			out = append(out, "| AGENTS.md | no violation gh bills can see |")
		}
	} else {
		out = append(out, "| AGENTS.md | no policy section |")
	}
	if s := x.Standing; s != nil {
		burst := ""
		if s.BurstWarning {
			burst = " (**burst warning**)"
		}
		out = append(out, "| Author | `"+s.Login+"` is `"+s.Tier+"`"+burst+", merge rate "+fmtRate(s.ExternalMergeRate)+
			" outside their own repositories |")
	}
	if r := x.Receipt; r != nil && r.PublicReviews != nil && r.PublicReviews.VerifiedCount > 0 {
		l := "| Execution reviews | " + strconv.FormatInt(r.PublicReviews.VerifiedCount, 10) + " verified: " +
			reviewList(r.PublicReviews, ", ", func(rv publicReview) string {
				return "`" + rv.Reviewer + "` (" + mdCode(rv.KindLabel, 100) + " at `" + rv.MatchedSHAPrefix + "`)"
			})
		if x.ReceiptStale {
			l += " (**stale**: for commit `" + short(*r.HeadSHA) + "`)"
		}
		out = append(out, l+" |")
	}
	links := "[Receipt](" + x.ReceiptURL + ")"
	if x.Standing != nil {
		links += " - [Contributor Passport](" + x.Standing.ProfileURL + ")"
	}
	out = append(out, "", links)
	return strings.Join(out, "\n")
}
