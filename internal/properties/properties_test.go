package properties

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeProperties(t *testing.T, content string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, FileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestReadGivesHeap(t *testing.T) {
	root := writeProperties(t, "# Server of the large repo\n\n heap = 6g \n")

	read, err := Read(root)

	if err != nil {
		t.Fatalf("Read returned error: %v", err)
	}
	if read.Heap != "6g" {
		t.Fatalf("heap = %q, want 6g", read.Heap)
	}
}

func TestReadGivesSharedServer(t *testing.T) {
	for content, want := range map[string]bool{"heap=6g\n": true, "shared-server=true\n": true, "shared-server = false\n": false} {
		read, err := Read(writeProperties(t, content))

		if err != nil || read.SharedServer != want {
			t.Errorf("Read(%q) = %+v, %v, want the shared server %v", content, read, err, want)
		}
	}
}

func fakeJavaHome(t *testing.T) string {
	t.Helper()
	javaHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(javaHome, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(javaHome, "bin", "java"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return javaHome
}

func TestReadGivesJavaHomeOfFile(t *testing.T) {
	t.Setenv("JAVA_HOME", "/from/environment")
	javaHome := fakeJavaHome(t)
	root := writeProperties(t, "java-home = "+javaHome+"\n")

	read, err := Read(root)

	if err != nil {
		t.Fatalf("Read returned error: %v", err)
	}
	if read.JavaHome != javaHome {
		t.Fatalf("java home = %q, want %q", read.JavaHome, javaHome)
	}
}

func TestReadGivesJavaHomeVariableWithoutKey(t *testing.T) {
	t.Setenv("JAVA_HOME", "/from/environment")
	for name, root := range map[string]string{
		"no file": t.TempDir(),
		"no key":  writeProperties(t, "heap=6g\n"),
	} {
		read, err := Read(root)

		if err != nil {
			t.Fatalf("%s: Read returned error: %v", name, err)
		}
		if read.JavaHome != "/from/environment" {
			t.Errorf("%s: java home = %q, want /from/environment", name, read.JavaHome)
		}
	}
}

func TestReadGivesDefaultsWithoutFile(t *testing.T) {
	t.Setenv("JAVA_HOME", "")
	read, err := Read(t.TempDir())

	if err != nil {
		t.Fatalf("Read returned error: %v", err)
	}
	if read != (Properties{SharedServer: true, IdleStop: time.Hour}) {
		t.Fatalf("properties = %+v, want only a shared server and the default idle stop", read)
	}
}

func TestReadRejectsInvalidFiles(t *testing.T) {
	for content, wantText := range map[string]string{
		"heap=6 GB\n":              `"6 GB"`,
		"heep=6g\n":                `"heep"`,
		"heap\n":                   `"heap"`,
		"heap=\n":                  `""`,
		"java-home=/missing/jdk\n": `"/missing/jdk"`,
		"shared-server=no\n":       `"no"`,
	} {
		root := writeProperties(t, content)

		_, err := Read(root)

		if err == nil {
			t.Errorf("Read(%q) returned no error", content)
			continue
		}
		for _, want := range []string{wantText, filepath.Join(root, FileName)} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("Read(%q) error %q does not contain %s", content, err, want)
			}
		}
	}
}

func TestReadParsesIdleStop(t *testing.T) {
	root := writeProperties(t, "idle-stop=30m\n")

	read, err := Read(root)

	if err != nil {
		t.Fatalf("Read returned error: %v", err)
	}
	if read.IdleStop != 30*time.Minute {
		t.Fatalf("idle stop = %s, want 30m", read.IdleStop)
	}
}

func TestReadDefaultsIdleStop(t *testing.T) {
	for name, root := range map[string]string{
		"no file": t.TempDir(),
		"no key":  writeProperties(t, "heap=6g\n"),
	} {
		read, err := Read(root)

		if err != nil {
			t.Fatalf("%s: Read returned error: %v", name, err)
		}
		if read.IdleStop != time.Hour {
			t.Errorf("%s: idle stop = %s, want 1h", name, read.IdleStop)
		}
	}
}

func TestReadRejectsInvalidIdleStop(t *testing.T) {
	for _, value := range []string{"0", "-1m", "abc", "30"} {
		root := writeProperties(t, "idle-stop="+value+"\n")

		_, err := Read(root)

		if err == nil || !strings.Contains(err.Error(), "idle-stop") || !strings.Contains(err.Error(), ":1:") {
			t.Errorf("idle-stop=%s: error = %v, want an error with idle-stop and :1:", value, err)
		}
	}
}
