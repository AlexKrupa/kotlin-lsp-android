// Package properties reads the settings of a root from optional files.
package properties

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

const FileName = ".kotlin-lsp.properties"

type Properties struct {
	// SharedServer means that the root uses one server with the other roots of its git repo.
	SharedServer bool
	// Heap is the maximum heap size of the server in the format of -Xmx, for example 6g.
	Heap string
	// JavaHome is the JDK of Gradle: the java-home key, or else the JAVA_HOME variable. Without
	// the key, the JDK depends on the environment of the client.
	JavaHome string
	// IdleStop is the time with no client before the server stops.
	IdleStop time.Duration
	// AllVariants means that the import configures all Android variants, and not only the ones that
	// the LSP uses.
	AllVariants bool
}

const defaultIdleStop = time.Hour

var heapPattern = regexp.MustCompile(`^[0-9]+[kKmMgG]?$`)

// Read merges the file of the main checkout with the file of the root. A key in the file of the root
// wins.
func Read(rootPath string) (Properties, error) {
	read := Properties{SharedServer: true, JavaHome: os.Getenv("JAVA_HOME"), IdleStop: defaultIdleStop}
	if mainRoot, found := root.MainRoot(rootPath); found {
		if err := read.add(filepath.Join(mainRoot, FileName)); err != nil {
			return Properties{}, err
		}
	}
	if err := read.add(filepath.Join(rootPath, FileName)); err != nil {
		return Properties{}, err
	}
	return read, nil
}

func (read *Properties) add(path string) error {
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}

	for lineIndex, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !found {
			return fmt.Errorf("%s:%d: %q has no =", path, lineIndex+1, key)
		}
		switch key {
		case "shared-server":
			if value != "true" && value != "false" {
				return fmt.Errorf("%s:%d: shared-server %q is not true or false", path, lineIndex+1, value)
			}
			read.SharedServer = value == "true"
		case "heap":
			if !heapPattern.MatchString(value) {
				return fmt.Errorf("%s:%d: heap %q is not a size like 6g or 4096m", path, lineIndex+1, value)
			}
			read.Heap = value
		case "java-home":
			// kotlin-lsp uses the JDK with no check.
			if _, err := os.Stat(filepath.Join(value, "bin", "java")); err != nil {
				return fmt.Errorf("%s:%d: java-home %q has no bin/java", path, lineIndex+1, value)
			}
			read.JavaHome = value
		case "idle-stop":
			idleStop, err := time.ParseDuration(value)
			if err != nil || idleStop <= 0 {
				return fmt.Errorf("%s:%d: idle-stop %q is not a duration greater than 0, like 30m or 2h", path, lineIndex+1, value)
			}
			read.IdleStop = idleStop
		case "all-variants":
			if value != "true" && value != "false" {
				return fmt.Errorf("%s:%d: all-variants %q is not true or false", path, lineIndex+1, value)
			}
			read.AllVariants = value == "true"
		default:
			return fmt.Errorf("%s:%d: unknown key %q, the known keys are shared-server, heap, java-home, idle-stop, and all-variants", path, lineIndex+1, key)
		}
	}
	return nil
}
