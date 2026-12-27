package lsp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

var twoProjects = []Project{
	{Type: "gradle", Path: "file:///root", Env: map[string]string{"VARIANT": "debug", "OUTPUT": "/cache"}, JavaHome: "/zulu-21"},
	{Type: "json", Path: "file:///cache/workspace.json"},
}

func objectOf(t *testing.T, body []byte) map[string]json.RawMessage {
	t.Helper()
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		t.Fatalf("invalid JSON %s: %v", body, err)
	}
	return object
}

func optionsOf(t *testing.T, body []byte) map[string]json.RawMessage {
	t.Helper()
	params := objectOf(t, objectOf(t, body)["params"])
	return objectOf(t, params["initializationOptions"])
}

func projectsOf(t *testing.T, options map[string]json.RawMessage) []Project {
	t.Helper()
	var projects []Project
	if err := json.Unmarshal(options["projects"], &projects); err != nil {
		t.Fatalf("invalid projects %s: %v", options["projects"], err)
	}
	return projects
}

func TestRewriteInitializeAddsProjects(t *testing.T) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":1}}`)

	rewritten, err := RewriteInitialize(body, Workspace{Root: "/root", Projects: twoProjects})

	if err != nil {
		t.Fatalf("RewriteInitialize returned error: %v", err)
	}
	projects := projectsOf(t, optionsOf(t, rewritten))
	if !reflect.DeepEqual(projects, twoProjects) {
		t.Fatalf("projects = %v, want %v", projects, twoProjects)
	}
}

// A changed text of the settings starts an import.
func TestRewriteInitializeWritesSettingsInOneForm(t *testing.T) {
	rewritten, err := RewriteInitialize([]byte(`{"id":1,"method":"initialize","params":{}}`), Workspace{Root: "/root", Projects: twoProjects[:1]})

	if err != nil {
		t.Fatalf("RewriteInitialize returned error: %v", err)
	}
	want := `[{"type":"gradle","path":"file:///root","env":{"OUTPUT":"/cache","VARIANT":"debug"},"java-home":"/zulu-21"}]`
	if got := string(optionsOf(t, rewritten)["projects"]); got != want {
		t.Fatalf("projects = %s, want %s", got, want)
	}
}

func TestRewriteInitializeAddsIndexSource(t *testing.T) {
	for source, want := range map[string]string{"": "", "/main root": `"file:///main%20root"`} {
		body := []byte(`{"id":1,"method":"initialize","params":{}}`)

		rewritten, err := RewriteInitialize(body, Workspace{Root: "/root", IndexSource: source})

		if err != nil {
			t.Fatalf("RewriteInitialize returned error: %v", err)
		}
		if got := string(optionsOf(t, rewritten)["fromWorkspace"]); got != want {
			t.Errorf("fromWorkspace = %s with the index source %q, want %s", got, source, want)
		}
	}
}

func TestIndexDirReadsInitializeResponse(t *testing.T) {
	for response, want := range map[string]string{
		`{"id":1,"result":{"capabilities":{"experimental":{"indexDir":"/caches/workspaces/d35e/index/kotlin-server"}}}}`: "/caches/workspaces/d35e",
		`{"id":1,"result":{"capabilities":{"experimental":{"indexDir":"/caches/workspaces/d35e"}}}}`:                     "",
		`{"id":1,"result":{"capabilities":{}}}`:       "",
		`{"id":1,"error":{"code":1,"message":"bad"}}`: "",
	} {
		if indexDir, found := IndexDir([]byte(response)); found != (want != "") || (found && indexDir != want) {
			t.Errorf("IndexDir(%s) = %q, %v, want %q", response, indexDir, found, want)
		}
	}
}

func TestRewriteInitializeKeepsClientOptions(t *testing.T) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"initializationOptions":` +
		`{"defaultSdk":"x","projects":[{"type":"maven","path":"file:///m"}]}}}`)

	rewritten, err := RewriteInitialize(body, Workspace{Root: "/root", Projects: twoProjects})

	if err != nil {
		t.Fatalf("RewriteInitialize returned error: %v", err)
	}
	options := optionsOf(t, rewritten)
	if string(options["defaultSdk"]) != `"x"` {
		t.Fatalf("defaultSdk = %s", options["defaultSdk"])
	}
	projects := projectsOf(t, options)
	want := []Project{{Type: "maven", Path: "file:///m"}, twoProjects[0], twoProjects[1]}
	if !reflect.DeepEqual(projects, want) {
		t.Fatalf("projects = %v, want %v", projects, want)
	}
}

func TestRewriteInitializeKeepsOtherMessages(t *testing.T) {
	body := []byte(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///a.kt"}}}`)

	rewritten, err := RewriteInitialize(body, Workspace{Root: "/root", Projects: twoProjects})

	if err != nil {
		t.Fatalf("RewriteInitialize returned error: %v", err)
	}
	if string(rewritten) != string(body) {
		t.Fatalf("rewritten = %s, want %s", rewritten, body)
	}
}

func TestRewriteInitializeKeepsUnknownFields(t *testing.T) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","extra":true,"params":{"x":{"y":1}}}`)

	rewritten, err := RewriteInitialize(body, Workspace{Root: "/root", Projects: twoProjects})

	if err != nil {
		t.Fatalf("RewriteInitialize returned error: %v", err)
	}
	top := objectOf(t, rewritten)
	if string(top["extra"]) != "true" {
		t.Fatalf("extra = %s", top["extra"])
	}
	params := objectOf(t, top["params"])
	if string(params["x"]) != `{"y":1}` {
		t.Fatalf("x = %s", params["x"])
	}
}

func TestRewriteInitializeSetsTheRootOfTheProxy(t *testing.T) {
	for _, params := range []string{
		`{}`,
		`{"rootPath":"/client","rootUri":"file:///root/","workspaceFolders":[{"uri":"file:///root/","name":"root"}]}`,
		`{"rootUri":"file:///root","workspaceFolders":null}`,
	} {
		body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":` + params + `}`)

		rewritten, err := RewriteInitialize(body, Workspace{Root: "/root", Projects: twoProjects})

		if err != nil {
			t.Fatalf("RewriteInitialize(%s) returned error: %v", params, err)
		}
		got := objectOf(t, objectOf(t, rewritten)["params"])
		want := map[string]string{
			"rootPath":         `"/root"`,
			"rootUri":          `"file:///root"`,
			"workspaceFolders": `[{"name":"root","uri":"file:///root"}]`,
		}
		for name, value := range want {
			if string(got[name]) != value {
				t.Fatalf("RewriteInitialize(%s): %s = %s, want %s", params, name, got[name], value)
			}
		}
	}
}

func TestInitializeRequestAddsProjects(t *testing.T) {
	body, err := InitializeRequest(1, Workspace{
		Root:     "/src/app",
		Projects: []Project{{Type: "jsonFile", Path: "file:///cache/workspace.json"}},
	})

	if err != nil {
		t.Fatalf("InitializeRequest returned error: %v", err)
	}
	if method := string(objectOf(t, body)["method"]); method != `"initialize"` {
		t.Fatalf("method = %s, want initialize", method)
	}
	params := string(objectOf(t, body)["params"])
	for _, want := range []string{`"rootUri":"file:///src/app"`, `"rootPath":"/src/app"`, `"uri":"file:///src/app"`, `"path":"file:///cache/workspace.json"`} {
		if !strings.Contains(params, want) {
			t.Fatalf("initialize params %s do not contain %s", params, want)
		}
	}
}
