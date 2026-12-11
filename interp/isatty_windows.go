package interp

import (
	"os"
	"syscall"
)

// isTerminal reports whether f is a console (std::io::IsTerminal).
func isTerminal(f *os.File) bool {
	rc, err := f.SyscallConn()
	if err != nil {
		return false
	}
	tty := false
	rc.Control(func(fd uintptr) {
		var mode uint32
		tty = syscall.GetConsoleMode(syscall.Handle(fd), &mode) == nil
	})
	return tty
}
