## Summary
- Closes #<issue-number>
- Short description of what changed and why.

## Verification (FAIL -> PASS Proof)
- [ ] `gofmt -l .` is empty, `go vet ./...` and `go test -count=1 ./...` pass
- [ ] Plain ASCII, LF line endings, Go 1.22 standard library only (no `go.sum`)
- [ ] Ran `gh bills prove --markdown -- go test ./...` or MCP `gitbills_pr_xray` (`https://gitbills.com/mcp`)

<!-- Paste receipt below (optional: add `GitBills-Clearing-Tx: <tx_id>` for instant $0 self-vouch) -->
