package root

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindPrefersSettingsOverModuleBuildFile(t *testing.T) {
	base := t.TempDir()
	touch(t, filepath.Join(base, "a", "settings.gradle.kts"))
	touch(t, filepath.Join(base, "a", "m", "build.gradle.kts"))
	start := filepath.Join(base, "a", "m", "src")
	if err := os.MkdirAll(start, 0o755); err != nil {
		t.Fatal(err)
	}

	found, err := Find(start)

	if err != nil {
		t.Fatalf("Find returned error: %v", err)
	}
	if want := filepath.Join(base, "a"); found != want {
		t.Fatalf("root = %q, want %q", found, want)
	}
}

func TestFindFallsBackToBuildFile(t *testing.T) {
	base := t.TempDir()
	touch(t, filepath.Join(base, "a", "build.gradle"))

	found, err := Find(filepath.Join(base, "a"))

	if err != nil {
		t.Fatalf("Find returned error: %v", err)
	}
	if want := filepath.Join(base, "a"); found != want {
		t.Fatalf("root = %q, want %q", found, want)
	}
}

func TestFindPrefersOutermostSettingsInGitRepo(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "repo", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(base, "settings.gradle.kts"))
	touch(t, filepath.Join(base, "repo", "settings.gradle.kts"))
	touch(t, filepath.Join(base, "repo", "build-logic", "settings.gradle.kts"))
	touch(t, filepath.Join(base, "repo", "build-logic", "convention", "src", "Plugin.kt"))

	found, err := Find(filepath.Join(base, "repo", "build-logic", "convention", "src"))

	if err != nil {
		t.Fatalf("Find returned error: %v", err)
	}
	if want := filepath.Join(base, "repo"); found != want {
		t.Fatalf("root = %q, want %q", found, want)
	}
}

func TestFindPrefersOutermostSettingsInGitWorktree(t *testing.T) {
	base := t.TempDir()
	// A linked worktree has a `.git` file, not a folder.
	touch(t, filepath.Join(base, "worktree", ".git"))
	touch(t, filepath.Join(base, "worktree", "settings.gradle"))
	touch(t, filepath.Join(base, "worktree", "build-logic", "settings.gradle"))

	found, err := Find(filepath.Join(base, "worktree", "build-logic"))

	if err != nil {
		t.Fatalf("Find returned error: %v", err)
	}
	if want := filepath.Join(base, "worktree"); found != want {
		t.Fatalf("root = %q, want %q", found, want)
	}
}

func TestFindFailsWithNoMarker(t *testing.T) {
	base := t.TempDir()

	_, err := Find(base)

	if err == nil {
		t.Fatal("Find returned no error")
	}
	if !strings.Contains(err.Error(), base) {
		t.Fatalf("error %q does not name %q", err, base)
	}
}

func TestKeyMatchesShellWrapper(t *testing.T) {
	// printf %s /Users/x/src/oss/nowinandroid | shasum -a 256, first 12 characters
	if got := key("/Users/x/src/oss/nowinandroid"); got != "695345205bef" {
		t.Fatalf("key = %q, want 695345205bef", got)
	}
}

func TestKeyOfPathWithSpacesAndUnicode(t *testing.T) {
	first := key("/tmp/a b/ąę")

	if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(first) {
		t.Fatalf("key = %q, want 12 hex characters", first)
	}
	if second := key("/tmp/a b/ąę"); second != first {
		t.Fatalf("key changed: %q then %q", first, second)
	}
}

func TestCacheRootUsesEnvironmentOverride(t *testing.T) {
	t.Setenv("KOTLIN_LSP_CACHE", "/custom/cache")

	if got := CacheRoot(); got != "/custom/cache" {
		t.Fatalf("CacheRoot = %q", got)
	}
	if got, want := CacheDir("/r"), filepath.Join("/custom/cache", key("/r")); got != want {
		t.Fatalf("CacheDir = %q, want %q", got, want)
	}
}

func TestCacheRootDefaultsToHomeCache(t *testing.T) {
	t.Setenv("KOTLIN_LSP_CACHE", "")
	t.Setenv("HOME", "/home/x")

	if got, want := CacheRoot(), "/home/x/.cache/kotlin-lsp"; got != want {
		t.Fatalf("CacheRoot = %q, want %q", got, want)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	config := []string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "protocol.file.allow=always"}
	if output, err := exec.Command("git", append(config, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func TestSharedServerDirIsOneFolderForEachGitRepo(t *testing.T) {
	t.Setenv("KOTLIN_LSP_CACHE", t.TempDir())
	// The user configuration can start an fsmonitor daemon for each repo.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	base := t.TempDir()
	library, main, linked := filepath.Join(base, "library"), filepath.Join(base, "main"), filepath.Join(base, "linked")
	for _, repo := range []string{library, main} {
		touch(t, filepath.Join(repo, "android", "settings.gradle.kts"))
		git(t, repo, "init", "-q")
		git(t, repo, "add", "-A")
		git(t, repo, "commit", "-q", "-m", "init")
	}
	git(t, main, "submodule", "--quiet", "add", library, "sub")
	git(t, main, "worktree", "add", "-q", linked)
	outside := filepath.Join(base, "outside")
	touch(t, filepath.Join(outside, "settings.gradle.kts"))

	shared := SharedServerDir(main)

	for _, same := range []string{filepath.Join(main, "android"), linked, filepath.Join(linked, "android")} {
		if got := SharedServerDir(same); got != shared {
			t.Errorf("server of %s = %s, want %s of the main worktree", same, got, shared)
		}
	}
	for _, other := range []string{filepath.Join(main, "sub"), library, outside} {
		if got := SharedServerDir(other); got == shared {
			t.Errorf("server of %s = %s, want another one than the main worktree", other, got)
		}
	}
	if got := SharedServerDir(outside); got != ServerDir(outside) {
		t.Errorf("server of a root outside git = %s, want its own server %s", got, ServerDir(outside))
	}
}

func TestMainRootIsSameFolderOfMainCheckout(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// git prints the real path of a worktree.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in := func(path string) string { return filepath.Join(base, path) }
	touch(t, in("main/android/settings.gradle.kts"))
	touch(t, in("outside/settings.gradle.kts"))
	git(t, in("main"), "init", "-q")
	git(t, in("main"), "add", "-A")
	git(t, in("main"), "commit", "-q", "-m", "init")
	git(t, in("main"), "worktree", "add", "-q", in("linked"))
	git(t, base, "clone", "-q", "--bare", in("main"), in("bare/.git"))
	git(t, in("bare/.git"), "worktree", "add", "-q", in("bare/linked"))
	git(t, base, "init", "-q", in("parent"))
	git(t, in("parent"), "submodule", "--quiet", "add", in("main"), "sub")

	for path, want := range map[string]string{
		"linked":             in("main"),
		"linked/android":     in("main/android"),
		"main/android":       "",
		"outside":            "",
		"bare/linked":        "",
		"parent/sub/android": "",
	} {
		mainRoot, found := MainRoot(in(path))

		if mainRoot != want || found != (want != "") {
			t.Errorf("MainRoot(%s) = %q, %v, want %q", path, mainRoot, found, want)
		}
	}
}
