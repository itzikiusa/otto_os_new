package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSourcePreparationThresholdHashesFullBytesAndDoesNotTruncateSource(t *testing.T) {
	p := newPreparation()
	body := append([]byte("# Heading\n[[target]] #tag\n"), bytes.Repeat([]byte{'x'}, MaxFTSBytes-len("# Heading\n[[target]] #tag\n"))...)
	n, e := p.bytes(context.Background(), "note.md", body, 1)
	if e != nil || n.Row.ContentIndexStatus != ContentFull || len(n.Links) != 1 || n.Row.Size != MaxFTSBytes {
		t.Fatal(n.Row, e)
	}
	body = append(body, 'x')
	n, e = p.bytes(context.Background(), "note.md", body, 2)
	if e != nil || n.Row.ContentIndexStatus != ContentSizeLimited || n.Body != "" || len(n.Links) != 0 || n.Row.TagsJSON != "[]" || n.Row.Hash != fmt.Sprintf("%x", sha256.Sum256(body)) {
		t.Fatal(n.Row, e)
	}
	if n.Row.Title != "note" || n.Row.WordCount != 0 || n.Row.HasFrontmatter {
		t.Fatal(n.Row)
	}
}
func TestSourcePreparationBoundedAdmissionAndCancellation(t *testing.T) {
	p := newPreparation()
	p.running <- struct{}{}
	p.running <- struct{}{}
	var wg sync.WaitGroup
	done := make(chan error, 4)
	ctx, cancel := context.WithCancel(context.Background())
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			use := context.Background()
			if i == 0 {
				use = ctx
			}
			_, e := p.bytes(use, "note.md", []byte("# Note"), 0)
			done <- e
		}(i)
	}
	deadline := time.Now().Add(time.Second)
	for len(p.admission) != 4 {
		if time.Now().After(deadline) {
			t.Fatal("admission did not fill")
		}
		time.Sleep(time.Millisecond)
	}
	if _, e := p.bytes(context.Background(), "extra.md", []byte("extra"), 0); e == nil || !strings.Contains(e.Error(), "busy") {
		t.Fatal(e)
	}
	cancel()
	if e := <-done; e == nil {
		t.Fatal("canceled prepare succeeded")
	}
	if len(p.admission) != 3 {
		t.Fatal("admission leaked", len(p.admission))
	}
	<-p.running
	<-p.running
	wg.Wait()
	for i := 0; i < 3; i++ {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	if len(p.admission) != 0 || len(p.running) != 0 {
		t.Fatal("permits leaked")
	}
}
func TestSourceFilePreparationRejectsLinksAndNonregularAndReturnsExactMetadata(t *testing.T) {
	p := newPreparation()
	root := t.TempDir()
	path := filepath.Join(root, "index.md")
	raw := []byte("# Note\n[[x]]\n")
	if e := os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	n, e := p.file(context.Background(), path, "index.md")
	if e != nil || !n.Row.Reserved || n.Row.Title != "Note" || n.Row.Size != int64(len(raw)) || n.Meta().Hash != n.Row.Hash {
		t.Fatal(n, e)
	}
	link := filepath.Join(root, "link.md")
	if e = os.Symlink(path, link); e != nil {
		t.Fatal(e)
	}
	if _, e = p.file(context.Background(), link, "link.md"); e == nil {
		t.Fatal("followed note symlink")
	}
	if _, e = p.file(context.Background(), root, "dir.md"); e == nil || !strings.Contains(e.Error(), "not a regular file") {
		t.Fatal(e)
	}
}
func TestSourcePreparationLossyUTF8AndCancellation(t *testing.T) {
	p := newPreparation()
	n, e := p.bytes(context.Background(), "raw.md", []byte{0xe2, 0x82, 'x', 0xff, 0xff}, 0)
	if e != nil || n.Body != "�x��" {
		t.Fatal(n.Body, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e = p.bytes(ctx, "a.md", []byte("x"), 0)
	if e == nil {
		t.Fatal("cancel ignored")
	}
}
