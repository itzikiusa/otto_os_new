package browser

import (
	"context"
	"errors"
	"otto/internal/core"
	"testing"
	"time"
)

type secretFixture struct {
	values              map[string]string
	calls               []string
	failPut, failDelete bool
}

func (s *secretFixture) Get(k string) (string, bool, error) {
	s.calls = append(s.calls, "get:"+k)
	v, ok := s.values[k]
	return v, ok, nil
}
func (s *secretFixture) Put(k, v string) error {
	s.calls = append(s.calls, "put:"+k)
	if s.failPut {
		return errors.New("put failed")
	}
	s.values[k] = v
	return nil
}
func (s *secretFixture) Delete(k string) error {
	s.calls = append(s.calls, "delete:"+k)
	if s.failDelete {
		return errors.New("delete failed")
	}
	delete(s.values, k)
	return nil
}
func TestCredentialSecretFirstCreateAndRejectedInsertCleanup(t *testing.T) {
	ctx := context.Background()
	r, _ := NewCredentialsRepo(browserStore(t))
	secrets := &secretFixture{values: map[string]string{}}
	svc, e := NewCredentialService(r, secrets)
	if e != nil {
		t.Fatal(e)
	}
	a, e := svc.Create(ctx, "w", CreateCredentialRequest{Domain: " EXAMPLE.COM... ", Username: " alice ", Password: " pass "})
	if e != nil {
		t.Fatal(e)
	}
	if a.Domain != "example.com" || a.Username != "alice" || a.AllowAgentUse || a.KeychainRef != "browser-cred-"+a.ID || secrets.values[a.KeychainRef] != " pass " {
		t.Fatal(a, secrets.calls)
	}
	_, e = svc.Create(ctx, "w", CreateCredentialRequest{Domain: "example.com", Username: "alice", Password: "second"})
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict || len(secrets.values) != 1 {
		t.Fatal(e, secrets.values)
	}
	n := len(secrets.calls)
	if n != 3 || secrets.calls[1][:4] != "put:" || secrets.calls[2] != "delete:"+secrets.calls[1][4:] {
		t.Fatal(secrets.calls)
	}
	secrets.failPut = true
	if _, e = svc.Create(ctx, "w", CreateCredentialRequest{Domain: "other.com", Username: "a", Password: "x"}); e == nil {
		t.Fatal("secret error ignored")
	}
	rows, _ := r.List(ctx, "w")
	if len(rows) != 1 {
		t.Fatal(rows)
	}
}
func TestCredentialRotateBeforeConflictNoRollbackAndBestEffortDelete(t *testing.T) {
	ctx := context.Background()
	r, _ := NewCredentialsRepo(browserStore(t))
	ss := &secretFixture{values: map[string]string{}}
	svc, _ := NewCredentialService(r, ss)
	_, e := svc.Create(ctx, "w", CreateCredentialRequest{Domain: "a.com", Username: "alice", Password: "a"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := svc.Create(ctx, "w", CreateCredentialRequest{Domain: "a.com", Username: "bob", Password: "b"})
	if e != nil {
		t.Fatal(e)
	}
	name, password := "alice", "rotated"
	_, e = svc.Update(ctx, b.ID, PatchCredentialRequest{Username: &name, Password: &password})
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict || ss.values[b.KeychainRef] != "rotated" {
		t.Fatal(e, ss.values)
	}
	got, _, _ := r.Get(ctx, b.ID)
	if got.Username != "bob" {
		t.Fatal(got)
	}
	before := len(ss.calls)
	notes := "changed"
	if _, e = svc.Update(ctx, b.ID, PatchCredentialRequest{Notes: &notes}); e != nil || len(ss.calls) != before {
		t.Fatal(e, ss.calls)
	}
	ss.failDelete = true
	if e = svc.Delete(ctx, b.ID); e != nil {
		t.Fatal(e)
	}
	_, ok, e := r.Get(ctx, b.ID)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
}
func TestCredentialRevealRequiresConfirmationWithoutSecretRead(t *testing.T) {
	ctx := context.Background()
	r, _ := NewCredentialsRepo(browserStore(t))
	ss := &secretFixture{values: map[string]string{}}
	svc, _ := NewCredentialService(r, ss)
	a, e := svc.Create(ctx, "w", CreateCredentialRequest{Domain: "a.com", Username: "a", Password: "secret"})
	if e != nil {
		t.Fatal(e)
	}
	n := len(ss.calls)
	if _, e = svc.Reveal(ctx, a.ID, false); e == nil || len(ss.calls) != n {
		t.Fatal(e, ss.calls)
	}
	password, e := svc.Reveal(ctx, a.ID, true)
	if e != nil || password != "secret" {
		t.Fatal(e)
	}
	a, _, _ = r.Get(ctx, a.ID)
	if a.LastUsedAt == nil {
		t.Fatal("last use not touched")
	}
}
func TestSourceLoginThrottleWindowAndDomainCap(t *testing.T) {
	now := time.Unix(100, 0)
	th := NewLoginThrottle(func() time.Time { return now })
	for i := 0; i < 3; i++ {
		if !th.TryAcquire("a") {
			t.Fatal(i)
		}
	}
	for i := 0; i < 4; i++ {
		if th.TryAcquire("a") {
			t.Fatal("rejected attempts recorded")
		}
	}
	if !th.TryAcquire("b") {
		t.Fatal("domains not independent")
	}
	now = now.Add(60 * time.Second)
	if !th.TryAcquire("a") {
		t.Fatal("boundary did not expire")
	}
	th = NewLoginThrottle(func() time.Time { return now })
	for i := 0; i < 10000; i++ {
		if !th.TryAcquire(string(rune(i))) {
			t.Fatal(i)
		}
	}
	if th.TryAcquire("untracked") {
		t.Fatal("live domain cap failed open")
	}
}

func TestCredentialServiceRejectsTypedNilAndUninitializedRepo(t *testing.T) {
	var ss *secretFixture
	repo, _ := NewCredentialsRepo(browserStore(t))
	if _, err := NewCredentialService(repo, ss); err == nil {
		t.Fatal("typednil SecretStore accepted")
	}
	if _, err := NewCredentialService(new(CredentialsRepo), &secretFixture{values: map[string]string{}}); err == nil {
		t.Fatal("uninitialized repository accepted")
	}
}
