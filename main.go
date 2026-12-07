// Command gh-bills is the gh bills extension for the GitHub CLI: a triaged cockpit of a repository's open pull
// requests, an X-Ray of one pull request (security, AGENTS.md, author standing), contributor standing, AGENTS.md
// policy, the offline gitbills preflight, commit-pinned vouches and gitbills.com links. Standard library only.
package main

import "os"

func main() {
	os.Exit(newApp().main(os.Args[1:]))
}
