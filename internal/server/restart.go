package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
)

// StopAll stops the server and the watch process of each root of cacheRoot, so that the next
// clients start the installed versions. It returns the roots whose server it stopped.
func StopAll(cacheRoot string) ([]string, error) {
	entries, err := os.ReadDir(cacheRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read cache folder %s: %w", cacheRoot, err)
	}
	var stoppedRoots []string
	var errs []error
	for _, entry := range entries {
		cacheDir := filepath.Join(cacheRoot, entry.Name())
		rootPath, err := os.ReadFile(filepath.Join(cacheDir, rootFileName))
		if err != nil {
			continue
		}
		stopped, err := stopWithWatch(cacheDir)
		if err != nil {
			errs = append(errs, fmt.Errorf("root %s: %w", rootPath, err))
		}
		if stopped {
			stoppedRoots = append(stoppedRoots, string(rootPath))
		}
	}
	return stoppedRoots, errors.Join(errs...)
}

// stopWithWatch holds the start lock, so that a client that reconnects at once starts its server
// only after the old one released the index.
func stopWithWatch(cacheDir string) (stopped bool, err error) {
	lock, err := lockStart(cacheDir)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err := stopWatch(cacheDir); err != nil {
		return false, err
	}
	pid := runningPID(cacheDir, "pid")
	if pid == 0 {
		return false, nil
	}
	if err := terminate(pid); err != nil {
		return false, fmt.Errorf("stop server %d: %w", pid, err)
	}
	if err := waitForExit(cacheDir); err != nil {
		return false, err
	}
	return true, nil
}

// runningPID returns 0 if the process ID in the file is of an ended or an unrelated process. The
// server and the watch process have cacheDir in their arguments.
func runningPID(cacheDir, name string) int {
	content, err := os.ReadFile(filepath.Join(cacheDir, name))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(string(content))
	if err != nil {
		return 0
	}
	arguments, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	// Only the key, because ps can escape the other characters of the path.
	if err != nil || !strings.Contains(string(arguments), filepath.Base(cacheDir)) {
		return 0
	}
	return pid
}

func terminate(pid int) error {
	if err := syscall.Kill(pid, syscall.SIGTERM); !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

const watchLockName = "watch.lock"

func lockWatch(cacheDir string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(cacheDir, watchLockName), how)
}

// The process ID in the lock file is valid only while the lock is held.
func writeWatchPID(lock *os.File) error {
	if err := lock.Truncate(0); err != nil {
		return fmt.Errorf("empty %s: %w", lock.Name(), err)
	}
	if _, err := lock.WriteAt([]byte(strconv.Itoa(os.Getpid())), 0); err != nil {
		return fmt.Errorf("write process ID to %s: %w", lock.Name(), err)
	}
	return nil
}

// stopWatch does not stop a watch process of an older version, which writes no process ID.
func stopWatch(cacheDir string) error {
	for deadline := time.Now().Add(stopTimeout); ; time.Sleep(pollInterval) {
		lock, err := lockWatch(cacheDir, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock.Close()
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		// Read again in each round, because a client that is already connected can start the next one.
		pid := runningPID(cacheDir, watchLockName)
		if pid == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("watch process %d still runs after %s", pid, stopTimeout)
		}
		if err := terminate(pid); err != nil {
			return fmt.Errorf("stop watch process %d: %w", pid, err)
		}
	}
}
