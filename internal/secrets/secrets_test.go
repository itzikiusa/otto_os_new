package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

type fakeBackend struct {
	mu         sync.Mutex
	items      map[string]string
	gets, adds int
	err        error
	wait       chan struct{}
}

func fake() *fakeBackend { return &fakeBackend{items: map[string]string{}} }
func (f *fakeBackend) Get(service, account string) (string, bool, error) {
	if f.wait != nil {
		<-f.wait
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	if f.err != nil {
		return "", false, f.err
	}
	v, ok := f.items[service+"/"+account]
	return v, ok, nil
}
func (f *fakeBackend) Add(service, account, value string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	k := service + "/" + account
	if _, ok := f.items[k]; ok {
		return false, nil
	}
	f.items[k] = value
	f.adds++
	return true, nil
}
func (f *fakeBackend) Set(service, account, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.items[service+"/"+account] = value
	return nil
}
func (f *fakeBackend) Delete(service, account string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	delete(f.items, service+"/"+account)
	return nil
}
func cell(b *fakeBackend) *MasterKeyCell {
	return NewMasterKeyCell(KeychainMasterKey{Backend: b}, time.Second, 30*time.Second)
}
func TestFormatRoundTripTampering(t *testing.T) {
	k := MasterKey{}
	for i := range k {
		k[i] = byte(i)
	}
	m := map[string]string{"conn-a": "secret café", "empty": ""}
	b, e := Seal(k, m)
	if e != nil {
		t.Fatal(e)
	}
	if string(b[:8]) != "OTTOSEC1" || len(b) < 36 || bytes.Contains(b, []byte("secret")) {
		t.Fatal("format/plaintext")
	}
	got, e := Unseal(k, b)
	if e != nil || !reflect.DeepEqual(got, m) {
		t.Fatal("roundtrip", e)
	}
	other, e := Seal(k, m)
	if e != nil || bytes.Equal(other, b) {
		t.Fatal("nonce reused")
	}
	for _, i := range []int{0, 8, 20, len(b) - 1} {
		bad := append([]byte(nil), b...)
		bad[i] ^= 1
		if _, e = Unseal(k, bad); e == nil {
			t.Fatal("tampering accepted", i)
		}
	}
	if _, e = Unseal(k, b[:12]); e == nil {
		t.Fatal("truncation accepted")
	}
	k[0] ^= 1
	if _, e = Unseal(k, b); e == nil {
		t.Fatal("wrong key accepted")
	}
}
func TestEncryptedStoreLazyAndOrphanSafety(t *testing.T) {
	dir := t.TempDir()
	b := fake()
	s := NewEncryptedStore(dir, cell(b))
	if _, ok, e := s.Get("absent"); e != nil || ok {
		t.Fatal(e)
	}
	s.Delete("absent")
	if b.gets != 0 {
		t.Fatal("fresh read prompted")
	}
	if e := s.Put("conn-a", "private-value"); e != nil {
		t.Fatal(e)
	}
	if b.adds != 1 {
		t.Fatal("master creation")
	}
	path := filepath.Join(dir, "secrets.enc")
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("private-value")) {
		t.Fatal("plaintext leaked")
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0600 {
		t.Fatal("mode")
	}
	b.mu.Lock()
	delete(b.items, ServiceName+"/"+MasterKeyAccount)
	b.mu.Unlock()
	orphan := NewEncryptedStore(dir, cell(b))
	if e := orphan.Put("new", "x"); !errors.Is(e, ErrMissing) {
		t.Fatal("orphan should refuse", e)
	}
	if b.adds != 1 {
		t.Fatal("replacement key minted")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, raw) {
		t.Fatal("orphan overwritten")
	}
	aside, e := orphan.SetAsideUnreadable()
	if e != nil || aside == "" {
		t.Fatal(e)
	}
	if e = orphan.Put("new", "x"); e != nil {
		t.Fatal(e)
	}
	if _, e = orphan.SetAsideUnreadable(); e == nil {
		t.Fatal("readable store reset")
	}
}
func TestKeyCellBoundedSingleFlightAndBackoff(t *testing.T) {
	b := fake()
	b.items[ServiceName+"/"+MasterKeyAccount] = "0101010101010101010101010101010101010101010101010101010101010101"
	b.wait = make(chan struct{})
	c := NewMasterKeyCell(KeychainMasterKey{Backend: b}, 20*time.Millisecond, 30*time.Second)
	started := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := c.Fetch(false); !errors.Is(e, ErrLocked) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if time.Since(started) > 300*time.Millisecond {
		t.Fatal("serialized timeout")
	}
	if c.StateLabel() != "locked" {
		t.Fatal(c.StateLabel())
	}
	close(b.wait)
	deadline := time.Now().Add(time.Second)
	for c.StateLabel() != "unlocked" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if b.gets != 1 {
		t.Fatal("stacked keychain reads", b.gets)
	}
	if _, e := c.Fetch(false); e != nil {
		t.Fatal(e)
	}
	failed := fake()
	failed.err = errors.New("locked fake")
	c = NewMasterKeyCell(KeychainMasterKey{Backend: failed}, time.Second, time.Hour)
	if _, e := c.Fetch(true); e == nil {
		t.Fatal("error fallback")
	}
	if _, e := c.Fetch(true); e == nil {
		t.Fatal("error cached as success")
	}
	if failed.gets != 1 || failed.adds != 0 {
		t.Fatal("backoff/fallback", failed.gets, failed.adds)
	}
}
func TestModeDecision(t *testing.T) {
	for _, tc := range []struct {
		i    ModeInputs
		want Mode
	}{{ModeInputs{}, Keychain}, {ModeInputs{EncryptedExists: true}, Encrypted}, {ModeInputs{Env: "keychain", EncryptedExists: true}, Keychain}, {ModeInputs{Env: "file"}, Plaintext}, {ModeInputs{Env: "file", Strict: true}, Encrypted}, {ModeInputs{Env: "file", Strict: true, PlaintextExists: true}, Plaintext}, {ModeInputs{Env: "file", EncryptedExists: true, AllowPlaintext: true}, Encrypted}, {ModeInputs{Env: "file", Strict: true, AllowPlaintext: true}, Plaintext}} {
		if got := ChooseMode(tc.i); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
func TestMigrationReadOnlyPrivateAndVerified(t *testing.T) {
	old := t.TempDir()
	dst := t.TempDir()
	src := filepath.Join(old, "secrets.json")
	body := []byte(`{"conn-a":"password","git-b":"token","empty":""}`)
	if e := os.WriteFile(src, body, 0600); e != nil {
		t.Fatal(e)
	}
	before, _ := os.Stat(src)
	b := fake()
	opts := MigrationOptions{Source: src, Destination: dst, Key: cell(b)}
	if _, e := MigrateCopy(context.Background(), opts); e == nil {
		t.Fatal("unmarked destination allowed")
	}
	if b.gets != 0 {
		t.Fatal("keychain before destination validation")
	}
	os.WriteFile(filepath.Join(dst, ValidationMarker), []byte(ValidationMarkerContents), 0600)
	writeManifest(t, old, dst)
	report, e := MigrateCopy(context.Background(), opts)
	if e != nil {
		t.Fatal(e)
	}
	if report.Migrated != 3 || report.Verified != 3 || len(report.SourceSHA256) != 64 {
		t.Fatal("report", report)
	}
	after, _ := os.Stat(src)
	got, _ := os.ReadFile(src)
	if !os.SameFile(before, after) || before.ModTime() != after.ModTime() || !bytes.Equal(body, got) {
		t.Fatal("source modified")
	}
	if _, e = os.Stat(filepath.Join(dst, "secrets.json")); !os.IsNotExist(e) {
		t.Fatal("plaintext copied")
	}
	store := NewEncryptedStore(dst, cell(b))
	v, ok, e := store.Get("conn-a")
	if e != nil || !ok || v != "password" {
		t.Fatal("missing reference", e)
	}
	if _, e = MigrateCopy(context.Background(), opts); e == nil {
		t.Fatal("existing destination overwritten")
	}
}

func writeManifest(t *testing.T, src, dst string) {
	t.Helper()
	g, e := CaptureSourceGeneration(src)
	if e != nil {
		t.Fatal(e)
	}
	body, e := json.Marshal(map[string]any{"source": src, "ready_for_adoption": false, "secret_source_generation": g})
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dst, "migration-manifest.json"), body, 0600); e != nil {
		t.Fatal(e)
	}
}
func TestMigrationRejectsChangedGenerationBeforeKeychain(t *testing.T) {
	srcDir := t.TempDir()
	dst := t.TempDir()
	src := filepath.Join(srcDir, "secrets.json")
	os.WriteFile(src, []byte(`{"a":"one"}`), 0600)
	os.WriteFile(filepath.Join(dst, ValidationMarker), []byte(ValidationMarkerContents), 0600)
	writeManifest(t, srcDir, dst)
	os.WriteFile(src, []byte(`{"a":"longer"}`), 0600)
	b := fake()
	if _, e := MigrateCopy(context.Background(), MigrationOptions{Source: src, Destination: dst, Key: cell(b)}); e == nil {
		t.Fatal("changed snapshot generation accepted")
	}
	if b.gets != 0 {
		t.Fatal("keychain accessed on stale snapshot")
	}
}

func TestExistingMasterNeverOverwrittenAndMissingRetries(t *testing.T) {
	b := fake()
	existing := "0202020202020202020202020202020202020202020202020202020202020202"
	b.items[ServiceName+"/"+MasterKeyAccount] = existing
	c := cell(b)
	k, e := c.Fetch(true)
	if e != nil || k[0] != 2 || b.adds != 0 {
		t.Fatal("existing key replaced", e)
	}
	broken := fake()
	broken.items[ServiceName+"/"+MasterKeyAccount] = "malformed"
	if _, e = cell(broken).Fetch(true); e == nil || broken.adds != 0 {
		t.Fatal("malformed key replaced")
	}
	missing := fake()
	c = NewMasterKeyCell(KeychainMasterKey{Backend: missing}, time.Second, time.Hour)
	if _, e = c.Fetch(false); !errors.Is(e, ErrMissing) {
		t.Fatal(e)
	}
	missing.mu.Lock()
	missing.items[ServiceName+"/"+MasterKeyAccount] = existing
	missing.mu.Unlock()
	if _, e = c.Fetch(false); !errors.Is(e, ErrMissing) {
		t.Fatal("missing cache ignored")
	}
	c.mu.Lock()
	c.at = time.Now().Add(-2 * time.Hour)
	c.mu.Unlock()
	if k, e = c.Fetch(false); e != nil || k[0] != 2 {
		t.Fatal("restored key not reloaded", e)
	}
}
func TestNativeScopeThroughFakeBackend(t *testing.T) {
	b := fake()
	s := &KeychainStore{Backend: b}
	if e := s.Put("conn-id", "pw"); e != nil {
		t.Fatal(e)
	}
	if b.items["com.otto.daemon/conn-id"] != "pw" {
		t.Fatal("service/account mismatch")
	}
	v, ok, e := s.Get("conn-id")
	if e != nil || !ok || v != "pw" {
		t.Fatal(e)
	}
	if e = s.Delete("conn-id"); e != nil {
		t.Fatal(e)
	}
	_, ok, e = s.Get("conn-id")
	if e != nil || ok {
		t.Fatal(e)
	}
}
func TestPayloadRejectsNullNonStringAndInvalidUTF8(t *testing.T) {
	for _, b := range [][]byte{[]byte(`null`), []byte(`{"x":null}`), []byte(`{"x":3}`), []byte{123, 34, 120, 34, 58, 34, 255, 34, 125}} {
		if _, e := parsePlain(b); e == nil {
			t.Fatal("invalid payload accepted")
		}
	}
}

func TestMigrationRejectsAnySourceDestinationOverlap(t *testing.T) {
	for _, relation := range []string{"child", "parent"} {
		t.Run(relation, func(t *testing.T) {
			base := t.TempDir()
			source := filepath.Join(base, "source")
			destination := filepath.Join(source, "validation-child")
			if relation == "parent" {
				destination = base
			}
			if e := os.MkdirAll(source, 0700); e != nil {
				t.Fatal(e)
			}
			if e := os.MkdirAll(destination, 0700); e != nil {
				t.Fatal(e)
			}
			src := filepath.Join(source, PlaintextFile)
			os.WriteFile(src, []byte(`{"fixture":"private"}`), 0600)
			os.WriteFile(filepath.Join(destination, ValidationMarker), []byte(ValidationMarkerContents), 0600)
			writeManifest(t, source, destination)
			b := fake()
			if _, e := MigrateCopy(context.Background(), MigrationOptions{Source: src, Destination: destination, Key: cell(b)}); e == nil {
				t.Error("overlapping destination accepted")
			}
			if b.gets != 0 {
				t.Error("Keychain reached before overlap rejected")
			}
			if _, e := os.Stat(filepath.Join(destination, EncryptedFile)); !os.IsNotExist(e) {
				t.Error("overlapping original tree written")
			}
		})
	}
}
func TestPlaintextMapRejectsLoneEscapedUTF16(t *testing.T) {
	for _, body := range []string{`{"x":"\ud800"}`, `{"x":"\udc00"}`, `{"\ud800":"v"}`, `{"x":"before\ud800after"}`} {
		if _, e := parsePlain([]byte(body)); e == nil {
			t.Errorf("source-incompatible surrogate accepted: %q", body)
		}
	}
	m, e := parsePlain([]byte(`{"x":"\ud83d\ude00"}`))
	if e != nil || m["x"] != "😀" {
		t.Fatal("valid surrogate pair rejected", e)
	}
}
