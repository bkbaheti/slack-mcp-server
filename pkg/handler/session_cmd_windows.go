//go:build windows

package handler

import "os/exec"

// ownProcessGroup does nothing on Windows; WaitDelay still bounds the wait.
func ownProcessGroup(cmd *exec.Cmd) {}
