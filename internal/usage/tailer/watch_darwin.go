//go:build darwin && cgo && !otto_no_fsevents

package tailer

import (
	"github.com/fsnotify/fsevents"
	"path/filepath"
	"sync"
	"time"
)

type nativeWatch struct {
	streams    map[string]*fsevents.EventStream
	stop, done chan struct{}
	events     chan []fsevents.Event
	once       sync.Once
}

func OpenNativeWatch(callback func(WatchBatch)) (WatchStream, error) {
	w := &nativeWatch{streams: map[string]*fsevents.EventStream{}, stop: make(chan struct{}), done: make(chan struct{}), events: make(chan []fsevents.Event, 64)}
	go func() {
		defer close(w.done)
		for {
			select {
			case <-w.stop:
				return
			case events := <-w.events:
				batch := WatchBatch{}
				for _, e := range events {
					if e.Flags&(fsevents.MustScanSubDirs|fsevents.UserDropped|fsevents.KernelDropped|fsevents.EventIDsWrapped|fsevents.RootChanged) != 0 {
						batch.Rescan = true
					}
					p := e.Path
					if !filepath.IsAbs(p) {
						p = "/" + p
					}
					batch.Paths = append(batch.Paths, p)
				}
				callback(batch)
			}
		}
	}()
	return w, nil
}
func (w *nativeWatch) EnsureRoots(roots []string) {
	for _, r := range roots {
		if w.streams[r] != nil || !watchableRoot(r) {
			continue
		}
		stream := &fsevents.EventStream{Paths: []string{r}, Events: w.events, Latency: 500 * time.Millisecond, Flags: fsevents.FileEvents | fsevents.WatchRoot}
		if stream.Start() == nil {
			w.streams[r] = stream
		}
	}
}
func (w *nativeWatch) Close() error {
	w.once.Do(func() {
		for _, s := range w.streams {
			s.Stop()
		}
		close(w.stop)
		<-w.done
	})
	return nil
}
