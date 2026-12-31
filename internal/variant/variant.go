package variant

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/warmup"
)

func List(cacheDir string) ([]string, error) {
	path := filepath.Join(cacheDir, "variants.json")
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: the init script has not run: %w", path, err)
	}
	var file struct {
		Modules map[string][]string `json:"modules"`
	}
	if err := json.Unmarshal(content, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var names []string
	for _, moduleNames := range file.Modules {
		names = append(names, moduleNames...)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// Set saves the variant and selects the variants of all modules for it.
func Set(rootPath, name string) error {
	names, err := List(root.CacheDir(rootPath))
	if err != nil {
		return err
	}
	read, err := properties.Read(rootPath)
	if err != nil {
		return err
	}
	if !slices.Contains(names, name) {
		return fmt.Errorf("unknown variant %q, known variants: %s", name, strings.Join(names, ", "))
	}
	// A client that starts now waits until the R classes of the new variant exist.
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		return err
	}
	defer worktree.Close()
	variantPath := filepath.Join(worktree.CacheDir, "variant")
	if err := os.WriteFile(variantPath, []byte(name+"\n"), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", variantPath, err)
	}
	return selectVariants(worktree, read)
}

// Refresh selects the variants again if an import found that the selection is old.
func Refresh(rootPath string) error {
	if !sources.HasOldSelection(root.CacheDir(rootPath)) {
		return nil
	}
	read, err := properties.Read(rootPath)
	if err != nil {
		return err
	}
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		return err
	}
	defer worktree.Close()
	// Another process can select the variants during the wait for the worktree.
	if !sources.HasOldSelection(worktree.CacheDir) {
		return nil
	}
	return selectVariants(worktree, read)
}

// selectVariants runs Gradle for the selection. If the server of the last client runs, a short client
// gives it the new selection, also after a failed Gradle run. The other clients of the root stay
// connected and get the new selection from the import of the short client.
func selectVariants(worktree *server.Worktree, read properties.Properties) error {
	rootPath := worktree.Root
	prepareErr := sources.Prepare(rootPath, worktree.CacheDir, read)
	if !server.Opened(worktree.CacheDir) {
		return prepareErr
	}
	client, err := worktree.Connect(read)
	if err != nil {
		return errors.Join(prepareErr, err)
	}
	// The server can stop just before Connect, which then starts a new one.
	if err := client.StartWatch(); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: idle stop: %v\n", err)
	}
	workspace := lsp.Workspace{Root: rootPath, Projects: sources.Projects(rootPath, worktree.CacheDir, read)}
	// Other clients of the root can start during the import.
	worktree.Close()
	if client.StartsImport {
		return errors.Join(prepareErr, warmup.Import(client, workspace))
	}
	if err := warmup.Run(client, workspace); err != nil {
		return errors.Join(prepareErr, err)
	}
	// The result of the last import, which had the same settings.
	_, importErr := client.ImportEnded(time.Time{})
	return errors.Join(prepareErr, importErr)
}
