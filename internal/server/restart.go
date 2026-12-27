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
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// StopAll stops the servers and the watch processes of cacheRoot, so that the next clients start the
// installed versions. It returns the roots of each server that it stopped.
func StopAll(cacheRoot string) ([][]string, error) {
	entries, err := os.ReadDir(cacheRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read cache folder %s: %w", cacheRoot, err)
	}
	var stoppedRoots [][]string
	var errs []error
	for _, entry := range entries {
		rootPath, err := stopLegacy(filepath.Join(cacheRoot, entry.Name()))
		errs = append(errs, err)
		if rootPath != "" {
			stoppedRoots = append(stoppedRoots, []string{rootPath})
		}
	}
	for _, serverDir := range serverDirs(cacheRoot) {
		roots, stopped, err := stopLocked(serverDir)
		errs = append(errs, err)
		if stopped {
			stoppedRoots = append(stoppedRoots, roots)
		}
	}
	return stoppedRoots, errors.Join(errs...)
}

func serverDirs(cacheRoot string) []string {
	serverDirs, _ := filepath.Glob(filepath.Join(cacheRoot, root.ServersName, "*"))
	return serverDirs
}

// stopLocked holds the lock of the server, so that a client that reconnects at once starts its
// server only after the old one released the index.
func stopLocked(serverDir string) (roots []string, stopped bool, err error) {
	lock, err := lockFolder(serverDir)
	if err != nil {
		return nil, false, err
	}
	defer lock.Close()
	roots = rootsOf(serverDir)
	stopped, err = stopWithWatch(serverDir)
	if err != nil {
		return nil, false, fmt.Errorf("server of %s: %w", strings.Join(roots, ", "), err)
	}
	return roots, stopped, nil
}

func stopWithWatch(serverDir string) (stopped bool, err error) {
	if err := stopWatch(serverDir); err != nil {
		return false, err
	}
	pid := runningPID(serverDir, pidFileName)
	if pid == 0 {
		return false, nil
	}
	if err := terminate(pid); err != nil {
		return false, fmt.Errorf("stop server %d: %w", pid, err)
	}
	if err := waitForExit(serverDir); err != nil {
		return false, err
	}
	return true, nil
}

// runningPID returns 0 if the process ID in the file is of an ended or an unrelated process. The
// server and the watch process have serverDir in their arguments.
func runningPID(serverDir, name string) int {
	content, err := os.ReadFile(filepath.Join(serverDir, name))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(string(content))
	if err != nil {
		return 0
	}
	arguments, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	// Only the key, because ps can escape the other characters of the path.
	if err != nil || !strings.Contains(string(arguments), filepath.Base(serverDir)) {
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

func lockWatch(serverDir string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(serverDir, watchLockName), how)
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
func stopWatch(serverDir string) error {
	for deadline := time.Now().Add(stopTimeout); ; time.Sleep(pollInterval) {
		lock, err := lockWatch(serverDir, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock.Close()
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		// Read again in each round, because a client that is already connected can start the next one.
		pid := runningPID(serverDir, watchLockName)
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
