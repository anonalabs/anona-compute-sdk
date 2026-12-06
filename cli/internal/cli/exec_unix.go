//go:build !windows

package cli

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// pipeHasData reports whether bytes are already queued in the pipe or socket
// f, without reading them (FIONREAD).
func pipeHasData(f *os.File) bool {
	rc, err := f.SyscallConn()
	if err != nil {
		return false
	}
	var n int
	var ioErr error
	err = rc.Control(func(fd uintptr) {
		n, ioErr = unix.IoctlGetInt(int(fd), fionread)
	})
	return err == nil && ioErr == nil && n > 0
}

// execReplace replaces the current process image with path, so ssh/scp own
// the terminal, signals and exit status directly.
func execReplace(path string, args, env []string) error {
	return syscall.Exec(path, args, env)
}

// notifyWinch relays terminal resize signals to ch.
func notifyWinch(ch chan os.Signal) {
	signal.Notify(ch, syscall.SIGWINCH)
}
