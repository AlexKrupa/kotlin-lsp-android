package sources

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
)

func writeWorkspaceJson(t *testing.T, cacheDir string) {
	t.Helper()
	folder := filepath.Join(cacheDir, "library-sources")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "workspace.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeSelection(t *testing.T, cacheDir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cacheDir, "variant-selection.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHasSelectionNeedsCurrentFileWithSameKey(t *testing.T) {
	cacheDir := t.TempDir()
	if HasSelection(cacheDir, properties.Properties{}) {
		t.Error("HasSelection = true with no file")
	}

	writeSelection(t, cacheDir, `{"allVariants": false}`)
	if !HasSelection(cacheDir, properties.Properties{}) {
		t.Error("HasSelection = false with a current file")
	}
	if HasSelection(cacheDir, properties.Properties{AllVariants: true}) {
		t.Error("HasSelection = true after a change of all-variants")
	}

	if err := os.WriteFile(filepath.Join(cacheDir, "variant-selection-old"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if HasSelection(cacheDir, properties.Properties{}) {
		t.Error("HasSelection = true with an old selection")
	}
}

func TestProjectsOmitsJsonWithoutFile(t *testing.T) {
	root := "/tmp/some root/ąę"
	cacheDir := t.TempDir()

	projects := Projects(root, cacheDir, properties.Properties{})

	want := []lsp.Project{{
		Type: "gradle",
		Path: "file:///tmp/some%20root/%C4%85%C4%99",
		Env:  map[string]string{"KOTLIN_LSP_ANDROID_OUTPUT": cacheDir},
	}}
	if !reflect.DeepEqual(projects, want) {
		t.Fatalf("projects = %v, want %v", projects, want)
	}
}

func TestProjectsAddsJsonWithFile(t *testing.T) {
	cacheDir := t.TempDir()
	writeWorkspaceJson(t, cacheDir)

	projects := Projects("/tmp/root", cacheDir, properties.Properties{})

	want := lsp.Project{Type: "json", Path: "file://" + cacheDir + "/library-sources"}
	if len(projects) != 2 || projects[0].Type != "gradle" || !reflect.DeepEqual(projects[1], want) {
		t.Fatalf("projects = %v, want gradle then %v", projects, want)
	}
}

func TestProjectsHaveSettingsOfWorktree(t *testing.T) {
	cacheDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cacheDir, "variant"), []byte("prodDebug\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	project := Projects("/tmp/root", cacheDir, properties.Properties{JavaHome: "/zulu-21"})[0]

	want := map[string]string{"KOTLIN_LSP_ANDROID_OUTPUT": cacheDir, "LSP_ANDROID_VARIANT": "prodDebug", "JAVA_HOME": "/zulu-21"}
	if !reflect.DeepEqual(project.Env, want) || project.JavaHome != "/zulu-21" {
		t.Fatalf("project = %+v, want the environment %v and the Java home /zulu-21", project, want)
	}
}

func fakeGradlew(t *testing.T, root, body string) {
	t.Helper()
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(root, "gradlew"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestExistsReportsWorkspaceJson(t *testing.T) {
	cacheDir := t.TempDir()
	if Exists(cacheDir) {
		t.Fatal("Exists = true with no workspace.json")
	}

	writeWorkspaceJson(t, cacheDir)

	if !Exists(cacheDir) {
		t.Fatal("Exists = false with a workspace.json")
	}
}

func TestPrepareRunsGradlewWithScriptAndSettingsOfWorktree(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	report := filepath.Join(root, "report")
	fakeGradlew(t, root, `echo "$PWD|$*|$KOTLIN_LSP_ANDROID_OUTPUT|$JAVA_HOME|$(wc -l < "$3" | grep -c '[1-9]')" >> `+report)

	if err := Prepare(root, cacheDir, properties.Properties{JavaHome: "/zulu-21"}); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	resolvedRoot, _ := filepath.EvalSymlinks(root)
	command := resolvedRoot + "|-q -I " + filepath.Join(cacheDir, "lsp-library-sources.gradle")
	settings := "|" + cacheDir + "|/zulu-21|1\n"
	want := command + " lspLibrarySources" + settings
	if string(content) != want {
		t.Fatalf("gradlew call = %q, want %q", content, want)
	}
}

func TestPrepareReportsMissingGradlew(t *testing.T) {
	root := t.TempDir()

	err := Prepare(root, t.TempDir(), properties.Properties{})

	if err == nil || !strings.Contains(err.Error(), root) {
		t.Fatalf("error = %v, want an error that names %s", err, root)
	}
}

func TestPrepareReportsFailedGradlew(t *testing.T) {
	root := t.TempDir()
	fakeGradlew(t, root, "exit 3")

	err := Prepare(root, t.TempDir(), properties.Properties{})

	if err == nil || !strings.Contains(err.Error(), root) {
		t.Fatalf("error = %v, want an error that names %s", err, root)
	}
}

const moduleList = `{"modules": [{"path": ":app", "main": {"namespace": "com.example", "resourceFolders": [], "extraNames": [{"type": "string", "name": "%s"}]}}]}`

func moduleListWith(name string) string {
	folder := `"$KOTLIN_LSP_ANDROID_OUTPUT/library-sources"`
	return "mkdir -p " + folder + " && echo '" + fmt.Sprintf(moduleList, name) + "' > " + folder + "/modules.json"
}

func assertAppHasName(t *testing.T, cacheDir, name string) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(cacheDir, "r-src", "~app", "main", "com", "example", "R.java"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), " "+name+" ") {
		t.Fatalf("R.java = %s, want the name %s", content, name)
	}
}

func TestPrepareWritesRClassesOfNewModuleList(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	for _, name := range []string{"first", "second"} {
		fakeGradlew(t, root, moduleListWith(name))

		if err := Prepare(root, cacheDir, properties.Properties{}); err != nil {
			t.Fatal(err)
		}

		assertAppHasName(t, cacheDir, name)
	}
}

func TestPrepareMissingWritesRClassesWithNoGradleRunForCompleteCache(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	writeWorkspaceJson(t, cacheDir)
	if err := os.WriteFile(ModuleListFile(cacheDir), fmt.Appendf(nil, moduleList, "title"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSelection(t, cacheDir, `{"allVariants": false}`)
	fakeGradlew(t, root, "exit 3")

	if err := PrepareMissing(root, cacheDir, properties.Properties{}); err != nil {
		t.Fatal(err)
	}

	assertAppHasName(t, cacheDir, "title")
}

func TestPrepareMissingRunsGradleForMissingOrOldSelection(t *testing.T) {
	for _, test := range []struct{ name, selection, oldMark string }{
		{"missing", "", ""},
		{"old", `{"allVariants": false}`, ":app"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, cacheDir := t.TempDir(), t.TempDir()
			writeWorkspaceJson(t, cacheDir)
			if err := os.WriteFile(ModuleListFile(cacheDir), fmt.Appendf(nil, moduleList, "old"), 0o644); err != nil {
				t.Fatal(err)
			}
			if test.selection != "" {
				writeSelection(t, cacheDir, test.selection)
			}
			if test.oldMark != "" {
				if err := os.WriteFile(filepath.Join(cacheDir, "variant-selection-old"), []byte(test.oldMark), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			fakeGradlew(t, root, moduleListWith("title"))

			if err := PrepareMissing(root, cacheDir, properties.Properties{}); err != nil {
				t.Fatal(err)
			}

			assertAppHasName(t, cacheDir, "title")
		})
	}
}

func TestPrepareMissingUpdatesCacheOfOlderVersion(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	writeWorkspaceJson(t, cacheDir)
	oldJars := filepath.Join(cacheDir, "r-jars", "debug", "lib")
	if err := os.MkdirAll(oldJars, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGradlew(t, root, moduleListWith("title"))

	if err := PrepareMissing(root, cacheDir, properties.Properties{}); err != nil {
		t.Fatal(err)
	}

	assertAppHasName(t, cacheDir, "title")
	if exists(filepath.Join(cacheDir, "r-jars")) {
		t.Fatal("the cache folder has r-jars after the update")
	}
}

func TestPrepareMissingKeepsOnlyCurrentLibraryJar(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	folder := filepath.Join(cacheDir, "library-sources", "r-classes")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"old.jar": "", "new.jar": "", "current.txt": "new.jar"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fakeGradlew(t, root, "")

	if err := PrepareMissing(root, cacheDir, properties.Properties{}); err != nil {
		t.Fatal(err)
	}

	if exists(filepath.Join(folder, "old.jar")) || !exists(filepath.Join(folder, "new.jar")) {
		t.Fatal("the folder has the old jar, or no current jar")
	}
}

func TestFailedPrepareLeavesNoJsonProject(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	fakeGradlew(t, root, "exit 3")

	if err := Prepare(root, cacheDir, properties.Properties{}); err == nil {
		t.Fatal("Prepare returned no error for a failed Gradle run")
	}
	projects := Projects(root, cacheDir, properties.Properties{})

	if len(projects) != 1 || projects[0].Type != "gradle" {
		t.Fatalf("projects = %v, want only the gradle project", projects)
	}
}
