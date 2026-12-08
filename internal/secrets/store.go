package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/serdejson"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

type SecretStore interface {
	Get(string) (string, bool, error)
	Put(string, string) error
	Delete(string) error
}
type KeychainStore struct{ Backend Backend }

func (s *KeychainStore) Get(k string) (string, bool, error) {
	v, ok, e := s.Backend.Get(ServiceName, k)
	if e != nil {
		return "", false, errors.New("keychain secret read failed")
	}
	return v, ok, nil
}
func (s *KeychainStore) Put(k, v string) error {
	if s.Backend.Set(ServiceName, k, v) != nil {
		return errors.New("keychain secret write failed")
	}
	return nil
}
func (s *KeychainStore) Delete(k string) error {
	if s.Backend.Delete(ServiceName, k) != nil {
		return errors.New("keychain secret delete failed")
	}
	return nil
}

type FileStore struct {
	path string
	mu   sync.Mutex
}

func NewFileStore(dir string) *FileStore { return &FileStore{path: filepath.Join(dir, PlaintextFile)} }
func readPlain(path string) (map[string]string, error) {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return map[string]string{}, nil
	}
	if e != nil {
		return nil, errors.New("plaintext secrets read failed")
	}
	defer clear(b)
	return parsePlain(b)
}
func parsePlain(b []byte) (map[string]string, error) {
	m, e := serdejson.ParseStringMap(b)
	if e != nil {
		return nil, errors.New("secrets JSON string map invalid")
	}
	return m, nil
}

func (s *FileStore) Get(k string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, e := readPlain(s.path)
	if e != nil {
		return "", false, e
	}
	v, ok := m[k]
	return v, ok, nil
}
func (s *FileStore) Put(k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, e := readPlain(s.path)
	if e != nil {
		return e
	}
	m[k] = v
	return savePlain(s.path, m)
}
func (s *FileStore) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, e := readPlain(s.path)
	if e != nil {
		return e
	}
	if _, ok := m[k]; !ok {
		return nil
	}
	delete(m, k)
	return savePlain(s.path, m)
}
func savePlain(path string, m map[string]string) error {
	b, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		return errors.New("plaintext secrets serialization failed")
	}
	defer clear(b)
	return writeAtomic(path, b)
}

type EncryptedStore struct {
	path string
	key  *MasterKeyCell
	mu   sync.Mutex
}

func NewEncryptedStore(dir string, k *MasterKeyCell) *EncryptedStore {
	return &EncryptedStore{path: filepath.Join(dir, EncryptedFile), key: k}
}
func exists(path string) bool { _, e := os.Stat(path); return e == nil }
func (s *EncryptedStore) load(k MasterKey) (map[string]string, error) {
	b, e := os.ReadFile(s.path)
	if os.IsNotExist(e) {
		return map[string]string{}, nil
	}
	if e != nil {
		return nil, errors.New("encrypted secrets read failed")
	}
	return Unseal(k, b)
}
func (s *EncryptedStore) Get(name string) (string, bool, error) {
	if !exists(s.path) {
		return "", false, nil
	}
	k, e := s.key.Fetch(false)
	if e != nil {
		return "", false, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, e := s.load(k)
	if e != nil {
		return "", false, e
	}
	v, ok := m[name]
	return v, ok, nil
}
func (s *EncryptedStore) Put(name, value string) error {
	k, e := s.key.Fetch(!exists(s.path))
	if e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, e := s.load(k)
	if e != nil {
		return e
	}
	m[name] = value
	return s.save(k, m)
}
func (s *EncryptedStore) save(k MasterKey, m map[string]string) error {
	b, e := Seal(k, m)
	if e != nil {
		return e
	}
	return writeAtomic(s.path, b)
}
func (s *EncryptedStore) Delete(name string) error {
	if !exists(s.path) {
		return nil
	}
	k, e := s.key.Fetch(false)
	if e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, e := s.load(k)
	if e != nil {
		return e
	}
	if _, ok := m[name]; !ok {
		return nil
	}
	delete(m, name)
	return s.save(k, m)
}
func (s *EncryptedStore) SetAsideUnreadable() (string, error) {
	return s.setAsideUnreadableWithClock(time.Now)
}

func (s *EncryptedStore) setAsideUnreadableWithClock(now func() time.Time) (string, error) {
	k, e := s.key.Fetch(false)
	if e != nil && !errors.Is(e, ErrMissing) {
		return "", e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !exists(s.path) {
		return "", nil
	}
	if e == nil {
		if _, e = s.load(k); e == nil {
			return "", conflict("secrets.enc is readable with the current master key; nothing to reset")
		}
	}
	seconds := now().Unix()
	if seconds < 0 {
		seconds = 0
	}
	aside := s.path + ".orphaned-" + strconv.FormatInt(seconds, 10)
	if e = moveUnreadableNoReplace(s.path, aside); e != nil {
		return "", fmt.Errorf("secrets.enc set aside: %w", e)
	}
	return aside, nil
}
