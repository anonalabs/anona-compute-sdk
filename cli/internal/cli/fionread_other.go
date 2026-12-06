//go:build !linux && !windows

package cli

// fionread is the ioctl that reports queued bytes on macOS and the BSDs,
// _IOR('f', 127, int). x/sys/unix does not define it for these systems.
const fionread = 0x4004667f
