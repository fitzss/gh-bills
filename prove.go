package main

import (
	"regexp"
	"strings"
)

// gh bills prove runs gitbills prove with the arguments given, through runGitbills exactly as the preflight runs:
// in a temporary worktree, PROGRAM (after --, run as an argument list) must fail on the merge base with only the
// change's test files (fail-before), then pass with the whole change merged onto the current base (pass-after).
// PROGRAM is the checkout's own code at work, so besides the GitHub credentials no variable named like a credential
// goes with it, whichever gitbills runs.

// proveSince is the first gitbills release with prove.
const proveSince = "0.3.0"

// credentialRE matches, in any case, the name of a variable that holds a credential: GH_TOKEN, NPM_TOKEN,
// AWS_SECRET_ACCESS_KEY, OPENAI_API_KEY, DJANGO_SECRET_KEY, PGPASSWORD, GOOGLE_APPLICATION_CREDENTIALS and the like.
var credentialRE = regexp.MustCompile(`(?i)(?:TOKEN|SECRET|SECRET_KEY|ACCESS_KEY|PRIVATE_KEY|API_?KEY|PASSWORD|PASSWD|PASSPHRASE|CREDENTIALS?)$`)

// credentialVars are the GitHub credentials and every variable of the environment credentialRE matches.
func (a *app) credentialVars() []string {
	names := append([]string{}, githubCredentials...)
	for _, kv := range a.environ() {
		if i := strings.IndexByte(kv, '='); i > 0 && credentialRE.MatchString(kv[:i]) {
			names = append(names, kv[:i])
		}
	}
	return names
}

func (a *app) cmdProve(args []string) (int, error) {
	return a.runGitbills("prove", proveSince, args, a.credentialVars())
}
