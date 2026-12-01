// Package warmup opens the project of a root on the server, so that the import and the index load
// end before an editor or an agent connects.
package warmup

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// kotlin-lsp sends this notification when the import and the indexing end.
const readyMethod = "intellij/ready-for-test"

const initializeID = 1

type serverMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Items []json.RawMessage `json:"items"`
	} `json:"params"`
}

// Lock waits until no warm-up of another root runs. Parallel imports of several roots take longer in
// total than one import after the other. The caller closes the file to release the lock.
func Lock() (*os.File, error) {
	cacheRoot := root.CacheRoot()
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create cache folder %s: %w", cacheRoot, err)
	}
	lockPath := filepath.Join(cacheRoot, "warmup.lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", lockPath, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock %s: %w", lockPath, err)
	}
	return lock, nil
}

// Run calls check at the initialize response, before the initialized notification.
func Run(conn net.Conn, root string, projects []lsp.Project, timeout time.Duration, check func() error) error {
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("set deadline for the warm-up of %s: %w", root, err)
	}
	initialize, err := lsp.InitializeRequest(initializeID, root, projects)
	if err != nil {
		return err
	}
	if err := lsp.WriteMessage(conn, initialize); err != nil {
		return fmt.Errorf("send initialize for %s: %w", root, err)
	}

	reader := bufio.NewReader(conn)
	for {
		body, err := lsp.ReadMessage(reader)
		if err != nil {
			return fmt.Errorf("warm-up of %s did not get %s: %w", root, readyMethod, err)
		}
		var message serverMessage
		if err := json.Unmarshal(body, &message); err != nil {
			return fmt.Errorf("decode server message %s: %w", body, err)
		}
		switch {
		case message.Method == readyMethod:
			return nil
		case message.Method == "" && string(message.ID) == fmt.Sprint(initializeID):
			if err := check(); err != nil {
				return err
			}
			err = send(conn, map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}})
		case message.Method != "" && message.ID != nil:
			err = send(conn, map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result(message)})
		}
		if err != nil {
			return fmt.Errorf("answer %s for %s: %w", message.Method, root, err)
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
