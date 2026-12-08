package secrets

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type memoryStore struct {
	mu               sync.Mutex
	m                map[string]string
	gets             int
	err              error
	started, release chan struct{}
}

func (m *memoryStore) Get(k string) (string, bool, error) {
	m.mu.Lock()
	m.gets++
	v, ok := m.m[k]
	e := m.err
	m.mu.Unlock()
	if m.started != nil {
		m.started <- struct{}{}
		<-m.release
	}
	return v, ok, e
}
func (m *memoryStore) Put(k, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[k] = v
	return m.err
}
func (m *memoryStore) Delete(k string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.m, k)
	return m.err
}
func TestCacheAbsenceExpiryErrorsAndBound(t *testing.T) {
	b := &memoryStore{m: map[string]string{}}
	c := NewCache(b, time.Minute)
	c.Get("none")
	c.Get("none")
	if b.gets != 1 {
		t.Fatal("missing not cached")
	}
	if e := c.Put("none", "v"); e != nil {
		t.Fatal(e)
	}
	v, ok, e := c.Get("none")
	if e != nil || !ok || v != "v" {
		t.Fatal("put stale")
	}
	c.Delete("none")
	_, ok, e = c.Get("none")
	if e != nil || ok {
		t.Fatal("delete stale")
	}
	b.err = errors.New("backend")
	c.Get("bad")
	c.Get("bad")
	if _, _, cached := c.GetCached("bad"); cached {
		t.Fatal("error cached")
	}
	b.err = nil
	for i := 0; i < 1100; i++ {
		c.Get(fmt.Sprint(i))
	}
	if c.Len() > 1024 {
		t.Fatal("unbounded")
	}
	c = NewCache(b, 0)
	c.Get("none")
	if _, _, cached := c.GetCached("none"); cached {
		t.Fatal("expired served")
	}
}
func TestCacheReadRacingWriteCannotRememberStale(t *testing.T) {
	b := &memoryStore{m: map[string]string{"k": "old"}, started: make(chan struct{}, 1), release: make(chan struct{})}
	c := NewCache(b, time.Minute)
	done := make(chan struct{})
	go func() { c.Get("k"); close(done) }()
	<-b.started
	c.Put("k", "new")
	close(b.release)
	<-done
	if _, _, cached := c.GetCached("k"); cached {
		t.Fatal("stale racing read cached")
	}
}
