package testfixture

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestFeatureSuiteOwnsTemplateNotIndependentClones(t *testing.T) {
	var suite FeatureSuite
	ctx := context.Background()
	parent := t.TempDir()
	keep := filepath.Join(parent, "keep")
	if err := os.WriteFile(keep, []byte("owned by caller"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := suite.Clone(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := suite.Clone(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err = first.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at)VALUES('only-first','first','none','now')`); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = second.Reader.QueryRow(`SELECT count(*) FROM users`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	templateRoot := suite.root
	if err = suite.Close(); err != nil {
		t.Fatal(err)
	}
	if err = suite.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(templateRoot); !os.IsNotExist(err) {
		t.Fatal("owned template root retained", err)
	}
	if body, err := os.ReadFile(keep); err != nil || string(body) != "owned by caller" {
		t.Fatal("caller files changed", err)
	}
	if err = first.Reader.PingContext(ctx); err != nil {
		t.Fatal("close borrowed clone", err)
	}
	if _, err = suite.Clone(ctx, parent); err == nil {
		t.Fatal("clone admitted after suite close")
	}
}

func TestFeatureSuiteLazyCancelAndConcurrentClones(t *testing.T) {
	var suite FeatureSuite
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := suite.Clone(ctx, t.TempDir()); err == nil || suite.root != "" {
		t.Fatal("cancelled caller allocated template", err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	parent := t.TempDir()
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store, err := suite.Clone(context.Background(), parent)
			if err == nil {
				err = store.Close()
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := suite.Close(); err != nil {
		t.Fatal(err)
	}
	var inert FeatureSuite
	if err := inert.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := inert.Clone(context.Background(), t.TempDir()); err == nil {
		t.Fatal("closed inert suite initialized")
	}
}

func TestFeatureSuiteCapturesTempRootBeforeFirstCallerOverride(t *testing.T) {
	stable := t.TempDir()
	t.Setenv("TMPDIR", stable)
	suite := NewFeatureSuite()
	defer suite.Close()
	caller := t.TempDir()
	perTest := t.TempDir()
	t.Setenv("TMPDIR", perTest)
	first, err := suite.Clone(context.Background(), caller)
	if err != nil {
		t.Fatal(err)
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(perTest); err != nil {
		t.Fatal(err)
	}
	second, err := suite.Clone(context.Background(), caller)
	if err != nil {
		t.Fatal("a caller temporary-directory cleanup destroyed the suite template", err)
	}
	if err = second.Close(); err != nil {
		t.Fatal(err)
	}
}
