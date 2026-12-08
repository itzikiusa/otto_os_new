package testfixture

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/state"
)

// Use a fixed -benchtime (for example 20x) so a coordinator can bound disk/CPU.
// Setup and cleanup remain in the measured operations except the amortized pool.
func BenchmarkFreshOpen(b *testing.B) {
	ctx := context.Background()
	root := b.TempDir()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dir, err := os.MkdirTemp(root, "fresh-")
		if err != nil {
			b.Fatal(err)
		}
		s, err := state.Open(ctx, filepath.Join(dir, "state.db"))
		if err != nil {
			b.Fatal(err)
		}
		if err = s.Close(); err != nil {
			b.Fatal(err)
		}
		if err = os.RemoveAll(dir); err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkTemplateInitialization(b *testing.B) {
	ctx := context.Background()
	root := b.TempDir()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, err := New(ctx, root)
		if err != nil {
			b.Fatal(err)
		}
		if err = p.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkTemplateClone(b *testing.B) {
	benchmarkClone(b, false)
}
func BenchmarkTemplateCloneParallel(b *testing.B) {
	benchmarkClone(b, true)
}
func benchmarkClone(b *testing.B, parallel bool) {
	ctx := context.Background()
	root := b.TempDir()
	started := time.Now()
	p, err := New(ctx, root)
	if err != nil {
		b.Fatal(err)
	}
	setup := time.Since(started)
	defer p.Close()
	b.ReportAllocs()
	b.ResetTimer()
	clone := func() {
		s, path, err := p.Clone(ctx, root)
		if err != nil {
			b.Error(err)
			return
		}
		if err = s.Close(); err != nil {
			b.Error(err)
		}
		if err = os.RemoveAll(filepath.Dir(path)); err != nil {
			b.Error(err)
		}
	}
	if parallel {
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				clone()
			}
		})
	} else {
		for i := 0; i < b.N; i++ {
			clone()
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(setup.Nanoseconds()), "template-setup-ns")
}
