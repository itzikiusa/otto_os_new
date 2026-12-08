package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/state/testfixture"
)

// These are feature-authority factories, not cold migration/boot fixtures. Their
// seeded owners and mutable runtimes must remain local to a separate real clone.
func TestFeatureFixtureRootsUseSealedPoolAndKeepOwnersPrivate(t *testing.T) {
	type fixture struct {
		store      *state.Store
		token, dir string
	}
	factories := []struct {
		name   string
		create func(*testing.T) fixture
	}{
		{"usage", func(t *testing.T) fixture {
			f := newUsageHostFixture(t)
			return fixture{store: f.store, token: f.token}
		}},
		{"notifications", func(t *testing.T) fixture {
			f := newNotificationHostFixture(t)
			return fixture{f.store, f.token, f.dir}
		}},
		{"backup", func(t *testing.T) fixture {
			f := newBackupHostFixture(t)
			return fixture{store: f.store, token: f.token}
		}},
	}
	for _, factory := range factories {
		t.Run(factory.name, func(t *testing.T) {
			first, second := factory.create(t), factory.create(t)
			firstDir, err := ownedStateDirectory(context.Background(), first.store)
			if err != nil {
				t.Fatal(err)
			}
			secondDir, err := ownedStateDirectory(context.Background(), second.store)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(filepath.Base(firstDir), "otto-state-clone-") || !strings.HasPrefix(filepath.Base(secondDir), "otto-state-clone-") {
				t.Fatal("feature factory reran cold migrations instead of using the sealed clone pool", firstDir, secondDir)
			}
			if firstDir == secondDir || first.store == second.store {
				t.Fatal("mutable database owner shared")
			}
			if first.dir != "" && first.dir != firstDir {
				t.Fatal("fixture dir is not actual database parent", first.dir, firstDir)
			}
			for _, dir := range []string{firstDir, secondDir} {
				info, err := os.Stat(dir)
				if err != nil || info.Mode().Perm() != 0700 {
					t.Fatal("private clone directory", info, err)
				}
			}
			user, err := identity.New(first.store).Create(context.Background(), "clone-exclusive-owner", "unused", "Private", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := identity.New(second.store).Get(context.Background(), user.ID); err == nil {
				t.Fatal("row leaked across fixtures")
			}
			if _, err := auth.New(second.store).Authenticate(context.Background(), first.token); err == nil {
				t.Fatal("token leaked across fixtures")
			}
			if err := first.store.Close(); err != nil {
				t.Fatal(err)
			}
			if err := second.store.Reader.PingContext(context.Background()); err != nil {
				t.Fatal("first close affected second owner", err)
			}
		})
	}
}

// An owned private SQLite measurement, not a production workload or a threshold
// assertion. Setup initializes the sealed template before timing either case.
func BenchmarkFeatureFixtureFreshVersusClone(b *testing.B) {
	ctx := context.Background()
	pool, err := testfixture.New(ctx, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := pool.Close(); err != nil {
			b.Error(err)
		}
	})
	b.Run("fresh-open-close", func(b *testing.B) {
		parent := b.TempDir()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s, err := state.Open(ctx, filepath.Join(parent, fmt.Sprint(i), "state.db"))
			if err != nil {
				b.Fatal(err)
			}
			if err := s.Close(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("sealed-clone-open-close", func(b *testing.B) {
		parent := b.TempDir()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s, _, err := pool.Clone(ctx, parent)
			if err != nil {
				b.Fatal(err)
			}
			if err := s.Close(); err != nil {
				b.Fatal(err)
			}
		}
	})
}
