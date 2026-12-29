//go:build !linux

package benchmark

// Benchmark execution requires Linux no-follow descriptor semantics.
func verifyWorkspace(string, manifest) error { return errGit }
