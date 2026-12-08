//go:build linux && !otto_no_fsevents

package gitservice

import (
	"encoding/binary"
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type nativeWatch struct {
	fd         int
	stop, done chan struct{}
	once       sync.Once
	paths      map[int]string
	callback   func(WatchBatch)
}

func OpenNativeWatch(roots []string, callback func(WatchBatch)) (WatchStream, error) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	watch := &nativeWatch{fd: fd, stop: make(chan struct{}), done: make(chan struct{}), paths: map[int]string{}, callback: callback}
	for _, root := range roots {
		if err := watch.addTree(root); err != nil {
			unix.Close(fd)
			return nil, err
		}
	}
	go watch.run()
	return watch, nil
}
func (w *nativeWatch) addTree(root string) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		wd, err := unix.InotifyAddWatch(w.fd, path, unix.IN_CREATE|unix.IN_DELETE|unix.IN_MODIFY|unix.IN_ATTRIB|unix.IN_MOVED_FROM|unix.IN_MOVED_TO|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_ONLYDIR|unix.IN_DONT_FOLLOW)
		if err != nil {
			return err
		}
		w.paths[wd] = path
		return nil
	})
}
func (w *nativeWatch) run() {
	defer close(w.done)
	buffer := make([]byte, 64<<10)
	for {
		select {
		case <-w.stop:
			return
		default:
		}
		poll := []unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLIN}}
		if _, err := unix.Poll(poll, 250); err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			w.callback(WatchBatch{Rescan: true})
			return
		}
		if poll[0].Revents&unix.POLLIN == 0 {
			continue
		}
		n, err := unix.Read(w.fd, buffer)
		if err != nil {
			if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
				continue
			}
			w.callback(WatchBatch{Rescan: true})
			return
		}
		batch := WatchBatch{}
		for offset := 0; offset+unix.SizeofInotifyEvent <= n; {
			event := buffer[offset:]
			wd := int(int32(binary.NativeEndian.Uint32(event)))
			mask := binary.NativeEndian.Uint32(event[4:])
			length := int(binary.NativeEndian.Uint32(event[12:]))
			end := offset + unix.SizeofInotifyEvent + length
			if end > n {
				batch.Rescan = true
				break
			}
			name := strings.TrimRight(string(buffer[offset+unix.SizeofInotifyEvent:end]), "\x00")
			offset = end
			if mask&unix.IN_Q_OVERFLOW != 0 {
				batch.Rescan = true
				continue
			}
			root, ok := w.paths[wd]
			if !ok {
				continue
			}
			if mask&unix.IN_IGNORED != 0 {
				delete(w.paths, wd)
				continue
			}
			path := root
			if name != "" {
				path = filepath.Join(root, name)
			}
			batch.Paths = append(batch.Paths, path)
			if mask&unix.IN_ISDIR != 0 && mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
				if err := w.addTree(path); err != nil {
					batch.Rescan = true
				}
			}
			if mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 {
				for id, p := range w.paths {
					if p == root || strings.HasPrefix(p, root+string(filepath.Separator)) {
						unix.InotifyRmWatch(w.fd, uint32(id))
						delete(w.paths, id)
					}
				}
			}
		}
		if len(batch.Paths) > 0 || batch.Rescan {
			w.callback(batch)
		}
	}
}
func (w *nativeWatch) Close() error {
	var err error
	w.once.Do(func() { close(w.stop); <-w.done; err = unix.Close(w.fd) })
	return err
}
