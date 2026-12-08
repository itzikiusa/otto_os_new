package designassist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/fsio"
	"path/filepath"
)

type ReferenceFile struct {
	Label     string
	Body      []byte
	Thumbnail *string
}
type Assembled struct {
	Brief        BriefInput
	Offered      []designhall.OfferedRef
	RefFiles     []ReferenceFile
	Rules        [][2]string
	Brand        json.RawMessage
	RenderSource *string
}

func fileError(label string, e error) error {
	return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("%s: %v", label, e)}
}
func isPNGFile(path string) bool {
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() {
		return false
	}
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	var head [8]byte
	_, e = io.ReadFull(f, head[:])
	return e == nil && bytes.Equal(head[:], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
}
func copyContextFile(src, dst string) error {
	in, e := os.Open(src)
	if e != nil {
		return e
	}
	defer in.Close()
	out, e := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0666)
	if e != nil {
		return e
	}
	_, e = io.Copy(out, in)
	closeErr := out.Close()
	if e != nil {
		return e
	}
	return closeErr
}

// writeContext receives trusted, assembled numbered labels and private paths;
// optional thumbnails/renders retain source best-effort copying semantics.
func writeContext(dir string, a Assembled) error {
	fail := func(e error) error { return fileError("design assist dir", e) }
	if e := os.MkdirAll(dir, 0777); e != nil {
		return fail(e)
	}
	for _, name := range []string{"provenance.json", "findings.json"} {
		_ = unix.Unlink(filepath.Join(dir, name))
	}
	for _, sub := range []string{"refs", "render"} {
		_ = fsio.RemoveDirAll(filepath.Join(dir, sub))
	}
	if e := os.WriteFile(filepath.Join(dir, "CONTEXT.md"), []byte(RenderBrief(a.Brief)), 0666); e != nil {
		return fail(e)
	}
	if len(a.RefFiles) > 0 {
		refs := filepath.Join(dir, "refs")
		if e := os.MkdirAll(refs, 0777); e != nil {
			return fail(e)
		}
		for _, ref := range a.RefFiles {
			if e := os.WriteFile(filepath.Join(refs, ref.Label+".json"), ref.Body, 0666); e != nil {
				return fail(e)
			}
			if ref.Thumbnail != nil {
				_ = copyContextFile(*ref.Thumbnail, filepath.Join(refs, ref.Label+".png"))
			}
		}
	}
	if a.RenderSource != nil {
		render := filepath.Join(dir, "render")
		if e := os.MkdirAll(render, 0777); e != nil {
			return fail(e)
		}
		_ = copyContextFile(*a.RenderSource, filepath.Join(render, "current.png"))
	}
	return nil
}
func materialize(dir string, adapter Adapter, work *string, base []byte, turnID string) (string, error) {
	fail := func(e error) (string, error) { return "", fileError("design assist working copy", e) }
	if e := os.MkdirAll(dir, 0777); e != nil {
		return fail(e)
	}
	if work != nil {
		if existing, e := os.ReadFile(*work); e == nil && !bytes.Equal(existing, base) {
			name := filepath.Base(*work)
			_ = os.Rename(*work, filepath.Join(dir, name+".pre-assist-"+takeChars(turnID, 8)+".bak"))
		}
		if e := os.WriteFile(*work, base, 0666); e != nil {
			return fail(e)
		}
	}
	path := filepath.Join(dir, adapter.AgentFile)
	if adapter.CanvasInner != nil || work == nil {
		if e := os.WriteFile(path, []byte(adapter.Source(base)), 0666); e != nil {
			return fail(e)
		}
	}
	return path, nil
}

// Source read_capped checks metadata before its read. This is not a hard
// allocation cap if another writer grows the file between stat and read.
func readCapped(path string, capBytes uint64) []byte {
	info, e := os.Stat(path)
	if e != nil || info.Size() < 0 || uint64(info.Size()) > capBytes {
		return nil
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return nil
	}
	return b
}
func restoreDocument(ctx context.Context, s *designhall.Service, a designhall.DesignArtifact, adapter Adapter, work *string, agent string) error {
	publication, e := s.LockWorkingCopy(ctx, a.ID)
	if e != nil {
		return e
	}
	defer publication.Release()
	fresh, e := s.Store().RequireArtifact(ctx, a.ID)
	if e != nil {
		return e
	}
	_, head, e := s.HeadContent(ctx, fresh)
	if e != nil {
		return e
	}
	if work != nil {
		if e = os.WriteFile(*work, head, 0666); e != nil {
			return fileError("restore design working copy", e)
		}
	}
	if adapter.CanvasInner != nil {
		if e = os.WriteFile(agent, []byte(adapter.Source(head)), 0666); e != nil {
			return fileError("restore design working copy", e)
		}
	}
	return nil
}
