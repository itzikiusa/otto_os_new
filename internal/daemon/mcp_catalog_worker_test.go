package daemon

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"otto/internal/spa"
)

func TestMCPDiscoveryWarmupCoalescesWithoutBlockingLibrary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		held := make(chan struct{})
		release := sync.OnceFunc(func() { close(held) })
		defer release()
		var checks int
		prepare := prepareMCPProviderCatalog(ctx, func() {
			checks++
			<-held
		})
		prepare()
		synctest.Wait()
		for range 10 {
			prepare()
		}
		synctest.Wait()
		if checks != 1 {
			t.Fatal("a held verifier admitted another Library warm-up")
		}
		release()
		synctest.Wait()
		prepare()
		synctest.Wait()
		if checks != 1 {
			t.Fatal("a burst triggered a second verifier pass")
		}
		time.Sleep(time.Second)
		prepare()
		synctest.Wait()
		if checks != 2 {
			t.Fatal("a subsequent Library load could not refresh the verifier")
		}
		cancel()
		time.Sleep(time.Second)
		prepare()
		synctest.Wait()
		if checks != 2 {
			t.Fatal("application cancellation admitted a new check")
		}
	})
}

func TestMCPDiscoveryWorkerDeclinesAbsentInstalledPackage(t *testing.T) {
	packages := spa.NewFirstPartyPluginUI(t.TempDir())
	project := boundedMCPProviderCatalog(func() (spa.CachedMCPWorker, bool) {
		return packages.TryCachedMCPWorker(mcpCatalogWorkerSHA)
	}, func(context.Context, spa.CachedMCPWorker, []byte) []byte {
		t.Error("a cold or missing package reached process launch")
		return nil
	})
	for range 2 {
		if result, ok := project(context.Background(), []byte(`{"tools":[{"name":"fixture"}]}`)); ok || result != nil {
			t.Fatal("absent package did not decline to the normal native read")
		}
	}
}

func TestMCPDiscoveryWorkerReplyHasHardBound(t *testing.T) {
	reply := &mcpCatalogReply{}
	if n, err := reply.Write(make([]byte, mcpCatalogFrameSize)); err != nil || n != mcpCatalogFrameSize {
		t.Fatal("exact bounded response rejected")
	}
	if n, err := reply.Write([]byte{1}); err == nil || n != 0 || reply.buffer.Len() != mcpCatalogFrameSize {
		t.Fatal("oversized response grew the buffer")
	}
}

func TestMCPDiscoveryWorkerTimeoutKeepsItsAttemptPermit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		held := make(chan struct{})
		release := sync.OnceFunc(func() { close(held) })
		defer release()
		var starts int
		var lookups int
		project := boundedMCPProviderCatalog(func() (spa.CachedMCPWorker, bool) {
			lookups++
			return spa.CachedMCPWorker{}, true
		}, func(_ context.Context, _ spa.CachedMCPWorker, _ []byte) []byte {
			starts++
			if starts == 1 {
				// Model filesystem work that cannot observe cancellation.
				<-held
			}
			return []byte("[]")
		})
		input := []byte(`{"tools":[{"name":"fixture"}]}`)
		if _, ok := project(t.Context(), input); ok {
			t.Fatal("held attempt survived its virtual deadline")
		}
		if _, ok := project(t.Context(), input); ok || lookups != 1 {
			t.Fatal("timed-out attempt permitted a queued successor")
		}
		release()
		synctest.Wait()
		if output, ok := project(t.Context(), input); !ok || string(output) != "[]" || starts != 2 {
			t.Fatal("slot did not become reusable after actual work retired")
		}
	})
}
