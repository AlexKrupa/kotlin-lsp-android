package server

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	initscript "github.com/AlexKrupa/kotlin-lsp-android/gradle"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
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

// StartWatch starts Watch in a background process that outlives the client.
func StartWatch(cacheDir string, idleStop time.Duration) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find own executable: %w", err)
	}
	logPath := filepath.Join(cacheDir, "watch.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open watch log %s: %w", logPath, err)
	}
	defer log.Close()
	child := exec.Command(executable, "watch", cacheDir, idleStop.String())
	child.Stdout = log
	child.Stderr = log
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		return fmt.Errorf("start watch process %s: %w", executable, err)
	}
	return child.Process.Release()
}

// Watch stops the server of cacheDir after idleStop with no client, or with no client and no root,
// and writes the init script again when it is missing. At its start, it removes the caches of roots
// that no longer exist and the unused kotlin-lsp indexes. If another Watch runs for cacheDir, it
// returns at once.
func Watch(cacheDir string, idleStop time.Duration) error {
	watchLock, err := lockfile.Lock(filepath.Join(cacheDir, "watch.lock"), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer watchLock.Close()
	// In a goroutine, so that the restore of the init script does not wait for large removals.
	go removeStale(filepath.Dir(cacheDir), workspacesDir())

	lastClientTime := time.Now()
	idleCheck := time.NewTicker(watchInterval)
	defer idleCheck.Stop()
	restore := time.NewTicker(restoreInterval)
	defer restore.Stop()
	for {
		select {
		case <-restore.C:
			if err := initscript.Restore(cacheDir); err != nil {
				fmt.Fprintf(os.Stderr, "kotlin-lsp-android: restore init script: %v\n", err)
			}
		case <-idleCheck.C:
			stopped, err := stopIfIdle(cacheDir, idleStop, &lastClientTime)
			if err != nil {
				return err
			}
			if stopped {
				removeIfStale(cacheDir)
				return nil
			}
		}
	}
}

// stopIfIdle holds the start lock, so that no client connects during the check and the stop.
func stopIfIdle(cacheDir string, idleStop time.Duration, lastClientTime *time.Time) (stopped bool, err error) {
	lock, err := lockStart(cacheDir)
	if err != nil {
		return false, err
	}
	defer lock.Close()

	// A connection for the check would add lines to the server log.
	if !Runs(cacheDir) {
		return true, nil
	}
	clients, err := lockClients(cacheDir, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		*lastClientTime = time.Now()
		return false, nil
	}
	if err != nil {
		return false, err
	}
	clients.Close()
	if time.Since(*lastClientTime) < idleStop && !cacheRootGone(cacheDir) {
		return false, nil
	}
	if err := Stop(cacheDir); err != nil {
		return false, fmt.Errorf("stop idle server of %s: %w", cacheDir, err)
	}
	return true, nil
}

// Runs reports whether the server process of cacheDir runs.
func Runs(cacheDir string) bool {
	content, err := os.ReadFile(filepath.Join(cacheDir, "pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}
