//go:build !darwin && !linux

package recorder

import "errors"

func spoolFreeSpace(string) (int64, error) {
	return 0, errors.New("available disk space is unsupported on this platform")
}
