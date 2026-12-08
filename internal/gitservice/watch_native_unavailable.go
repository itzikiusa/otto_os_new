//go:build (!darwin && !linux) || (darwin && !cgo) || otto_no_fsevents

package gitservice

func OpenNativeWatch([]string, func(WatchBatch)) (WatchStream, error) {
	return nil, ErrWatchUnavailable
}
