package server

import (
	"sync/atomic"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
)

// The indexing starts a moment after the import, and it has several progress reports in a row.
const idleTime = time.Second

type activity struct {
	// The number of progress reports with no end, for example of the indexing.
	activeCount        atomic.Int32
	importMessageCount atomic.Int32
	// The last message was about the end of an import that succeeded.
	imported atomic.Bool
}

func (activity *activity) importChanged(succeeded bool) {
	activity.imported.Store(succeeded)
	activity.importMessageCount.Add(1)
}

// Progressed takes 1 for the start of a progress report, and -1 for its end.
func (client *Client) Progressed(change int) {
	client.activity.activeCount.Add(int32(change))
}

// WaitForIndexing waits after an import until its indexing has ended. It returns false if the server
// did not tell this client that the import succeeded, or if the client gets a message about another
// import or closes during the wait.
func (client *Client) WaitForIndexing() (ended bool) {
	messageCount := client.activity.importMessageCount.Load()
	for idleStart := time.Now(); time.Since(idleStart) < idleTime; time.Sleep(pollInterval) {
		if client.activity.importMessageCount.Load() != messageCount {
			return false
		}
		if client.activity.activeCount.Load() > 0 {
			idleStart = time.Now()
		}
	}
	return client.activity.imported.Load()
}

// UseNewLibraries gives the libraries of the last import to the server. Without the end of an import
// that succeeded, it does nothing.
func (client *Client) UseNewLibraries() error {
	if !client.activity.imported.Load() {
		return nil
	}
	return sources.UseNextWorkspace(client.cacheDir)
}
