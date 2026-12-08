package channels

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"
)

func TestAttachmentSourceErrnoOmitsWrappedPath(t *testing.T) {
	err := fmt.Errorf("private outer path: %w", &os.PathError{Op: "lstat", Path: "/private-owner-directory/missing.md", Err: syscall.ENOENT})
	if got := attachmentSourceIOError(err); got != "No such file or directory (os error 2)" {
		t.Fatal(got)
	}
	plain := &os.PathError{Op: "lstat", Path: "/private-owner-directory/missing.md", Err: errors.New("plain source reason")}
	if got := attachmentSourceIOError(plain); got != "plain source reason" {
		t.Fatal(got)
	}
}
