package rbac

import (
	"context"
	"encoding/base64"
	"errors"
	"otto/internal/core"
	"strings"
	"testing"
	"time"
)

func TestPasswordUnicodePolicy(t *testing.T) {
	for _, p := range []string{strings.Repeat("界", 10), strings.Repeat(" ", 10), "a\u0301a\u0301a\u0301a\u0301a\u0301"} {
		if err := ValidatePassword(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"", strings.Repeat("界", 9)} {
		var e core.Error
		if err := ValidatePassword(p); !errors.As(err, &e) || e.Kind != core.Invalid {
			t.Fatalf("policy: %v", err)
		}
	}
}

// Public vectors from the exact source dependency argon2 0.6.0/tests/phc_strings.rs.
var sourcePasswordFixtures = []string{
	"$argon2i$v=19$m=65536,t=1,p=1$c29tZXNhbHQAAAAAAAAAAA$+r0d29hqEB0yasKr55ZgICsQGSkl0v0kgwhd+U3wyRo",
	"$argon2id$v=19$m=65536,t=2,p=1$c29tZXNhbHQ$CTFhFdXPJO1aFaMaO6Mm5c8y7cJHAph8ArZWb2GRPPc",
	"$argon2d$v=19$m=65536,t=2,p=1$YzI5dFpYTmhiSFFBQUFBQUFBQUFBQQ$Jxy74cswY2mq9y+u+iJcJy8EqOp4t/C7DWDzGwGB3IM",
	"$argon2d$v=19$m=65536,t=2,p=1,keyid=8PDw8A$YzI5dFpYTmhiSFFBQUFBQUFBQUFBQQ$Jxy74cswY2mq9y+u+iJcJy8EqOp4t/C7DWDzGwGB3IM",
	"$argon2d$v=16$m=32,t=2,p=3,data=Dw8PDw8P$AAAAAAAAAAA$KnH4gniiaFnDvlA1xev3yovC4cnrrI6tnHOYtmja90o",
	"$argon2d$v=16$m=32,t=2,p=3,keyid=8PDw8A,data=Dw8PDw8P$AAAAAAAAAAA$KnH4gniiaFnDvlA1xev3yovC4cnrrI6tnHOYtmja90o",
}

func TestPasswordSourceFixtures(t *testing.T) {
	for _, h := range sourcePasswordFixtures {
		ok, err := VerifyPassword("password", h)
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", h, ok, err)
		}
		ok, err = VerifyPassword("sassword", h)
		if err != nil || ok {
			t.Fatalf("mismatch: %v %v", ok, err)
		}
	}
}
func TestPasswordFreshDefaultHashes(t *testing.T) {
	a, err := HashPassword("")
	if err != nil {
		t.Fatal(err)
	}
	b, err := HashPassword("")
	if err != nil {
		t.Fatal(err)
	}
	if a == b || !strings.HasPrefix(a, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatal(a, b)
	}
	p := strings.Split(a, "$")
	salt, _ := base64.RawStdEncoding.DecodeString(p[4])
	digest, _ := base64.RawStdEncoding.DecodeString(p[5])
	if len(salt) != 16 || len(digest) != 32 {
		t.Fatal("default lengths")
	}
	ok, err := VerifyPassword("", a)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
}
func TestPasswordParseVersusVerifyFailure(t *testing.T) {
	for _, h := range []string{"", "garbage", "$argon2id$v=x$m=1$salt$bad"} {
		var e core.Error
		_, err := VerifyPassword("x", h)
		if !errors.As(err, &e) || e.Kind != core.Internal {
			t.Fatalf("parse %q: %v", h, err)
		}
	}
	for _, h := range []string{"$argon2id", "$other", strings.Replace(sourcePasswordFixtures[1], "v=19", "v=42", 1), strings.Replace(sourcePasswordFixtures[1], "m=65536", "m=dummy", 1)} {
		ok, err := VerifyPassword("password", h)
		if err != nil || ok {
			t.Fatalf("verify %q: %v %v", h, ok, err)
		}
	}
}
func TestPasswordBoundedCancellationAndSaturation(t *testing.T) {
	for i := 0; i < MaxConcurrentVerifies; i++ {
		verifyPermits <- struct{}{}
	}
	defer func() {
		for i := 0; i < MaxConcurrentVerifies; i++ {
			<-verifyPermits
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	_, err := VerifyPasswordBounded(ctx, "x", sourcePasswordFixtures[0])
	if !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
		t.Fatal(err)
	}
	start = time.Now()
	_, err = VerifyPasswordBounded(context.Background(), "x", sourcePasswordFixtures[0])
	if !errors.Is(err, ErrVerifySaturated) || time.Since(start) < 1900*time.Millisecond {
		t.Fatal(err)
	}
	if len(verifyPermits) != MaxConcurrentVerifies {
		t.Fatal("leaked or stolen permits")
	}
}
func TestPasswordBoundedReleasesPermit(t *testing.T) {
	ok, err := VerifyPasswordBounded(context.Background(), "password", sourcePasswordFixtures[1])
	if !ok || err != nil || len(verifyPermits) != 0 {
		t.Fatal(ok, err, len(verifyPermits))
	}
}

func TestPasswordSourceParameterFlexibility(t *testing.T) {
	h := sourcePasswordFixtures[1]
	for _, v := range []string{strings.Replace(h, "m=65536,t=2,p=1", "p=1,t=2,m=65536", 1), strings.Replace(h, "$v=19", "", 1), strings.Replace(h, "m=65536,t=2,p=1", "m=32,m=65536,t=2,p=1", 1)} {
		ok, err := VerifyPassword("password", v)
		if !ok || err != nil {
			t.Fatal(v, ok, err)
		}
	}
	generated, err := HashPassword("policy separate")
	if err != nil {
		t.Fatal(err)
	}
	generated = strings.Replace(generated, "$m=19456,t=2,p=1", "", 1)
	ok, err := VerifyPassword("policy separate", generated)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestPasswordCanceledWorkerRetainsPermitUntilFinished(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := VerifyPasswordBounded(ctx, "password", sourcePasswordFixtures[1]); done <- err }()
	deadline := time.Now().Add(time.Second)
	for len(verifyPermits) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled active verify: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for len(verifyPermits) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(verifyPermits) != 0 {
		t.Fatal("canceled worker leaked permit")
	}
}
