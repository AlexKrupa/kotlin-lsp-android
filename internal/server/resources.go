package server

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsevents"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/rclass"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
)

const resourceEventLatency = 50 * time.Millisecond

// resourceWatch uses one FSEvents stream, because macOS allows only 1024.
type resourceWatch struct {
	serverDir string
	worktrees map[string]*resourceWorktree
	paths     []string
	// failedPaths prevents a new try at each event.
	failedPaths []string
	stream      *fsevents.EventStream
	events      chan []fsevents.Event
}

type resourceWorktree struct {
	rootPath string
	listPath string
	writer   *rclass.Writer
	isRead   bool
}

// watchResources looks for new and removed worktrees after each value of changed.
func watchResources(serverDir string, changed <-chan struct{}) (stop func()) {
	watch := &resourceWatch{serverDir: serverDir, worktrees: map[string]*resourceWorktree{}, events: make(chan []fsevents.Event)}
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-done:
				watch.close()
				return
			case <-changed:
				watch.updateWorktrees()
			case events := <-watch.events:
				watch.handle(events)
			}
		}
	}()
	return sync.OnceFunc(func() {
		close(done)
		<-ended
	})
}

func (watch *resourceWatch) updateWorktrees() {
	opened := openedWorktrees(watch.serverDir)
	for cacheDir := range watch.worktrees {
		if !slices.Contains(opened, cacheDir) {
			delete(watch.worktrees, cacheDir)
		}
	}
	for _, cacheDir := range opened {
		if watch.worktrees[cacheDir] != nil {
			continue
		}
		rootPath, err := os.ReadFile(filepath.Join(cacheDir, rootFileName))
		if err != nil {
			continue
		}
		watch.worktrees[cacheDir] = &resourceWorktree{
			rootPath: rclass.ResolveLinks(string(rootPath)),
			listPath: rclass.ResolveLinks(sources.ModuleListFile(cacheDir)),
			writer:   sources.RClassWriter(cacheDir),
		}
	}
	watch.failedPaths = nil
	watch.updateStream()
}

func (watch *resourceWatch) handle(events []fsevents.Event) {
	eventsLost := false
	var paths []string
	for _, event := range events {
		eventsLost = eventsLost || event.Flags&fsevents.MustScanSubDirs != 0
		paths = append(paths, event.Path)
	}
	for _, worktree := range watch.worktrees {
		if eventsLost || slices.Contains(paths, worktree.listPath) {
			worktree.isRead = false
		}
		worktree.update(paths)
	}
	watch.updateStream()
}

func (watch *resourceWatch) updateStream() {
	for {
		paths := watch.streamPaths()
		failedBefore := watch.failedPaths != nil && slices.Equal(paths, watch.failedPaths)
		if slices.Equal(paths, watch.paths) || failedBefore || !watch.replaceStream(paths) {
			return
		}
	}
}

// replaceStream keeps the old stream if all FSEvents clients are in use.
func (watch *resourceWatch) replaceStream(paths []string) (replaced bool) {
	var stream *fsevents.EventStream
	if len(paths) > 0 {
		stream = &fsevents.EventStream{
			Paths:   paths,
			Events:  watch.events,
			Latency: resourceEventLatency,
			Flags:   fsevents.FileEvents | fsevents.NoDefer,
		}
		if err := stream.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: watch the resources of %s: %v\n", strings.Join(paths, ", "), err)
			watch.failedPaths = paths
			return false
		}
	}
	if old := watch.stream; old != nil {
		go func() {
			// Stop drops the events that wait for the latency.
			time.Sleep(4 * resourceEventLatency)
			old.Stop()
		}()
	}
	oldPaths := watch.paths
	watch.stream, watch.paths, watch.failedPaths = stream, paths, nil
	// No event reports an earlier change of a new path.
	for _, worktree := range watch.worktrees {
		isNew := func(path string) bool { return !slices.Contains(oldPaths, path) }
		if slices.ContainsFunc(worktree.paths(), isNew) {
			worktree.isRead = false
			worktree.update(nil)
		}
	}
	return true
}

func (watch *resourceWatch) streamPaths() []string {
	var paths []string
	for _, worktree := range watch.worktrees {
		paths = append(paths, worktree.paths()...)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (watch *resourceWatch) close() {
	if watch.stream == nil {
		return
	}
	stopped := make(chan struct{})
	go func() {
		watch.stream.Stop()
		close(stopped)
	}()
	for {
		select {
		case <-watch.events:
		case <-stopped:
			return
		}
	}
}

func (worktree *resourceWorktree) paths() []string {
	paths := []string{worktree.rootPath, filepath.Dir(worktree.listPath)}
	for _, folder := range worktree.writer.Folders() {
		if !strings.HasPrefix(folder, worktree.rootPath+"/") {
			paths = append(paths, folder)
		}
	}
	return paths
}

func (worktree *resourceWorktree) update(changedPaths []string) {
	// A write would create the cache folder of a removed worktree again.
	if !exists(worktree.rootPath) || !exists(worktree.listPath) {
		worktree.isRead = false
		return
	}
	var err error
	if worktree.isRead {
		err = worktree.writer.Update(changedPaths)
	} else {
		err = worktree.writer.WriteAll()
		worktree.isRead = true
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: write the R classes of %s: %v\n", worktree.rootPath, err)
	}
}

func openedWorktrees(serverDir string) []string {
	pid, err := readPID(serverDir)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(worktreesOf(serverDir), func(cacheDir string) bool {
		_, recorded, _ := recordedServer(cacheDir, serverFileName)
		return recorded != pid
	})
}
