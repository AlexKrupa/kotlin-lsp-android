package variant

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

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

func writeVariants(t *testing.T, cacheDir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cacheDir, "variants.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const twoModules = `{"modules": {":app": ["prodDebug", "demoDebug"], ":lib": ["debug"]}, "selected": {}}`

func TestListMergesModules(t *testing.T) {
	cacheDir := t.TempDir()
	writeVariants(t, cacheDir, twoModules)

	names, err := List(cacheDir)

	if err != nil {
		t.Fatal(err)
	}
	want := []string{"debug", "demoDebug", "prodDebug"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}

func TestListWithoutFileFails(t *testing.T) {
	cacheDir := t.TempDir()

	_, err := List(cacheDir)

	if err == nil || !strings.Contains(err.Error(), "init script has not run") {
		t.Fatalf("error = %v, want an error that says the init script has not run", err)
	}
}

func fakeGradlew(t *testing.T, root, body string) {
	t.Helper()
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(root, "gradlew"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// newRoot returns a root in a new cache root and its cache folder with the variants of twoModules. Its
// server stops at the end of the test.
func newRoot(t *testing.T) (rootPath, cacheDir string) {
	t.Helper()
	cacheRoot := t.TempDir()
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	t.Cleanup(func() {
		if _, err := server.StopAll(cacheRoot); err != nil {
			t.Error(err)
		}
	})
	rootPath = t.TempDir()
	cacheDir = root.CacheDir(rootPath)
	if err := os.Mkdir(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeVariants(t, cacheDir, twoModules)
	return rootPath, cacheDir
}

func connect(t *testing.T, rootPath string) {
	t.Helper()
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()
	client, err := worktree.Connect(properties.Properties{})
	if err != nil {
		t.Fatal(err)
	}
	client.Close()
}

func TestSetRejectsUnknownName(t *testing.T) {
	rootPath, cacheDir := newRoot(t)
	marker := filepath.Join(rootPath, "marker")
	fakeGradlew(t, rootPath, "touch "+marker)

	err := Set(rootPath, "prodBeta")

	if err == nil {
		t.Fatal("Set accepted an unknown name")
	}
	for _, known := range []string{"prodBeta", "debug", "demoDebug", "prodDebug"} {
		if !strings.Contains(err.Error(), known) {
			t.Errorf("error %q does not contain %q", err, known)
		}
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "variant")); err == nil {
		t.Error("variant file exists after a rejected name")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("gradlew ran after a rejected name")
	}
}

func TestSetWritesFileRunsPrepareAndStops(t *testing.T) {
	rootPath, cacheDir := newRoot(t)
	report := filepath.Join(rootPath, "report")
	fakeGradlew(t, rootPath, `echo "$LSP_ANDROID_VARIANT" > `+report)
	connect(t, rootPath)

	if err := Set(rootPath, "demoDebug"); err != nil {
		t.Fatal(err)
	}

	variant, err := os.ReadFile(filepath.Join(cacheDir, "variant"))
	if err != nil {
		t.Fatal(err)
	}
	if string(variant) != "demoDebug\n" {
		t.Errorf("variant file = %q, want %q", variant, "demoDebug\n")
	}
	recorded, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("gradlew did not run: %v", err)
	}
	if strings.TrimSpace(string(recorded)) != "demoDebug" {
		t.Errorf("gradlew saw LSP_ANDROID_VARIANT = %q, want demoDebug", recorded)
	}
	if server.Opened(cacheDir) {
		t.Error("the server still runs")
	}
}

func TestSetStopsServerWhenPrepareFails(t *testing.T) {
	rootPath, cacheDir := newRoot(t)
	fakeGradlew(t, rootPath, "exit 3")
	connect(t, rootPath)

	err := Set(rootPath, "debug")

	if err == nil || !strings.Contains(err.Error(), rootPath) {
		t.Fatalf("error = %v, want the Prepare error that names %s", err, rootPath)
	}
	if server.Opened(cacheDir) {
		t.Error("the server still runs")
	}
}

func TestSetKeepsNewClientsOutUntilPrepareEnds(t *testing.T) {
	rootPath, _ := newRoot(t)
	started, finish := filepath.Join(rootPath, "started"), filepath.Join(rootPath, "finish")
	fakeGradlew(t, rootPath, "touch "+started+"; while [ ! -e "+finish+" ]; do sleep 0.05; done")
	set := make(chan error, 1)
	go func() { set <- Set(rootPath, "demoDebug") }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("gradlew did not start")
		}
	}

	opened := make(chan error, 1)
	go func() {
		worktree, err := server.OpenWorktree(rootPath)
		if err == nil {
			worktree.Close()
		}
		opened <- err
	}()

	select {
	case err := <-opened:
		t.Errorf("the worktree opened during the Gradle run, error: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(finish, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := <-set; err != nil {
		t.Errorf("Set returned error: %v", err)
	}
	if err := <-opened; err != nil {
		t.Errorf("OpenWorktree returned error: %v", err)
	}
}
