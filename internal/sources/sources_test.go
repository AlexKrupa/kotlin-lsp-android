package sources

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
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

func TestProjectsOmitsJsonWithoutFile(t *testing.T) {
	root := "/tmp/some root/ąę"
	cacheDir := t.TempDir()

	projects := Projects(root, cacheDir, "")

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

	projects := Projects("/tmp/root", cacheDir, "")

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

	project := Projects("/tmp/root", cacheDir, "/zulu-21")[0]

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

	if err := Prepare(root, cacheDir, "/zulu-21"); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	resolvedRoot, _ := filepath.EvalSymlinks(root)
	command := resolvedRoot + "|-q -I " + filepath.Join(cacheDir, "lsp-library-sources.gradle")
	settings := "|" + cacheDir + "|/zulu-21|1\n"
	want := command + " lspLibrarySources" + settings + command + " lspRClassJars --continue" + settings
	if string(content) != want {
		t.Fatalf("gradlew call = %q, want %q", content, want)
	}
}

func TestPrepareReportsMissingGradlew(t *testing.T) {
	root := t.TempDir()

	err := Prepare(root, t.TempDir(), "")

	if err == nil || !strings.Contains(err.Error(), root) {
		t.Fatalf("error = %v, want an error that names %s", err, root)
	}
}

func TestPrepareReportsFailedGradlew(t *testing.T) {
	root := t.TempDir()
	fakeGradlew(t, root, "exit 3")

	err := Prepare(root, t.TempDir(), "")

	if err == nil || !strings.Contains(err.Error(), root) {
		t.Fatalf("error = %v, want an error that names %s", err, root)
	}
}

func TestPrepareIgnoresFailedRClassJarsAfterLibrarySources(t *testing.T) {
	root := t.TempDir()
	report := filepath.Join(root, "report")
	fakeGradlew(t, root, `echo "$4" >> `+report+`; [ "$4" = lspLibrarySources ]`)

	err := Prepare(root, t.TempDir(), "")

	content, _ := os.ReadFile(report)
	if string(content) != "lspLibrarySources\nlspRClassJars\n" {
		t.Fatalf("gradlew tasks = %q, want lspLibrarySources, then lspRClassJars", content)
	}
	if err != nil {
		t.Fatalf("error = %v, want none", err)
	}
}

func TestPrepareMissingBuildsOnlyRClassJarsOnceForCacheWithoutThem(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	writeWorkspaceJson(t, cacheDir)
	report := filepath.Join(root, "report")
	fakeGradlew(t, root, `echo "$4" >> `+report+`; exit 3`)

	for range 2 {
		if err := PrepareMissing(root, cacheDir, ""); err != nil {
			t.Fatal(err)
		}
	}

	if content, _ := os.ReadFile(report); string(content) != "lspRClassJars\n" {
		t.Fatalf("gradlew tasks = %q, want one run of lspRClassJars", content)
	}
}

func TestPrepareMissingRunsBothTasksWithoutWorkspaceJson(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(cacheDir, "r-jars"), 0o755); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(root, "report")
	fakeGradlew(t, root, `echo "$4" >> `+report)

	if err := PrepareMissing(root, cacheDir, ""); err != nil {
		t.Fatal(err)
	}

	if content, _ := os.ReadFile(report); string(content) != "lspLibrarySources\nlspRClassJars\n" {
		t.Fatalf("gradlew tasks = %q, want lspLibrarySources, then lspRClassJars", content)
	}
}

func TestFailedPrepareLeavesNoJsonProject(t *testing.T) {
	root, cacheDir := t.TempDir(), t.TempDir()
	fakeGradlew(t, root, "exit 3")

	if err := Prepare(root, cacheDir, ""); err == nil {
		t.Fatal("Prepare returned no error for a failed Gradle run")
	}
	projects := Projects(root, cacheDir, "")

	if len(projects) != 1 || projects[0].Type != "gradle" {
		t.Fatalf("projects = %v, want only the gradle project", projects)
	}
}
