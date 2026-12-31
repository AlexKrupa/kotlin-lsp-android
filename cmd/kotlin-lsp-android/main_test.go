package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
)

func TestMain(m *testing.M) {
	// connect starts its own executable, which is the test binary here.
	if len(os.Args) == 3 && (os.Args[1] == "watch" || os.Args[1] == "download") {
		main()
		os.Exit(0)
	}
	binDir, err := os.MkdirTemp("", "fakeserver")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary := filepath.Join(binDir, "fakeserver")
	build := exec.Command("go", "build", "-o", binary, "../../internal/server/testdata/fakeserver")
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

const gradlew = `#!/bin/sh
folder="$KOTLIN_LSP_ANDROID_OUTPUT/library-sources"
mkdir -p "$folder"
echo '{}' > "$folder/workspace.json"
echo run >> "$KOTLIN_LSP_ANDROID_OUTPUT/runs"
echo '{"allVariants": '"${KOTLIN_LSP_ANDROID_ALL_VARIANTS:-false}"'}' > "$KOTLIN_LSP_ANDROID_OUTPUT/variant-selection.json"
rm -f "$KOTLIN_LSP_ANDROID_OUTPUT/variant-selection-old"
echo '{"modules": [{"path": ":app", "main": {"namespace": "com.example", "resourceFolders": ["'"$PWD"'/res"]}}]}' > "$folder/modules.json"
`

func newRepo(t *testing.T) string {
	t.Helper()
	cacheRoot := t.TempDir()
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Cleanup(func() {
		if _, err := server.StopAll(cacheRoot); err != nil {
			t.Error(err)
		}
	})
	rootPath, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mainRoot := filepath.Join(rootPath, "main")
	writeFile(t, filepath.Join(mainRoot, "gradlew"), gradlew)
	writeString(t, mainRoot, "in_main")
	git(t, mainRoot, "init", "-q")
	git(t, mainRoot, "add", "-A")
	git(t, mainRoot, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "init")
	return mainRoot
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	if output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeString(t *testing.T, rootPath, name string) {
	t.Helper()
	writeFile(t, filepath.Join(rootPath, "res", "values", "strings.xml"), fmt.Sprintf(`<resources><string name=%q>A</string></resources>`, name))
}

func connectOnce(t *testing.T, rootPath string) {
	t.Helper()
	client, _, err := connect(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
}

func assertRClassHas(t *testing.T, rootPath, name string) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root.CacheDir(rootPath), "r-src", "~app", "main", "com", "example", "R.java"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), " "+name+" ") {
		t.Errorf("R.java of %s = %s, want the name %s", rootPath, content, name)
	}
}

func TestConnectWritesRClassesBeforeInitialize(t *testing.T) {
	mainRoot := newRepo(t)

	connectOnce(t, mainRoot)

	assertRClassHas(t, mainRoot, "in_main")
}

func TestConnectWritesRClassesOfNewWorktreeWithItsOwnNames(t *testing.T) {
	mainRoot := newRepo(t)
	connectOnce(t, mainRoot)
	linkedRoot := filepath.Join(filepath.Dir(mainRoot), "linked")
	git(t, mainRoot, "worktree", "add", "-q", linkedRoot)
	writeString(t, linkedRoot, "in_linked")
	// With no Gradle run, the module list is a copy of the main one.
	writeFile(t, filepath.Join(linkedRoot, "gradlew"), "#!/bin/sh\nexit 3\n")

	connectOnce(t, linkedRoot)

	assertRClassHas(t, linkedRoot, "in_linked")
	assertRClassHas(t, mainRoot, "in_main")
}

const (
	importSucceeded = `{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"tool":"gradle","status":"SUCCESS"}]}}`
	indexingStarted = `{"jsonrpc":"2.0","method":"$/progress","params":{"token":"t","value":{"kind":"begin","title":"Indexing"}}}`
	indexingEnded   = `{"jsonrpc":"2.0","method":"$/progress","params":{"token":"t","value":{"kind":"end"}}}`
)

// openEditor returns a function that makes the fake server send a message, because it sends each client
// message back.
func openEditor(t *testing.T, rootPath string) (receive func(message string)) {
	t.Helper()
	clientIn, input := io.Pipe()
	ended := make(chan struct{})
	go func() {
		_ = serve(rootPath, clientIn, io.Discard)
		close(ended)
	}()
	t.Cleanup(func() {
		input.Close()
		<-ended
	})
	receive = func(message string) {
		t.Helper()
		if err := lsp.WriteMessage(input, []byte(message)); err != nil {
			t.Fatal(err)
		}
	}
	receive(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	return receive
}

func waitForFile(t *testing.T, path, content string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		read, err := os.ReadFile(path)
		if err == nil && string(read) == content {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %q, %v, want %q", path, read, err, content)
		}
	}
}

func TestServeUsesNewLibrariesAfterIndexing(t *testing.T) {
	mainRoot := newRepo(t)
	receive := openEditor(t, mainRoot)
	folder := filepath.Join(root.CacheDir(mainRoot), "library-sources")
	waitForFile(t, filepath.Join(folder, "workspace.json"), "{}\n")
	writeFile(t, filepath.Join(folder, "workspace-next.json"), "new")

	receive(indexingStarted)
	receive(importSucceeded)

	time.Sleep(1500 * time.Millisecond)
	waitForFile(t, filepath.Join(folder, "workspace.json"), "{}\n")
	receive(indexingEnded)
	waitForFile(t, filepath.Join(folder, "workspace.json"), "new")
}

func assertRunCount(t *testing.T, rootPath string, want int) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root.CacheDir(rootPath), "runs"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(content), "run"); got != want {
		t.Errorf("Gradle ran %d times, want %d", got, want)
	}
}

func TestConnectToOpenWorktreeLeavesSelectionToTheNextImport(t *testing.T) {
	mainRoot := newRepo(t)
	cacheDir := root.CacheDir(mainRoot)
	connectOnce(t, mainRoot)

	writeFile(t, filepath.Join(cacheDir, "variant-selection-old"), ":app")
	connectOnce(t, mainRoot)
	if err := os.Remove(filepath.Join(cacheDir, "variant-selection.json")); err != nil {
		t.Fatal(err)
	}
	connectOnce(t, mainRoot)

	assertRunCount(t, mainRoot, 1)
}

func TestConnectStartsImportAfterChangeOfAllVariants(t *testing.T) {
	mainRoot := newRepo(t)
	connectOnce(t, mainRoot)
	writeFile(t, filepath.Join(mainRoot, ".kotlin-lsp.properties"), "all-variants=true\n")

	client, _, err := connect(mainRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	assertRunCount(t, mainRoot, 2)
	if !client.StartsImport {
		t.Error("the change of all-variants starts no import")
	}
}

func TestServeSelectsVariantsAgainAfterImportWithOldSelection(t *testing.T) {
	mainRoot := newRepo(t)
	receive := openEditor(t, mainRoot)
	cacheDir := root.CacheDir(mainRoot)
	waitForFile(t, filepath.Join(cacheDir, "runs"), "run\n")
	receive(importSucceeded)
	time.Sleep(1500 * time.Millisecond)
	assertRunCount(t, mainRoot, 1)
	writeFile(t, filepath.Join(cacheDir, "variant-selection-old"), ":new")

	receive(importSucceeded)

	waitForFile(t, filepath.Join(cacheDir, "runs"), "run\nrun\n")
}
