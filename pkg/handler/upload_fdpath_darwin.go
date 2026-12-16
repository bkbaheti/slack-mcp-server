//go:build darwin

package handler

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// descriptorPath returns the real path of an open file, from the kernel
// (fcntl F_GETPATH). It has the canonical case of the file system.
func descriptorPath(f *os.File, _ string) (string, error) {
	var buf [1024]byte // MAXPATHLEN
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return "", errno
	}
	for i, c := range buf {
		if c == 0 {
			if i == 0 {
				return "", errors.New("empty path")
			}
			return string(buf[:i]), nil
		}
	}
	return "", errors.New("path too long")
}
