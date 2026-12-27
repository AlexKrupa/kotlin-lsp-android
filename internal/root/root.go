package root

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

var settingsMarkers = []string{"settings.gradle.kts", "settings.gradle"}

var buildMarkers = []string{"build.gradle.kts", "build.gradle"}

// Find returns the outermost settings folder of the git repo, so that an included build shares the
// server of the build that includes it.
func Find(dir string) (string, error) {
	if settingsDir, found := findSettings(dir); found {
		return settingsDir, nil
	}
	for _, marker := range buildMarkers {
		for current := dir; ; current = filepath.Dir(current) {
			if exists(filepath.Join(current, marker)) {
				return current, nil
			}
			if filepath.Dir(current) == current {
				break
			}
		}
	}
	markers := append(slices.Clone(settingsMarkers), buildMarkers...)
	return "", fmt.Errorf("no Gradle root found from %s: none of %v exists in it or its parents", dir, markers)
}

func findSettings(dir string) (string, bool) {
	var nearest, outermost string
	for current := dir; ; current = filepath.Dir(current) {
		if slices.ContainsFunc(settingsMarkers, func(marker string) bool { return exists(filepath.Join(current, marker)) }) {
			nearest = cmp.Or(nearest, current)
			outermost = current
		}
		if exists(filepath.Join(current, ".git")) {
			return outermost, outermost != ""
		}
		if filepath.Dir(current) == current {
			// Outside a git repo, an outer settings file can belong to another build.
			return nearest, nearest != ""
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func key(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])[:12]
}

func CacheRoot() string {
	if override := os.Getenv("KOTLIN_LSP_CACHE"); override != "" {
		return override
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "kotlin-lsp")
	}
	return filepath.Join(home, ".cache", "kotlin-lsp")
}

func CacheDir(root string) string {
	return filepath.Join(CacheRoot(), key(root))
}

const ServersName = "servers"

// ServerDir returns the folder of a server. path is the Gradle root for a server of one root, or the
// git common folder for a shared server.
func ServerDir(path string) string {
	return filepath.Join(CacheRoot(), ServersName, key(path))
}

// SharedServerDir returns the folder of the server that all Gradle roots of a git repo use, with its
// linked worktrees. A submodule is a repo of its own. Outside git, it is the ServerDir of the root.
func SharedServerDir(root string) string {
	output, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ServerDir(root)
	}
	return ServerDir(strings.TrimSuffix(string(output), "\n"))
}
