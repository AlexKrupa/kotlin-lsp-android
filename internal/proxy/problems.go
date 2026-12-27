package proxy

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
)

// A variable so that tests can make it shorter.
var problemsInterval = time.Second

// showProblems shows each problem of the imports once. It reads the saved results, because kotlin-lsp
// reports an import to only one client of the worktree.
func showProblems(server Server, clientOut io.Writer, stopped <-chan struct{}) {
	shown := map[string]bool{}
	for {
		for _, message := range server.NewProblems() {
			if shown[message] {
				continue
			}
			shown[message] = true
			if err := writeErrorMessage(clientOut, message); err != nil {
				fmt.Fprintf(os.Stderr, "kotlin-lsp-android: show a problem of the import: %v\n", err)
			}
		}
		select {
		case <-stopped:
			return
		case <-time.After(problemsInterval):
		}
	}
}

func writeErrorMessage(clientOut io.Writer, text string) error {
	return lsp.WriteErrorMessage(clientOut, "kotlin-lsp-android: "+text)
}
