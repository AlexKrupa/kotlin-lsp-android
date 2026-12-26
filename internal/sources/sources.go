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
func PrepareMissing(root, cacheDir, scriptPath string, env []string) error {
	if !Exists(cacheDir) {
		return Prepare(root, cacheDir, scriptPath, env)
	}
	if _, err := os.Stat(rClassJarsDir(cacheDir)); errors.Is(err, fs.ErrNotExist) {
		return buildRClassJars(root, cacheDir, scriptPath, env)
	}
	return nil
}

// Prepare runs the init script before the server starts, so that its first import finds the
// library sources and the R jars. The R jars get a separate run, because a missing library fails
// their task graph. Gradle writes to stderr, because stdout is the LSP channel.
func Prepare(root, cacheDir, scriptPath string, env []string) error {
	return errors.Join(
		runTask(root, scriptPath, env, "lspLibrarySources"),
		buildRClassJars(root, cacheDir, scriptPath, env),
	)
}

// buildRClassJars creates the folder before the run, so that PrepareMissing does not repeat a failed
// run at each start. A failed run is no error: only R stays unresolved, and Gradle shows the cause on
// stderr. With --continue, a failed module does not stop the jars of the other modules.
func buildRClassJars(root, cacheDir, scriptPath string, env []string) error {
	if err := os.MkdirAll(rClassJarsDir(cacheDir), 0o755); err != nil {
		return fmt.Errorf("create the folder of the R jars: %w", err)
	}
	_ = runTask(root, scriptPath, env, "lspRClassJars", "--continue")
	return nil
}

func rClassJarsDir(cacheDir string) string {
	return filepath.Join(cacheDir, "r-jars")
}

func runTask(root, scriptPath string, env []string, arguments ...string) error {
	gradlew := filepath.Join(root, "gradlew")
	if _, err := os.Stat(gradlew); err != nil {
		return fmt.Errorf("no gradlew in %s: %w", root, err)
	}
	command := exec.Command(gradlew, append([]string{"-q", "-I", scriptPath}, arguments...)...)
	command.Dir = root
	command.Env = env
	command.Stdout = os.Stderr
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("run %s %s in %s: %w", gradlew, strings.Join(arguments, " "), root, err)
	}
	return nil
}

// The json project has no content without a workspace.json.
func Projects(root, cacheDir string) []lsp.Project {
	projects := []lsp.Project{{Type: "gradle", Path: fileURI(root)}}
	if !Exists(cacheDir) {
		return projects
	}
	return append(projects, lsp.Project{Type: "json", Path: fileURI(filepath.Join(cacheDir, "library-sources"))})
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}
