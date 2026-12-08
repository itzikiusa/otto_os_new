package dbviewer

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type secretFixture struct {
	mu    sync.Mutex
	value string
	found bool
	err   error
	reads int
}

func (s *secretFixture) Get(string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	return s.value, s.found, s.err
}
func (s *secretFixture) Put(string, string) error { panic("read-only fixture") }
func (s *secretFixture) Delete(string) error      { panic("read-only fixture") }
func TestCompletionSecretCacheOnlyCompletionPopulatesFreshReadsAlwaysReachStore(t *testing.T) {
	now := time.Unix(100, 0)
	backend := &secretFixture{value: "fixture-one", found: true}
	reader := newSecretReader(backend, func() time.Time { return now })
	if value := mustValue(reader.get("reference", false)); value == nil || *value != "fixture-one" {
		t.Fatal("fresh read")
	}
	if len(reader.entries) != 0 {
		t.Fatal("ordinary query populated completion cache")
	}
	_ = mustValue(reader.get("reference", true))
	_ = mustValue(reader.get("reference", true))
	if backend.reads != 2 {
		t.Fatal("completion miss/hit", backend.reads)
	}
	backend.value = "fixture-two"
	_ = mustValue(reader.get("reference", false))
	value := mustValue(reader.get("reference", true))
	if value == nil || *value != "fixture-two" || backend.reads != 3 {
		t.Fatal("fresh read did not refresh existing completion entry")
	}
	// Return pointers are private copies, not a mutable cache cell.
	*value = "caller mutation"
	if got := mustValue(reader.get("reference", true)); *got != "fixture-two" {
		t.Fatal("caller changed cached secret")
	}
	now = now.Add(30 * time.Second)
	backend.value = "fixture-three"
	if got := mustValue(reader.get("reference", true)); *got != "fixture-three" || backend.reads != 4 {
		t.Fatal("expiry boundary")
	}
	reader.forget("reference")
	_ = mustValue(reader.get("reference", true))
	if backend.reads != 5 {
		t.Fatal("forget did not evict")
	}
}
func TestCompletionSecretCacheNegativeHitsErrorsAndHitPathSweep(t *testing.T) {
	now := time.Unix(100, 0)
	backend := &secretFixture{}
	reader := newSecretReader(backend, func() time.Time { return now })
	if got := mustValue(reader.get("old", true)); got != nil {
		t.Fatal("missing secret")
	}
	_ = mustValue(reader.get("old", true))
	if backend.reads != 1 {
		t.Fatal("negative cache lost")
	}
	now = now.Add(20 * time.Second)
	_ = mustValue(reader.get("recent", true))
	now = now.Add(10 * time.Second)
	_ = mustValue(reader.get("recent", true))
	if _, ok := reader.entries["old"]; ok {
		t.Fatal("hit path retained expired plaintext")
	}
	backend.err = errors.New("fixture backend refused")
	if _, e := reader.get("failed", true); e == nil {
		t.Fatal("backend error swallowed")
	}
	if _, ok := reader.entries["failed"]; ok {
		t.Fatal("error cached as missing secret")
	}
}
