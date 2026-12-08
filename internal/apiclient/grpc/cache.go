package grpcclient

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"sync"
	"time"
)

type timed[T any] struct {
	value T
	at    time.Time
}
type ttl[T any] struct {
	mu       sync.Mutex
	values   map[string]timed[T]
	duration time.Duration
	cap      int
}

func newTTL[T any](d time.Duration, cap int) *ttl[T] {
	return &ttl[T]{values: map[string]timed[T]{}, duration: d, cap: cap}
}
func (c *ttl[T]) get(key string) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for k, v := range c.values {
		if now.Sub(v.at) >= c.duration {
			delete(c.values, k)
		}
	}
	v, ok := c.values[key]
	if ok {
		v.at = now
		c.values[key] = v
	}
	return v.value, ok
}
func (c *ttl[T]) put(key string, v T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.values[key]; !ok && len(c.values) >= c.cap {
		old := ""
		var at time.Time
		for k, x := range c.values {
			if old == "" || x.at.Before(at) {
				old = k
				at = x.at
			}
		}
		delete(c.values, old)
	}
	c.values[key] = timed[T]{v, time.Now()}
}
func shaKey(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], uint64(len(p)))
		h.Write(b[:])
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}
func reflectKey(url string, headers []KV, local bool) string {
	flag := "0"
	if local {
		flag = "1"
	}
	p := []string{url, flag}
	for _, h := range headers {
		p = append(p, h.Key, h.Value)
	}
	return "reflect:" + shaKey(p...)
}
