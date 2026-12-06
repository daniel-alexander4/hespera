//go:build !(linux || darwin)

package web

// diskFree can't read free space here; callers skip their check.
func diskFree(string) (uint64, bool) { return 0, false }
