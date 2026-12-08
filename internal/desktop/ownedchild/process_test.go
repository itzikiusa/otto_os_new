package ownedchild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureFinishedArtifactNoPathFallback(t *testing.T) {
	p := filepath.Join(t.TempDir(), "finished-ottod")
	body := []byte("private finished-byte fixture, not executable")
	if e := os.WriteFile(p, body, 0700); e != nil {
		t.Fatal(e)
	}
	a, e := CaptureArtifact(context.Background(), p)
	sum := sha256.Sum256(body)
	if e != nil || a.Path != p || a.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("%#v %v", a, e)
	}
	if _, e = CaptureArtifact(context.Background(), "ottod"); e == nil {
		t.Fatal("PATH selector accepted")
	}
	if e = os.Chmod(p, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = CaptureArtifact(context.Background(), p); e == nil {
		t.Fatal("nonexecutable accepted")
	}
}
func TestOwnedLauncherConstructorInertAndCancellationBeforeOSStart(t *testing.T) {
	v := validStart()
	l, e := NewLauncher(v, []string{"HOME=/private/owned-home"}, io.Discard, io.Discard)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	child, e := l.Start(ctx)
	if child != nil || e != context.Canceled {
		t.Fatalf("child%v err%v", child, e)
	}
	// No selected files exist; constructor must not inspect or launch them.
	if strings.Contains(e.Error(), "no such file") {
		t.Fatal("constructor inspected absent deployment")
	}
}
