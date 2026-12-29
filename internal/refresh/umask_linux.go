//go:build linux

package refresh

import "syscall"

func withUmask(fn func()) {
	old := syscall.Umask(0o027)
	defer syscall.Umask(old)
	fn()
}
