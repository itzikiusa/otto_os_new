package secrets

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

// Backend operations never receive secrets through process arguments.
type Backend interface {
	Get(service, account string) (string, bool, error)
	Add(service, account, value string) (bool, error)
	Set(service, account, value string) error
	Delete(service, account string) error
}
type MasterKeySource interface {
	Load() (*MasterKey, error)
	StoreIfAbsent(MasterKey) (bool, error)
}
type KeychainMasterKey struct{ Backend Backend }

func (s KeychainMasterKey) Load() (*MasterKey, error) {
	v, ok, e := s.Backend.Get(ServiceName, MasterKeyAccount)
	if e != nil {
		return nil, errors.New("keychain master-key read failed")
	}
	if !ok {
		return nil, nil
	}
	b, e := hex.DecodeString(strings.TrimSpace(v))
	defer clear(b)
	if e != nil || len(b) != 32 {
		return nil, errors.New("keychain master-key item malformed")
	}
	var k MasterKey
	copy(k[:], b)
	return &k, nil
}
func (s KeychainMasterKey) StoreIfAbsent(k MasterKey) (bool, error) {
	ok, e := s.Backend.Add(ServiceName, MasterKeyAccount, hex.EncodeToString(k[:]))
	if e != nil {
		return false, errors.New("keychain master-key creation failed")
	}
	return ok, nil
}

type MasterKeyCell struct {
	source         MasterKeySource
	timeout, retry time.Duration
	mu             sync.Mutex
	state          string
	key            MasterKey
	err            error
	at             time.Time
	done           chan struct{}
}

func NewMasterKeyCell(s MasterKeySource, timeout, retry time.Duration) *MasterKeyCell {
	return &MasterKeyCell{source: s, timeout: timeout, retry: retry, state: "idle"}
}
func (c *MasterKeyCell) StateLabel() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.state {
	case "ready":
		return "unlocked"
	case "loading":
		return "locked"
	case "failed":
		return "error"
	default:
		return "not_loaded"
	}
}
func (c *MasterKeyCell) Fetch(create bool) (MasterKey, error) {
	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	for {
		c.mu.Lock()
		switch c.state {
		case "ready":
			k := c.key
			c.mu.Unlock()
			return k, nil
		case "missing":
			if !create && time.Since(c.at) < c.retry {
				c.mu.Unlock()
				return MasterKey{}, ErrMissing
			}
		case "failed":
			if time.Since(c.at) < c.retry {
				e := c.err
				c.mu.Unlock()
				return MasterKey{}, e
			}
		}
		if c.state != "loading" {
			c.state = "loading"
			c.done = make(chan struct{})
			go c.load(create)
		}
		done := c.done
		c.mu.Unlock()
		select {
		case <-done:
		case <-timer.C:
			return MasterKey{}, ErrLocked
		}
	}
}
func (c *MasterKeyCell) load(create bool) {
	k, e := c.source.Load()
	if e == nil && k == nil && create {
		var generated MasterKey
		if _, e = rand.Read(generated[:]); e == nil {
			var added bool
			added, e = c.source.StoreIfAbsent(generated)
			if e == nil {
				k, e = c.source.Load()
				if e == nil && (k == nil || (added && *k != generated)) {
					e = errors.New("master key did not read back after creation")
				}
			}
		}
		clear(generated[:])
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = time.Now()
	if e != nil {
		c.state = "failed"
		c.err = e
	} else if k == nil {
		c.state = "missing"
	} else {
		c.key = *k
		c.state = "ready"
	}
	close(c.done)
}
