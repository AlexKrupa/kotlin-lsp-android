package sources

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	initscript "github.com/AlexKrupa/kotlin-lsp-android/gradle"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/environment"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
)

func Exists(cacheDir string) bool {
	_, err := os.Stat(WorkspaceFile(cacheDir))
	return err == nil
}

// WorkspaceFile is the file of the json project. kotlin-lsp imports the workspace again when it
// changes.
func WorkspaceFile(cacheDir string) string {
	return filepath.Join(cacheDir, "library-sources", "workspace.json")
}

// PrepareMissing runs the init script only for the files that cacheDir does not have.
func PrepareMissing(root, cacheDir, javaHome string) error {
	if !Exists(cacheDir) {
		return Prepare(root, cacheDir, javaHome)
	}
	if _, err := os.Stat(rClassJarsDir(cacheDir)); errors.Is(err, fs.ErrNotExist) {
		return buildRClassJars(root, cacheDir, javaHome)
	}
	return nil
}

// Prepare runs the init script before the server starts, so that its first import finds the
// library sources and the R jars. The R jars get a separate run, because a missing library fails
// their task graph. Gradle writes to stderr, because stdout is the LSP channel.
func Prepare(root, cacheDir, javaHome string) error {
	return errors.Join(
		runTask(root, cacheDir, javaHome, "lspLibrarySources"),
		buildRClassJars(root, cacheDir, javaHome),
	)
}

// buildRClassJars creates the folder before the run, so that PrepareMissing does not repeat a failed
// run at each start. A failed run is no error: only R stays unresolved, and Gradle shows the cause on
// stderr. With --continue, a failed module does not stop the jars of the other modules.
func buildRClassJars(root, cacheDir, javaHome string) error {
	if err := os.MkdirAll(rClassJarsDir(cacheDir), 0o755); err != nil {
		return fmt.Errorf("create the folder of the R jars: %w", err)
	}
	_ = runTask(root, cacheDir, javaHome, "lspRClassJars", "--continue")
	return nil
}

func rClassJarsDir(cacheDir string) string {
	return filepath.Join(cacheDir, "r-jars")
}

// runTask uses a copy of the init script in cacheDir, because the server deletes its own copy after
// each import.
func runTask(root, cacheDir, javaHome string, arguments ...string) error {
	scriptPath, err := initscript.Write(cacheDir)
	if err != nil {
		return err
	}
	gradlew := filepath.Join(root, "gradlew")
	if _, err := os.Stat(gradlew); err != nil {
		return fmt.Errorf("no gradlew in %s: %w", root, err)
	}
	command := exec.Command(gradlew, append([]string{"-q", "-I", scriptPath}, arguments...)...)
	command.Dir = root
	command.Env = environment.Gradle(cacheDir, javaHome)
	command.Stdout = os.Stderr
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("run %s %s in %s: %w", gradlew, strings.Join(arguments, " "), root, err)
	}
	return nil
}

// Projects gives the projects of the initialize request with the settings of the worktree. The json
// project has no content without a workspace.json.
func Projects(root, cacheDir, javaHome string) []lsp.Project {
	projects := []lsp.Project{{
		Type:     "gradle",
		Path:     fileURI(root),
		Env:      environment.Worktree(cacheDir, javaHome),
		JavaHome: javaHome,
	}}
	if !Exists(cacheDir) {
		return projects
	}
	return append(projects, lsp.Project{Type: "json", Path: fileURI(filepath.Join(cacheDir, "library-sources"))})
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}
