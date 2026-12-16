//go:build !linux && !darwin

package handler

import "os"

// descriptorPath has no kernel answer on this platform; the path the file was
// opened by is used, so a parent folder swapped after the check is not caught
// here.
func descriptorPath(_ *os.File, opened string) (string, error) { return opened, nil }
