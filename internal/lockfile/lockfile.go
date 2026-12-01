// Package lockfile takes flock locks that end when the file closes or the process ends.
package lockfile

import (
	"fmt"
	"os"
	"syscall"
)

// Lock takes the lock of how, a syscall.Flock operation such as syscall.LOCK_EX.
func Lock(path string, how int) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(file.Fd()), how); err != nil {
		file.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return file, nil
}
