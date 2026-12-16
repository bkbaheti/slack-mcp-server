//go:build windows

package handler

// Windows has no O_NOFOLLOW/O_NONBLOCK; the post-open IsRegular check still
// rejects anything that is not a plain file. From upstream
// korotovsky/slack-mcp-server#334.
const openUploadExtraFlags = 0
