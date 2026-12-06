//go:build linux || darwin

package web

import "syscall"

// diskFree is the space an unprivileged user can still write on the
// filesystem holding path; false when it can't be read.
func diskFree(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}
