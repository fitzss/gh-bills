package main

import (
	"os"
)

func main() {
	if len(os.Args) < 2 {
		// ... existing logic
		return
	}

	switch os.Args[1] {
	case "badge":
		if err := runBadge(os.Args[2:]); err != nil {
			os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
	// ... existing cases
	}
}
