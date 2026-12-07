//go:build !(linux || darwin)

package main

import "os"

// openNoFollow opens a file for reading; safeReadFile's same-file check catches a link swapped in after the check.
func openNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}
