//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package scripts

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
)

// Rust io::Error's OS display omits Go's syscall/path wrapper. These are source
// child-start/read failures, not an opportunity to expose an executable path.
func sourceIOError(err error) string {
	var number syscall.Errno
	if errors.As(err, &number) {
		text := number.Error()
		if text != "" {
			text = strings.ToUpper(text[:1]) + text[1:]
		}
		return fmt.Sprintf("%s (os error %d)", text, number)
	}
	return err.Error()
}
