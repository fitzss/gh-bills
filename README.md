# gh-bills

`gh bills` is a [GitHub CLI](https://cli.github.com/) extension for people who review pull requests: a triaged
cockpit of a repository's open pull requests, a three-second X-Ray of one pull request (security grade and slop,
the AGENTS.md rules it meets or breaks, its author's record outside their own repositories), contributor standing,
AGENTS.md policy, the offline [gitbills](https://github.com/fitzss/gitbills) preflight, and commit-pinned vouches.
One Go program, standard library only, for Windows, macOS and Linux.

## Install

```sh
gh extension install fitzss/gh-bills
```

If you once made `bills` an alias (`gh alias set bills ...`), delete the alias first: gh runs an alias before an
extension of the same name, so the old alias would keep answering `gh bills`.

```sh
gh alias delete bills
gh extension install fitzss/gh-bills
```

`gh extension upgrade bills` updates it and `gh extension remove bills` removes it. Each release carries prebuilt
binaries for darwin-amd64, darwin-arm64, linux-amd64, linux-arm64, windows-amd64 and windows-arm64 (with
`checksums.txt`); gh picks the one for your system. On another system, clone the repository and run
`gh extension install .` inside it: the `gh-bills` launcher then builds the extension with Go when Go is on PATH,
and otherwise hands the commands it shares with gitbills to the gitbills CLI.

## Use

```sh
gh bills                          # cockpit: the current repository's open pull requests, triaged live
gh bills owner/repo --limit 20    # another repository (1 to 20 pull requests; --json or --markdown)
gh bills 123                      # X-Ray of pull request 123 (or owner/repo#123, or its URL)
gh bills standing @octocat        # merge ratio outside their own repositories, 7-day velocity, burst check
gh bills policy                   # the agent rules of this checkout's AGENTS.md (or: gh bills policy owner/repo)
gh bills preflight --markdown     # the offline gitbills preflight of this checkout's change
gh bills vouch 123                # prints /gitbills vouch <sha> for the head commit of pull request 123
gh bills vouch 123 <sha> --post   # posts it with gh pr comment, only while <sha> is still the head
gh bills url 123 --open           # the gitbills.com page of pull request 123, opened in the browser
```

Without `owner/repo`, gh bills uses `GH_REPO`, else the GitHub remote of the checkout you are in (the one
`gh repo set-default` chose, else `upstream`, `github`, `origin`). It reads `.git/config` itself and never runs git.

### Cockpit

gitbills.com triages the open pull requests when you ask (up to 60 seconds for a large queue) into four buckets:
Ready for review, Needs vouch, Batch / defer and Attention required. Each Needs vouch row carries the exact
command to vouch for its head commit and the link to read that commit first.

### X-Ray

One command, every part fetched at once (each request has a 15 second deadline; it usually takes about three seconds):

- GitHub's record: state, head commit, author and how they relate to the repository, files and lines changed.
- The gitbills.com receipt: security grade (14 rules), signal count, slop score and verdict. When the receipt is for
  an older commit than the head, the X-Ray says it is stale.
- The base repository's AGENTS.md (its default branch, never the pull request's copy) held against the pull request:
  `agents: maintainers_only`, max files and lines changed, protected paths (`**/` spans any number of folders, none
  included), a change to AGENTS.md or VOUCHED.td itself, tests for code changes, a linked issue and AI disclosure;
  each rule is OK, VIOLATION or UNCHECKED.
- The author's standing (skipped for bot accounts) and Contributor Passport.

`--json` prints all of it as `gh-bills-xray/1`; `--markdown` prints a table for a pull request comment.

### Standing

`gh bills standing LOGIN` counts the login's pull requests in repositories they do not own: merged, closed
unmerged, and opened in the last 7 days. From those come the merge ratio, a tier (`newcomer`,
`emerging_contributor`, `proven_contributor`, `high_volume_low_merge`) and a burst warning (15 or more in 7 days at
a merge rate under 0.25), next to the gitbills.com passport. Public GitHub data only.

### Preflight

`gh bills preflight [ARGS...]` runs `gitbills preflight` with your arguments: the 14 security rules, the slop
heuristics and the AGENTS.md policy, offline, on this checkout's change. It runs `gitbills` from PATH, else
`uvx --from gitbills==0.2.2 gitbills`, else `npx --yes github:fitzss/gitbills#v0.2.2` (on Windows, node with npm's
`npx-cli.js`). `GITBILLS_CLI_VERSION=X.Y.Z` picks another release. `gh bills preflight --help` lists its options.
The preflight sends nothing, so it runs without `GH_TOKEN` or `GITHUB_TOKEN` in its environment (its `--author`
standing lookup goes out unauthenticated).

### Vouch

A vouch names one commit. `gh bills vouch N` prints `/gitbills vouch <sha>` for the head GitHub reports now, with
the link to that commit. Short SHAs are refused. With `<sha>`, the head must still be that commit; `--post` (which
needs the `<sha>` you reviewed) posts the comment with `gh pr comment` and refuses when the head has moved or the
pull request is closed. `--scout` adds a Scout co-sign.

## Settings

| Variable | Effect |
|---|---|
| `GH_REPO` | the repository when none is named (`OWNER/REPO` or `github.com/OWNER/REPO`) |
| `GH_TOKEN`, `GITHUB_TOKEN` | the GitHub token; without one, gh bills asks `gh auth token` |
| `GITBILLS_ORIGIN` | another gitbills.com: `https://HOST[:PORT]`, or `http://localhost[:PORT]`; no path or credentials |
| `GITBILLS_GITHUB_API` | another GitHub API base (GitHub Enterprise: `https://HOST/api/v3`) |
| `GITBILLS_CLI_VERSION` | the gitbills release `gh bills preflight` runs through uvx or npx (default 0.2.2) |
| `GH_PATH` | the gh program to use for `gh auth token` and `vouch --post` |

Exit codes: 0 done; 1 refused, or a remote failure; 2 invalid usage or input. `gh bills policy` exits 1 when there is
no policy section.

## Security

- Every request goes to an https URL (or http on loopback), follows no redirect, has a deadline (15 seconds, 60 for
  the triage) and reads at most 2 MiB. `GITBILLS_ORIGIN` must be `https://HOST[:PORT]` (or http on localhost) with
  no path or credentials; any other value is ignored with a note.
- The GitHub token is sent to the GitHub API and nowhere else: gitbills.com never receives a credential.
- Text from a server or a pull request is shown with control, ANSI escape, bidi and zero-width characters written
  as `[U+XXXX]`; Markdown output puts it in code spans; JSON output escapes every non-ASCII character.
- Programs (gh, gitbills, uvx, npx, the browser opener) run with an argument list, never through a shell or a batch
  file, and never from the working folder or the checkout around it; the PATH they receive holds only those same
  trusted folders, so nothing they look up in turn (such as npx's `node`) comes from the checkout either.
- Local `gitdir:` and `commondir:` pointers to UNC or device paths are refused, so reading a checkout's config never
  opens a network share.
- Local files (AGENTS.md, `.git/config`) are read only as regular files, never through a symbolic link.

## Develop

```sh
gofmt -l .
go vet ./...
go test ./...
gh extension install .            # this checkout as the extension: the launcher builds it with Go
```

Build to another name than `gh-bills` (that is the launcher): `go build -o dist/gh-bills .`. A release is a
`vX.Y.Z` tag on main after bumping `version` in app.go and the launcher; `.github/workflows/release.yml` tests it,
builds the six binaries and `checksums.txt` in a job without write access, and a separate job publishes them.

## License

MIT
