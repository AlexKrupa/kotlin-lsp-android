package proxy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
)

const (
	withBarrier    = `{"executeCommandProvider":{"commands":["decompile","wait-for-highwatermark"]}}`
	withoutBarrier = `{"executeCommandProvider":{"commands":["decompile"]}}`

	references = `{"jsonrpc":"2.0","id":7,"method":"textDocument/references","params":{"textDocument":{"uri":"file:///A.kt"},"position":{"line":1,"character":4}}}`
	hover      = `{"jsonrpc":"2.0","id":8,"method":"textDocument/hover","params":{"textDocument":{"uri":"file:///A.kt"},"position":{"line":1,"character":4}}}`
)

type silentServer struct{ net.Conn }

func (silentServer) Initialized([]byte) error { return nil }
func (silentServer) ImportStarted()           {}
func (silentServer) ImportCancelled()         {}
func (silentServer) Imported(bool)            {}
func (silentServer) Progressed(int)           {}
func (silentServer) NewProblems() []string    { return nil }

// session is a proxy between a client and a server that send only what the test tells them to.
type session struct {
	client, server peer
}

type peer struct {
	writer   io.WriteCloser
	received chan string
}

// inSession runs the test in a bubble, which also fails if a goroutine stays after the end of Run.
func inSession(t *testing.T, capabilities string, test func(t *testing.T, session session)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		clientIn, toProxy := io.Pipe()
		fromProxy, clientOut := io.Pipe()
		serverEnd, proxyEnd := net.Pipe()
		go func() {
			_ = Run(clientIn, clientOut, silentServer{proxyEnd}, lsp.Workspace{Root: "/project"})
			clientOut.Close()
		}()
		session := session{client: newPeer(toProxy, fromProxy), server: newPeer(serverEnd, serverEnd)}
		defer serverEnd.Close()
		defer toProxy.Close()

		session.client.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
		session.server.next(t)
		session.server.send(t, `{"jsonrpc":"2.0","id":1,"result":{"capabilities":`+capabilities+`}}`)
		session.client.next(t)

		test(t, session)
	})
}

func newPeer(writer io.WriteCloser, reader io.Reader) peer {
	received := make(chan string, 100)
	go func() {
		messages := bufio.NewReader(reader)
		for {
			body, err := lsp.ReadMessage(messages)
			if err != nil {
				return
			}
			received <- string(body)
		}
	}()
	return peer{writer: writer, received: received}
}

func (peer peer) send(t *testing.T, body string) {
	t.Helper()
	if err := lsp.WriteMessage(peer.writer, []byte(body)); err != nil {
		t.Fatal(err)
	}
}

func (peer peer) next(t *testing.T) string {
	t.Helper()
	synctest.Wait()
	select {
	case body := <-peer.received:
		return body
	default:
		t.Fatal("no message")
		return ""
	}
}

func (peer peer) expect(t *testing.T, want string) {
	t.Helper()
	if got := peer.next(t); got != want {
		t.Fatalf("message = %s, want %s", got, want)
	}
}

func (peer peer) expectNothing(t *testing.T) {
	t.Helper()
	synctest.Wait()
	select {
	case body := <-peer.received:
		t.Fatalf("message = %s, want none", body)
	default:
	}
}

// expectBarrier returns the ID of the barrier.
func (peer peer) expectBarrier(t *testing.T) string {
	t.Helper()
	body := peer.next(t)
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Command   string `json:"command"`
			Arguments []any  `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if request.ID == nil || request.Method != "workspace/executeCommand" || request.Params.Command != "wait-for-highwatermark" || request.Params.Arguments == nil {
		t.Fatalf("message = %s, want a barrier", body)
	}
	return string(request.ID)
}

func (peer peer) expectError(t *testing.T, id string, code int, text string) {
	t.Helper()
	body := peer.next(t)
	var response struct {
		ID    json.RawMessage `json:"id"`
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &response); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if string(response.ID) != id || response.Error.Code != code || !strings.Contains(response.Error.Message, text) {
		t.Fatalf("response = %s, want the error %d with %q for the request %s", body, code, text, id)
	}
}

func barrierAnswer(id string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"reimportNeeded":false,"importPending":false}}`, id)
}

func TestProxyHoldsSearchUntilIndexIsReady(t *testing.T) {
	for _, method := range []string{
		"textDocument/references", "textDocument/rename", "textDocument/implementation", "workspace/symbol",
		"callHierarchy/incomingCalls", "typeHierarchy/subtypes", `textDocument\/references`,
	} {
		t.Run(method, func(t *testing.T) {
			inSession(t, withBarrier, func(t *testing.T, session session) {
				search := `{"jsonrpc":"2.0","id":"a","method":"` + method + `","params":{}}`
				session.client.send(t, search)
				barrier := session.server.expectBarrier(t)
				session.server.expectNothing(t)

				session.server.send(t, barrierAnswer(barrier))

				session.server.expect(t, search)
				session.client.expectNothing(t)
				response := `{"jsonrpc":"2.0","id":"a","result":[]}`
				session.server.send(t, response)
				session.client.expect(t, response)
				time.Sleep(2 * indexTimeout)
				session.client.expectNothing(t)
			})
		})
	}
}

func TestProxyReleasesOnlySearchOfAnsweredBarrier(t *testing.T) {
	inSession(t, withBarrier, func(t *testing.T, session session) {
		second := strings.Replace(references, `"id":7`, `"id":"7"`, 1)
		session.client.send(t, references)
		firstBarrier := session.server.expectBarrier(t)
		session.client.send(t, second)
		secondBarrier := session.server.expectBarrier(t)

		session.server.send(t, barrierAnswer(secondBarrier))
		session.server.expect(t, second)
		session.server.expectNothing(t)

		session.server.send(t, barrierAnswer(firstBarrier))
		session.server.expect(t, references)
	})
}

func TestProxySendsOtherMessagesDuringHold(t *testing.T) {
	inSession(t, withBarrier, func(t *testing.T, session session) {
		session.client.send(t, references)
		session.server.expectBarrier(t)
		others := []string{
			hover,
			`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///B.kt","text":"\"textDocument/references\""}}}`,
			`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"file:///B.kt"},"contentChanges":[]}}`,
			`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":8}}`,
		}

		for _, message := range others {
			session.client.send(t, message)
		}

		for _, message := range others {
			session.server.expect(t, message)
		}
		session.client.expectNothing(t)
	})
}

func TestProxyRejectsSearchIfIndexIsNotReadyInTime(t *testing.T) {
	timeout := indexTimeout
	indexTimeout = time.Second
	defer func() { indexTimeout = timeout }()
	inSession(t, withBarrier, func(t *testing.T, session session) {
		session.client.send(t, references)
		barrier := session.server.expectBarrier(t)

		time.Sleep(indexTimeout - time.Millisecond)
		session.client.expectNothing(t)
		time.Sleep(time.Millisecond)

		session.client.expectError(t, "7", -32803, "index is not ready")
		session.server.send(t, barrierAnswer(barrier))
		session.server.expectNothing(t)
		session.client.expectNothing(t)
	})
}

func TestProxySendsSearchAfterFailedBarrier(t *testing.T) {
	inSession(t, withBarrier, func(t *testing.T, session session) {
		session.client.send(t, references)
		barrier := session.server.expectBarrier(t)

		session.server.send(t, `{"jsonrpc":"2.0","id":`+barrier+`,"error":{"code":-32603,"message":"Internal error"}}`)

		session.server.expect(t, references)
		session.client.expectNothing(t)
	})
}

func TestProxyCancelsHeldSearch(t *testing.T) {
	inSession(t, withBarrier, func(t *testing.T, session session) {
		session.client.send(t, references)
		barrier := session.server.expectBarrier(t)

		session.client.send(t, `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":7}}`)

		session.client.expectError(t, "7", -32800, "")
		session.server.send(t, barrierAnswer(barrier))
		time.Sleep(2 * indexTimeout)
		session.server.expectNothing(t)
		session.client.expectNothing(t)
	})
}

func TestProxyAnswersSearchOnceIfCancelMeetsBarrierAnswer(t *testing.T) {
	inSession(t, withBarrier, func(t *testing.T, session session) {
		cancel := `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":7}}`
		for range 200 {
			session.client.send(t, references)
			barrier := session.server.expectBarrier(t)

			go func() { _ = lsp.WriteMessage(session.server.writer, []byte(barrierAnswer(barrier))) }()
			session.client.send(t, cancel)

			synctest.Wait()
			if len(session.client.received) > 0 {
				session.client.expectError(t, "7", -32800, "")
			} else {
				session.server.expect(t, references)
				session.server.expect(t, cancel)
			}
			session.server.expectNothing(t)
			session.client.expectNothing(t)
		}
	})
}

func TestProxyLeavesCancelOfSentSearchToServer(t *testing.T) {
	inSession(t, withBarrier, func(t *testing.T, session session) {
		cancel := `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":7}}`
		session.client.send(t, references)
		session.server.send(t, barrierAnswer(session.server.expectBarrier(t)))
		session.server.expect(t, references)

		session.client.send(t, cancel)

		session.server.expect(t, cancel)
		session.client.expectNothing(t)
	})
}

func TestProxyRejectsHeldSearchAfterChangeOfItsDocument(t *testing.T) {
	for _, search := range []string{
		references,
		`{"jsonrpc":"2.0","id":7,"method":"callHierarchy/incomingCalls","params":{"item":{"uri":"file:///A.kt"}}}`,
	} {
		for _, change := range []string{
			`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"file:///A.kt"},"contentChanges":[]}}`,
			`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///A.kt","text":""}}}`,
		} {
			inSession(t, withBarrier, func(t *testing.T, session session) {
				session.client.send(t, search)
				barrier := session.server.expectBarrier(t)

				session.client.send(t, change)

				session.client.expectError(t, "7", -32801, "")
				session.server.expect(t, change)
				session.server.send(t, barrierAnswer(barrier))
				session.server.expectNothing(t)
				session.client.expectNothing(t)
			})
		}
	}
}

func TestProxyReadsServerThatDoesNotRead(t *testing.T) {
	inSession(t, withBarrier, func(t *testing.T, session session) {
		session.client.send(t, references)
		barrier := session.server.expectBarrier(t)
		// The reader of the server holds one more message than its channel.
		unreadCount := cap(session.server.received) + 1
		for range unreadCount {
			session.client.send(t, hover)
		}
		synctest.Wait()

		session.server.send(t, barrierAnswer(barrier))
		response := `{"jsonrpc":"2.0","id":8,"result":null}`
		session.server.send(t, response)

		session.client.expect(t, response)
		for range unreadCount {
			session.server.expect(t, hover)
		}
		session.server.expect(t, references)
	})
}

func TestProxyHoldsNothingIfServerHasNoBarrier(t *testing.T) {
	for _, capabilities := range []string{withoutBarrier, `{}`} {
		inSession(t, capabilities, func(t *testing.T, session session) {
			session.client.send(t, references)

			session.server.expect(t, references)
		})
	}
}

func TestProxyEndsWithHeldSearch(t *testing.T) {
	for name, end := range map[string]func(session) error{
		"client": func(session session) error { return session.client.writer.Close() },
		"server": func(session session) error { return session.server.writer.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			inSession(t, withBarrier, func(t *testing.T, session session) {
				session.client.send(t, references)
				session.server.expectBarrier(t)

				if err := end(session); err != nil {
					t.Fatal(err)
				}

				time.Sleep(2 * indexTimeout)
				session.client.expectNothing(t)
			})
		})
	}
}
