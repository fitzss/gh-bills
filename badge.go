package main

import (
	"fmt"
	"regexp"
	"strings"
)

var workIDRegex = regexp.MustCompile(`^gbw_[0-9a-f]{16}$`)

func runBadge(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: gh bills badge [repo|pr|contributor|work] [value]")
	}

	sub := args[0]
	val := args[1]

	var md string
	switch sub {
	case "repo":
		if !strings.Contains(val, "/") {
			return fmt.Errorf("invalid repo format: expected OWNER/REPO")
		}
		md = fmt.Sprintf("[![GitBills](https://gitbills.com/badge/repo/%s.svg)](https://gitbills.com/%s)", val, val)
	case "pr":
		parts := strings.Split(val, "#")
		if len(parts) != 2 {
			return fmt.Errorf("invalid pr format: expected OWNER/REPO#N")
		}
		md = fmt.Sprintf("[![GitBills PR](https://gitbills.com/badge/pr/%s/%s.svg)](https://gitbills.com/%s/pull/%s)", parts[0], parts[1], parts[0], parts[1])
	case "contributor":
		md = fmt.Sprintf("[![GitBills Verified Builder](https://gitbills.com/badge/contributor/%s.svg)](https://gitbills.com/%s)", val, val)
	case "work":
		if !workIDRegex.MatchString(val) {
			return fmt.Errorf("invalid work ID: must match ^gbw_[0-9a-f]{16}$")
		}
		md = fmt.Sprintf("[![GitBills Work](https://gitbills.com/badge/work/%s.svg)](https://gitbills.com/work/%s)", val, val)
	default:
		return fmt.Errorf("unknown badge type: %s", sub)
	}

	displayText(md)
	return nil
}
