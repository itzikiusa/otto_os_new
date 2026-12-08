//go:build darwin && cgo && !otto_no_fsevents

package gitservice

import (
	"github.com/fsnotify/fsevents"
	"path/filepath"
	"sync"
	"time"
)

type nativeWatch struct {
	stream     *fsevents.EventStream
	stop, done chan struct{}
	once       sync.Once
}

// OpenNativeWatch owns one recursive FSEvents stream, including linked-worktree
// metadata roots. The consumer keeps draining while Stop joins native callbacks.
func OpenNativeWatch(paths []string, callback func(WatchBatch)) (WatchStream, error) {
	events := make(chan []fsevents.Event, 64)
	stream := &fsevents.EventStream{Paths: paths, Events: events, Latency: 50 * time.Millisecond, Flags: fsevents.FileEvents | fsevents.NoDefer | fsevents.WatchRoot}
	watch := &nativeWatch{stream: stream, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(watch.done)
		for {
			select {
			case <-watch.stop:
				return
			case native := <-events:
				batch := WatchBatch{}
				for _, event := range native {
					if event.Flags&(fsevents.MustScanSubDirs|fsevents.UserDropped|fsevents.KernelDropped|fsevents.EventIDsWrapped|fsevents.RootChanged) != 0 {
						batch.Rescan = true
					}
					path := event.Path
					if !filepath.IsAbs(path) {
						path = string(filepath.Separator) + path
					}
					batch.Paths = append(batch.Paths, filepath.Clean(path))
				}
				callback(batch)
			}
		}
	}()
	if err := stream.Start(); err != nil {
		close(watch.stop)
		<-watch.done
		return nil, err
	}
	return watch, nil
}
func (w *nativeWatch) Close() error {
	w.once.Do(func() { w.stream.Stop(); close(w.stop); <-w.done })
	return nil
}
