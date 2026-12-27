package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
)

// ErrServerClosed means that the server closed the connection before the client.
var ErrServerClosed = errors.New("the server closed the connection")

// Run copies messages between the client and the server. It replaces locations in R.java with the XML.
// It calls imported after each Gradle import that the server reports to this client. It calls check
// with the initialize response. If check fails, Run sends the error to the client and ends.
func Run(clientIn io.Reader, clientOut io.Writer, conn net.Conn, workspace lsp.Workspace, check func(response []byte) error, imported func(failed bool)) error {
	defer conn.Close()
	done := make(chan error, 2)
	initializeIDs := make(chan json.RawMessage, 1)
	go func() { done <- copyToServer(clientIn, conn, workspace, initializeIDs) }()
	go func() { done <- copyToClient(conn, clientOut, initializeIDs, check, imported) }()
	return <-done
}

func copyToClient(conn net.Conn, clientOut io.Writer, initializeIDs <-chan json.RawMessage, check func(response []byte) error, imported func(failed bool)) error {
	reader := bufio.NewReader(conn)
	var initializeID json.RawMessage
	checked := false
	for {
		body, err := lsp.ReadMessage(reader)
		if err != nil {
			return fmt.Errorf("read server message: %w", serverError(err))
		}
		if !checked {
			// The ID is here before the response, because copyToServer sends it before the request.
			if initializeID == nil {
				select {
				case initializeID = <-initializeIDs:
				default:
				}
			}
			if initializeID != nil && bytes.Equal(messageID(body), initializeID) {
				checked = true
				if err := check(body); err != nil {
					return errors.Join(err, lsp.WriteErrorMessage(clientOut, "kotlin-lsp-android: "+err.Error()))
				}
			}
		}
		if failed, found := lsp.ImportEnd(body); found {
			imported(failed)
		}
		if err := lsp.WriteMessage(clientOut, locateResources(body)); err != nil {
			return fmt.Errorf("send server message to client: %w", err)
		}
	}
}

func copyToServer(clientIn io.Reader, conn net.Conn, workspace lsp.Workspace, initializeIDs chan<- json.RawMessage) error {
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
		if err := lsp.WriteMessage(conn, body); err != nil {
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
