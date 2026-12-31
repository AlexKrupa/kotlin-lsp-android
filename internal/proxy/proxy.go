package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"syscall"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
)

// ErrServerClosed means that the server closed the connection before the client.
var ErrServerClosed = errors.New("the server closed the connection")

// Server is the connection of one client to kotlin-lsp, with the imports of the worktree.
type Server interface {
	net.Conn
	// Initialized gets the initialize response. After an error, Run sends it to the client and ends.
	Initialized(response []byte) error
	// ImportStarted, ImportCancelled, and Imported get the imports that the server reports to this client.
	ImportStarted()
	ImportCancelled()
	Imported(failed bool)
	// Progressed gets 1 for the start of a progress report of the server, and -1 for its end.
	Progressed(change int)
	// NewProblems returns the messages of an import only once.
	NewProblems() []string
}

// Run copies messages between the client and the server. It replaces locations in R.java with the XML,
// and it shows the problems of the imports.
func Run(clientIn io.Reader, clientOut io.Writer, server Server, workspace lsp.Workspace) error {
	toServer, toClient := &messageWriter{writer: server}, &messageWriter{writer: clientOut}
	held := &heldSearches{server: toServer, client: toClient}
	defer held.close()
	defer server.Close()
	done := make(chan error, 2)
	stopped := make(chan struct{})
	defer close(stopped)
	initializeIDs := make(chan json.RawMessage, 1)
	go func() { done <- copyToServer(clientIn, toServer, workspace, initializeIDs, held) }()
	go func() { done <- copyToClient(server, toClient, initializeIDs, stopped, held) }()
	return <-done
}

// messageWriter is for more than one goroutine, because lsp.WriteMessage writes a message at once.
type messageWriter struct {
	lock   sync.Mutex
	writer io.Writer
}

func (output *messageWriter) Write(message []byte) (int, error) {
	output.lock.Lock()
	defer output.lock.Unlock()
	return output.writer.Write(message)
}

func copyToClient(server Server, clientOut io.Writer, initializeIDs <-chan json.RawMessage, stopped <-chan struct{}, held *heldSearches) error {
	reader := bufio.NewReader(server)
	var initializeID json.RawMessage
	initialized := false
	for {
		body, err := lsp.ReadMessage(reader)
		if err != nil {
			return fmt.Errorf("read server message: %w", serverError(err))
		}
		if held.takeFromServer(body) {
			continue
		}
		if !initialized {
			// The ID is here before the response, because copyToServer sends it before the request.
			if initializeID == nil {
				select {
				case initializeID = <-initializeIDs:
				default:
				}
			}
			if initializeID != nil && bytes.Equal(messageID(body), initializeID) {
				initialized = true
				if err := server.Initialized(body); err != nil {
					return errors.Join(err, writeErrorMessage(clientOut, err.Error()))
				}
				held.initialized(body)
				go showProblems(server, clientOut, stopped)
			}
		}
		if failed, found := lsp.ImportEnd(body); found {
			server.Imported(failed)
		} else if lsp.ImportStarted(body) {
			server.ImportStarted()
		} else if lsp.ImportCancelled(body) {
			server.ImportCancelled()
		} else if change := lsp.ProgressChange(body); change != 0 {
			server.Progressed(change)
		}
		if err := lsp.WriteMessage(clientOut, locateResources(body)); err != nil {
			return fmt.Errorf("send server message to client: %w", err)
		}
	}
}

func copyToServer(clientIn io.Reader, toServer io.Writer, workspace lsp.Workspace, initializeIDs chan<- json.RawMessage, held *heldSearches) error {
	reader := bufio.NewReader(clientIn)
	// Only the first message of a client is the initialize request, so later bodies need no decode.
	rewritten := false
	for {
		body, err := lsp.ReadMessage(reader)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read client message: %w", err)
		}
		if !rewritten {
			if body, err = lsp.RewriteInitialize(body, workspace); err != nil {
				return err
			}
			rewritten = true
			initializeIDs <- messageID(body)
		}
		taken, err := held.takeFromClient(body)
		if err != nil {
			return err
		}
		if taken {
			continue
		}
		if err := lsp.WriteMessage(toServer, body); err != nil {
			return fmt.Errorf("send client message to server: %w", serverError(err))
		}
	}
}

// serverError adds ErrServerClosed to an error of a closed connection. A server that crashes with an
// unread message resets the connection, or ends it in the middle of a message.
func serverError(err error) error {
	for _, closed := range []error{io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET, syscall.EPIPE} {
		if errors.Is(err, closed) {
			return fmt.Errorf("%w: %w", ErrServerClosed, err)
		}
	}
	return err
}

// messageID returns the ID of a message, or nil for a notification or invalid JSON.
func messageID(body []byte) json.RawMessage {
	var message struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(body, &message); err != nil {
		return nil
	}
	return message.ID
}
