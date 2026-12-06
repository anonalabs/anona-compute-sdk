//go:build linux

package cli

import "golang.org/x/sys/unix"

// fionread is the ioctl that reports queued bytes. Linux calls it TIOCINQ,
// with the same value as the BSD FIONREAD.
const fionread = unix.TIOCINQ
