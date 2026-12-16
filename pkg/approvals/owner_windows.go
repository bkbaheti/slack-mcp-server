//go:build windows

package approvals

import "os"

func ownedByCurrentUser(os.FileInfo) bool { return true }
