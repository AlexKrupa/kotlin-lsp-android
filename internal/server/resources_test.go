package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/fsnotify/fsevents"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
)

func writeStrings(t *testing.T, rootPath, file, name string) {
	t.Helper()
	writeFile(t, filepath.Join(rootPath, file), `<resources><string name="`+name+`">A</string></resources>`)
}

// The init script also replaces the list with a rename.
func writeModuleList(t *testing.T, rootPath string, folders ...string) {
	t.Helper()
	var paths []string
	for _, folder := range folders {
		paths = append(paths, filepath.Join(rootPath, folder))
	}
	content, err := json.Marshal(map[string]any{"modules": []any{
		map[string]any{"path": ":app", "main": map[string]any{"namespace": "com.example", "resourceFolders": paths}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	listPath := sources.ModuleListFile(root.CacheDir(rootPath))
	writeFile(t, listPath+".new", string(content))
	rename(t, listPath+".new", listPath)
}

func rename(t *testing.T, source, target string) {
	t.Helper()
	if err := os.Rename(source, target); err != nil {
		t.Fatal(err)
	}
}

var stringFieldPattern = regexp.MustCompile(`public static int (\w+) `)

func waitForNames(t *testing.T, rootPath string, want ...string) {
	t.Helper()
	path := filepath.Join(root.CacheDir(rootPath), "r-src", "~app", "main", "com", "example", "R.java")
	var names []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		content, _ := os.ReadFile(path)
		names = nil
		for _, match := range stringFieldPattern.FindAllStringSubmatch(string(content), -1) {
			names = append(names, match[1])
		}
		if len(content) > 0 && slices.Equal(names, want) {
			return
		}
	}
	t.Fatalf("names of %s = %q, want %q", rootPath, names, want)
}

const (
	debugFolder = "app/src/debug/res"
	mainFolder  = "app/src/main/res"
	stringsFile = mainFolder + "/values/strings.xml"
)

func watchApp(t *testing.T) (rootPath string) {
	t.Helper()
	rootPath = newRoot(t)
	writeStrings(t, rootPath, stringsFile, "title")
	writeModuleList(t, rootPath, debugFolder, mainFolder)
	startWatchOf(t, connectTo(t, rootPath, ownProperties))
	waitForNames(t, rootPath, "title")
	return rootPath
}

func startWatchOf(t *testing.T, client *Client) {
	t.Helper()
	done := watchServer(t, client.serverDir, time.Hour)
	t.Cleanup(func() {
		if _, err := stop(client.serverDir); err != nil {
			t.Error(err)
		}
		waitDone(t, done, 5*time.Second)
	})
}

func TestWatchFollowsResourceFiles(t *testing.T) {
	shortWatch(t)
	rootPath := watchApp(t)
	newFile := filepath.Join(rootPath, mainFolder, "values", "new.xml")

	writeStrings(t, rootPath, stringsFile, "changed")
	waitForNames(t, rootPath, "changed")
	// Many editors save a new file and rename it.
	writeStrings(t, rootPath, "saved.xml", "added")
	rename(t, filepath.Join(rootPath, "saved.xml"), newFile)
	waitForNames(t, rootPath, "added", "changed")
	if err := os.Remove(newFile); err != nil {
		t.Fatal(err)
	}
	waitForNames(t, rootPath, "changed")
}

func TestWatchFollowsResourceFolders(t *testing.T) {
	shortWatch(t)
	rootPath := watchApp(t)

	writeStrings(t, rootPath, debugFolder+"/values/strings.xml", "in_debug")
	waitForNames(t, rootPath, "in_debug", "title")
	rename(t, filepath.Join(rootPath, "app/src/debug"), filepath.Join(rootPath, "app/src/other"))
	waitForNames(t, rootPath, "title")
	rename(t, filepath.Join(rootPath, "app/src/other"), filepath.Join(rootPath, "app/src/debug"))
	waitForNames(t, rootPath, "in_debug", "title")
	if err := os.RemoveAll(filepath.Join(rootPath, mainFolder)); err != nil {
		t.Fatal(err)
	}
	waitForNames(t, rootPath, "in_debug")
}

func TestWatchFollowsModuleList(t *testing.T) {
	shortWatch(t)
	rootPath := watchApp(t)
	writeStrings(t, rootPath, "app/src/new/res/values/strings.xml", "in_new")

	writeModuleList(t, rootPath, "app/src/new/res", "../shared/res")
	waitForNames(t, rootPath, "in_new")

	writeStrings(t, rootPath, "../shared/res/values/strings.xml", "shared")
	waitForNames(t, rootPath, "in_new", "shared")
}

func TestWatchFollowsWorktreeThatJoinsLater(t *testing.T) {
	shortWatch(t)
	mainRoot, linkedRoot := newWorktrees(t)
	for _, rootPath := range []string{mainRoot, linkedRoot} {
		writeStrings(t, rootPath, stringsFile, "title")
		writeModuleList(t, rootPath, mainFolder)
	}
	startWatchOf(t, connectTo(t, mainRoot, sharedProperties))
	waitForNames(t, mainRoot, "title")

	connectTo(t, linkedRoot, sharedProperties)
	waitForNames(t, linkedRoot, "title")
	writeStrings(t, linkedRoot, stringsFile, "in_linked")
	waitForNames(t, linkedRoot, "in_linked")
	writeStrings(t, mainRoot, stringsFile, "in_main")
	waitForNames(t, mainRoot, "in_main")

	waitForNames(t, linkedRoot, "in_linked")
}

func TestWatchKeepsCacheOfRemovedRootDeleted(t *testing.T) {
	shortWatch(t)
	mainRoot, linkedRoot := newWorktrees(t)
	for _, rootPath := range []string{mainRoot, linkedRoot} {
		writeStrings(t, rootPath, stringsFile, "title")
		writeModuleList(t, rootPath, mainFolder)
	}
	startWatchOf(t, connectTo(t, mainRoot, sharedProperties))
	linkedClient := connectTo(t, linkedRoot, sharedProperties)
	waitForNames(t, linkedRoot, "title")

	linkedClient.Close()
	if err := os.RemoveAll(linkedRoot); err != nil {
		t.Fatal(err)
	}

	waitForRemoval(t, root.CacheDir(linkedRoot))
	time.Sleep(500 * time.Millisecond)
	if exists(root.CacheDir(linkedRoot)) {
		t.Fatal("the cache folder of the removed root is back")
	}
}

func TestResourceWatchReadsAllOfRecreatedWorktree(t *testing.T) {
	rootPath := newRoot(t)
	writeStrings(t, rootPath, stringsFile, "old_main")
	writeStrings(t, rootPath, debugFolder+"/values/strings.xml", "old_debug")
	writeModuleList(t, rootPath, debugFolder, mainFolder)
	cacheDir := root.CacheDir(rootPath)
	watch := &resourceWatch{worktrees: map[string]*resourceWorktree{cacheDir: {
		rootPath: rootPath, listPath: sources.ModuleListFile(cacheDir), writer: sources.RClassWriter(cacheDir),
	}}}
	t.Cleanup(watch.close)
	watch.handle([]fsevents.Event{{Path: rootPath}})
	waitForNames(t, rootPath, "old_debug", "old_main")

	for _, folder := range []string{rootPath, cacheDir} {
		if err := os.RemoveAll(folder); err != nil {
			t.Fatal(err)
		}
	}
	watch.handle([]fsevents.Event{{Path: rootPath}})
	writeStrings(t, rootPath, stringsFile, "new_main")
	writeStrings(t, rootPath, debugFolder+"/values/strings.xml", "new_debug")
	writeModuleList(t, rootPath, debugFolder, mainFolder)
	watch.handle([]fsevents.Event{{Path: filepath.Join(rootPath, stringsFile)}})

	waitForNames(t, rootPath, "new_debug", "new_main")
}

func TestResourceWatchReadsAllAfterLostEvents(t *testing.T) {
	rootPath := newRoot(t)
	writeStrings(t, rootPath, stringsFile, "title")
	writeModuleList(t, rootPath, mainFolder)
	cacheDir := root.CacheDir(rootPath)
	watch := &resourceWatch{worktrees: map[string]*resourceWorktree{cacheDir: {
		rootPath: rootPath, listPath: sources.ModuleListFile(cacheDir), writer: sources.RClassWriter(cacheDir),
	}}}
	t.Cleanup(watch.close)

	watch.handle([]fsevents.Event{{Path: "/", Flags: fsevents.MustScanSubDirs}})

	waitForNames(t, rootPath, "title")
}
