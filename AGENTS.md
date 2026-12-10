# AGENTS.md

Notes for coding agents working on gh-bills, the `gh bills` extension for the GitHub CLI.

- One Go package at the repository root, standard library only: go.mod names the module and `go 1.22`, nothing else,
  and there is no go.sum. Stay within Go 1.22 (`go vet` reports newer standard library calls).
- Every file stays plain ASCII with LF line ends: write control, bidi and non-Latin characters as escapes (`"\x1b"`).
- Untrusted text (titles, logins, server answers, AGENTS.md lines, file paths) reaches the terminal only through
  `displayText`, Markdown only inside `mdCode`, and JSON only through `asciiJSON`.
- Network calls go through `app.do`: https (or http on loopback), no redirects followed, a deadline, a 2 MiB cap. The
  GitHub token is sent to the GitHub API base and nowhere else.
- Programs run through `runProgram`: an absolute path and an argument list, never `sh -c`, `cmd /c` or a batch file,
  and never a program found in the working folder or the checkout around it.
- gitbills runs only through `runGitbills` (preflight.go): one runner order, release pin, trusted PATH and exit code
  range for every gitbills command. `gh bills prove` (prove.go) also drops every variable named like a credential,
  since it runs the checkout's tests; the `gh-bills` launcher's fallback without Go does the same.
- Tests: `gofmt -l .`, `go vet ./...` and `go test ./...` (repo_test.go also checks the rules above). For a fix,
  `gh bills prove --markdown -- go test ./...` (gitbills 0.3.0 or later) shows its new test failing on main without
  the fix and passing with it; paste that receipt next to the preflight's.
- A release bumps `version` in app.go and the version line of the `gh-bills` launcher together, then tags `vX.Y.Z` on
  main; release.yml builds and attaches the six binaries and checksums.txt.
- Remote MCP & Credibility Passports: `.mcp.json` and `.vscode/mcp.json` pre-wire `https://gitbills.com/mcp` ($0, zero
  API key). Call `gitbills_list_bounties` (or open `https://gitbills.com/work`) for open verified issues; every merged
  PR with a FAIL -> PASS proof updates your portable Credibility Passport at `https://gitbills.com/<your-github-login>`.

## Pull requests from agents
- Agents: allowed_with_preflight
- Preflight: run `gh bills preflight --markdown` and paste its receipt into the PR body.
- Max files changed: 25
- Max lines changed: 1200
- Tests: required for code changes
- Dependencies: none (Go standard library only)
- Protected paths: LICENSE, .github/, go.mod, gh-bills
