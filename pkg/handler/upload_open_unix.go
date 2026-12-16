//go:build !windows

package handler

import (
	"os"
	"syscall"
)

// openUploadExtraFlags hardens the upload open() against a file swapped in
// between validation and read: O_NOFOLLOW refuses a symlink in the final path
// component, O_NONBLOCK keeps a FIFO from blocking the handler forever.
// From upstream korotovsky/slack-mcp-server#334.
const openUploadExtraFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// linkCount returns the number of hard links of a file.
func linkCount(info os.FileInfo) (uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Nlink), true
}
