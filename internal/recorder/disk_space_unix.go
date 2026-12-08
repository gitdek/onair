//go:build darwin || linux

package recorder

import (
	"errors"
	"syscall"
)

// Bavail is space available to this process, without Finder's estimate of
// purgeable space. Statfs follows a spool symlink onto its own filesystem.
func spoolFreeSpace(root string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(root, &stat); err != nil {
		return 0, err
	}
	const max = uint64(1<<63 - 1)
	if stat.Bsize <= 0 || uint64(stat.Bavail) > max/uint64(stat.Bsize) {
		return 0, errors.New("invalid available disk space from statfs")
	}
	return int64(uint64(stat.Bavail) * uint64(stat.Bsize)), nil
}
