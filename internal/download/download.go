package download

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// baseURL is a variable so that tests can point it at a local server.
var baseURL = "https://services.gradle.org/distributions"

// The long limit only stops a hung connection, which would hold the download lock.
var client = &http.Client{Timeout: 15 * time.Minute}

type missingSources struct {
	AndroidPlatforms []string `json:"androidPlatforms"`
	GradleVersions   []string `json:"gradleVersions"`
}

// Start runs Run in a background process, only for a list of missing sources that an import wrote
// after the last start.
func Start(cacheDir string) error {
	missingPath := filepath.Join(cacheDir, missingFileName)
	missingInfo, err := os.Stat(missingPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read time of %s: %w", missingPath, err)
	}
	startedPath := filepath.Join(cacheDir, startedFileName)
	if startedInfo, err := os.Stat(startedPath); err == nil && startedInfo.ModTime().Equal(missingInfo.ModTime()) {
		return nil
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find own executable: %w", err)
	}
	cacheRoot := root.CacheRoot()
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return fmt.Errorf("create cache folder %s: %w", cacheRoot, err)
	}
	logPath := filepath.Join(cacheRoot, "download.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open download log %s: %w", logPath, err)
	}
	defer log.Close()
	child := exec.Command(executable, "download", cacheDir)
	child.Stdout = log
	child.Stderr = log
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		return fmt.Errorf("start download process %s: %w", executable, err)
	}
	if err := child.Process.Release(); err != nil {
		return err
	}
	// The time of the list, not the current time, so that a coarse file time cannot hide a new list.
	if err := os.WriteFile(startedPath, nil, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", startedPath, err)
	}
	if err := os.Chtimes(startedPath, missingInfo.ModTime(), missingInfo.ModTime()); err != nil {
		return fmt.Errorf("set the list time on %s: %w", startedPath, err)
	}
	return nil
}

const (
	missingFileName = "missing-sources.json"
	// The time of the list of missing sources at the last start.
	startedFileName = "download-started"
)

// Run waits for the lock, because the download that holds it can be for another root.
func Run(cacheDir string) error {
	cacheRoot := root.CacheRoot()
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return fmt.Errorf("create cache folder %s: %w", cacheRoot, err)
	}
	lockPath := filepath.Join(cacheRoot, "download.lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("open lock %s: %w", lockPath, err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", lockPath, err)
	}

	missingPath := filepath.Join(cacheDir, missingFileName)
	data, err := os.ReadFile(missingPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", missingPath, err)
	}
	var missing missingSources
	if err := json.Unmarshal(data, &missing); err != nil {
		return fmt.Errorf("parse %s: %w", missingPath, err)
	}

	var errs []error
	for _, platform := range missing.AndroidPlatforms {
		errs = append(errs, sdkSources(platform))
	}
	for _, version := range missing.GradleVersions {
		errs = append(errs, gradleSources(filepath.Join(cacheRoot, "gradle-sources"), version))
	}
	return errors.Join(errs...)
}

func sdkSources(platform string) error {
	packageName := "sources/" + platform
	output, err := exec.Command("android", "sdk", "install", packageName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("android sdk install %s: %w: %s", packageName, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func gradleSources(sourcesDir, version string) error {
	name := "gradle-" + version
	finalDir := filepath.Join(sourcesDir, name)
	if _, err := os.Stat(finalDir); err == nil {
		return nil
	}
	if err := os.MkdirAll(sourcesDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", sourcesDir, err)
	}

	url := baseURL + "/" + name + "-src.zip"
	wantChecksum, err := fetchChecksum(url + ".sha256")
	if err != nil {
		return err
	}
	archive, err := os.CreateTemp(sourcesDir, name+"-*.zip")
	if err != nil {
		return fmt.Errorf("create temporary file in %s: %w", sourcesDir, err)
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	gotChecksum, err := fetchTo(archive, url)
	if err != nil {
		return err
	}
	if gotChecksum != wantChecksum {
		return fmt.Errorf("checksum of %s is %s, want %s", url, gotChecksum, wantChecksum)
	}

	partialDir := finalDir + ".partial"
	if err := os.RemoveAll(partialDir); err != nil {
		return fmt.Errorf("remove %s: %w", partialDir, err)
	}
	if err := extractSrcMain(archive.Name(), name, partialDir); err != nil {
		os.RemoveAll(partialDir)
		return err
	}
	if err := os.Rename(partialDir, finalDir); err != nil {
		os.RemoveAll(partialDir)
		return fmt.Errorf("rename %s to %s: %w", partialDir, finalDir, err)
	}
	return nil
}

// get returns the body of url. The caller closes it.
func get(url string) (io.ReadCloser, error) {
	response, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", url, err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("get %s: %s", url, response.Status)
	}
	return response.Body, nil
}

func fetchChecksum(url string) (string, error) {
	responseBody, err := get(url)
	if err != nil {
		return "", err
	}
	defer responseBody.Close()
	body, err := io.ReadAll(responseBody)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", url, err)
	}
	fields := strings.Fields(string(body))
	if len(fields) == 0 {
		return "", fmt.Errorf("checksum file %s is empty", url)
	}
	return fields[0], nil
}

func fetchTo(target *os.File, url string) (string, error) {
	body, err := get(url)
	if err != nil {
		return "", err
	}
	defer body.Close()
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(target, hash), body); err != nil {
		return "", fmt.Errorf("download %s to %s: %w", url, target.Name(), err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func extractSrcMain(archivePath, topDir, targetDir string) error {
	reader, err := zip.OpenReader(archivePath)
	// The stdlib reports names with ".." but still returns a reader. The check below rejects them
	// with a message that names the entry.
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return fmt.Errorf("open archive %s: %w", archivePath, err)
	}
	defer reader.Close()

	extracted := 0
	for _, entry := range reader.File {
		relative, found := strings.CutPrefix(entry.Name, topDir+"/")
		if !found || !entry.Mode().IsRegular() || !hasSrcMain(relative) {
			continue
		}
		if !filepath.IsLocal(relative) {
			return fmt.Errorf("archive entry %q leaves the target folder %s", entry.Name, targetDir)
		}
		if err := extractFile(entry, filepath.Join(targetDir, relative)); err != nil {
			return err
		}
		extracted++
	}
	if extracted == 0 {
		return fmt.Errorf("archive %s has no src/main files in %s/", archivePath, topDir)
	}
	return nil
}

func hasSrcMain(path string) bool {
	return strings.Contains("/"+path, "/src/main/")
}

func extractFile(entry *zip.File, targetPath string) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return fmt.Errorf("create folder of %s: %w", targetPath, err)
	}
	source, err := entry.Open()
	if err != nil {
		return fmt.Errorf("open archive entry %q: %w", entry.Name, err)
	}
	defer source.Close()
	target, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", targetPath, err)
	}
	if _, err := io.Copy(target, source); err != nil {
		target.Close()
		return fmt.Errorf("extract %q to %s: %w", entry.Name, targetPath, err)
	}
	return target.Close()
}
