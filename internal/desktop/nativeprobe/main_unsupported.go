//go:build !darwin || !cgo

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "nativeprobe requires macOS, a GUI login session, Xcode CLT and CGO_ENABLED=1")
	os.Exit(2)
}
