package core

import (
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNewIDULIDFormatAndTimestamp(t *testing.T) {
	before := time.Now().UnixMilli()
	id := NewID()
	after := time.Now().UnixMilli()
	if !regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`).MatchString(id) {
		t.Fatalf("not a canonical uppercase ULID: %q", id)
	}
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var millis int64
	for _, c := range id[:10] {
		millis = millis*32 + int64(strings.IndexRune(alphabet, c))
	}
	if millis < before || millis > after {
		t.Fatalf("ULID timestamp %d outside generation interval [%d, %d]", millis, before, after)
	}
}

func TestNewIDConcurrentUniqueness(t *testing.T) {
	const workers, perWorker = 32, 256
	ids := make(chan string, workers*perWorker)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWorker {
				ids <- NewID()
			}
		}()
	}
	wg.Wait()
	close(ids)
	seen := make(map[string]bool, workers*perWorker)
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate ID: %s", id)
		}
		seen[id] = true
	}
	if len(seen) != workers*perWorker {
		t.Fatalf("generated %d IDs, want %d", len(seen), workers*perWorker)
	}
}
