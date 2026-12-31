package sources

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	initscript "github.com/AlexKrupa/kotlin-lsp-android/gradle"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/environment"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/rclass"
)

func Exists(cacheDir string) bool {
	return exists(WorkspaceFile(cacheDir))
}

// WorkspaceFile is the file of the json project. kotlin-lsp imports the workspace again when it
// changes.
func WorkspaceFile(cacheDir string) string {
	return filepath.Join(cacheDir, "library-sources", "workspace.json")
}

// UseNextWorkspace replaces workspace.json with the new file of the last server import. A call during an
// import makes kotlin-lsp cancel it and run Gradle again.
func UseNextWorkspace(cacheDir string) error {
	workspaceFile := WorkspaceFile(cacheDir)
	err := os.Rename(filepath.Join(filepath.Dir(workspaceFile), "workspace-next.json"), workspaceFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// ModuleListFile has the resource folders of the Android modules.
func ModuleListFile(cacheDir string) string {
	return filepath.Join(cacheDir, "library-sources", "modules.json")
}

func RClassWriter(cacheDir string) *rclass.Writer {
	return rclass.NewWriter(ModuleListFile(cacheDir), filepath.Join(cacheDir, "r-src"))
}

// PrepareMissing deletes old jars, so no server can use cacheDir during the call.
func PrepareMissing(root, cacheDir string, read properties.Properties) error {
	removeErr := removeOldRClasses(cacheDir)
	if Exists(cacheDir) && exists(ModuleListFile(cacheDir)) && HasSelection(cacheDir, read) {
		return errors.Join(removeErr, writeRClasses(cacheDir))
	}
	return errors.Join(removeErr, Prepare(root, cacheDir, read))
}

// After a failed run, Prepare writes the R classes from the last module list.
func Prepare(root, cacheDir string, read properties.Properties) error {
	return errors.Join(runTask(root, cacheDir, read, "lspLibrarySources"), writeRClasses(cacheDir))
}

func writeRClasses(cacheDir string) error {
	if !exists(ModuleListFile(cacheDir)) {
		return nil
	}
	return RClassWriter(cacheDir).WriteAll()
}

// Only an older version of the binary uses `r-jars`.
func removeOldRClasses(cacheDir string) error {
	errs := []error{os.RemoveAll(filepath.Join(cacheDir, "r-jars"))}
	folder := filepath.Join(cacheDir, "library-sources", "r-classes")
	current, err := os.ReadFile(filepath.Join(folder, "current.txt"))
	if err != nil {
		return errors.Join(errs...)
	}
	jars, _ := filepath.Glob(filepath.Join(folder, "*.jar"))
	for _, jar := range jars {
		if filepath.Base(jar) != string(current) {
			errs = append(errs, os.Remove(jar))
		}
	}
	return errors.Join(errs...)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// runTask uses a copy of the init script in cacheDir, because the server deletes its own copy after
// each import. Gradle writes to stderr, because stdout is the LSP channel.
func runTask(root, cacheDir string, read properties.Properties, task string) error {
	scriptPath, err := initscript.Write(cacheDir)
	if err != nil {
		return err
	}
	gradlew := filepath.Join(root, "gradlew")
	if _, err := os.Stat(gradlew); err != nil {
		return fmt.Errorf("no gradlew in %s: %w", root, err)
	}
	command := exec.Command(gradlew, "-q", "-I", scriptPath, task)
	command.Dir = root
	command.Env = environment.Gradle(cacheDir, read)
	command.Stdout = os.Stderr
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("run %s %s in %s: %w", gradlew, task, root, err)
	}
	return nil
}

// Projects gives the projects of the initialize request with the settings of the worktree. The json
// project has no content without a workspace.json.
func Projects(root, cacheDir string, read properties.Properties) []lsp.Project {
	projects := []lsp.Project{{
		Type:     "gradle",
		Path:     lsp.FileURI(root),
		Env:      environment.Worktree(cacheDir, read),
		JavaHome: read.JavaHome,
	}}
	if !Exists(cacheDir) {
		return projects
	}
	return append(projects, lsp.Project{Type: "json", Path: lsp.FileURI(filepath.Join(cacheDir, "library-sources"))})
}
