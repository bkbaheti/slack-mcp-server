//go:build windows

package handler

import "os"

// Windows has no O_NOFOLLOW/O_NONBLOCK; the post-open IsRegular check still
// rejects anything that is not a plain file. From upstream
// korotovsky/slack-mcp-server#334.
const openUploadExtraFlags = 0

// linkCount is not available on Windows.
func linkCount(os.FileInfo) (uint64, bool) { return 0, false }
