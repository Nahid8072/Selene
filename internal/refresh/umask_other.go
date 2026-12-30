//go:build !linux

package refresh

func withUmask(fn func()) { fn() }
