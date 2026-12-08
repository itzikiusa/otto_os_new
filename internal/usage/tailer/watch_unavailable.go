//go:build !darwin || !cgo || otto_no_fsevents

package tailer

import "errors"

func OpenNativeWatch(func(WatchBatch)) (WatchStream, error) {
	return nil, errors.New("usage FSEvents watcher unavailable; polling every 20 seconds")
}
