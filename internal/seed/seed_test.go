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
	writeFile(t, filepath.Join(mainCache, "variant-selection.json"), "{}")
	writeFile(t, filepath.Join(mainCache, "variant-selection-old"), ":app")
	writeFile(t, filepath.Join(mainCache, "variant"), "demoDebug\n")
	writeFile(t, filepath.Join(mainCache, "library-sources", "modules.json"), paths)
	writeFile(t, filepath.Join(mainCache, "library-sources", "r-classes", "a.jar"), "jar")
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

// connect returns a client whose server stops at the end of the test.
func connect(t *testing.T, rootPath string, read properties.Properties) *server.Client {
	t.Helper()
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()
	client, err := worktree.Connect(read)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		client.Close()
		if _, err := server.StopAll(root.CacheRoot()); err != nil {
			t.Error(err)
		}
	})
	return client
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

	for _, name := range []string{"workspace.json", "gradle-scripts.json", "modules.json"} {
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
	for _, name := range []string{
		"variants.json", "variant", "variant-selection.json", "variant-selection-old", "library-sources/r-classes/a.jar",
	} {
		if !exists(filepath.Join(cacheDir, name)) {
			t.Fatalf("%s is not copied", name)
		}
	}
	if exists(filepath.Join(cacheDir, "index")) {
		t.Fatal("the record of the main index is copied")
	}
}

func TestCopyCacheTakesLibrariesOfLastImport(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	fillMainCache(t, mainRoot)
	writeFile(t, filepath.Join(root.CacheDir(mainRoot), "library-sources", "workspace-next.json"), mainRoot+"/next")
	cacheDir := root.CacheDir(linkedRoot)

	CopyCache(linkedRoot, cacheDir)

	folder := filepath.Join(cacheDir, "library-sources")
	if got := readFile(t, filepath.Join(folder, "workspace.json")); got != linkedRoot+"/next" {
		t.Errorf("workspace.json = %s, want %s/next", got, linkedRoot)
	}
	if exists(filepath.Join(folder, "workspace-next.json")) {
		t.Error("the new worktree has a workspace-next.json")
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

func TestIndexSourceIsMainRootOnlyWithOneServer(t *testing.T) {
	shared, own := properties.Properties{SharedServer: true}, properties.Properties{}
	for _, test := range []struct {
		name  string
		setup func(t *testing.T, mainRoot, linkedRoot, mainIndex string)
		found bool
	}{
		{"no server opened the main index", func(*testing.T, string, string, string) {}, true},
		{"the same server opened the main index", func(t *testing.T, mainRoot, _, _ string) {
			connect(t, mainRoot, shared)
		}, true},
		{"another server opened the main index", func(t *testing.T, mainRoot, _, _ string) {
			connect(t, mainRoot, own)
		}, false},
		{"another server can open the main index later", func(t *testing.T, mainRoot, _, _ string) {
			writeFile(t, filepath.Join(mainRoot, properties.FileName), "shared-server=false\n")
		}, false},
		{"a server of an older binary runs for the main worktree", func(t *testing.T, mainRoot, _, mainIndex string) {
			mainCache := root.CacheDir(mainRoot)
			writeFile(t, filepath.Join(mainCache, "server.log"), "Index directory: "+mainIndex+"/index/kotlin-server\n")
			// Any process with the cache folder in its arguments.
			process := exec.Command("tail", "-f", filepath.Join(mainCache, "server.log"))
			if err := process.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = process.Process.Kill()
				_ = process.Wait()
			})
			writeFile(t, filepath.Join(mainCache, "pid"), fmt.Sprint(process.Process.Pid))
		}, false},
		{"the linked worktree has an index", func(t *testing.T, _, linkedRoot, _ string) {
			writeFile(t, filepath.Join(root.CacheDir(linkedRoot), "index"), "/index")
		}, false},
		{"the main index is gone", func(t *testing.T, _, _, mainIndex string) {
			if err := os.RemoveAll(mainIndex); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			mainRoot, linkedRoot := newWorktrees(t)
			test.setup(t, mainRoot, linkedRoot, fillMainCache(t, mainRoot))
			client := connect(t, linkedRoot, shared)

			source := IndexSource(linkedRoot, root.CacheDir(linkedRoot), client)

			if want := map[bool]string{true: mainRoot}[test.found]; source != want {
				t.Fatalf("IndexSource = %q, want %q", source, want)
			}
		})
	}
}

func TestMainWorktreeUsesServerThatCopiesItsIndex(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	fillMainCache(t, mainRoot)
	client := connect(t, linkedRoot, properties.Properties{SharedServer: true})
	if source := IndexSource(linkedRoot, root.CacheDir(linkedRoot), client); source != mainRoot {
		t.Fatalf("IndexSource = %q, want %s", source, mainRoot)
	}
	if server.Opened(root.CacheDir(mainRoot)) {
		t.Error("Opened = true for the main worktree with no client")
	}

	connect(t, mainRoot, properties.Properties{})

	mainServer, linkedServer := readFile(t, filepath.Join(root.CacheDir(mainRoot), "server")), readFile(t, filepath.Join(root.CacheDir(linkedRoot), "server"))
	if mainServer != linkedServer {
		t.Fatalf("server of the main worktree = %s, want %s, which has its index open", mainServer, linkedServer)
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
