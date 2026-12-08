// Package secrets preserves Otto's secret formats without selecting a profile.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const ServiceName = "com.otto.daemon"
const MasterKeyAccount = "otto-secrets-master-key-v1"
const EncryptedFile = "secrets.enc"
const PlaintextFile = "secrets.json"
const magic = "OTTOSEC1"

var ErrLocked = errors.New("secret store locked: the macOS Keychain did not answer (locked, or an access prompt is waiting) — unlock it / approve the prompt and retry")
var ErrMissing = errors.New("secret store: secrets.enc exists but its master key is missing from the Keychain — restore the \"Otto\" Keychain item (picked up within a minute), or use Settings → Secrets → Reset secret store (the unreadable file is moved aside, not deleted)")
var ErrUnsupported = errors.New("native Keychain unsupported on this platform")

type MasterKey [32]byte

func (k MasterKey) String() string   { return "MasterKey(<redacted>)" }
func (k MasterKey) GoString() string { return k.String() }
func aead(k MasterKey) (cipher.AEAD, error) {
	b, e := aes.NewCipher(k[:])
	if e != nil {
		return nil, e
	}
	return cipher.NewGCM(b)
}
func Seal(k MasterKey, m map[string]string) ([]byte, error) {
	a, e := aead(k)
	if e != nil {
		return nil, e
	}
	plain, e := json.Marshal(m)
	if e != nil {
		return nil, errors.New("secrets serialization failed")
	}
	defer clear(plain)
	nonce := make([]byte, 12)
	if _, e = rand.Read(nonce); e != nil {
		return nil, errors.New("secrets: system randomness unavailable")
	}
	out := append([]byte(magic), nonce...)
	return a.Seal(out, nonce, plain, []byte(magic)), nil
}
func Unseal(k MasterKey, b []byte) (map[string]string, error) {
	if len(b) < 36 || string(b[:8]) != magic {
		return nil, errors.New("not an Otto encrypted secrets file")
	}
	a, e := aead(k)
	if e != nil {
		return nil, e
	}
	plain, e := a.Open(nil, b[8:20], b[20:], []byte(magic))
	if e != nil {
		return nil, errors.New("encrypted secrets authentication failed")
	}
	defer clear(plain)
	return parsePlain(plain)
}
func writeAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if e != nil {
		return errors.New("secrets temporary file creation failed")
	}
	name := f.Name()
	defer os.Remove(name)
	defer f.Close()
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	if e == nil {
		e = f.Close()
	}
	if e != nil {
		return errors.New("secrets durable write failed")
	}
	if e = os.Rename(name, path); e != nil {
		return errors.New("secrets atomic publication failed")
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	if e = d.Sync(); e != nil {
		return fmt.Errorf("secrets directory sync: %w", e)
	}
	return nil
}
