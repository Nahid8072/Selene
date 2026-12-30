//go:build !linux

package benchmark

// Directory fsync through os.File.Sync is not portable.
// Linux retains the required directory durability operation.
// Non-Linux builds retain file syncing but do not claim
// equivalent directory-entry crash durability.
func syncDirectory(string) error {
	return nil
}
