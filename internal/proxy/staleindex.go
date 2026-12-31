package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
)

// This file is a workaround for a problem of kotlin-lsp, seen in 271.6135.0. The server answers a search
// of the whole project from its index before the index has the latest file changes. The result is then
// incomplete, with no error. The problem is not reported upstream. The related issue is
// https://github.com/Kotlin/kotlin-lsp/issues/267.

// The server answers this command when all earlier file changes are in the index.
const barrierCommand = "wait-for-highwatermark"

const barrierIDPrefix = "kotlin-lsp-android-barrier-"

// The error codes of the LSP specification.
const (
	requestCancelled = -32800
	contentModified  = -32801
	requestFailed    = -32803
)

// A variable so that tests can make it shorter.
var indexTimeout = time.Minute

var searchMethods = []string{
	"textDocument/references",
	"textDocument/rename",
	"textDocument/implementation",
	"workspace/symbol",
	"callHierarchy/incomingCalls",
	"typeHierarchy/subtypes",
}

var rejectingMethods = []string{"$/cancelRequest", "textDocument/didChange", "textDocument/didOpen"}

// heldSearches holds each search of the whole project until the server has answered a barrier.
type heldSearches struct {
	server, client io.Writer

	// Held also during the write of a search, so that a cancel or a change cannot overtake it.
	lock         sync.Mutex
	enabled      bool
	barrierCount int
	searches     []heldSearch
}

type heldSearch struct {
	barrierID string
	id        json.RawMessage
	// Empty for a search with no document.
	documentURI string
	body        []byte
	timer       *time.Timer
}

// initialized gets the initialize response. Before it, and without the barrier command, no search is held.
func (held *heldSearches) initialized(response []byte) {
	var message struct {
		Result struct {
			Capabilities struct {
				ExecuteCommandProvider struct {
					Commands []string `json:"commands"`
				} `json:"executeCommandProvider"`
			} `json:"capabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response, &message); err != nil {
		return
	}
	held.lock.Lock()
	defer held.lock.Unlock()
	held.enabled = slices.Contains(message.Result.Capabilities.ExecuteCommandProvider.Commands, barrierCommand)
}

// close waits for the write of a search, so close the server connection first.
func (held *heldSearches) close() {
	held.lock.Lock()
	defer held.lock.Unlock()
	held.enabled = false
	held.take(func(heldSearch) bool { return true })
}

// takeFromClient returns whether the message must not go to the server now.
func (held *heldSearches) takeFromClient(body []byte) (taken bool, err error) {
	if !held.concerns(body) {
		return false, nil
	}
	var message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ID           json.RawMessage `json:"id"`
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
			Item struct {
				URI string `json:"uri"`
			} `json:"item"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &message); err != nil {
		return false, nil
	}
	documentURI := message.Params.TextDocument.URI
	switch {
	case message.Method == "$/cancelRequest":
		return held.reject(func(search heldSearch) bool {
			return bytes.Equal(search.id, message.Params.ID)
		}, requestCancelled, "the request was cancelled")
	// A client can reload a document with didClose and didOpen, without didChange.
	case message.Method == "textDocument/didChange" || message.Method == "textDocument/didOpen":
		_, err := held.reject(func(search heldSearch) bool {
			return search.documentURI == documentURI
		}, contentModified, "the document changed before the search")
		return false, err
	case message.ID != nil && slices.Contains(searchMethods, message.Method):
		if documentURI == "" {
			documentURI = message.Params.Item.URI
		}
		return held.hold(heldSearch{id: message.ID, documentURI: documentURI, body: body})
	default:
		return false, nil
	}
}

// concerns skips the decode of most messages, because a didChange can have the text of a whole file.
func (held *heldSearches) concerns(body []byte) bool {
	held.lock.Lock()
	enabled, holding := held.enabled, len(held.searches) > 0
	held.lock.Unlock()
	if !enabled {
		return false
	}
	hasMethod := func(method string) bool { return mayHaveMethod(body, method) }
	return slices.ContainsFunc(searchMethods, hasMethod) || holding && slices.ContainsFunc(rejectingMethods, hasMethod)
}

// mayHaveMethod compares only the text after the slash, because some clients write the slash as `\/`.
func mayHaveMethod(body []byte, method string) bool {
	_, name, _ := bytes.Cut([]byte(method), []byte("/"))
	return bytes.Contains(body, slices.Concat([]byte("/"), name, []byte(`"`)))
}

func (held *heldSearches) hold(search heldSearch) (taken bool, err error) {
	held.lock.Lock()
	if !held.enabled {
		held.lock.Unlock()
		return false, nil
	}
	held.barrierCount++
	barrierID := fmt.Sprintf("%s%d", barrierIDPrefix, held.barrierCount)
	search.barrierID = barrierID
	search.timer = time.AfterFunc(indexTimeout, func() { held.expire(barrierID) })
	held.searches = append(held.searches, search)
	held.lock.Unlock()

	barrier := fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%q,"method":"workspace/executeCommand","params":{"command":%q,"arguments":[]}}`,
		barrierID, barrierCommand)
	if err := lsp.WriteMessage(held.server, barrier); err != nil {
		return true, fmt.Errorf("send barrier to server: %w", serverError(err))
	}
	return true, nil
}

// takeFromServer returns whether the message is the answer of a barrier. An error is an answer too.
func (held *heldSearches) takeFromServer(body []byte) (taken bool) {
	// This skips the decode of large responses.
	if !bytes.Contains(body, []byte(barrierIDPrefix)) {
		return false
	}
	var barrierID string
	if err := json.Unmarshal(messageID(body), &barrierID); err != nil || !strings.HasPrefix(barrierID, barrierIDPrefix) {
		return false
	}
	// The server can stop reading until the proxy reads its messages, so the reader must not wait for the
	// write.
	go held.release(barrierID)
	return true
}

func (held *heldSearches) release(barrierID string) {
	held.lock.Lock()
	defer held.lock.Unlock()
	for _, search := range held.take(func(search heldSearch) bool { return search.barrierID == barrierID }) {
		// After a failed write, the connection is closed, and the reader of the server messages ends Run.
		_ = lsp.WriteMessage(held.server, search.body)
	}
}

func (held *heldSearches) expire(barrierID string) {
	_, err := held.reject(func(search heldSearch) bool {
		return search.barrierID == barrierID
	}, requestFailed, "the index is not ready, so the result can be incomplete. Try again later.")
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: reject a search after %s: %v\n", indexTimeout, err)
	}
}

func (held *heldSearches) reject(matches func(heldSearch) bool, code int, text string) (rejected bool, err error) {
	held.lock.Lock()
	searches := held.take(matches)
	held.lock.Unlock()
	for _, search := range searches {
		if err := lsp.WriteErrorResponse(held.client, search.id, code, "kotlin-lsp-android: "+text); err != nil {
			return true, fmt.Errorf("send error response to client: %w", err)
		}
	}
	return len(searches) > 0, nil
}

// take needs the lock. Only the caller that gets a search answers it, so each search has one answer.
func (held *heldSearches) take(matches func(heldSearch) bool) (taken []heldSearch) {
	held.searches = slices.DeleteFunc(held.searches, func(search heldSearch) bool {
		if !matches(search) {
			return false
		}
		search.timer.Stop()
		taken = append(taken, search)
		return true
	})
	return taken
}
