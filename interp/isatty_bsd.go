//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package interp

import (
	"os"
	"syscall"
	"unsafe"
)

// isTerminal reports whether f is a terminal (std::io::IsTerminal, isatty).
func isTerminal(f *os.File) bool {
	rc, err := f.SyscallConn()
	if err != nil {
		return false
	}
	tty := false
	rc.Control(func(fd uintptr) {
		var t syscall.Termios
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCGETA, uintptr(unsafe.Pointer(&t)))
		tty = errno == 0
	})
	return tty
}
