package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

func writeNextWorkspace(t *testing.T, rootPath string) (workspaceFile string) {
	t.Helper()
	folder := filepath.Join(root.CacheDir(rootPath), "library-sources")
	writeFile(t, filepath.Join(folder, "workspace.json"), "current")
	writeFile(t, filepath.Join(folder, "workspace-next.json"), "next")
	return filepath.Join(folder, "workspace.json")
}

func TestFirstClientUsesLibrariesOfLastImport(t *testing.T) {
	rootPath := newRoot(t)
	first := connectClient(t, rootPath)
	workspaceFile := writeNextWorkspace(t, rootPath)

	connectClient(t, rootPath).Close()
	if got := readFile(t, workspaceFile); got != "current" {
		t.Errorf("workspace.json = %s after the start of a second client, want current", got)
	}
	first.Close()
	connectClient(t, rootPath)

	if got := readFile(t, workspaceFile); got != "next" {
		t.Errorf("workspace.json = %s after the start of a first client, want next", got)
	}
}

func TestUseNewLibrariesNeedsSuccessfulImport(t *testing.T) {
	for _, test := range []struct {
		name  string
		event func(client *Client)
		want  string
	}{
		{"no import", func(*Client) {}, "current"},
		{"a failed import", func(client *Client) { client.Imported(true) }, "current"},
		{"a running import", func(client *Client) { client.Imported(false); client.ImportStarted() }, "current"},
		{"a successful import", func(client *Client) { client.Imported(false) }, "next"},
	} {
		t.Run(test.name, func(t *testing.T) {
			rootPath := newRoot(t)
			client := connectClient(t, rootPath)
			workspaceFile := writeNextWorkspace(t, rootPath)
			test.event(client)

			if err := client.UseNewLibraries(); err != nil {
				t.Fatal(err)
			}

			if got := readFile(t, workspaceFile); got != test.want {
				t.Errorf("workspace.json = %s, want %s", got, test.want)
			}
		})
	}
}

func TestWaitForIndexingEndsAtNextImport(t *testing.T) {
	client := connectClient(t, newRoot(t))
	client.Imported(false)
	client.Progressed(1)
	ended := make(chan bool, 1)
	go func() { ended <- client.WaitForIndexing() }()
	time.Sleep(2 * pollInterval)

	client.ImportStarted()

	select {
	case got := <-ended:
		if got {
			t.Error("WaitForIndexing = true during the next import, want false")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForIndexing waits after the start of the next import")
	}
}
