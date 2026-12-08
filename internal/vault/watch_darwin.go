//go:build darwin && cgo && !otto_no_fsevents

package vault

import (
	"github.com/fsnotify/fsevents"
	"strings"
	"sync"
)

func startVaultNativeWatch(root string, callback func(watchTouch, error)) (func(), error) {
	// Keep draining until native Stop has joined callbacks; reversing that order
	// can deadlock a callback trying to publish its final event batch.
	events := make(chan []fsevents.Event, watchQueueSize)
	stream := &fsevents.EventStream{Paths: []string{root}, Events: events, Latency: 0, Flags: fsevents.FileEvents | fsevents.NoDefer}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case batch := <-events:
				touch := watchTouch{paths: []string{}}
				if len(batch) > watchMaxPaths {
					touch.rescan = true
				} else {
					for _, event := range batch {
						if event.Flags&(fsevents.MustScanSubDirs|fsevents.UserDropped|fsevents.KernelDropped|fsevents.EventIDsWrapped|fsevents.RootChanged) != 0 {
							touch.rescan = true
							touch.paths = nil
							break
						}
						path := event.Path
						if !strings.HasPrefix(path, "/") {
							path = "/" + path
						}
						touch.paths = append(touch.paths, path)
					}
				}
				callback(touch, nil)
			}
		}
	}()
	if err := stream.Start(); err != nil {
		close(stop)
		<-done
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { stream.Stop(); close(stop); <-done }) }, nil
}
