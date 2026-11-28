package seed

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
)

func TestMain(m *testing.M) {
	binDir, err := os.MkdirTemp("", "fakeserver")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary := filepath.Join(binDir, "fakeserver")
	build := exec.Command("go", "build", "-o", binary, "../server/testdata/fakeserver")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fake server:", err)
		os.Exit(1)
	}
	os.Setenv("KOTLIN_LSP_SERVER", binary)
	code := m.Run()
	os.RemoveAll(binDir)
	os.Exit(code)
}

// tempDir has no symlink in its path, because git prints the real path of a worktree.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func newWorktrees(t *testing.T) (mainRoot, linkedRoot string) {
	t.Helper()
	base := tempDir(t)
	t.Setenv("KOTLIN_LSP_CACHE", filepath.Join(base, "cache"))
	// The user configuration can start an fsmonitor daemon for each repo.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	mainRoot = filepath.Join(base, "main")
	linkedRoot = filepath.Join(base, "linked")
	if err := os.Mkdir(mainRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, mainRoot, "init", "-q", "-b", "main")
	git(t, mainRoot, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	git(t, mainRoot, "worktree", "add", "-q", "-b", "linked", linkedRoot)
	return mainRoot, linkedRoot
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fillMainCache writes a cache folder for mainRoot and an index folder that its server.log names.
// It returns the index folder.
func fillMainCache(t *testing.T, mainRoot string) string {
	t.Helper()
	mainCache := root.CacheDir(mainRoot)
	paths := fmt.Sprintf(`{"sources":"%s/library-sources/java-sources/a","module":"%s/app"}`, mainCache, mainRoot)
	writeFile(t, filepath.Join(mainCache, "library-sources", "workspace.json"), paths)
	writeFile(t, filepath.Join(mainCache, "library-sources", "gradle-scripts.json"), paths)
	writeFile(t, filepath.Join(mainCache, "variants.json"), `{"modules":{}}`)
	writeFile(t, filepath.Join(mainCache, "variant"), "demoDebug\n")
	writeFile(t, filepath.Join(mainCache, "r-jars", "app.jar"), "jar")
	mainIndex := filepath.Join(filepath.Dir(mainCache), "jetbrains", "workspaces", "main-key")
	rocks := filepath.Join(mainIndex, "index", "kotlin-server", "rocks", "v241")
	writeFile(t, filepath.Join(rocks, "000001.sst"), "sst")
	writeFile(t, filepath.Join(rocks, "LOCK"), "")
	writeFile(t, filepath.Join(mainCache, "server.log"), "INFO - #c.i.l.s.w.LsWorkspaceKt - Index directory: "+mainIndex+"/index/kotlin-server\n")
	return mainIndex
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(content)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func run(t *testing.T, rootPath string) (Result, string) {
	t.Helper()
	cacheDir := root.CacheDir(rootPath)
	t.Cleanup(func() {
		if err := server.Stop(cacheDir); err != nil {
			t.Error(err)
		}
	})
	return Run(rootPath, cacheDir, os.Environ()), cacheDir
}

func TestRunCopiesCacheAndIndexOfMainWorktree(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	mainIndex := fillMainCache(t, mainRoot)
	mainCache := root.CacheDir(mainRoot)

	result, cacheDir := run(t, linkedRoot)

	if !result.CacheComplete || !strings.HasPrefix(result.ClonedIndex, cacheDir+"/") {
		t.Fatalf("Run = %+v, want a complete cache and an index under %s", result, cacheDir)
	}
	for _, name := range []string{"workspace.json", "gradle-scripts.json"} {
		content := readFile(t, filepath.Join(cacheDir, "library-sources", name))
		for _, want := range []string{cacheDir + "/library-sources/java-sources/a", linkedRoot + "/app"} {
			if !strings.Contains(content, want) {
				t.Fatalf("%s = %s, want %s in it", name, content, want)
			}
		}
		for _, old := range []string{mainCache, mainRoot} {
			if strings.Contains(content, old) {
				t.Fatalf("%s = %s, want no %s in it", name, content, old)
			}
		}
	}
	for _, name := range []string{"variants.json", "variant", "r-jars/app.jar"} {
		if !exists(filepath.Join(cacheDir, name)) {
			t.Fatalf("%s is not copied", name)
		}
	}
	rocks := filepath.Join(result.ClonedIndex, "index", "kotlin-server", "rocks", "v241")
	if !exists(filepath.Join(rocks, "000001.sst")) || exists(filepath.Join(rocks, "LOCK")) {
		t.Fatalf("index clone %s has no 000001.sst or still has LOCK", rocks)
	}
	if !exists(filepath.Join(mainIndex, "index", "kotlin-server", "rocks", "v241", "LOCK")) {
		t.Fatal("the LOCK of the main index is gone")
	}
	if starts := strings.Count(readFile(t, filepath.Join(cacheDir, "starts")), "\n"); starts != 1 {
		t.Fatalf("server starts = %d, want 1", starts)
	}
}

func TestRunSkipsMainWorktree(t *testing.T) {
	mainRoot, _ := newWorktrees(t)
	fillMainCache(t, mainRoot)

	result, cacheDir := run(t, mainRoot)

	if result != (Result{}) {
		t.Fatalf("Run = %+v, want an empty result", result)
	}
	for _, name := range []string{"starts", "workspaces"} {
		if exists(filepath.Join(cacheDir, name)) {
			t.Fatalf("%s exists after Run on the main worktree", name)
		}
	}
}

func TestRunSkipsMainWithoutCache(t *testing.T) {
	_, linkedRoot := newWorktrees(t)

	result, cacheDir := run(t, linkedRoot)

	if result != (Result{}) {
		t.Fatalf("Run = %+v, want an empty result", result)
	}
	if exists(filepath.Join(cacheDir, "library-sources")) {
		t.Fatal("library-sources exists with no main cache")
	}
}

func TestRunSkipsFolderOutsideGit(t *testing.T) {
	t.Setenv("KOTLIN_LSP_CACHE", tempDir(t))

	result, _ := run(t, tempDir(t))

	if result != (Result{}) {
		t.Fatalf("Run = %+v, want an empty result", result)
	}
}

func TestRunCopiesCacheOnlyWithoutIndexLine(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	fillMainCache(t, mainRoot)
	writeFile(t, filepath.Join(root.CacheDir(mainRoot), "server.log"), "INFO - no index line\n")

	result, cacheDir := run(t, linkedRoot)

	if result != (Result{CacheComplete: true}) {
		t.Fatalf("Run = %+v, want a complete cache and no index", result)
	}
	if exists(filepath.Join(cacheDir, "starts")) {
		t.Fatal("the server started with no main index")
	}
}

func TestRunCopiesCacheOnlyWithoutIndexFolder(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	if err := os.RemoveAll(fillMainCache(t, mainRoot)); err != nil {
		t.Fatal(err)
	}

	result, cacheDir := run(t, linkedRoot)

	if result != (Result{CacheComplete: true}) {
		t.Fatalf("Run = %+v, want a complete cache and no index", result)
	}
	if exists(filepath.Join(cacheDir, "starts")) {
		t.Fatal("the server started with no main index")
	}
}

func TestRunUsesSameSubfolderOfMainWorktree(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	mainAndroid := filepath.Join(mainRoot, "android")
	linkedAndroid := filepath.Join(linkedRoot, "android")
	fillMainCache(t, mainAndroid)
	if err := os.Mkdir(linkedAndroid, 0o755); err != nil {
		t.Fatal(err)
	}

	mainCache, found := MainCache(linkedAndroid)

	if !found || mainCache != root.CacheDir(mainAndroid) {
		t.Fatalf("MainCache = %s, %v, want %s, true", mainCache, found, root.CacheDir(mainAndroid))
	}
}
