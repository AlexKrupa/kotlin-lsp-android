// Package warmup opens the project of a root on the server with no editor, so that the import and the
// index load end before an editor or an agent connects, or so that connected editors get new settings.
package warmup

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// kotlin-lsp sends this notification when the import and the indexing end.
const readyMethod = "intellij/ready-for-test"

const initializeID = 1

const importPollInterval = 100 * time.Millisecond

// The first import after a kotlin-lsp update builds the index again, which takes minutes. This is a
// variable so that tests can make it shorter.
var readyTimeout = 30 * time.Minute

type serverMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Items []json.RawMessage `json:"items"`
		Value struct {
			Kind string `json:"kind"`
		} `json:"value"`
	} `json:"params"`
}

// Lock waits until no other warm-up runs, because parallel imports compete for the CPU. Closing the
// file releases the lock.
func Lock() (*os.File, error) {
	cacheRoot := root.CacheRoot()
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create cache folder %s: %w", cacheRoot, err)
	}
	return lockfile.Lock(filepath.Join(cacheRoot, "warmup.lock"), syscall.LOCK_EX)
}

// Client is a server.Client, or a fake in the tests.
type Client interface {
	net.Conn
	Initialized(response []byte) error
	ImportStarted()
	ImportCancelled()
	Imported(failed bool)
	ImportEnded(start time.Time) (ended bool, err error)
}

// Run opens the workspace and closes the client when the workspace is ready. For the first client of a
// workspace, this is after an import.
func Run(client Client, workspace lsp.Workspace) error {
	defer client.Close()
	return open(client, workspace).waitForReady()
}

// Import opens the workspace with changed settings and closes the client after the import that they
// start, and its indexing. With another client of the workspace, the server reports that it is ready
// before the import.
func Import(client Client, workspace lsp.Workspace) error {
	defer client.Close()
	start := time.Now()
	session := open(client, workspace)
	if err := session.waitForReady(); err != nil {
		return err
	}
	if err := session.poll(func() (bool, error) { return client.ImportEnded(start) }); err != nil {
		return err
	}
	// The first check is one interval later, because the indexing can start a moment after the import.
	return session.poll(func() (bool, error) { return session.activeCount.Load() == 0, nil })
}

// session answers the server until the connection closes or the timeout ends.
type session struct {
	ready  chan struct{}
	closed chan error
	// The number of progress reports with no end, for example of the indexing.
	activeCount atomic.Int32
}

func open(client Client, workspace lsp.Workspace) *session {
	session := &session{ready: make(chan struct{}), closed: make(chan error, 1)}
	go func() { session.closed <- session.converse(client, workspace) }()
	return session
}

func (session *session) waitForReady() error {
	select {
	case <-session.ready:
		return nil
	case err := <-session.closed:
		return err
	}
}

// poll calls done after each interval, until it returns true or an error.
func (session *session) poll(done func() (bool, error)) error {
	for {
		select {
		case err := <-session.closed:
			return err
		case <-time.After(importPollInterval):
		}
		if ended, err := done(); ended {
			return err
		}
	}
}

func (session *session) converse(client Client, workspace lsp.Workspace) error {
	ready := sync.OnceFunc(func() { close(session.ready) })
	if err := client.SetDeadline(time.Now().Add(readyTimeout)); err != nil {
		return fmt.Errorf("set deadline for the import of %s: %w", workspace.Root, err)
	}
	initialize, err := lsp.InitializeRequest(initializeID, workspace)
	if err != nil {
		return err
	}
	if err := lsp.WriteMessage(client, initialize); err != nil {
		return fmt.Errorf("send initialize for %s: %w", workspace.Root, err)
	}

	reader := bufio.NewReader(client)
	for {
		body, err := lsp.ReadMessage(reader)
		if err != nil {
			return fmt.Errorf("the import of %s did not end: %w", workspace.Root, err)
		}
		if failed, found := lsp.ImportEnd(body); found {
			client.Imported(failed)
		} else if lsp.ImportStarted(body) {
			client.ImportStarted()
		} else if lsp.ImportCancelled(body) {
			client.ImportCancelled()
		}
		var message serverMessage
		if err := json.Unmarshal(body, &message); err != nil {
			return fmt.Errorf("decode server message %s: %w", body, err)
		}
		switch {
		case message.Method == readyMethod:
			ready()
		case message.Method == "$/progress" && message.Params.Value.Kind == "begin":
			session.activeCount.Add(1)
		case message.Method == "$/progress" && message.Params.Value.Kind == "end":
			session.activeCount.Add(-1)
		case message.Method == "" && string(message.ID) == fmt.Sprint(initializeID):
			// Before the initialized notification, so that the server does no work after a failed check.
			if err := client.Initialized(body); err != nil {
				return err
			}
			err = send(client, map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}})
		case message.Method != "" && message.ID != nil:
			err = send(client, map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result(message)})
		}
		if err != nil {
			return fmt.Errorf("answer %s for %s: %w", message.Method, workspace.Root, err)
		}
	}
}

// workspace/configuration needs one result for each item.
func result(message serverMessage) any {
	if message.Method == "workspace/configuration" {
		return make([]any, len(message.Params.Items))
	}
	return nil
}

func send(conn net.Conn, message map[string]any) error {
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	return lsp.WriteMessage(conn, body)
}
