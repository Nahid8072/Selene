//go:build !linux

package workspace

import "errors"

var errUnsupported = errors.New("workspace filesystem operations require linux")

func openTrustedDir(string) (int, error)                { return -1, errUnsupported }
func openOrCreateChild(int, string) (int, error)        { return -1, errUnsupported }
func mkdirExclusive(int, string) (int, error)           { return -1, errUnsupported }
func openExistingDir(int, string) (int, error)          { return -1, errUnsupported }
func writeNewFile(int, string, []byte) error            { return errUnsupported }
func writeAlternates(string, string, string) error      { return errUnsupported }
func writeAlternatesFromWorkspace(string, string) error { return errUnsupported }
func closeFD(int)                                       {}
func createWorkspaceDir(string, string) error           { return errUnsupported }
func removeWorkspaceDir(string, string) error           { return errUnsupported }
func workspaceAbsent(string, string) (bool, error)      { return false, errUnsupported }
