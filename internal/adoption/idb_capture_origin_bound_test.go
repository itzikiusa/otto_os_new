package adoption

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

type idbMetadataReadCounter struct {
	*os.File
	reads int
}

func (f *idbMetadataReadCounter) Read(p []byte) (int, error) { f.reads++; return f.File.Read(p) }
func TestIndexedDBBoundCaptureOversizedMetadataBeforeAnyRead(t *testing.T) {
	for _, name := range []string{"salt", "origin"} {
		t.Run(name, func(t *testing.T) {
			_, request, origin := idbBoundFixture(t)
			path := origin
			if name == "salt" {
				path = filepath.Join(request.Origins, "salt")
			}
			writer, e := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0600)
			if e != nil {
				t.Fatal(e)
			}
			if e = writer.Truncate(65537); e != nil {
				writer.Close()
				t.Fatal(e)
			}
			if e = writer.Close(); e != nil {
				t.Fatal(e)
			}
			opened, e := idbCaptureOpenRead(path)
			if e != nil {
				t.Fatal(e)
			}
			counter := &idbMetadataReadCounter{File: opened}
			_, _, e = idbCaptureReadSmallFD(context.Background(), path, counter)
			opened.Close()
			if e == nil || counter.reads != 0 {
				t.Fatal("oversized metadata was read/hashed before FD-size rejection", counter.reads, e)
			}
			worker := newIndexedDBCapturer()
			cloned := false
			worker.clone = func(a, b string) error { cloned = true; return idbCopyFile(a, b) }
			if _, e = worker.captureBound(context.Background(), request); e == nil || cloned {
				t.Fatal("oversized bound source reached payload capture", cloned, e)
			}
		})
	}
}
