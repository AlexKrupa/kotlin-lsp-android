package server

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	initscript "github.com/AlexKrupa/kotlin-lsp-android/gradle"
)

// These are variables so that tests can make them shorter.
var (
	watchInterval = time.Minute
	// kotlin-lsp deletes its init scripts after each import. The next import can start 0.5 s after a
	// build script change.
	restoreInterval = 200 * time.Millisecond
)

// workspacesDir is the folder where kotlin-lsp keeps its indexes, or "" for no removal of unused
// indexes. Tests replace it.
var workspacesDir = func() string {
	// The cache folders of the default cache root also refer to the folder, but the sweep sees only
	// the folders of the override.
	if os.Getenv("KOTLIN_LSP_CACHE") != "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Caches", "JetBrains", "IntelliJServer", "workspaces")
}

func startWatch(serverDir string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find own executable: %w", err)
	}
	logPath := filepath.Join(serverDir, "watch.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open watch log %s: %w", logPath, err)
	}
	defer log.Close()
	child := exec.Command(executable, "watch", serverDir)
	child.Stdout = log
	child.Stderr = log
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		return fmt.Errorf("start watch process %s: %w", executable, err)
	}
	return child.Process.Release()
}

// Watch stops the server of serverDir after its idle-stop time with no client, or with no client and
// no root, and writes the init script again when it is missing. At its start and its end, it removes
// the caches of roots that no longer exist and the unused server folders. At its start, it also
// removes the unused kotlin-lsp indexes. If another Watch runs for serverDir, it returns at once.
func Watch(serverDir string) error {
	watchLock, err := lockWatch(serverDir, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer watchLock.Close()
	if err := writeWatchPID(watchLock); err != nil {
		return err
	}
	idleStop, err := readIdleStop(serverDir)
	if err != nil {
		return err
	}
	cacheRoot := filepath.Dir(filepath.Dir(serverDir))
	// In a goroutine, so that the restore of the init script does not wait for large removals.
	go removeStale(cacheRoot, workspacesDir())

	lastClientTime := time.Now()
	idleCheck := time.NewTicker(watchInterval)
	defer idleCheck.Stop()
	restore := time.NewTicker(restoreInterval)
	defer restore.Stop()
	for {
		select {
		case <-restore.C:
			if err := initscript.Restore(serverDir); err != nil {
				fmt.Fprintf(os.Stderr, "kotlin-lsp-android: restore init script: %v\n", err)
			}
		case <-idleCheck.C:
			stopped, err := stopIfIdle(serverDir, idleStop, &lastClientTime)
			if err != nil {
				return err
			}
			if stopped {
				// Before the removal, so that the watch process of a new server can take the lock.
				watchLock.Close()
				removeStale(cacheRoot, "")
				return nil
			}
		}
	}
}

// stopIfIdle holds the start lock, so that no client connects during the check and the stop.
func stopIfIdle(serverDir string, idleStop time.Duration, lastClientTime *time.Time) (stopped bool, err error) {
	lock, err := lockFolder(serverDir)
	if err != nil {
		return false, err
	}
	defer lock.Close()

	// A connection for the check would add lines to the server log.
	if !runs(serverDir) {
		return true, nil
	}
	clients, err := lockClients(serverDir, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		*lastClientTime = time.Now()
		return false, nil
	}
	if err != nil {
		return false, err
	}
	clients.Close()
	if time.Since(*lastClientTime) < idleStop && !rootsGone(serverDir) {
		return false, nil
	}
	if err := stop(serverDir); err != nil {
		return false, fmt.Errorf("stop idle server of %s: %w", serverDir, err)
	}
	return true, nil
}

func readIdleStop(serverDir string) (time.Duration, error) {
	path := filepath.Join(serverDir, idleStopFileName)
	content, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", path, err)
	}
	idleStop, err := time.ParseDuration(string(content))
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", path, err)
	}
	return idleStop, nil
}
