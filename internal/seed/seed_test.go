package seed

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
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

// fillMainCache writes a cache folder for mainRoot with the record of an index folder.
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
	writeFile(t, filepath.Join(mainCache, "index"), mainIndex)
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

func cloneIndexOf(t *testing.T, rootPath string) string {
	t.Helper()
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()
	return CloneIndex(worktree, properties.Properties{})
}

func TestCopyCacheReplacesPathsOfMainWorktree(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	fillMainCache(t, mainRoot)
	mainCache, cacheDir := root.CacheDir(mainRoot), root.CacheDir(linkedRoot)

	if !CopyCache(linkedRoot, cacheDir) {
		t.Fatal("CopyCache = false, want a copy")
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
	if exists(filepath.Join(cacheDir, "index")) {
		t.Fatal("the record of the main index is copied")
	}
}

func TestCopyCacheSkipsRClassJarsOfOldFolder(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	fillMainCache(t, mainRoot)
	writeFile(t, filepath.Join(root.CacheDir(mainRoot), "server.log"), "")
	cacheDir := root.CacheDir(linkedRoot)

	if !CopyCache(linkedRoot, cacheDir) {
		t.Fatal("CopyCache = false, want a copy")
	}

	if exists(filepath.Join(cacheDir, "r-jars")) || !exists(filepath.Join(cacheDir, "variants.json")) {
		t.Fatal("the copy has the r-jars of an old folder, or no variants.json")
	}
}

func TestCopyCacheSkipsRootWithNoMainCache(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	for name, rootPath := range map[string]string{
		"no main cache":   linkedRoot,
		"outside git":     tempDir(t),
		"a main worktree": mainRoot,
	} {
		cacheDir := root.CacheDir(rootPath)
		if CopyCache(rootPath, cacheDir) || exists(filepath.Join(cacheDir, "library-sources")) {
			t.Errorf("%s: CopyCache made a copy, want none", name)
		}
	}
}

func TestCloneIndexFillsIndexFolder(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	mainIndex := fillMainCache(t, mainRoot)

	clonedIndex := cloneIndexOf(t, linkedRoot)

	if recorded, _ := server.RecordedIndexDir(root.CacheDir(linkedRoot)); clonedIndex == "" || clonedIndex != recorded {
		t.Fatalf("CloneIndex = %q, want the recorded index folder %q", clonedIndex, recorded)
	}
	rocks := filepath.Join(clonedIndex, "index", "kotlin-server", "rocks", "v241")
	if !exists(filepath.Join(rocks, "000001.sst")) || exists(filepath.Join(rocks, "LOCK")) {
		t.Fatalf("index clone %s has no 000001.sst or still has LOCK", rocks)
	}
	if !exists(filepath.Join(mainIndex, "index", "kotlin-server", "rocks", "v241", "LOCK")) {
		t.Fatal("the LOCK of the main index is gone")
	}
	if server.Opened(root.CacheDir(linkedRoot)) {
		t.Fatal("the server still runs after CloneIndex")
	}
}

func TestCloneIndexStartsNoServerWithoutMainIndex(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	if err := os.RemoveAll(fillMainCache(t, mainRoot)); err != nil {
		t.Fatal(err)
	}

	clonedIndex := cloneIndexOf(t, linkedRoot)

	if clonedIndex != "" || exists(root.ServerDir(linkedRoot)) {
		t.Fatalf("CloneIndex = %q, server folder exists: %v, want no index and no server", clonedIndex, exists(root.ServerDir(linkedRoot)))
	}
}

func TestMainCacheUsesSameSubfolderOfMainWorktree(t *testing.T) {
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
