package server

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// An older binary kept the state of the server in the cache folder of the root. This file moves such
// a folder to the current files. It can go away when no such folder is in use.

// The log is the mark of an older folder, so migrateLegacy deletes it last.
const legacyMark = "server.log"

// The files of the server, and `r-jars`, which had one path for all variants.
var legacyNames = []string{"r-jars", "port", "pid", "clients", "watch.lock", "watch.log", "watcher-checked", "system", ".app.lock"}

// The older binary read the index folder from this line of the log of kotlin-lsp:
// `Index directory: <index folder>/index/kotlin-server`.
const (
	legacyIndexPrefix = "Index directory: "
	legacyIndexSuffix = "/index/kotlin-server"
)

// IsLegacy reports whether cacheDir is still in the form of an older binary.
func IsLegacy(cacheDir string) bool {
	return exists(filepath.Join(cacheDir, legacyMark))
}

// migrateLegacy stops the old server and keeps the index folder of the root. The caller holds the
// lock of cacheDir, which was the start lock of the older binary.
func migrateLegacy(cacheDir string) error {
	if !IsLegacy(cacheDir) {
		return nil
	}
	if _, err := stopWithWatch(cacheDir); err != nil {
		return fmt.Errorf("stop the server of an older version in %s: %w", cacheDir, err)
	}
	if indexDir, found := legacyIndexDir(cacheDir); found {
		if err := writeRecord(cacheDir, indexFileName, indexDir); err != nil {
			return err
		}
	}
	for _, name := range append(legacyNames, legacyMark) {
		if err := os.RemoveAll(filepath.Join(cacheDir, name)); err != nil {
			return fmt.Errorf("remove the old file %s of %s: %w", name, cacheDir, err)
		}
	}
	return nil
}

// stopLegacy returns the root whose old server it stopped, or "".
func stopLegacy(cacheDir string) (string, error) {
	rootPath, err := os.ReadFile(filepath.Join(cacheDir, rootFileName))
	if err != nil || !IsLegacy(cacheDir) {
		return "", nil
	}
	lock, err := lockFolder(cacheDir)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	stopped, err := stopWithWatch(cacheDir)
	if err != nil {
		return "", fmt.Errorf("root %s: %w", rootPath, err)
	}
	if !stopped {
		return "", nil
	}
	return string(rootPath), nil
}

// legacyRuns reports whether a server of an older binary runs for cacheDir.
func legacyRuns(cacheDir string) bool {
	return IsLegacy(cacheDir) && runs(cacheDir)
}

func legacyIndexDir(cacheDir string) (string, bool) {
	file, err := os.Open(filepath.Join(cacheDir, legacyMark))
	if err != nil {
		return "", false
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadString('\n')
		if _, path, found := strings.Cut(line, legacyIndexPrefix); found {
			// A line that the server still writes has no suffix yet.
			if indexDir, found := strings.CutSuffix(strings.TrimSpace(path), legacyIndexSuffix); found {
				return indexDir, true
			}
		}
		if err != nil {
			return "", false
		}
	}
}
