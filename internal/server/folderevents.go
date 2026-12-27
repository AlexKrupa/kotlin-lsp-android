package server

import (
	"errors"
	"fmt"
	"syscall"
	"time"
)

// folderEvents waits for new, deleted, and renamed entries of folders. It uses a kernel queue and not
// FSEvents, because macOS allows only 1024 FSEvents clients.
type folderEvents struct {
	queue    int
	handlers map[int]func()
}

func newFolderEvents() (*folderEvents, error) {
	queue, err := syscall.Kqueue()
	if err != nil {
		return nil, fmt.Errorf("create kernel queue: %w", err)
	}
	syscall.CloseOnExec(queue)
	return &folderEvents{queue: queue, handlers: map[int]func(){}}, nil
}

// watch calls onChange once at once, because a change can come before the registration. Then wait
// calls it after each change of the entries of dir. A write into a file of dir is no change.
func (events *folderEvents) watch(dir string, onChange func()) error {
	folder, err := syscall.Open(dir, syscall.O_EVTONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open folder %s: %w", dir, err)
	}
	change := syscall.Kevent_t{Fflags: syscall.NOTE_WRITE}
	// EV_CLEAR keeps a change that comes during onChange for the next wait.
	syscall.SetKevent(&change, folder, syscall.EVFILT_VNODE, syscall.EV_ADD|syscall.EV_CLEAR)
	if _, err := syscall.Kevent(events.queue, []syscall.Kevent_t{change}, nil, nil); err != nil {
		syscall.Close(folder)
		return fmt.Errorf("watch folder %s: %w", dir, err)
	}
	events.handlers[folder] = onChange
	onChange()
	return nil
}

// wait handles the changes until the deadline.
func (events *folderEvents) wait(deadline time.Time) error {
	received := make([]syscall.Kevent_t, 8)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil
		}
		timeout := syscall.NsecToTimespec(int64(remaining))
		count, err := syscall.Kevent(events.queue, nil, received, &timeout)
		// The Go runtime sends signals to its own threads.
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("wait for folder changes: %w", err)
		}
		for _, event := range received[:count] {
			events.handlers[int(event.Ident)]()
		}
	}
}

func (events *folderEvents) close() {
	for folder := range events.handlers {
		syscall.Close(folder)
	}
	syscall.Close(events.queue)
}
