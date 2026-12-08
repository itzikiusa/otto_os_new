package designhall

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestReviewImportIOErrorsRetainSourceErrnoAndHidePathContext(t *testing.T) {
	for _, item := range []struct {
		prefix string
		err    error
		number syscall.Errno
	}{{"file unavailable", &os.PathError{Op: "lstat", Path: "/private/profile/secret-name", Err: syscall.ENOENT}, syscall.ENOENT}, {"attachments root unavailable", &os.LinkError{Op: "readlink", Old: "/private/old", New: "/private/new", Err: syscall.EACCES}, syscall.EACCES}, {"stat", syscall.ENOTDIR, syscall.ENOTDIR}, {"read", syscall.EISDIR, syscall.EISDIR}, {"file unavailable", errors.New("EvalSymlinks: too many links"), syscall.ELOOP}} {
		detail := item.number.Error()
		want := item.prefix + ": " + strings.ToUpper(detail[:1]) + detail[1:] + fmt.Sprintf(" (os error %d)", item.number)
		if got := importIOError(item.prefix, item.err).Error(); got != want || strings.Contains(got, "/private/") {
			t.Fatalf("got %q want %q", got, want)
		}
	}
}
