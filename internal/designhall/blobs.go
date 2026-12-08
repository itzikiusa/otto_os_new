package designhall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	"otto/internal/core"
	"otto/internal/fsidentity"
	"otto/internal/rustdebug"
)

// BlobStore owns no background worker. Every opened file and temporary write
// is joined/closed by its caller before return. The root is explicitly supplied.
type BlobStore struct{ root string }

func NewBlobStore(root string) *BlobStore { return &BlobStore{root: root} }
func (b *BlobStore) Root() string         { return b.root }
func SHA256Hex(bytes []byte) string       { sum := sha256.Sum256(bytes); return hex.EncodeToString(sum[:]) }
func IsSHA(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func (b *BlobStore) path(sha string) (string, error) {
	if !IsSHA(sha) {
		return "", core.Error{Kind: core.Invalid, Detail: "bad blob id " + rustdebug.Quote(sha)}
	}
	return filepath.Join(b.root, sha), nil
}
func blobError(label string, e error) error {
	return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("%s: %v", label, e)}
}
func (b *BlobStore) Put(ctx context.Context, bytes []byte) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	return b.putHashed(ctx, bytes, SHA256Hex(bytes))
}

// The service computes this hash once before its reference transaction.
func (b *BlobStore) putHashed(ctx context.Context, bytes []byte, sha string) (string, error) {
	dest, e := b.path(sha)
	if e != nil {
		return "", e
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	if info, e := os.Stat(dest); e == nil && uint64(info.Size()) == uint64(len(bytes)) {
		return sha, nil
	}
	if e = os.MkdirAll(b.root, 0777); e != nil {
		return "", blobError("create blob dir", e)
	}
	tmp := filepath.Join(b.root, ".tmp-"+sha[:16]+"-"+core.NewID())
	published := false
	defer func() {
		if !published {
			_ = os.Remove(tmp)
		}
	}()
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0666)
	if e != nil {
		return "", blobError("write blob", e)
	}
	_, writeErr := f.Write(bytes)
	if writeErr == nil {
		writeErr = fsidentity.SyncAll(int(f.Fd()))
	}
	closeErr := f.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return "", blobError("write blob", writeErr)
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	if e = os.Rename(tmp, dest); e != nil {
		return "", blobError("publish blob", e)
	}
	published = true
	if dir, e := os.Open(b.root); e == nil {
		_ = fsidentity.SyncAll(int(dir.Fd()))
		_ = dir.Close()
	}
	return sha, nil
}
func (b *BlobStore) Get(ctx context.Context, sha string) ([]byte, error) {
	p, e := b.path(sha)
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	bytes, e := os.ReadFile(p)
	if e != nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "design blob " + sha}
	}
	return bytes, nil
}
func (b *BlobStore) Size(ctx context.Context, sha string) (uint64, error) {
	p, e := b.path(sha)
	if e != nil {
		return 0, e
	}
	if e = ctx.Err(); e != nil {
		return 0, e
	}
	info, e := os.Stat(p)
	if e != nil {
		return 0, core.Error{Kind: core.NotFound, Detail: "design blob " + sha}
	}
	return uint64(info.Size()), nil
}
func (b *BlobStore) GetLimited(ctx context.Context, sha string, cap uint64) ([]byte, error) {
	p, e := b.path(sha)
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	f, e := os.Open(p)
	if e != nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "design blob " + sha}
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	tooLarge := func() error {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "design asset exceeds its export budget"}
	}
	if uint64(info.Size()) > cap {
		return nil, tooLarge()
	}
	bytes := []byte{}
	buffer := make([]byte, 64*1024)
	for {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		remaining := cap - uint64(len(bytes))
		want := uint64(len(buffer))
		if remaining < want {
			want = remaining + 1
		}
		n, readErr := f.Read(buffer[:want])
		bytes = append(bytes, buffer[:n]...)
		if uint64(len(bytes)) > cap {
			return nil, tooLarge()
		}
		if readErr == io.EOF {
			return bytes, nil
		}
		if readErr != nil {
			return nil, blobError("read design asset", readErr)
		}
	}
}
func (b *BlobStore) Exists(ctx context.Context, sha string) bool {
	p, e := b.path(sha)
	if e != nil || ctx.Err() != nil {
		return false
	}
	_, e = os.Stat(p)
	return e == nil
}
func (b *BlobStore) List(ctx context.Context) []string {
	out := []string{}
	if ctx.Err() != nil {
		return out
	}
	entries, e := os.ReadDir(b.root)
	if e != nil {
		return out
	}
	for _, entry := range entries {
		if IsSHA(entry.Name()) {
			out = append(out, entry.Name())
		}
	}
	return out
}
func (b *BlobStore) Usage(ctx context.Context) (uint64, uint64) {
	if ctx.Err() != nil {
		return 0, 0
	}
	entries, e := os.ReadDir(b.root)
	if e != nil {
		return 0, 0
	}
	var n, bytes uint64
	for _, entry := range entries {
		if !IsSHA(entry.Name()) {
			continue
		}
		if info, e := entry.Info(); e == nil {
			n++
			bytes += uint64(info.Size())
		}
	}
	return n, bytes
}
func (b *BlobStore) Remove(ctx context.Context, sha string) (bool, error) {
	p, e := b.path(sha)
	if e != nil {
		return false, e
	}
	if e = ctx.Err(); e != nil {
		return false, e
	}
	e = unix.Unlink(p)
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil {
		return false, blobError("remove blob", e)
	}
	return true, nil
}
