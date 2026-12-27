package server

import (
	"bufio"
	"errors"
	"fmt"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
)

// IndexDir returns the index folder that kotlin-lsp uses for the root of initialize. It starts the
// server for it, because the folder name has no known formula, and stops it before it returns.
func (worktree *Worktree) IndexDir(read properties.Properties, initialize []byte) (indexDir string, err error) {
	client, err := worktree.Connect(read)
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, client.Close(), worktree.StopServer(), waitForExit(client.serverDir))
	}()
	if err := client.SetDeadline(time.Now().Add(indexFolderTimeout)); err != nil {
		return "", fmt.Errorf("set deadline for the index folder of %s: %w", worktree.Root, err)
	}
	if err := lsp.WriteMessage(client, initialize); err != nil {
		return "", fmt.Errorf("send initialize for %s: %w", worktree.Root, err)
	}
	reader := bufio.NewReader(client)
	for {
		body, err := lsp.ReadMessage(reader)
		if err != nil {
			return "", fmt.Errorf("the server for %s gives no index folder: %w", worktree.Root, err)
		}
		if indexDir, found := lsp.IndexDir(body); found {
			return indexDir, client.Initialized(body)
		}
	}
}
