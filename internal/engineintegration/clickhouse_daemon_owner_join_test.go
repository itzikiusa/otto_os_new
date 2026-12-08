//go:build otto_clickhouse_interop

package engineintegration

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestDaemonInteropOriginalRunJoinRetainsStackAfterFirstTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original := make(chan error, 1)
		returned := make(chan error, 1)
		notices := 0
		go func() { returned <- waitDaemonInteropRun(original, func() { notices++ }) }()
		time.Sleep(15 * time.Second)
		synctest.Wait()
		if notices != 1 {
			t.Fatal("original15s failure diagnostic missing", notices)
		}
		select {
		case <-returned:
			t.Fatal("original Run owner abandoned at first timeout")
		default:
		}
		time.Sleep(25 * time.Second)
		synctest.Wait()
		if notices != 1 {
			t.Fatal("unjoined owner produced repeated diagnostics", notices)
		}
		select {
		case <-returned:
			t.Fatal("original Run owner replaced or released during retry")
		default:
		}
		terminal := errors.New("original Run terminal diagnostic")
		original <- terminal
		synctest.Wait()
		select {
		case err := <-returned:
			if !errors.Is(err, terminal) {
				t.Fatal("original terminal error discarded", err)
			}
		default:
			t.Fatal("same original Run completion not observed")
		}
	})
}
func TestDaemonInteropOriginalRunImmediateResultPreservesNilAndError(t *testing.T) {
	for _, terminal := range []error{nil, errors.New("original startup/shutdown error")} {
		synctest.Test(t, func(t *testing.T) {
			original := make(chan error, 1)
			original <- terminal
			called := false
			start := time.Now()
			err := waitDaemonInteropRun(original, func() { called = true })
			if !errors.Is(err, terminal) || called || !time.Now().Equal(start) {
				t.Fatal("original immediate Run result changed", err, called)
			}
		})
	}
}
