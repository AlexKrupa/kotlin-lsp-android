package warmup

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
)

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// fakeServer is the server end of a connection to Run.
type fakeServer struct {
	t      *testing.T
	conn   net.Conn
	reader *bufio.Reader
}

func newFakeServer(t *testing.T) (*fakeServer, net.Conn) {
	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() { serverConn.Close() })
	return &fakeServer{t: t, conn: serverConn, reader: bufio.NewReader(serverConn)}, clientConn
}

func (server *fakeServer) read() message {
	server.t.Helper()
	body, err := lsp.ReadMessage(server.reader)
	if err != nil {
		server.t.Fatalf("read client message: %v", err)
	}
	var decoded message
	if err := json.Unmarshal(body, &decoded); err != nil {
		server.t.Fatalf("decode client message %s: %v", body, err)
	}
	return decoded
}

func (server *fakeServer) send(body string) {
	server.t.Helper()
	if err := lsp.WriteMessage(server.conn, []byte(body)); err != nil {
		server.t.Fatalf("send server message: %v", err)
	}
}

// fakeClient is the client end of the connection. check is its Initialized.
type fakeClient struct {
	net.Conn
	check   func([]byte) error
	results chan bool
	events  chan string
	// Has a value after UseNewLibraries.
	updated chan struct{}
	// Has a value during a progress report.
	active chan struct{}
}

func (client fakeClient) Initialized(response []byte) error { return client.check(response) }

func (client fakeClient) ImportStarted() { client.events <- "started" }

func (client fakeClient) ImportCancelled() { client.events <- "cancelled" }

func (client fakeClient) Imported(failed bool) { client.results <- failed }

func (client fakeClient) Progressed(change int) {
	if change > 0 {
		client.active <- struct{}{}
	} else {
		<-client.active
	}
}

func (client fakeClient) WaitForIndexing() bool {
	for len(client.active) > 0 {
		time.Sleep(time.Millisecond)
	}
	return true
}

func (client fakeClient) UseNewLibraries() error {
	client.updated <- struct{}{}
	return nil
}

// ImportEnded gives the results of Imported. The test can add the result of another client.
func (client fakeClient) ImportEnded(time.Time) (ended bool, err error) {
	select {
	case failed := <-client.results:
		if failed {
			return true, errors.New("failed import")
		}
		return true, nil
	default:
		return false, nil
	}
}

func newClient(conn net.Conn) fakeClient {
	return fakeClient{
		Conn:    conn,
		check:   func([]byte) error { return nil },
		results: make(chan bool, 1),
		events:  make(chan string, 2),
		updated: make(chan struct{}, 1),
		active:  make(chan struct{}, 1),
	}
}

func run(conn net.Conn, root string) chan error {
	done := make(chan error, 1)
	go func() { done <- Run(newClient(conn), lsp.Workspace{Root: root}) }()
	return done
}

func waitFor(t *testing.T, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("no end after 5 s")
		return nil
	}
}

func TestRunInitializesRootAndWaitsForReady(t *testing.T) {
	server, conn := newFakeServer(t)
	done := run(conn, "/src/app")

	initialize := server.read()
	server.send(`{"jsonrpc":"2.0","id":"create-1","method":"window/workDoneProgress/create","params":{"token":"t"}}`)
	progressResponse := server.read()
	server.send(`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}`)
	initialized := server.read()
	server.send(`{"jsonrpc":"2.0","method":"intellij/ready-for-test","params":{}}`)

	if initialize.Method != "initialize" {
		t.Fatalf("first message = %q, want initialize", initialize.Method)
	}
	if string(progressResponse.ID) != `"create-1"` || progressResponse.Method != "" {
		t.Fatalf("response to the server request = %+v, want the result for id create-1", progressResponse)
	}
	if initialized.Method != "initialized" {
		t.Fatalf("message after the initialize response = %q, want initialized", initialized.Method)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run still waits after the ready notification")
	}
}

func TestRunAnswersConfigurationWithOneResultForEachItem(t *testing.T) {
	server, conn := newFakeServer(t)
	run(conn, "/src/app")
	server.read()

	server.send(`{"jsonrpc":"2.0","id":7,"method":"workspace/configuration","params":{"items":[{},{}]}}`)

	if response := server.read(); string(response.Result) != "[null,null]" {
		t.Fatalf("configuration result = %s, want [null,null]", response.Result)
	}
}

func TestRunFailsAfterTimeout(t *testing.T) {
	server, conn := newFakeServer(t)
	defaultTimeout := readyTimeout
	readyTimeout = 200 * time.Millisecond
	t.Cleanup(func() { readyTimeout = defaultTimeout })
	done := run(conn, "/src/app")
	server.read()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "/src/app") {
			t.Fatalf("Run error = %v, want a timeout error that names the root", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run still waits after the timeout")
	}
}

func TestRunFailsAfterFailedCheck(t *testing.T) {
	server, conn := newFakeServer(t)
	done := make(chan error, 1)
	client := newClient(conn)
	client.check = func([]byte) error { return errors.New("watcher") }
	go func() { done <- Run(client, lsp.Workspace{Root: "/src/app"}) }()
	server.read()

	server.send(`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}`)

	select {
	case err := <-done:
		if err == nil || err.Error() != "watcher" {
			t.Fatalf("Run error = %v, want the check error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run still waits after the failed check")
	}
	if body, err := lsp.ReadMessage(server.reader); err == nil {
		t.Fatalf("Run sent %s after the failed check, want no message", body)
	}
}

const readyMessage = `{"jsonrpc":"2.0","method":"intellij/ready-for-test","params":{}}`

// openForImport returns the server and the client of an Import that is ready.
func openForImport(t *testing.T) (*fakeServer, fakeClient, chan error) {
	t.Helper()
	server, conn := newFakeServer(t)
	client := newClient(conn)
	done := make(chan error, 1)
	go func() { done <- Import(client, lsp.Workspace{Root: "/src/app"}) }()
	server.read()
	server.send(`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}`)
	server.read()
	server.send(readyMessage)
	return server, client, done
}

func TestImportWaitsForResultOfOtherClient(t *testing.T) {
	for _, failed := range []bool{false, true} {
		_, client, done := openForImport(t)
		select {
		case err := <-done:
			t.Fatalf("Import returned %v before the end of the import", err)
		case <-time.After(3 * importPollInterval):
		}

		client.results <- failed

		if err := waitFor(t, done); (err != nil) != failed {
			t.Errorf("Import returned %v after an import with the failure %v", err, failed)
		}
	}
}

func TestImportWaitsForIndexing(t *testing.T) {
	server, client, done := openForImport(t)
	server.send(`{"jsonrpc":"2.0","method":"$/progress","params":{"token":"t","value":{"kind":"begin","title":"Indexing"}}}`)

	client.results <- false

	select {
	case err := <-done:
		t.Fatalf("Import returned %v during the indexing", err)
	case <-client.updated:
		t.Fatal("Import gave the new libraries to the server during the indexing")
	case <-time.After(5 * importPollInterval):
	}
	server.send(`{"jsonrpc":"2.0","method":"$/progress","params":{"token":"t","value":{"kind":"end"}}}`)
	if err := waitFor(t, done); err != nil {
		t.Fatalf("Import returned error: %v", err)
	}
	if len(client.updated) != 1 {
		t.Error("Import did not give the new libraries to the server")
	}
}

func TestImportGetsResultFromItsOwnConnection(t *testing.T) {
	server, _, done := openForImport(t)

	server.send(`{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"tool":"gradle","status":"FAILED"}]}}`)

	if err := waitFor(t, done); err == nil {
		t.Fatal("Import returned no error after a failed import")
	}
}

func TestImportReportsStartAndCancellation(t *testing.T) {
	server, client, _ := openForImport(t)

	server.send(`{"jsonrpc":"2.0","method":"intellij/importLog","params":{"tool":"Gradle","started":true}}`)
	server.send(`{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"CANCELLED","folders":[]}}`)

	for _, want := range []string{"started", "cancelled"} {
		select {
		case got := <-client.events:
			if got != want {
				t.Fatalf("event = %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no event %q after 5 s", want)
		}
	}
}

func TestImportFailsWhenServerStops(t *testing.T) {
	server, _, done := openForImport(t)

	server.conn.Close()

	if err := waitFor(t, done); err == nil {
		t.Fatal("Import returned no error after the end of the server")
	}
}

func TestLockWaitsForTheLockOfAnotherWarmUp(t *testing.T) {
	t.Setenv("KOTLIN_LSP_CACHE", t.TempDir())
	first, err := Lock()
	if err != nil {
		t.Fatalf("first Lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		second, err := Lock()
		if err == nil {
			second.Close()
		}
		done <- err
	}()

	select {
	case err := <-done:
		t.Fatalf("second Lock returned %v while the first lock was held, want a wait", err)
	case <-time.After(200 * time.Millisecond):
	}
	first.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("second Lock: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second Lock still waits after the release of the first lock")
	}
}
