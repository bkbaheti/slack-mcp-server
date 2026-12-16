//go:build linux

package handler

import (
	"fmt"
	"os"
)

// descriptorPath returns the real path of an open file, from the kernel.
func descriptorPath(f *os.File, _ string) (string, error) {
	return os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
}
